package source

import (
	"database/sql"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
)

// RustSec's informational advisories and a project's own cargo ignore list (RFC 0009,
// 2026-12-28): listed, counted in the reason, not graded. Rows a lake stored before the
// informational column get it from the kept feed copies, with no sync by hand.
func TestCargoAside(t *testing.T) {
	rec := func(id, extra, pkg, info string) string {
		if info != "" {
			info = `,"database_specific":{"informational":"` + info + `"}`
		}
		return `{"id":"` + id + `",` + extra + `"summary":"flaw ` + id + `",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"affected":[{"package":{"ecosystem":"crates.io","name":"` + pkg + `"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0.0.0-0"},{"fixed":"9.0.0"}]}]` + info + `}]}`
	}
	high := `"database_specific":{"severity":"HIGH"},`
	feed := map[string]string{
		"1.json": rec("RUSTSEC-2026-0001", "", "paste", "unmaintained"),
		"2.json": rec("RUSTSEC-2026-0002", `"aliases":["GHSA-aaaa-bbbb-cccc"],`, "rand", "unsound"),
		"3.json": rec("GHSA-aaaa-bbbb-cccc", `"aliases":["RUSTSEC-2026-0002"],`+high, "rand", ""),
		"4.json": rec("RUSTSEC-2026-0003", "", "url", ""),     // in both lock files, listed for one
		"5.json": rec("RUSTSEC-2026-0004", "", "rsa", ""),     // xtask only, on the xtask list
		"6.json": rec("RUSTSEC-2026-0005", "", "idna", ""),    // root only, on the default list
		"7.json": rec("RUSTSEC-2026-0006", "", "Ed_ward", ""), // root only, on the xtask list: stays open; the lock file has ed-ward
		// Known exploited: neither informational nor listed sets it aside.
		"8.json": rec("RUSTSEC-2026-0007", `"aliases":["CVE-2026-0007"],`, "kevone", "unsound"),
		// Accepted and rated high: in the default list, marked, and in no count.
		"9.json": rec("RUSTSEC-2026-0008", high, "zed", ""),
	}
	kev := `{"catalogVersion":"2026.11.24","vulnerabilities":[{"cveID":"CVE-2026-0007","vendorProject":"x",
"product":"x","vulnerabilityName":"x","dateAdded":"2026-11-20","shortDescription":"x",
"requiredAction":"x","dueDate":"2026-12-11","knownRansomwareCampaignUse":"Unknown"}]}`
	serveFeeds(t, fakeFeed{"osv:crates.io", advisory.OSV, osvZip(t, feed)},
		fakeFeed{"kev", advisory.KEV, []byte(kev)})
	lock := func(names ...string) string {
		s := "version = 3\n\n[[package]]\nname = \"app\"\nversion = \"0.1.0\"\n"
		for _, n := range names {
			s += "\n[[package]]\nname = \"" + n + "\"\nversion = \"1.0.0\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\n"
		}
		return s
	}
	w := gittest.Init(t)
	gittest.Commit(t, w, "Cargo.lock", lock("paste", "rand", "url", "idna", "ed-ward", "kevone", "zed"), "root")
	gittest.Commit(t, w, "ci/xtask/Cargo.lock", lock("rsa", "url"), "xtask")
	gittest.Commit(t, w, "ci/do-audit.sh", `#!/usr/bin/env bash

set -e

here="$(dirname "$0")"
src_root="$(readlink -f "${here}/..")"

cd "${src_root}"

# cargo-audit has no way to do this nicely
dep_tree_filter="grep -Ev '│|└|├|─'"

while [[ -n $1 ]]; do
  if [[ $1 = "--display-dependency-trees" ]]; then
    dep_tree_filter="cat"
    shift
  fi
done

default_args=(
  # no fixed upgrade for us
  --ignore RUSTSEC-2026-0005
  --ignore RUSTSEC-2026-0003
  --ignore RUSTSEC-2026-0099
  --ignore RUSTSEC-2026-0007
  --ignore RUSTSEC-2026-0008
)
xtask_args=(
  --ignore RUSTSEC-2026-0004
  --ignore RUSTSEC-2026-0006
)
lock_files="$(git ls-files ':**Cargo.lock')"

for lock_file in $lock_files; do
  args=()
  case "$lock_file" in
  ci/xtask/Cargo.lock)
    args=("${xtask_args[@]}")
    ;;
  *)
    args=("${default_args[@]}")
    ;;
  esac

  echo "--- [$lock_file]: cargo audit ${args[*]}"

  set +e
  (
    cd "$(dirname "$lock_file")"
    cargo audit --color always "${args[@]}" </dev/null
  ) | $dep_tree_filter
  pipeline_status=("${PIPESTATUS[@]}")
  set -e

  exit_code="${pipeline_status[0]}"
  if [[ $exit_code -ne 0 ]]; then
    exit "$exit_code"
  fi
done
`, "audit")
	gittest.Commit(t, w, "deny.toml", "[advisories\n", "broken")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}

	// The rows as a lake of an earlier release holds them: no informational column.
	stripped := dropInformational(t, s.Dir)
	if stripped == 0 {
		t.Fatal("no advisory files to strip")
	}
	sec := f.srv.Security()
	lacks := func() bool {
		st, release, err := sec.s.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		lacking, err := st.engine.AdvisoriesLackInformational(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return lacking
	}
	if !lacks() {
		t.Fatal("the fixture's rows carry informational, so nothing is tested")
	}
	if _, _, err := sec.FirstSync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if lacks() {
		t.Fatal("the stored rows still lack informational after FirstSync")
	}

	// The scheduled `ahto security sync` of a public gateway fills old rows too, with every
	// feed answering "not modified".
	dropInformational(t, s.Dir)
	if _, err := sec.write(t.Context(), func(l *lake.Lake) (advisory.Report, error) {
		return advisory.Sync(t.Context(), l, advisory.Options{Client: &http.Client{Transport: notModified{}}})
	}); err != nil {
		t.Fatal(err)
	}
	if lacks() {
		t.Fatal("a sync with unchanged feeds left the rows without informational")
	}

	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	assertAsideAgrees(t, f, repo, map[string]int64{"unmaintained": 1, "accepted_by_project": 3})
	for _, want := range []string{"1 informational (1 unmaintained), listed, not counted", "3 accepted by the project's own list (1 high, 2 not rated), listed, not counted"} {
		if !strings.Contains(p.GetGradeReason(), want) {
			t.Errorf("reason %q lacks %q", p.GetGradeReason(), want)
		}
	}
	if w := p.GetVex().GetWarnings(); len(w) != 1 || !strings.HasPrefix(w[0], "deny.toml: not read") {
		t.Errorf("warnings = %q", w)
	}
	var fl securityv1.ListFindingsResponse
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}}, &fl)
	open := map[string]bool{}
	var shown []*securityv1.Finding
	for _, x := range fl.GetFindings() {
		if x.GetAside() != "" {
			shown = append(shown, x)
			continue
		}
		open[x.GetPackage()] = true
	}
	if len(open) != 4 || !open["kevone"] || !open["rand"] || !open["url"] || !open["ed-ward"] {
		t.Errorf("open = %v", open)
	}
	if len(shown) != 1 || shown[0].GetPackage() != "zed" || shown[0].GetAside() != "accepted_by_project" ||
		!strings.HasPrefix(shown[0].GetAsideReason(), "ci/do-audit.sh:") {
		t.Errorf("accepted and shown = %v", shown)
	}
	for _, name := range []string{"ed-ward", "Ed_ward", "ed_ward"} { // the list of advisories takes each spelling too
		var al securityv1.SearchAdvisoriesResponse
		f.rest(t, "/v1/security/advisories", url.Values{"package": {name}}, &al)
		if as := al.GetAdvisories(); len(as) != 1 || as[0].GetId() != "RUSTSEC-2026-0006" {
			t.Errorf("advisories of %s = %v", name, as)
		}
	}
	// The shown row is in no count: the list's numbers are the posture's graded ones.
	sum := func(fs []*securityv1.Facet) (n int64) {
		for _, x := range fs {
			n += x.GetCount()
		}
		return n
	}
	if fl.GetTotal() != 4 || p.GetGradedFindings() != 4 || !slices.EqualFunc(fl.GetSeverities(), p.GetGradedBySeverity(),
		func(x, y *securityv1.Facet) bool { return proto.Equal(x, y) }) ||
		fl.GetKev() != 1 || fl.GetFixable() != p.GetGradedFixable() ||
		sum(fl.GetEcosystems()) != 4 || sum(fl.GetKinds()) != 4 || sum(fl.GetFolders()) != 4 {
		t.Errorf("list: total %d, severities %v, kev %d, fixable %d, facets %v %v %v; posture: graded %d %v, fixable %d",
			fl.GetTotal(), fl.GetSeverities(), fl.GetKev(), fl.GetFixable(), fl.GetEcosystems(), fl.GetKinds(), fl.GetFolders(),
			p.GetGradedFindings(), p.GetGradedBySeverity(), p.GetGradedFixable())
	}
	// Paging goes over the rows, the shown one among them.
	var page securityv1.ListFindingsResponse
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "page_size": {"4"}}, &page)
	if len(page.GetFindings()) != 4 || page.GetNextPageToken() == "" || page.GetTotal() != 4 {
		t.Errorf("first page: %d rows, total %d, next %q", len(page.GetFindings()), page.GetTotal(), page.GetNextPageToken())
	}
	// The stream sends it too, marked.
	streamed := false
	_, body := f.get(t, "/v1/security/findings/stream?repo="+url.QueryEscape(repo))
	sse(t, body, func(data []byte) {
		m := &securityv1.StreamFindingsResponse{}
		if err := protojson.Unmarshal(data, m); err != nil {
			t.Fatal(err)
		}
		streamed = streamed || m.GetFinding().GetPackage() == "zed" && m.GetFinding().GetAside() == "accepted_by_project"
	})
	if !streamed {
		t.Error("the stream lacks the accepted high finding")
	}
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "aside_reason": {"accepted_by_project"}, "aside": {"true"}}, &fl)
	for _, x := range fl.GetFindings() {
		if !strings.HasPrefix(x.GetAsideReason(), "ci/do-audit.sh:") {
			t.Errorf("%s: reason %q", x.GetPackage(), x.GetAsideReason())
		}
	}
}

// dropInformational rewrites the lake's advisory files without the informational column.
// notModified answers every request 304, as a feed that has not changed does.
type notModified struct{}

func (notModified) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusNotModified, Status: "304 Not Modified", Body: http.NoBody, Request: r}, nil
}

func dropInformational(t *testing.T, dir string) (n int) {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".parquet") ||
			!strings.Contains(path, "advisory_events") && !strings.Contains(path, "advisory_versions") {
			return err
		}
		// A file an earlier call stripped, and a later run replaced, may still be on disk.
		var has int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM parquet_schema('"+path+"') WHERE name = 'informational'").Scan(&has); err != nil || has == 0 {
			return err
		}
		if _, err := db.ExecContext(t.Context(), "COPY (SELECT * EXCLUDE (informational) FROM read_parquet('"+path+"', hive_partitioning = false)) TO '"+path+".old' (FORMAT parquet)"); err != nil {
			return err
		}
		n++
		return os.Rename(path+".old", path)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}
