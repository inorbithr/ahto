package source

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/protocol"
)

// fakeFeed is one advisory feed body for serveFeeds.
type fakeFeed struct {
	name string
	kind advisory.Kind
	body []byte
}

// serveFeeds serves each feed from one local server in place of advisory.Feeds for the test,
// and restores the list when the test ends. It returns the server URL. A request for any other path is a 404.
func serveFeeds(t *testing.T, feeds ...fakeFeed) string {
	t.Helper()
	bodies := map[string][]byte{}
	list := make([]advisory.Feed, 0, len(feeds))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := bodies[r.URL.Path]; ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	for i, f := range feeds {
		path := fmt.Sprintf("/feed%d", i)
		bodies[path] = f.body
		list = append(list, advisory.Feed{Name: f.name, URL: srv.URL + path, Kind: f.kind, Default: true})
	}
	saved := advisory.Feeds
	advisory.Feeds = list
	t.Cleanup(func() { advisory.Feeds = saved })
	return srv.URL
}

// osvZip packs records (file name to JSON) as one OSV zip feed body.
func osvZip(t *testing.T, records map[string]string) []byte {
	t.Helper()
	var zb bytes.Buffer
	z := zip.NewWriter(&zb)
	for file, rec := range records {
		w, _ := z.Create(file)
		_, _ = w.Write([]byte(rec))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return zb.Bytes()
}

// osvFeed serves records as one OSV zip feed in place of advisory.Feeds for the test.
func osvFeed(t *testing.T, name string, records map[string]string) {
	t.Helper()
	serveFeeds(t, fakeFeed{name, advisory.OSV, osvZip(t, records)})
}

// TestCommitFindings matches advisories whose ranges are commits (OSV GIT ranges) against
// a repository with a stable branch: introduced and fixed on the branch read, fixed only
// on another branch, fixed by a commit the lake does not have, last_affected, another
// repository's range, and a range that starts on the other branch.
func TestCommitFindings(t *testing.T) {
	w0 := gittest.Init(t)
	c1 := gittest.Commit(t, w0, "a.c", "int a;\n", "one")
	gittest.Git(t, w0, "tag", "v1") // the crawl takes every tag
	gittest.Git(t, w0, "checkout", "-q", "-b", "stable")
	s1 := gittest.Commit(t, w0, "a.c", "int a = 0;\n", "fix on stable")
	gittest.Git(t, w0, "tag", "v1.0.1")
	gittest.Git(t, w0, "checkout", "-q", "main")
	c2 := gittest.Commit(t, w0, "b.c", "int b;\n", "two")
	c3 := gittest.Commit(t, w0, "c.c", "int c;\n", "three")
	repoURL := "file://" + w0
	missing := strings.Repeat("d", 40)
	rec := func(id, sev, repo, events string) string {
		return `{"id":"` + id + `","aliases":["CVE-` + id[4:] + `"],"summary":"flaw ` + id + `",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"severity":[{"type":"CVSS_V3","score":"` + sev + `"}],
"affected":[{"ranges":[{"type":"GIT","repo":"` + repo + `","events":[` + events + `]}]}]}`
	}
	crit := "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"
	low := "CVSS:3.1/AV:L/AC:H/PR:H/UI:R/S:U/C:L/I:N/A:N"
	osvFeed(t, "osv:GIT", map[string]string{
		// Fixed only on stable, and by a commit the lake does not have: open on main.
		"a.json": rec("GIT-2026-0001", crit, repoURL, `{"introduced":"`+c1+`"},{"fixed":"`+missing+`"},{"fixed":"`+s1+`"}`),
		// Fixed on main by c2: open at c1 only.
		"b.json": rec("GIT-2026-0002", low, repoURL+"/", `{"introduced":"`+c1+`"},{"fixed":"`+c2+`"}`),
		// From the start up to c1: open at c1 only.
		"c.json": rec("GIT-2026-0003", low, repoURL, `{"introduced":"0"},{"last_affected":"`+c1+`"}`),
		// Another repository.
		"d.json": rec("GIT-2026-0004", crit, "https://github.com/example/other", `{"introduced":"0"}`),
		// Introduced on stable only: never on main.
		"e.json": rec("GIT-2026-0005", crit, repoURL, `{"introduced":"`+s1+`"}`),
	})

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w0, false)
	f := serveWith(t, w0, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()

	var fl securityv1.ListFindingsResponse
	ids := func() []string {
		var out []string
		for _, x := range fl.GetFindings() {
			out = append(out, x.GetAdvisory().GetId())
		}
		return out
	}
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}}, &fl)
	if fl.GetTotal() != 1 || fl.GetCommit() != c3 {
		t.Fatalf("findings at the head = %v %v", ids(), &fl)
	}
	x := fl.GetFindings()[0]
	if x.GetKind() != "vulnerable_commit" || x.GetId() != "vulnerable_commit:GIT-2026-0001" ||
		x.GetIntroducedCommit() != c1 || x.GetFixedCommit() != s1 || len(x.GetFixedCommits()) != 2 ||
		x.GetFixedCommits()[1] != missing || x.GetRule() != "git" || x.GetEcosystem() != "GIT" || x.GetDirect() ||
		x.GetAdvisory().GetSeverity() != securityv1.Severity_SEVERITY_CRITICAL {
		t.Fatalf("finding = %v", x)
	}
	if k := fl.GetKinds(); len(k) != 5 || k[0].GetValue() != "vulnerable_dependency" || k[0].GetCount() != 0 ||
		k[1].GetValue() != "vulnerable_commit" || k[1].GetCount() != 1 || fl.GetFixable() != 1 {
		t.Fatalf("kinds = %v, fixable %d", k, fl.GetFixable())
	}

	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "commit": {c1}}, &fl)
	if got := strings.Join(ids(), " "); fl.GetTotal() != 3 || !strings.Contains(got, "GIT-2026-0001") ||
		!strings.Contains(got, "GIT-2026-0002") || !strings.Contains(got, "GIT-2026-0003") {
		t.Fatalf("findings at c1 = %s", got)
	}
	for _, x := range fl.GetFindings() {
		if x.GetAdvisory().GetId() == "GIT-2026-0003" && (x.GetIntroducedCommit() != "0" || x.GetFixedCommit() != "") {
			t.Fatalf("from the start = %v", x)
		}
	}
	// A commit finding's ecosystem is the advisory's or GIT, not a manifest one: it stays
	// filterable on the list and the stream, and a value no finding holds is empty, not 400.
	for _, route := range []string{"/v1/security/findings", "/v1/security/findings/stream"} {
		for eco, want := range map[string]string{"GIT": "GIT-2026-0001", "git": "GIT-2026-0001", "bogus": ""} {
			resp, body := f.get(t, route+"?repo="+url.QueryEscape(repo)+"&ecosystem="+eco)
			if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "GIT-2026-0001") != (want != "") {
				t.Errorf("ecosystem %s on %s: %d %s", eco, route, resp.StatusCode, body)
			}
		}
	}
	// The kind filter narrows, and its facet counts before it narrows.
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "commit": {c1}, "kinds": {"vulnerable_dependency"}}, &fl)
	if fl.GetTotal() != 0 || fl.GetKinds()[1].GetCount() != 3 {
		t.Fatalf("dependency findings at c1 = %v", &fl)
	}
	if code, body := f.get(t, "/v1/security/findings?repo="+url.QueryEscape(repo)+"&kinds=nope"); code.StatusCode != http.StatusBadRequest {
		t.Fatalf("an unknown kind: %d %s", code.StatusCode, body)
	}

	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	if p.GetGrade() != securityv1.Grade_GRADE_E || p.GetFindings() != 1 || p.GetFixable() != 1 || len(p.GetByKind()) != 5 ||
		p.GetByKind()[1].GetCount() != 1 || p.GetAdvisories() != 1 {
		t.Fatalf("posture = %v", &p)
	}
}

// TestKernelStableOnlyFix is the shape of the kernel CNA's records (seen on the demo on
// 2026-12-07): one GIT range, introduced on the mainline, fixed by one stable backport that
// the mainline head does not have. The head is not made vulnerable by it. A kernel range
// whose fix is unknown to the lake, or lies ahead of the commit, or is missing, stays open,
// and so does a stable-only fix on a repository that is not the kernel.
func TestKernelStableOnlyFix(t *testing.T) {
	for _, kernel := range []bool{true, false} {
		t.Run(fmt.Sprint("kernel=", kernel), func(t *testing.T) {
			w0 := gittest.Init(t)
			gittest.Commit(t, w0, "a.c", "int a;\n", "base")
			intro := gittest.Commit(t, w0, "b.c", "int b;\n", "introduce the flaw")
			gittest.Git(t, w0, "tag", "v1")
			gittest.Git(t, w0, "checkout", "-q", "-b", "stable")
			backport := gittest.Commit(t, w0, "b.c", "int b = 0;\n", "backport on stable")
			gittest.Git(t, w0, "tag", "v1.0.1")
			gittest.Git(t, w0, "checkout", "-q", "main")
			ahead := gittest.Commit(t, w0, "c.c", "int c;\n", "mainline fix")
			head := gittest.Commit(t, w0, "d.c", "int d;\n", "head")
			gittest.Git(t, w0, "tag", "v2")
			missing := strings.Repeat("d", 40)
			repoURL := "file://" + w0
			if kernel {
				repoURL = "https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git"
			}
			rec := func(id, events string) string {
				return `{"id":"` + id + `","aliases":["CVE-` + id[4:] + `"],"summary":"flaw ` + id + `",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"affected":[{"ranges":[{"type":"GIT","repo":"` + repoURL + `","events":[` + events + `]}]},
{"package":{"name":"Kernel","ecosystem":"Linux"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"6.19.0"},{"fixed":"7.2.10"}]}]}]}`
			}
			recs := map[string]string{
				// The demo's shape: the only fix is a stable backport.
				"a.json": rec("GIT-2026-0101", `{"introduced":"`+intro+`"},{"fixed":"`+backport+`"}`),
				// A real open kernel flaw: the fix is not in the lake yet.
				"b.json": rec("GIT-2026-0102", `{"introduced":"`+intro+`"},{"fixed":"`+missing+`"}`),
				// Fixed by a commit ahead of intro: open there, fixed at the head.
				"c.json": rec("GIT-2026-0103", `{"introduced":"`+intro+`"},{"fixed":"`+ahead+`"}`),
				// No fix at all.
				"d.json": rec("GIT-2026-0104", `{"introduced":"`+intro+`"}`),
			}
			// AHTO_BENCH_KERNEL=n adds n stable-only records and logs the cold time of the
			// head's findings (a bench of the kernel step, not a check).
			n, _ := strconv.Atoi(os.Getenv("AHTO_BENCH_KERNEL"))
			for i := range n {
				recs[fmt.Sprintf("x%d.json", i)] = rec(fmt.Sprintf("GIT-2026-%04d", 1000+i), `{"introduced":"`+intro+`"},{"fixed":"`+backport+`"}`)
			}
			osvFeed(t, "osv:GIT", recs)
			var s lake.Settings
			s.SetDefaults()
			s.Dir = filepath.Join(t.TempDir(), "lake")
			if kernel { // crawl the local copy as the kernel's mirror
				l := laketest.OpenWrite(t, s)
				in, err := crawl.ResolveInputs(s, []string{w0})
				if err != nil {
					t.Fatal(err)
				}
				in[0].Remote.IdentityKey = "github.com/torvalds/linux"
				if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{Tags: []string{"*"}}}); err != nil {
					t.Fatal(err)
				}
				_ = l.Close()
			} else {
				crawlInto(t, s, w0, false)
			}
			f := serveWith(t, w0, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
				local, err := src.Security().Local()
				if err != nil {
					t.Fatal(err)
				}
				return []protocol.Local{local}, nil
			})
			if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
				t.Fatalf("sync: %d %s", code, body)
			}
			var repos sourcev1.ListRepositoriesResponse
			f.rest(t, "/v1/source/repositories", nil, &repos)
			repo := repos.GetRepositories()[0].GetId()
			at := func(commit string) string {
				var fl securityv1.ListFindingsResponse
				f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "commit": {commit}}, &fl)
				var out []string
				for _, x := range fl.GetFindings() {
					out = append(out, strings.TrimPrefix(x.GetAdvisory().GetId(), "GIT-2026-"))
				}
				slices.Sort(out)
				return strings.Join(out, " ")
			}
			wantHead, wantIntro := "0101 0102 0104", "0101 0102 0103 0104"
			if kernel { // at the head 0101 is stable-only; at intro the backport descends from it
				wantHead = "0102 0104"
			}
			start := time.Now()
			got := at(head)
			if n > 0 {
				t.Logf("kernel=%v records=%d findings at the head: %v", kernel, n+4, time.Since(start))
				return
			}
			// The MCP tool answers the same: a fixture advisory, a tiny repo, one call.
			session := mcpSession(t, f.url, "", nil)
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "security_list_findings",
				Arguments: map[string]any{"repo": repo, "commit": head}})
			if err != nil || res.IsError || len(res.Content) == 0 {
				t.Fatalf("security_list_findings: %v %v", err, res)
			}
			text := res.Content[0].(*mcp.TextContent).Text
			if kernel == strings.Contains(text, "GIT-2026-0101") || !strings.Contains(text, "GIT-2026-0102") {
				t.Errorf("security_list_findings at the head (kernel=%v) = %s", kernel, text)
			}
			if got != wantHead {
				t.Errorf("at the head = %q, want %q", got, wantHead)
			}
			if got := at(intro); got != wantIntro {
				t.Errorf("at the introducing commit = %q, want %q", got, wantIntro)
			}
		})
	}
}

// TestSecurityFixCommits finds fix commits by the ids their messages name: a CVE an
// advisory has as its alias, a GHSA id in another case, an id no advisory has, and text
// that only looks like an id (study 0031, G3).
func TestSecurityFixCommits(t *testing.T) {
	duckdbtest.NeedArrow(t)
	w0 := gittest.Init(t)
	gittest.Commit(t, w0, "a.c", "int a;\n", "one")
	c2 := gittest.Commit(t, w0, "b.c", "int b;\n", "fix overflow (CVE-2026-0002)")
	c3 := gittest.Commit(t, w0, "c.c", "int c;\n", "net: reject long headers\n\nFixes GHSA-C3FG-h4jm-p5qr.")
	c4 := gittest.Commit(t, w0, "d.c", "int d;\n", "parser: harden against cve-2025-12345")
	gittest.Commit(t, w0, "e.c", "int e;\n", "docs: CVE- naming and GHSA-xyz are not ids")
	gittest.Git(t, w0, "tag", "v1") // the crawl takes every tag
	other := `"affected":[{"ranges":[{"type":"GIT","repo":"https://github.com/example/other","events":[{"introduced":"0"}]}]}]}`
	osvFeed(t, "osv:GIT", map[string]string{
		"a.json": `{"id":"GIT-2026-0002","aliases":["CVE-2026-0002"],"summary":"overflow","modified":"2026-11-01T10:00:00Z",
"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}],` + other,
		"b.json": `{"id":"GHSA-c3fg-h4jm-p5qr","summary":"long headers","modified":"2026-11-01T10:00:00Z",
"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:L/AC:H/PR:H/UI:R/S:U/C:L/I:N/A:N"}],` + other,
	})

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w0, false)
	f := serveWith(t, w0, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: f.srv.FunctionResolve(), Builtins: f.srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(t.Context()) })
	call := func(args map[string]string) map[string][]string {
		t.Helper()
		got, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "security_fix_commits", Repository: repo, Args: args})
		if err != nil || got.GetError() != nil {
			t.Fatalf("call %v: %v %v", args, got, err)
		}
		cols := map[string][]string{}
		for _, c := range got.GetRows().GetColumns() {
			for i, v := range c.GetStrings() {
				if len(c.GetNulls()) > i && c.GetNulls()[i] {
					v = "null"
				}
				cols[c.GetName()] = append(cols[c.GetName()], v)
			}
		}
		return cols
	}

	got := call(nil)
	want := map[string][]string{
		"commit_oid":  {c2, c3, c4},
		"advisory_id": {"GIT-2026-0002", "GHSA-c3fg-h4jm-p5qr", "CVE-2025-12345"},
		"cve":         {"CVE-2026-0002", "null", "CVE-2025-12345"},
		"severity":    {"critical", "low", "null"},
		"found_by":    {"message", "message", "message"},
		"subject":     {"fix overflow (CVE-2026-0002)", "net: reject long headers", "parser: harden against cve-2025-12345"},
	}
	for k, v := range want {
		if strings.Join(got[k], " | ") != strings.Join(v, " | ") {
			t.Fatalf("%s = %q, want %q", k, got[k], v)
		}
	}
	if got := call(map[string]string{"severity": "high"}); strings.Join(got["commit_oid"], " ") != c2 {
		t.Fatalf("severity high = %q", got["commit_oid"])
	}
	if got := call(map[string]string{"kev": "only"}); len(got["commit_oid"]) != 0 {
		t.Fatalf("kev only = %q", got["commit_oid"])
	}
}
