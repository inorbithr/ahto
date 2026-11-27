package advisory

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

func TestCVSS3(t *testing.T) {
	for vector, want := range map[string]float64{
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:H": 7.5,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H": 9.8,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H": 10.0,
		"CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H": 7.8,
		"CVSS:3.0/AV:N/AC:L/PR:N/UI:R/S:C/C:L/I:L/A:N": 6.1,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:N": 0,
	} {
		got, ok := cvss3(vector)
		if !ok || got != want {
			t.Errorf("cvss3(%s) = %v, %v; want %v", vector, got, ok, want)
		}
	}
	for _, bad := range []string{"", "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N", "CVSS:3.1/AV:X/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", "AV:N/AC:L/Au:N/C:P/I:P/A:P"} {
		if _, ok := cvss3(bad); ok {
			t.Errorf("cvss3(%q) scored a vector it should refuse", bad)
		}
	}
	if rating(9.8) != "critical" || rating(7) != "high" || rating(4) != "medium" || rating(0.1) != "low" || rating(0) != "none" {
		t.Error("rating boundaries are wrong")
	}
}

func TestCommitRef(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/golang/go/commit/0123456789abcdef0123456789abcdef01234567":         "0123456789abcdef0123456789abcdef01234567",
		"https://git.kernel.org/stable/c/abcdef1234567":                                        "abcdef1234567",
		"https://git.kernel.org/cgit/linux/kernel/git/torvalds/linux.git/commit/?id=deadbeef1": "deadbeef1",
		"https://gitlab.com/x/y/-/commit/1234567abc?view=parallel":                             "1234567abc",
		"https://github.com/rust-lang/rust/pull/1234":                                          "",
	} {
		m := commitRef.FindStringSubmatch(url)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("commit in %s = %q, want %q", url, got, want)
		}
	}
}

// feedServer serves fixed bodies with an ETag, answers 304 to a matching If-None-Match,
// and fails a path on demand.
type feedServer struct {
	*httptest.Server
	bodies map[string][]byte
	gets   atomic.Int64 // 200 answers
	fail   atomic.Bool
}

func newFeedServer(t *testing.T, bodies map[string][]byte) *feedServer {
	s := &feedServer{bodies: bodies}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.fail.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		b, ok := s.bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		etag := fmt.Sprintf(`"%d"`, len(b))
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		s.gets.Add(1)
		w.Header().Set("ETag", etag)
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	return s
}

func osvZip(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gz(t *testing.T, s string) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write([]byte(s))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const (
	ghsa = `{"id":"GHSA-aaaa-bbbb-cccc","aliases":["CVE-2026-0001"],"summary":"Path traversal in fetcher",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N"}],
"affected":[{"package":{"ecosystem":"Go","name":"example.com/fetch","purl":"pkg:golang/example.com/fetch"},
 "ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.4.2"}]}]}],
"references":[{"type":"FIX","url":"https://github.com/example/fetch/commit/0123456789abcdef0123456789abcdef01234567"}],
"database_specific":{"severity":"MODERATE","cwe_ids":["CWE-22"]}}`
	kernel = `{"id":"CVE-2026-0002","summary":"use after free in netfilter","modified":"2026-11-02T00:00:00Z",
"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H"}],
"affected":[{"package":{"ecosystem":"Linux","name":"Kernel"},
 "ranges":[{"type":"GIT","repo":"https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git",
  "events":[{"introduced":"1111111111111111111111111111111111111111"},{"fixed":"2222222222222222222222222222222222222222"}]}],
 "versions":["6.1","6.2"]}],
"references":[{"type":"WEB","url":"https://git.kernel.org/stable/c/2222222222222222222222222222222222222222"}]}`
	kevJSON = `{"catalogVersion":"2026.11.24","vulnerabilities":[{"cveID":"CVE-2026-0002","vendorProject":"Linux",
"product":"Kernel","vulnerabilityName":"Linux Kernel UAF","dateAdded":"2026-11-20","shortDescription":"UAF",
"requiredAction":"Patch","dueDate":"2026-12-11","knownRansomwareCampaignUse":"Unknown","cwes":["CWE-416"]}]}`
	epssCSV = "#model_version:v2025.03.14,score_date:2026-11-24T12:55:00Z\ncve,epss,percentile\n" +
		"CVE-2026-0001,0.00123,0.41\nCVE-2026-0002,0.91,0.998\n"
)

func testLake(t *testing.T) *lake.Lake {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func sqlRows(t *testing.T, l *lake.Lake, q string) [][]any {
	t.Helper()
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(t.Context(), q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return res.Rows
}

// TestSync is one lake run with every advisory table: severity from the feed's rating or
// the CVSS score, duplicate ids across feeds kept once, a record that does not decode
// skipped, then a second sync that reuses the copies by ETag, a failed download that keeps
// the old copy, and a sync naming one feed that keeps the others.
func TestSync(t *testing.T) {
	srv := newFeedServer(t, map[string][]byte{
		"/Go/all.zip":    osvZip(t, map[string]string{"GHSA-aaaa-bbbb-cccc.json": ghsa, "bad.json": "{not json", "README": "x"}),
		"/Linux/all.zip": osvZip(t, map[string]string{"CVE-2026-0002.json": kernel, "GHSA-aaaa-bbbb-cccc.json": ghsa}),
		"/kev.json":      []byte(kevJSON),
		"/epss.csv.gz":   gz(t, epssCSV),
	})
	feeds := []Feed{
		{Name: "osv:Go", URL: srv.URL + "/Go/all.zip", Kind: OSV, Default: true},
		{Name: "osv:Linux", URL: srv.URL + "/Linux/all.zip", Kind: OSV, Default: true},
		{Name: "kev", URL: srv.URL + "/kev.json", Kind: KEV, Default: true},
		{Name: "epss", URL: srv.URL + "/epss.csv.gz", Kind: EPSS, Default: true},
	}
	saved := Feeds
	Feeds = feeds
	t.Cleanup(func() { Feeds = saved })
	l := testLake(t)
	clock := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	opts := Options{Feeds: feeds, Client: srv.Client(), Now: func() time.Time { return clock }}

	var phases []string
	opts.Progress = func(p Progress) { phases = append(phases, p.Feed+":"+p.Phase) }
	rep, err := Sync(t.Context(), l, opts)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Advisories != 2 || rep.Duplicates != 1 || rep.Skipped != 1 || rep.Seq == 0 {
		t.Fatalf("report %+v", rep)
	}
	if len(phases) != 12 {
		t.Errorf("progress %v", phases)
	}
	got := sqlRows(t, l, `select advisory_id, feed, cve, severity, score, cwes, ecosystems from advisories order by 1`)
	want := [][]any{
		{"CVE-2026-0002", "osv:Linux", "CVE-2026-0002", "high", 7.8, "", "Linux"},
		{"GHSA-aaaa-bbbb-cccc", "osv:Go", "CVE-2026-0001", "medium", 7.5, "CWE-22", "Go"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("advisories\n got %v\nwant %v", got, want)
	}
	if got := sqlRows(t, l, `select range_type, event, value from advisory_events where advisory_id = 'CVE-2026-0002' order by idx`); fmt.Sprint(got) !=
		"[[GIT introduced 1111111111111111111111111111111111111111] [GIT fixed 2222222222222222222222222222222222222222]]" {
		t.Errorf("events %v", got)
	}
	if got := sqlRows(t, l, `select count(*) from advisory_versions`); fmt.Sprint(got) != "[[2]]" {
		t.Errorf("versions %v", got)
	}
	if got := sqlRows(t, l, `select advisory_id, commit from advisory_refs order by 1`); fmt.Sprint(got) !=
		"[[CVE-2026-0002 2222222222222222222222222222222222222222] [GHSA-aaaa-bbbb-cccc 0123456789abcdef0123456789abcdef01234567]]" {
		t.Errorf("refs %v", got)
	}
	if got := sqlRows(t, l, `select k.cve, k.catalog_version, e.epss, e.score_date from kev k join epss e using (cve)`); fmt.Sprint(got) !=
		"[[CVE-2026-0002 2026.11.24 0.91 2026-11-24]]" {
		t.Errorf("kev join epss %v", got)
	}
	if got := sqlRows(t, l, `select name, status, records from advisory_sources order by 1`); fmt.Sprint(got) !=
		"[[epss ok 2] [kev ok 1] [osv:Go ok 1] [osv:Linux ok 1]]" {
		t.Errorf("sources %v", got)
	}

	// Again: every feed answers 304, nothing is downloaded, the tables are the same.
	before := srv.gets.Load()
	if _, err := Sync(t.Context(), l, Options{Feeds: feeds, Client: srv.Client()}); err != nil {
		t.Fatal(err)
	}
	if srv.gets.Load() != before {
		t.Errorf("a second sync downloaded %d feeds again", srv.gets.Load()-before)
	}
	if got := sqlRows(t, l, `select count(*), min(status), max(status) from advisory_sources`); fmt.Sprint(got) != "[[4 unchanged unchanged]]" {
		t.Errorf("sources after 304 %v", got)
	}

	// The server is down: the copies are read, each feed says failed and why.
	srv.fail.Store(true)
	rep, err = Sync(t.Context(), l, Options{Feeds: feeds, Client: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Advisories != 2 {
		t.Errorf("advisories from kept copies %d", rep.Advisories)
	}
	if got := sqlRows(t, l, `select count(*) from advisory_sources where status = 'failed' and error like '%502%'`); fmt.Sprint(got) != "[[4]]" {
		t.Errorf("failed sources %v", got)
	}
	srv.fail.Store(false)

	// One feed named: the others are read from their copies, so no table loses them.
	rep, err = Sync(t.Context(), l, Options{Feeds: feeds[2:3], Client: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if got := sqlRows(t, l, `select (select count(*) from advisories), (select count(*) from epss), (select count(*) from advisory_sources)`); fmt.Sprint(got) != "[[2 2 4]]" {
		t.Errorf("after a one feed sync %v", got)
	}

	// The feed's own URL refuses (as cisa.gov refuses some hosts): the mirror answers, the
	// source row names it, and the next sync asks the mirror with its ETag and gets a 304.
	kev := feeds[2]
	kev.URL, kev.Mirror = srv.URL+"/kev-refused.json", srv.URL+"/kev-mirror.json"
	srv.bodies["/kev-mirror.json"] = []byte(kevJSON)
	for i, want := range []string{"ok", "unchanged"} {
		if _, err := Sync(t.Context(), l, Options{Feeds: []Feed{kev}, Client: srv.Client()}); err != nil {
			t.Fatal(err)
		}
		if got := sqlRows(t, l, `select status, url, records from advisory_sources where name = 'kev'`); fmt.Sprint(got) !=
			fmt.Sprintf("[[%s %s 1]]", want, kev.Mirror) {
			t.Errorf("sync %d through the mirror: %v", i, got)
		}
	}
}

// TestSearchAndDetail reads the synced tables back through the query engine: an empty lake
// answers with zero counts, then words, ids, aliases, filters, facets, orders and pages,
// and one advisory whole by its id or an alias.
func TestSearchAndDetail(t *testing.T) {
	l := testLake(t)
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	page, err := e.SearchAdvisories(t.Context(), query.AdvisorySearch{})
	if err != nil || page.Total != 0 || len(page.Severities) != len(query.Severities) {
		t.Fatalf("empty lake: %+v, %v", page, err)
	}
	_ = e.Close()

	srv := newFeedServer(t, map[string][]byte{
		"/Go/all.zip":    osvZip(t, map[string]string{"GHSA-aaaa-bbbb-cccc.json": ghsa}),
		"/Linux/all.zip": osvZip(t, map[string]string{"CVE-2026-0002.json": kernel}),
		"/kev.json":      []byte(kevJSON),
		"/epss.csv.gz":   gz(t, epssCSV),
	})
	feeds := []Feed{
		{Name: "osv:Go", URL: srv.URL + "/Go/all.zip", Kind: OSV},
		{Name: "osv:Linux", URL: srv.URL + "/Linux/all.zip", Kind: OSV},
		{Name: "kev", URL: srv.URL + "/kev.json", Kind: KEV},
		{Name: "epss", URL: srv.URL + "/epss.csv.gz", Kind: EPSS},
	}
	if _, err := Sync(t.Context(), l, Options{Feeds: feeds, Client: srv.Client()}); err != nil {
		t.Fatal(err)
	}
	e, err = query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })

	ids := func(s query.AdvisorySearch) string {
		t.Helper()
		p, err := e.SearchAdvisories(t.Context(), s)
		if err != nil {
			t.Fatalf("%+v: %v", s, err)
		}
		var out []string
		for _, a := range p.Advisories {
			out = append(out, a.ID)
		}
		return fmt.Sprintf("%d %v", p.Total, out)
	}
	for _, c := range []struct {
		s    query.AdvisorySearch
		want string
	}{
		{query.AdvisorySearch{}, "2 [CVE-2026-0002 GHSA-aaaa-bbbb-cccc]"},
		{query.AdvisorySearch{Query: "netfilter FREE"}, "1 [CVE-2026-0002]"},
		{query.AdvisorySearch{Query: "CVE-2026-0001"}, "1 [GHSA-aaaa-bbbb-cccc]"},
		{query.AdvisorySearch{Query: "100%"}, "0 []"},
		{query.AdvisorySearch{Ecosystem: "Go"}, "1 [GHSA-aaaa-bbbb-cccc]"},
		{query.AdvisorySearch{Package: "example.com/fetch"}, "1 [GHSA-aaaa-bbbb-cccc]"},
		{query.AdvisorySearch{SeverityMin: "high"}, "1 [CVE-2026-0002]"},
		{query.AdvisorySearch{KEVOnly: true}, "1 [CVE-2026-0002]"},
		{query.AdvisorySearch{EPSSMin: 0.5}, "1 [CVE-2026-0002]"},
		{query.AdvisorySearch{Order: "score"}, "2 [CVE-2026-0002 GHSA-aaaa-bbbb-cccc]"},
		{query.AdvisorySearch{Order: "epss", Limit: 1, Offset: 1}, "2 [GHSA-aaaa-bbbb-cccc]"},
		{query.AdvisorySearch{Order: "published"}, "2 [GHSA-aaaa-bbbb-cccc CVE-2026-0002]"},
	} {
		if got := ids(c.s); got != c.want {
			t.Errorf("%+v: got %s, want %s", c.s, got, c.want)
		}
	}
	if _, err := e.SearchAdvisories(t.Context(), query.AdvisorySearch{SeverityMin: "bad"}); !errors.Is(err, query.ErrInvalid) {
		t.Errorf("bad severity: %v", err)
	}
	page, err = e.SearchAdvisories(t.Context(), query.AdvisorySearch{})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(page.Severities) != "[{critical 0} {high 1} {medium 1} {low 0} {none 0} {unknown 0}]" ||
		fmt.Sprint(page.Ecosystems) != "[{Go 1} {Linux 1}]" || page.KEV != 1 {
		t.Errorf("facets %v %v kev %d", page.Severities, page.Ecosystems, page.KEV)
	}
	if a := page.Advisories[0]; !a.KEV || a.EPSS == nil || *a.EPSS != 0.91 || a.Score == nil || *a.Score != 7.8 {
		t.Errorf("first advisory %+v", a)
	}

	d, err := e.Advisory(t.Context(), "CVE-2026-0001")
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "GHSA-aaaa-bbbb-cccc" || len(d.Affected) != 1 || d.Affected[0].Package != "example.com/fetch" ||
		fmt.Sprint(d.Affected[0].Ranges) != "[{SEMVER  [{introduced 0} {fixed 1.4.2}]}]" || len(d.References) != 1 || d.KEVEntry != nil {
		t.Errorf("by alias %+v", d)
	}
	d, err = e.Advisory(t.Context(), "CVE-2026-0002")
	if err != nil {
		t.Fatal(err)
	}
	if d.KEVEntry == nil || d.KEVEntry.DueDate != "2026-12-11" || fmt.Sprint(d.Affected[0].Versions) != "[6.1 6.2]" || len(d.Commits) != 0 {
		t.Errorf("kernel %+v", d)
	}
	if _, err := e.Advisory(t.Context(), "CVE-1999-0000"); !errors.Is(err, query.ErrNotInLake) {
		t.Errorf("missing: %v", err)
	}
}

// TestSyncNothingRead leaves the lake as it was when no feed can be read at all.
func TestSyncNothingRead(t *testing.T) {
	srv := newFeedServer(t, map[string][]byte{})
	l := testLake(t)
	seq := l.Current().Seq
	_, err := Sync(t.Context(), l, Options{Feeds: []Feed{{Name: "kev", URL: srv.URL + "/kev.json", Kind: KEV}}, Client: srv.Client()})
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v", err)
	}
	if l.Current().Seq != seq {
		t.Error("a sync that read nothing published a manifest")
	}
}

func TestSelect(t *testing.T) {
	def, err := Select(nil)
	if err != nil || len(def) == 0 {
		t.Fatal(def, err)
	}
	for _, f := range def {
		if !f.Default {
			t.Errorf("%s is not a default feed", f.Name)
		}
	}
	got, err := Select([]string{"go", "KEV"})
	if err != nil || len(got) != 2 || got[0].Name != "osv:Go" || got[1].Name != "kev" {
		t.Errorf("Select(go, KEV) = %v, %v", got, err)
	}
	if _, err := Select([]string{"nope"}); err == nil {
		t.Error("an unknown feed was accepted")
	}
}
