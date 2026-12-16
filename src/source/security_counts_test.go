package source

import (
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

// countsFixture syncs two small feeds and crawls a repository that pins one Go module in
// its root go.mod and another only in a generator module (_gen/go.mod, set aside).
func countsFixture(t *testing.T) (f *fixtureServer, repo string) {
	t.Helper()
	rec := func(id, extra string, affected ...string) string {
		return `{"id":"` + id + `","aliases":["CVE-` + id[len(id)-4:] + `"],"summary":"flaw ` + id + `",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",` + extra + `
"affected":[` + strings.Join(affected, ",") + `]}`
	}
	pkg := func(eco, name string) string {
		return `{"package":{"ecosystem":"` + eco + `","name":"` + name + `"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"9.0.0"}]}]}`
	}
	serveFeeds(t,
		fakeFeed{"osv:Go", advisory.OSV, osvZip(t, map[string]string{
			"1.json": rec("GO-2026-0001", "", pkg("Go", "example.com/fetch")),
			"2.json": rec("GO-2026-0002", "", pkg("Go", "example.com/gen")),
			"3.json": rec("GO-2026-0003", `"withdrawn":"2026-11-02T10:00:00Z",`, pkg("Go", "example.com/other")), // withdrawn
			"4.json": rec("GO-2026-0004", "", pkg("npm", "left-pad")),                                            // a Go feed record, no Go package
		})},
		fakeFeed{"osv:npm", advisory.OSV, osvZip(t, map[string]string{
			"5.json": rec("GHSA-2026-0005", "", pkg("npm", "left-pad"), pkg("Go", "example.com/both")), // names a Go package, other feed
			"6.json": rec("GO-2026-0001", "", pkg("Go", "example.com/fetch")),                          // an id the Go feed gave first
			"7.json": rec("GHSA-2026-0007", "", pkg("Go", "example.com/gen")),                          // a second advisory for the aside module
		})})
	w := gittest.Init(t)
	gittest.Commit(t, w, "go.mod", "module x\n\ngo 1.25\n\nrequire example.com/fetch v1.4.0\n", "root")
	gittest.Commit(t, w, "_gen/go.mod", "module x/gen\n\ngo 1.25\n\nrequire example.com/gen v1.0.0\n", "gen")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f = serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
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
	return f, repos.GetRepositories()[0].GetId()
}

// TestDependencyAside (#1200): the dependency list says which vulnerable dependencies the
// findings list sets aside, with the same reason, so the two tabs agree.
func TestDependencyAside(t *testing.T) {
	f, repo := countsFixture(t)
	var dl securityv1.ListDependenciesResponse
	f.rest(t, "/v1/security/dependencies", url.Values{"repo": {repo}, "vulnerable_only": {"true"}}, &dl)
	if dl.GetTotal() != 2 || dl.GetAside() != 1 {
		t.Fatalf("vulnerable dependencies = %v", &dl)
	}
	for _, d := range dl.GetDependencies() {
		want := map[string]string{"example.com/fetch": "", "example.com/gen": "tooling"}[d.GetName()]
		if d.GetAside() != want {
			t.Errorf("%s aside = %q, want %q", d.GetName(), d.GetAside(), want)
		}
	}
	// The aside count is dependencies; the findings list counts advisories. example.com/gen has
	// two advisories, so one dependency set aside is two findings set aside.
	var fl securityv1.ListFindingsResponse
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "kinds": {"vulnerable_dependency"}}, &fl)
	if fl.GetTotal() != 1 || fl.GetAside() != 2 || dl.GetAside() != 1 {
		t.Fatalf("findings total %d aside %d, dependencies aside %d", fl.GetTotal(), fl.GetAside(), dl.GetAside())
	}
}

// TestFeedRecordsVersusFacet (#1201): Source.records counts what a feed gave (withdrawn and
// no-Go-package records too, minus ids an earlier feed gave), the ecosystem facet counts
// the advisories that name a package of the ecosystem from any feed, withdrawn left out.
func TestFeedRecordsVersusFacet(t *testing.T) {
	f, _ := countsFixture(t)
	var src securityv1.GetSourcesResponse
	f.rest(t, "/v1/security/sources", nil, &src)
	records := map[string]int64{}
	for _, s := range src.GetSources() {
		records[s.GetName()] = s.GetRecords()
	}
	if records["osv:Go"] != 4 || records["osv:npm"] != 2 { // GO-2026-0001 in osv:npm is a duplicate
		t.Fatalf("records = %v", records)
	}
	var page securityv1.SearchAdvisoriesResponse
	f.rest(t, "/v1/security/advisories", nil, &page)
	facet := map[string]int64{}
	for _, e := range page.GetEcosystems() {
		facet[e.GetValue()] = e.GetCount()
	}
	// Go: GO-0001, GO-0002 and the npm feed's GHSA-0005 and GHSA-0007; not the withdrawn GO-0003, not GO-0004.
	if facet["Go"] != 4 || facet["npm"] != 2 || page.GetTotal() != 5 {
		t.Fatalf("facet = %v total %d", facet, page.GetTotal())
	}
}

// assertAsideAgrees (#1425): GetPosture's aside_by_reason is what ListFindings returns with
// aside set, grouped by Finding.aside, and sums to the posture's aside.
func assertAsideAgrees(t *testing.T, f *fixtureServer, repo string, want map[string]int64) {
	t.Helper()
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	got := map[string]int64{}
	var sum int64
	for _, a := range p.GetAsideByReason() {
		got[a.GetValue()] = a.GetCount()
		sum += a.GetCount()
	}
	var fl securityv1.ListFindingsResponse
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "aside": {"true"}, "page_size": {"500"}}, &fl)
	listed := map[string]int64{}
	for _, x := range fl.GetFindings() {
		listed[x.GetAside()]++
	}
	if !maps.Equal(got, listed) || !maps.Equal(got, want) || sum != p.GetAside() || fl.GetTotal() != p.GetAside() {
		t.Fatalf("posture by reason %v (sum %d, aside %d), list by aside %v (total %d), want %v",
			got, sum, p.GetAside(), listed, fl.GetTotal(), want)
	}
	// Each reason's count is the total ListFindings gives for that reason, every kind, through the server.
	for reason, n := range got {
		var one securityv1.ListFindingsResponse
		f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "aside": {"true"}, "aside_reason": {reason}, "page_size": {"500"}}, &one)
		if one.GetTotal() != n {
			t.Fatalf("aside_reason=%s lists a total of %d, posture counts %d", reason, one.GetTotal(), n)
		}
		for _, x := range one.GetFindings() {
			if x.GetAside() != reason {
				t.Fatalf("aside_reason=%s lists a finding set aside as %q", reason, x.GetAside())
			}
		}
	}
}

// TestPostureAsideByReason (#1425): a dependency set aside as tooling is counted under its reason.
func TestPostureAsideByReason(t *testing.T) {
	f, repo := countsFixture(t)
	assertAsideAgrees(t, f, repo, map[string]int64{"tooling": 2})
}

// postureGradedFixture crawls a repository holding the given files and serves it.
func postureGradedFixture(t *testing.T, files map[string]string) (f *fixtureServer, repo string) {
	t.Helper()
	w := gittest.Init(t)
	for _, p := range slices.Sorted(maps.Keys(files)) {
		gittest.Commit(t, w, p, files[p], p)
	}
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f = serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	return f, repos.GetRepositories()[0].GetId()
}

// assertGradedAgrees (#1470): GetPosture's graded count, fixable and severity facet are the
// total, fixable and severities ListFindings returns over the graded kinds (what the Security
// page reads); the plain findings keep counting the dangerous calls.
func assertGradedAgrees(t *testing.T, f *fixtureServer, repo string, wantFindings, wantGraded int64) {
	t.Helper()
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	var fl securityv1.ListFindingsResponse
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "kinds": query.GradedKinds}, &fl)
	facets := func(fs []*securityv1.Facet) map[string]int64 {
		m := map[string]int64{}
		for _, x := range fs {
			m[x.GetValue()] = x.GetCount()
		}
		return m
	}
	if p.GetFindings() != wantFindings || p.GetGradedFindings() != wantGraded || fl.GetTotal() != wantGraded ||
		p.GetGradedFixable() != fl.GetFixable() || !maps.Equal(facets(p.GetGradedBySeverity()), facets(fl.GetSeverities())) {
		t.Fatalf("posture findings %d graded %d fixable %d by severity %v; list total %d fixable %d severities %v; want %d and %d",
			p.GetFindings(), p.GetGradedFindings(), p.GetGradedFixable(), p.GetGradedBySeverity(),
			fl.GetTotal(), fl.GetFixable(), fl.GetSeverities(), wantFindings, wantGraded)
	}
}

// TestPostureGraded (#1470): with dangerous calls, graded is below findings and equals the
// graded ListFindings; without, graded equals findings.
func TestPostureGraded(t *testing.T) {
	fake := secscantest.Fake()
	call := "package main\n\nimport \"os/exec\"\n\nfunc run(name string) { _ = exec.Command(name, \"-v\").Run() }\n"
	f, repo := postureGradedFixture(t, map[string]string{
		"config/settings.go": "package config\n\nconst token = \"" + fake["github-pat"] + "\"\n",
		"cmd/run.go":         call,
		"cmd/other.go":       strings.Replace(call, "func run", "func other", 1),
	})
	assertGradedAgrees(t, f, repo, 3, 1)
	f, repo = postureGradedFixture(t, map[string]string{"config/settings.go": "package config\n\nconst token = \"" + fake["github-pat"] + "\"\n"})
	assertGradedAgrees(t, f, repo, 1, 1)
}

// TestPostureGradedMixed (#1470): a vulnerable dependency with a fixed version, a second
// graded severity, a dependency and a secret set aside in tests, a dangerous call set aside
// in a test file and one suppressed in code (shown by default, never graded): all three
// graded fields equal what ListFindings returns through the server, fixable included.
func TestPostureGradedMixed(t *testing.T) {
	rec := func(id, sev, pkg string) string {
		return `{"id":"` + id + `","aliases":["CVE-` + id[len(id)-4:] + `"],"summary":"flaw ` + id + `",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z","database_specific":{"severity":"` + sev + `"},
"affected":[{"package":{"ecosystem":"Go","name":"` + pkg + `"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"9.0.0"}]}]}]}`
	}
	serveFeeds(t, fakeFeed{"osv:Go", advisory.OSV, osvZip(t, map[string]string{
		"1.json": rec("GO-2026-0001", "high", "example.com/fetch"),
		"2.json": rec("GO-2026-0002", "critical", "example.com/crit"),
		"3.json": rec("GO-2026-0003", "high", "example.com/intest"),
	})})
	fake := secscantest.Fake()
	tlsCall := "package main\n\nimport \"crypto/tls\"\n\nvar c = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a lab broker\n"
	call := "package main\n\nimport \"os/exec\"\n\nfunc run(name string) { _ = exec.Command(name, \"-v\").Run() }\n"
	f, repo := postureGradedFixture(t, map[string]string{
		"go.mod":             "module x\n\ngo 1.25\n\nrequire (\n\texample.com/fetch v1.4.0\n\texample.com/crit v1.0.0\n)\n",
		"testdata/go.mod":    "module x/td\n\ngo 1.25\n\nrequire example.com/intest v1.0.0\n",
		"config/settings.go": "package config\n\nconst token = \"" + fake["github-pat"] + "\"\n",
		"testdata/key.go":    "package td\n\nconst token = \"" + fake["github-pat"] + "\"\n",
		"cmd/run.go":         call,
		"cmd/tls.go":         tlsCall,
		"cmd/run_test.go":    strings.Replace(call, "func run", "func TestRun", 1),
	})
	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	sev := map[string]int64{}
	for _, x := range p.GetGradedBySeverity() {
		sev[x.GetValue()] = x.GetCount()
	}
	// Graded: two dependencies (fixable, high and critical) and the secret in config/. Not
	// graded: the two calls; set aside: the dependency and the secret in testdata/.
	if p.GetGradedFindings() != 3 || p.GetGradedFixable() != 2 || len(sev) < 2 || p.GetFindings() != 4 || p.GetAside() < 2 {
		t.Fatalf("graded %d fixable %d severities %v findings %d aside %d", p.GetGradedFindings(), p.GetGradedFixable(), sev, p.GetFindings(), p.GetAside())
	}
	assertGradedAgrees(t, f, repo, 4, 3)
}
