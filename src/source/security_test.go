package source

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/encoding/protojson"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// TestSecurityRoutes syncs two small feeds over the REST stream, then reads them back
// through the search, detail and sources routes, and checks the refusals. The go.mod
// replaces one affected module with a local folder: it is counted, never a finding.
func TestSecurityRoutes(t *testing.T) {
	t.Parallel()
	osv := `{"id":"GO-2026-0001","aliases":["CVE-2026-0001"],"summary":"Path traversal in fetcher",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N"}],
"affected":[{"package":{"ecosystem":"Go","name":"example.com/fetch"},
 "ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.4.2"}]}]},
 {"package":{"ecosystem":"Go","name":"example.com/folder"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]}],
"references":[{"type":"FIX","url":"https://github.com/example/fetch/commit/0123456789abcdef0123456789abcdef01234567"}],
"database_specific":{"cwe_ids":["CWE-22"]}}`
	kev := `{"catalogVersion":"2026.11.24","vulnerabilities":[{"cveID":"CVE-2026-0001","vendorProject":"Example",
"product":"Fetch","vulnerabilityName":"Fetch traversal","dateAdded":"2026-11-20","shortDescription":"x",
"requiredAction":"Patch","dueDate":"2026-12-11","knownRansomwareCampaignUse":"Unknown"}]}`
	feedsURL := serveFeeds(t,
		fakeFeed{"osv:Go", advisory.OSV, osvZip(t, map[string]string{"GO-2026-0001.json": osv})},
		fakeFeed{"kev", advisory.KEV, []byte(kev)})

	w0 := fixture(t)
	clean := strings.TrimSpace(gittest.Git(t, w0, "rev-parse", "HEAD")) // before any dependency
	gittest.Commit(t, w0, "go.mod", "module x\n\ngo 1.25\n\nrequire (\n\texample.com/fetch v1.4.0\n\texample.com/folder v1.0.0\n"+
		"\texample.com/safe v0.2.0 // indirect\n)\n\nreplace example.com/folder => ../folder\n", "deps")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w0, false)
	var lakeSrc *Server
	withSecurity := func(src *Server) ([]protocol.Local, []protocol.Surface) {
		local, err := src.Security().Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	}
	f := serveWith(t, w0, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		lakeSrc = src
		return withSecurity(src)
	})

	// Before a sync: no sources, an empty search with every severity key.
	var src securityv1.GetSourcesResponse
	f.rest(t, "/v1/security/sources", nil, &src)
	if len(src.GetSources()) != 0 || len(src.GetKnown()) != 2 {
		t.Fatalf("sources before a sync = %v", &src)
	}
	// No feed has synced: the posture is unknown, never grade A.
	var repos0 sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos0)
	var p0 securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repos0.GetRepositories()[0].GetId()}}, &p0)
	if p0.GetGrade() != securityv1.Grade_GRADE_UNSPECIFIED || p0.GetFeeds() != securityv1.FeedState_FEED_STATE_NEVER_SYNCED ||
		p0.GetFeedsSynced() != nil || !strings.Contains(p0.GetGradeReason(), "never synced") {
		t.Fatalf("posture before a sync = %v", &p0)
	}
	if !strings.Contains(p0.GetGradeReason(), "no known vulnerable version") {
		t.Fatalf("the old grade reason was dropped: %q", p0.GetGradeReason())
	}
	if n := lakeSrc.Security().FeedNotice(t.Context()); !strings.Contains(n, "no advisory feed has ever synced") || !strings.Contains(n, "ahto security sync") {
		t.Fatalf("startup notice before a sync = %q", n)
	}
	var empty securityv1.SearchAdvisoriesResponse
	f.rest(t, "/v1/security/advisories", nil, &empty)
	if empty.GetTotal() != 0 || len(empty.GetSeverities()) != 6 {
		t.Fatalf("search before a sync = %v", &empty)
	}

	if code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{"feeds":["nope"]}`)); code != http.StatusBadRequest {
		t.Fatalf("an unknown feed: %d %s", code, body)
	}
	f.srv.SetPublic(true)
	code, body := f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`))
	f.srv.SetPublic(false)
	if code != http.StatusForbidden {
		t.Fatalf("a sync in public mode: %d %s", code, body)
	}

	// explain_symbol reads the advisories (its security section), so its cached answers
	// are keyed by the advisory files too: a sync must change that version.
	explainVersion := func() string {
		for _, b := range lakeSrc.Builtins() {
			if b.Name == "explain_symbol" {
				if b.Version == nil {
					t.Fatal("explain_symbol has no Version: its cached answers outlive an advisory sync")
				}
				return b.Version("")
			}
		}
		t.Fatal("no explain_symbol built-in")
		return ""
	}
	before := explainVersion()

	code, body = f.sendAs(t, http.MethodPost, "/v1/security/sync", "application/json", []byte(`{}`))
	if code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var report *securityv1.SyncReport
	steps := 0
	sse(t, body, func(data []byte) {
		var m securityv1.SyncAdvisoriesResponse
		if err := protojson.Unmarshal(data, &m); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		steps++
		if m.GetReport() != nil {
			report = m.GetReport()
		}
	})
	if report == nil || report.GetAdvisories() != 1 || len(report.GetSources()) != 2 || steps < 3 {
		t.Fatalf("sync stream (%d messages) report = %v\n%s", steps, report, body)
	}

	if explainVersion() == before {
		t.Fatalf("explain_symbol's version %q did not change with the sync", before)
	}

	// The sync is visible at once, with no restart.
	var page securityv1.SearchAdvisoriesResponse
	f.rest(t, "/v1/security/advisories", url.Values{"query": {"traversal"}, "severity_min": {"SEVERITY_HIGH"}, "page_size": {"1"}}, &page)
	if page.GetTotal() != 1 || page.GetKev() != 1 || len(page.GetAdvisories()) != 1 || page.GetNextPageToken() != "" {
		t.Fatalf("search = %v", &page)
	}
	// The chart facets count every result, every month and EPSS key present.
	month := func(fs []*securityv1.Facet, m string) int64 {
		for _, f := range fs {
			if f.GetValue() == m {
				return f.GetCount()
			}
		}
		return -1
	}
	if n := len(page.GetPublishedByMonth()); n != 36 || len(page.GetKevByMonth()) != 36 {
		t.Fatalf("months = %d, %d", n, len(page.GetKevByMonth()))
	}
	if last := page.GetPublishedByMonth()[35].GetValue(); last != time.Now().UTC().Format("2006-01") {
		t.Fatalf("the last month is %s", last)
	}
	if time.Now().Year() < 2029 && (month(page.GetPublishedByMonth(), "2026-10") != 1 || month(page.GetKevByMonth(), "2026-11") != 1 ||
		month(page.GetKevByMonth(), "2026-10") != 0) {
		t.Fatalf("by month = %v / %v", page.GetPublishedByMonth(), page.GetKevByMonth())
	}
	if e := page.GetEpssBuckets(); len(e) != 4 || e[0].GetValue() != "0-0.01" || e[3].GetValue() != "0.5-1" || e[0].GetCount() != 0 {
		t.Fatalf("epss buckets = %v", e)
	}
	if c := page.GetCwes(); len(c) != 1 || c[0].GetValue() != "CWE-22" || c[0].GetCount() != 1 {
		t.Fatalf("cwes = %v", c)
	}
	a := page.GetAdvisories()[0]
	if a.GetId() != "GO-2026-0001" || a.GetSeverity() != securityv1.Severity_SEVERITY_HIGH || a.GetScore() != 7.5 ||
		!a.GetKev() || a.GetPublished().AsTime().Format("2006-01-02") != "2026-10-30" || a.Epss != nil {
		t.Fatalf("advisory = %v", a)
	}
	f.rest(t, "/v1/security/advisories", url.Values{"severity_min": {"SEVERITY_CRITICAL"}}, &page)
	if page.GetTotal() != 0 {
		t.Fatalf("critical only = %v", &page)
	}
	if code, body := f.get(t, "/v1/security/advisories?page_token=zz"); code.StatusCode != http.StatusBadRequest {
		t.Fatalf("a bad page token: %d %s", code.StatusCode, body)
	}

	var d securityv1.GetAdvisoryResponse
	f.rest(t, "/v1/security/advisories/CVE-2026-0001", nil, &d)
	if d.GetAdvisory().GetId() != "GO-2026-0001" || d.GetKevEntry().GetDueDate() != "2026-12-11" ||
		len(d.GetAffected()) != 2 || len(d.GetAffected()[0].GetRanges()[0].GetEvents()) != 2 ||
		d.GetReferences()[0].GetCommit() != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("detail = %v", &d)
	}
	if code, body := f.get(t, "/v1/security/advisories/GO-1999-0000"); code.StatusCode != http.StatusNotFound {
		t.Fatalf("a missing advisory: %d %s", code.StatusCode, body)
	}

	// Posture, dependencies and findings of the repository at its head.
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	if p.GetGrade() != securityv1.Grade_GRADE_F || p.GetFindings() != 1 || p.GetKev() != 1 || p.GetFixable() != 1 ||
		len(p.GetBySeverity()) != 6 || p.GetBySeverity()[1].GetValue() != "high" || p.GetBySeverity()[1].GetCount() != 1 ||
		p.GetDependencies().GetTotal() != 3 || p.GetDependencies().GetDirect() != 2 || len(p.GetManifests()) != 1 ||
		p.GetOldestOpenPublished().AsTime().Format("2006-01-02") != "2026-10-30" || len(p.GetExposure()) != 1 ||
		p.GetExposure()[0].GetAdvisories() != 1 || p.GetCommit() == "" ||
		p.GetFeeds() != securityv1.FeedState_FEED_STATE_SYNCED || p.GetFeedsSynced() == nil {
		t.Fatalf("posture = %v", &p)
	}
	// The status is the worst of five checks: the grade F finding drives it.
	if p.GetStatus() != securityv1.PostureStatus_POSTURE_STATUS_NEEDS_ATTENTION || p.GetStatusCheck() != "vulns" || len(p.GetChecks()) != 5 ||
		p.GetChecks()[0].GetKey() != "vulns" || p.GetChecks()[0].GetLevel() != securityv1.CheckLevel_CHECK_LEVEL_RISK ||
		p.GetChecks()[3].GetKey() != "ownership" || p.GetChecks()[4].GetKey() != "feeds" {
		t.Fatalf("posture status = %v %q %v", p.GetStatus(), p.GetStatusCheck(), p.GetChecks())
	}
	// Synced and no match is grade A (the commit before go.mod has no dependency); a sync
	// older than lake.security.feed_max_age is stale: no finding is unknown, findings grade.
	// A server reads its settings while it polls, so the feed age is never changed on a
	// running one: each age is its own server over the same lake.
	withAge := func(age time.Duration) *fixtureServer {
		s := s
		s.Security.FeedMaxAge = age
		return serveWith(t, w0, s, withSecurity)
	}
	posture := func(f *fixtureServer, commit string) *securityv1.GetPostureResponse {
		var r securityv1.GetPostureResponse
		f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}, "commit": {commit}}, &r)
		return &r
	}
	if pc := posture(f, clean); pc.GetGrade() != securityv1.Grade_GRADE_A || pc.GetFeeds() != securityv1.FeedState_FEED_STATE_SYNCED {
		t.Fatalf("synced, no match = %v", pc)
	}
	if n := lakeSrc.Security().FeedNotice(t.Context()); n != "" {
		t.Fatalf("startup notice after a sync = %q", n)
	}
	stale := withAge(time.Nanosecond)
	if n := stale.srv.Security().FeedNotice(t.Context()); !strings.Contains(n, "feed_max_age") || !strings.Contains(n, "ahto security sync") {
		t.Fatalf("startup notice for a stale sync = %q", n)
	}
	if pc := posture(stale, clean); pc.GetGrade() != securityv1.Grade_GRADE_UNSPECIFIED || pc.GetFeeds() != securityv1.FeedState_FEED_STATE_STALE ||
		pc.GetFeedsSynced() == nil || !strings.Contains(pc.GetGradeReason(), "feed_max_age") ||
		!strings.Contains(pc.GetGradeReason(), "no manifest or lockfile") { // the old reason is kept
		t.Fatalf("stale, no match = %v", pc)
	}
	if ps := posture(stale, ""); ps.GetGrade() != securityv1.Grade_GRADE_F || ps.GetFeeds() != securityv1.FeedState_FEED_STATE_STALE {
		t.Fatalf("stale with a finding = %v", ps)
	}
	off := withAge(0)
	if pc := posture(off, clean); pc.GetGrade() != securityv1.Grade_GRADE_A || pc.GetFeeds() != securityv1.FeedState_FEED_STATE_SYNCED {
		t.Fatalf("check off = %v", pc)
	}
	var dl securityv1.ListDependenciesResponse
	f.rest(t, "/v1/security/dependencies", url.Values{"repo": {repo}, "vulnerable_only": {"true"}}, &dl)
	if dl.GetTotal() != 1 || dl.GetDependencies()[0].GetName() != "example.com/fetch" || !dl.GetDependencies()[0].GetKev() ||
		dl.GetDependencies()[0].GetMaxSeverity() != securityv1.Severity_SEVERITY_HIGH {
		t.Fatalf("vulnerable dependencies = %v", &dl)
	}
	f.rest(t, "/v1/security/dependencies", url.Values{"repo": {repo}, "page_size": {"1"}}, &dl)
	if dl.GetTotal() != 3 || len(dl.GetDependencies()) != 1 || dl.GetNextPageToken() == "" {
		t.Fatalf("dependency page = %v", &dl)
	}
	f.rest(t, "/v1/security/dependencies", url.Values{"repo": {repo}, "ecosystem": {"go"}}, &dl) // any case
	if dl.GetTotal() != 3 {
		t.Fatalf("go dependencies = %v", &dl)
	}
	// Only the dependency list is strict: its ecosystems are the manifest ones. Findings keep
	// any value the data holds (see TestCommitFindings), so a bogus one is an empty answer.
	resp, body := f.get(t, "/v1/security/dependencies?repo="+url.QueryEscape(repo)+"&ecosystem=bogus")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `ecosystem \"bogus\" is not one of Go, npm, crates.io`) {
		t.Errorf("an unknown ecosystem on dependencies: %d %s", resp.StatusCode, body)
	}
	var fl securityv1.ListFindingsResponse
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "query": {"traversal"}}, &fl)
	if fl.GetTotal() != 1 || fl.GetKev() != 1 {
		t.Fatalf("findings = %v", &fl)
	}
	if x := fl.GetFindings()[0]; x.GetFixedVersion() != "1.4.2" || x.GetVersion() != "1.4.0" || !x.GetDirect() ||
		x.GetAdvisory().GetId() != "GO-2026-0001" || x.GetKind() != "vulnerable_dependency" || x.GetPaths()[0] != "go.mod" {
		t.Fatalf("finding = %v", x)
	}
	f.rest(t, "/v1/security/findings", url.Values{"repo": {repo}, "severity_min": {"SEVERITY_CRITICAL"}}, &fl)
	if fl.GetTotal() != 0 || len(fl.GetSeverities()) != 6 {
		t.Fatalf("critical findings = %v", &fl)
	}

	f.rest(t, "/v1/security/sources", nil, &src)
	if len(src.GetSources()) != 2 || src.GetManifestSeq() != report.GetManifestSeq() {
		t.Fatalf("sources after a sync = %v", &src)
	}
	for _, x := range src.GetSources() {
		if x.GetStatus() != "ok" || x.GetRecords() != 1 || x.GetFetched() == nil || !strings.HasPrefix(x.GetUrl(), feedsURL) {
			t.Fatalf("source = %v", x)
		}
	}
}

// TestFirstSync: a never-synced lake syncs the default feeds once (#777), a synced lake does
// not, lake.security.first_sync: false and public mode leave it alone. It uses the same
// sync path as SyncAdvisories; the feed is a local test server, no network.
func TestFirstSync(t *testing.T) {
	rec := `{"id":"GO-2026-0002","summary":"x","modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"affected":[{"package":{"ecosystem":"Go","name":"example.com/fetch"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.4.2"}]}]}]}`
	osvFeed(t, "osv:Go", map[string]string{"GO-2026-0002.json": rec})
	w0 := fixture(t)
	serve := func(tune func(*lake.Settings)) *Security {
		var s lake.Settings
		s.SetDefaults()
		s.Dir = filepath.Join(t.TempDir(), "lake")
		if tune != nil {
			tune(&s)
		}
		crawlInto(t, s, w0, false)
		return serveWith(t, w0, s, nil).srv.Security()
	}
	notSynced := func(sec *Security) bool {
		return strings.Contains(sec.FeedNotice(t.Context()), "no advisory feed has ever synced")
	}

	off := serve(func(s *lake.Settings) { s.Security.FirstSync = false })
	if ran, _, err := off.FirstSync(t.Context()); ran || err != nil || !notSynced(off) {
		t.Fatalf("switched off: ran=%v err=%v", ran, err)
	}
	pub := serve(nil)
	pub.s.SetPublic(true)
	if ran, _, err := pub.FirstSync(t.Context()); ran || err != nil || !notSynced(pub) {
		t.Fatalf("public mode: ran=%v err=%v", ran, err)
	}

	sec := serve(nil)
	ran, rep, err := sec.FirstSync(t.Context())
	if !ran || err != nil || rep.Advisories != 1 {
		t.Fatalf("never synced: ran=%v report=%+v err=%v", ran, rep, err)
	}
	if n := sec.FeedNotice(t.Context()); n != "" {
		t.Fatalf("notice after the first sync = %q", n)
	}
	if ran, _, err := sec.FirstSync(t.Context()); ran || err != nil {
		t.Fatalf("already synced: ran=%v err=%v", ran, err)
	}
}

// TestFirstSyncDownloadsBeforeTheLock: while a slow feed downloads, another writer gets the lake
// and publishes; the feed's rows are stored after it, and the other's stay.
func TestFirstSyncDownloadsBeforeTheLock(t *testing.T) {
	rec := `{"id":"GO-2026-0002","summary":"x","modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"affected":[{"package":{"ecosystem":"Go","name":"example.com/fetch"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.4.2"}]}]}]}`
	osvFeed(t, "osv:Go", map[string]string{"GO-2026-0002.json": rec})
	asked, answer := make(chan struct{}), make(chan struct{})
	fast := advisory.Feeds[0].URL
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(asked)
		<-answer
		http.Redirect(w, r, fast, http.StatusFound)
	}))
	t.Cleanup(slow.Close)
	advisory.Feeds[0].URL = slow.URL
	w0 := gittest.Init(t)
	gittest.Commit(t, w0, "a.go", "package a\n", "one")
	gittest.Git(t, w0, "tag", "v1") // the crawl takes every tag
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w0, false)
	sec := serveWith(t, w0, s, nil).srv.Security()

	type result struct {
		rep advisory.Report
		err error
	}
	end := make(chan result, 1)
	go func() {
		_, rep, err := sec.FirstSync(t.Context())
		end <- result{rep, err}
	}()
	<-asked
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		close(answer)
		t.Fatalf("a writer while the feed downloads: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	gittest.Commit(t, w0, "late.go", "package a\n", "two")
	crawlInto(t, s, w0, false)
	close(answer)
	if r := <-end; r.err != nil || r.rep.Advisories != 1 {
		t.Fatalf("the sync after it: %+v, %v", r.rep, r.err)
	}
	if n := sec.FeedNotice(t.Context()); n != "" {
		t.Errorf("notice after the sync = %q", n)
	}
}

// TestPostureUpkeepKept: the upkeep the posture's maintenance and ownership checks read is
// kept per snapshot and commit, so a second posture does not read the history again (the
// warm-up reads it with the analysis and the code scan).
func TestPostureUpkeepKept(t *testing.T) {
	f := coldServer(t, fixture(t))
	_, r := f.onlyRepo(t)
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	x := f.srv.Security()
	u1, err := x.upkeepAuthors(t.Context(), r.Row.RepoID, head)
	if err != nil || u1 == nil || len(u1.authors) == 0 {
		t.Fatalf("upkeep = %v, %v", u1, err)
	}
	if u2, _ := x.upkeepAuthors(t.Context(), r.Row.RepoID, head); u2 != u1 {
		t.Fatal("the second upkeep was read again, not kept")
	}
}

// TestPostureUpkeepKeptAfterAnHour: the kept upkeep has no hour in its key, so the same
// snapshot and commit is not read again when the clock is an hour (and a day) later: the
// request path does not walk the history each hour (#1420).
func TestPostureUpkeepKeptAfterAnHour(t *testing.T) {
	f := coldServer(t, fixture(t))
	_, r := f.onlyRepo(t)
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f.srv.clock = func() time.Time { return now }
	x := f.srv.Security()
	u1, err := x.upkeepAuthors(t.Context(), r.Row.RepoID, head)
	if err != nil || u1 == nil {
		t.Fatalf("upkeep = %v, %v", u1, err)
	}
	for _, d := range []time.Duration{time.Hour + time.Minute, 25 * time.Hour} {
		now = now.Add(d)
		if u2, _ := x.upkeepAuthors(t.Context(), r.Row.RepoID, head); u2 != u1 {
			t.Fatalf("read again %v later, not kept", d)
		}
	}
}

// TestPostureUpkeepShared: callers that ask at once for one snapshot and commit share one
// read (Server.do): all get the same kept answer.
func TestPostureUpkeepShared(t *testing.T) {
	f := coldServer(t, fixture(t))
	_, r := f.onlyRepo(t)
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	x := f.srv.Security()
	const n = 16
	got := make([]*upkeepEntry, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got[i], _ = x.upkeepAuthors(t.Context(), r.Row.RepoID, head)
		}()
	}
	close(start)
	wg.Wait()
	for i, u := range got {
		if u == nil || u != got[0] {
			t.Fatalf("caller %d got %p, caller 0 got %p: the read was not shared", i, u, got[0])
		}
	}
}

// TestPostureUpkeepBounded: a kept upkeep weighs its active authors and goes out of the
// kept cache under its entry bound like any other answer.
func TestPostureUpkeepBounded(t *testing.T) {
	name := "a"
	small := &upkeepEntry{}
	big := &upkeepEntry{authors: []query.Owner{{Name: &name, Commits: 1}, {Name: &name, Commits: 1}}}
	if big.cacheSize() <= small.cacheSize() || small.cacheSize() <= 0 {
		t.Fatalf("weights %d and %d", small.cacheSize(), big.cacheSize())
	}
	if sizeOf(big) != big.cacheSize() {
		t.Fatal("the kept cache does not weigh an upkeepEntry by its cacheSize")
	}
	c := newLRU(2, 0)
	c.add("u1", small)
	c.add("u2", small)
	c.add("u3", small)
	if _, ok := c.get("u1"); ok {
		t.Fatal("the oldest upkeep stayed past the entry bound")
	}
	if _, ok := c.get("u3"); !ok {
		t.Fatal("the newest upkeep was dropped")
	}
	// A byte bound drops by weight.
	b := newLRU(100, big.cacheSize()*8)
	for i := range 40 {
		b.add(fmt.Sprint("u", i), big)
	}
	if _, ok := b.get("u0"); ok {
		t.Fatal("the byte bound kept every upkeep")
	}
}

// TestPostureUpkeepFailureLogged: a read that fails is logged (it was swallowed) and the
// answer is nil, so the posture still answers with maintenance and ownership "Could not
// ask" (unchecked, which query.maintenanceCheck and ownershipCheck say for a nil upkeep).
func TestPostureUpkeepFailureLogged(t *testing.T) {
	f := coldServer(t, fixture(t))
	_, r := f.onlyRepo(t)
	var buf bytes.Buffer
	f.srv.logger = zerolog.New(&buf)
	x := f.srv.Security()
	u, err := x.upkeep(t.Context(), r.Row.RepoID, git.OID(strings.Repeat("0", 40)))
	if err != nil || u != nil {
		t.Fatalf("upkeep = %v, %v", u, err)
	}
	if !strings.Contains(buf.String(), "upkeep not read") || !strings.Contains(buf.String(), `"level":"warn"`) {
		t.Fatalf("log = %q", buf.String())
	}
}

// TestPostureUpkeepMovesWithClock: the kept facts are the authors, not the upkeep, so as the
// clock moves from 5 to 7 months after the last change the maintenance check goes from good
// to watch without a new snapshot (the 6-month line).
func TestPostureUpkeepMovesWithClock(t *testing.T) {
	f := coldServer(t, fixture(t))
	_, r := f.onlyRepo(t)
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	x := f.srv.Security()
	e, err := x.upkeepAuthors(t.Context(), r.Row.RepoID, head)
	if err != nil || e == nil {
		t.Fatalf("authors = %v, %v", e, err)
	}
	u0 := query.UpkeepOf(e.authors, time.Now().UTC())
	if u0.Last == nil {
		t.Fatal("no last change")
	}
	last := time.Unix(*u0.Last, 0).UTC()
	level := func(months int) query.CheckLevel {
		f.srv.clock = func() time.Time { return last.AddDate(0, months, 5) }
		u, err := x.upkeep(t.Context(), r.Row.RepoID, head)
		if err != nil || u == nil {
			t.Fatalf("upkeep = %v, %v", u, err)
		}
		return query.PostureOf(&query.Analysis{}, query.PostureFacts{Upkeep: u, Now: f.srv.now()}).Checks[2].Level
	}
	if got := level(5); got != query.LevelGood {
		t.Fatalf("5 months: %s", got)
	}
	if got := level(7); got != query.LevelWatch {
		t.Fatalf("7 months: %s", got)
	}
}
