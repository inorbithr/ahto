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
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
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

// TestVersionRangesDecide: an advisory's version ranges (ECOSYSTEM) decide a commit range
// match when the head's version is known, for any repository. The kernel's records (seen on
// the demo on 2026-12-07) list a stable backport as the fixed commit, which a crawl of the
// default branch never holds; a release branch's backport in any project is the same. The
// version comes from a declared file (Makefile, package.json), else the highest release tag
// the head reaches. Unknown version: the commit ranges decide alone.
func TestVersionRangesDecide(t *testing.T) {
	kernelHead := "VERSION = 7\nPATCHLEVEL = 3\nSUBLEVEL = 0\nEXTRAVERSION = -rc2\nNAME = Test\n"
	kernelStable := "VERSION = 7\nPATCHLEVEL = 2\nSUBLEVEL = 5\nEXTRAVERSION =\nNAME = Test\n"
	type vers struct{ eco, rt, pkg, lo, old, above string } // the records' ranges for the project
	kernel := vers{"Linux", "ECOSYSTEM", "Kernel", "6.19.0", "7.2.10", "7.3.0"}
	lib := vers{"npm", "ECOSYSTEM", "p", "1.0.0", "2.0.5", "3.0.0"}
	libSemver := vers{"npm", "SEMVER", "p", "1.0.0", "2.0.5", "3.0.0"}
	fixedAtHead := vers{"npm", "ECOSYSTEM", "p", "1.0.0", "2.1.0", "3.0.0"}
	debian := vers{"Debian:12", "ECOSYSTEM", "p", "1.0.0", "2.0.5", "3.0.0"}
	// 0101 fixed below the head (the demo's shape); 0102 open, no fix; 0103 fixed above the
	// head; 0104 a record with commit ranges only.
	all := "0101 0102 0103 0104"
	for _, c := range []struct {
		name  string
		v     vers
		files map[string]string
		tag   string
		want  string
	}{
		{"kernel mainline head, Makefile 7.3-rc", kernel, map[string]string{"Makefile": kernelHead}, "", "0102 0103 0104"},
		{"kernel stable head 7.2.5", kernel, map[string]string{"Makefile": kernelStable}, "", all},
		{"kernel, no version known", kernel, nil, "", all},
		{"library main bumped to a pre-release after a backport", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-dev"}`}, "", "0102 0103 0104"},
		{"library file names a release a tag names", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0"}`}, "v2.1.0", "0102 0103 0104"},
		{"library file is ahead of the commit: release 2.1.0, no tag", fixedAtHead, map[string]string{"package.json": `{"name":"p","version":"2.1.0"}`}, "", all},
		{"library release branch before the backport", lib, map[string]string{"package.json": `{"name":"p","version":"2.0.1-dev"}`}, "", all},
		{"library pre-release 2.1.0-rc1 before its release", fixedAtHead, map[string]string{"package.json": `{"name":"p","version":"2.1.0-rc1"}`}, "", all},
		{"monorepo root file against another package's range", lib, map[string]string{"package.json": `{"name":"root","version":"2.1.0-rc1"}`}, "", all},
		{"a distro's range against an upstream version", debian, map[string]string{"package.json": `{"name":"p","version":"2.1.0-rc1"}`}, "", all},
		{"version from a release tag, SEMVER ranges", libSemver, nil, "v2.1.0", "0102 0103 0104"},
		{"version from a release tag, ECOSYSTEM ranges do not apply", lib, nil, "v2.1.0", all},
		{"tag that is no release", libSemver, nil, "nightly", all},
		// A hyphen alone is no pre-release: a packaging or post-release suffix does not sort
		// below its release, so the file may be ahead of the commit (found 2026-12-07, #1106).
		{"file with a packaging suffix 2.1.0-1 is not trusted", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-1"}`}, "", all},
		{"file with a distro suffix 2.1.0-r1 is not trusted", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-r1"}`}, "", all},
		{"VERSION file with a post-release suffix 2.1.0-2 is not trusted", libSemver, map[string]string{"VERSION": "2.1.0-2\n"}, "", all},
		{"pre-release dev.3 still trusted", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-dev.3"}`}, "", "0102 0103 0104"},
		{"pre-release beta2 still trusted", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-beta2"}`}, "", "0102 0103 0104"},
		{"marker in capitals -RC1 still trusted", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-RC1"}`}, "", "0102 0103 0104"},
		{"bare marker -rc still trusted", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-rc"}`}, "", "0102 0103 0104"},
		{"-devel is no marker", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-devel"}`}, "", all},
		{"-predicate is no marker", lib, map[string]string{"package.json": `{"name":"p","version":"2.1.0-predicate"}`}, "", all},
		// A tag floor never clears a range through "introduced": the true version may be higher.
		{"untrusted file 2.1.0-1, tag floor 1.9.0 below introduced 2.0.0", vers{"npm", "SEMVER", "p", "2.0.0", "2.5.0", "3.0.0"}, map[string]string{"package.json": `{"name":"p","version":"2.1.0-1"}`}, "v1.9.0", all},
		{"plain file 2.1.0 without its tag, tag floor 1.9.0 below introduced 2.0.0", vers{"npm", "SEMVER", "p", "2.0.0", "2.5.0", "3.0.0"}, map[string]string{"package.json": `{"name":"p","version":"2.1.0"}`}, "v1.9.0", all},
		{"untrusted file 2.1.0-1, tag floor 2.1.0 above fixed 2.0.5 still clears", libSemver, map[string]string{"package.json": `{"name":"p","version":"2.1.0-1"}`}, "v2.1.0", "0102 0103 0104"},
		// Per-package tags in a monorepo: a bare v3.0.0 may be another package's.
		{"monorepo with per-package tags, SEMVER range of package p", libSemver, nil, "v2.1.0 p-v1.2.0", all},
		{"pkg@1.2.0 tag is per-package", libSemver, nil, "v2.1.0 p@1.2.0", all},
		{"monorepo with per-package tags, range names the repository", vers{"npm", "SEMVER", "@repo", "1.0.0", "2.0.5", "3.0.0"}, nil, "v2.1.0 p-v1.2.0", "0102 0103 0104"},
		{"SEMVER range of another package than the file names", libSemver, map[string]string{"package.json": `{"name":"root","version":"2.1.0-rc1"}`}, "", all},
		{"repository-wide tags, SEMVER range still decides", libSemver, nil, "v2.1.0 v2.0.0", "0102 0103 0104"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w0 := gittest.Init(t)
			gittest.Commit(t, w0, "a.c", "int a;\n", "base")
			intro := gittest.Commit(t, w0, "b.c", "int b;\n", "introduce the flaw")
			for _, tag := range strings.Fields(c.tag) {
				gittest.Git(t, w0, "tag", tag)
			}
			head := gittest.Commit(t, w0, "d.c", "int d;\n", "head")
			for name, body := range c.files {
				head = gittest.Commit(t, w0, name, body, "version")
			}
			gittest.Git(t, w0, "tag", "nightly-head")
			if c.v.pkg == "@repo" { // the range's package is this repository
				c.v.pkg = filepath.Base(w0)
			}
			missing := strings.Repeat("d", 40) // a release branch's backport the crawl does not hold
			repoURL := "file://" + w0
			rec := func(id, git, eco string) string {
				affected := `{"ranges":[{"type":"GIT","repo":"` + repoURL + `","events":[` + git + `]}]}`
				if eco != "" {
					affected += `,{"package":{"name":"` + c.v.pkg + `","ecosystem":"` + c.v.eco + `"},"ranges":[{"type":"` + c.v.rt + `","events":[` + eco + `]}]}`
				}
				return `{"id":"` + id + `","aliases":["CVE-` + id[4:] + `"],"summary":"flaw ` + id + `",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z","affected":[` + affected + `]}`
			}
			fixedGit := `{"introduced":"` + intro + `"},{"fixed":"` + missing + `"}`
			recs := map[string]string{
				"a.json": rec("GIT-2026-0101", fixedGit, `{"introduced":"`+c.v.lo+`"},{"fixed":"`+c.v.old+`"}`),
				"b.json": rec("GIT-2026-0102", fixedGit, `{"introduced":"`+c.v.lo+`"}`),
				"c.json": rec("GIT-2026-0103", fixedGit, `{"introduced":"`+c.v.lo+`"},{"fixed":"`+c.v.above+`"}`),
				"d.json": rec("GIT-2026-0104", fixedGit, ""),
			}
			// AHTO_BENCH_KERNEL=n adds n records of the demo's shape and logs the cold time of
			// the head's findings (a bench of the kernel step, not a check).
			n, _ := strconv.Atoi(os.Getenv("AHTO_BENCH_KERNEL"))
			for i := range n {
				recs[fmt.Sprintf("x%d.json", i)] = rec(fmt.Sprintf("GIT-2026-%04d", 1000+i), fixedGit, `{"introduced":"`+c.v.lo+`"},{"fixed":"`+c.v.old+`"}`)
			}
			osvFeed(t, "osv:GIT", recs)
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
			start := time.Now()
			f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "commit": {head}}, &fl)
			if n > 0 {
				t.Logf("%s records=%d findings at the head: %v", c.name, n+4, time.Since(start))
				return
			}
			var out []string
			for _, x := range fl.GetFindings() {
				out = append(out, strings.TrimPrefix(x.GetAdvisory().GetId(), "GIT-2026-"))
			}
			slices.Sort(out)
			if got := strings.Join(out, " "); got != c.want {
				t.Errorf("findings = %q, want %q", got, c.want)
			}
			// The MCP tool answers the same: a fixture advisory, a tiny repo, one call.
			session := mcpSession(t, f.url, "", nil)
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "security_list_findings",
				Arguments: map[string]any{"repo": repo, "commit": head}})
			if err != nil || res.IsError || len(res.Content) == 0 {
				t.Fatalf("security_list_findings: %v %v", err, res)
			}
			text := res.Content[0].(*mcp.TextContent).Text
			for _, id := range []string{"0101", "0102", "0103", "0104"} {
				if strings.Contains(text, "GIT-2026-"+id) != strings.Contains(" "+c.want+" ", " "+id+" ") {
					t.Errorf("security_list_findings: %s presence wrong in %s", id, text)
				}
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

	// The security rows of a symbol are the same from the kept fix commits as from the tables.
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	r := st.repos[repo]
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	rows := func(q string) (out string) {
		t.Helper()
		if err := r.Each(t.Context(), `SELECT commit_oid, advisory_id, cve, severity, kev, rank, author_time, subject FROM (`+q+`) ORDER BY ALL`, nil, func(row []any) error {
			out += fmt.Sprintln(row...)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, commits := range []string{"SELECT '" + c2 + "' AS commit_oid", "SELECT commit_oid FROM commits", "SELECT '" + strings.Repeat("0", 40) + "' AS commit_oid"} {
		want := rows(fixesSQL(commits))
		if err := keepFixes(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		q := fixesOf(t.Context(), r, head, commits)
		if q == fixesSQL(commits) {
			t.Fatal("the kept fix commits are not used")
		}
		if got := rows(q); got != want || (want == "") != strings.Contains(commits, "0000000") {
			t.Errorf("%s: kept %s, tables %s", commits, got, want)
		}
	}
}
