package source

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/0x19/ahto/src/advisory"
	"github.com/0x19/ahto/src/lake"
	securityv1 "github.com/0x19/ahto/src/pb/ahto/security/v1"
	"github.com/0x19/ahto/src/protocol"
)

// TestSecurityRoutes syncs two small feeds over the REST stream, then reads them back
// through the search, detail and sources routes, and checks the refusals.
func TestSecurityRoutes(t *testing.T) {
	var zb bytes.Buffer
	z := zip.NewWriter(&zb)
	w, _ := z.Create("GO-2026-0001.json")
	_, _ = w.Write([]byte(`{"id":"GO-2026-0001","aliases":["CVE-2026-0001"],"summary":"Path traversal in fetcher",
"modified":"2026-11-01T10:00:00Z","published":"2026-10-30T09:00:00Z",
"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N"}],
"affected":[{"package":{"ecosystem":"Go","name":"example.com/fetch"},
 "ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.4.2"}]}]}],
"references":[{"type":"FIX","url":"https://github.com/example/fetch/commit/0123456789abcdef0123456789abcdef01234567"}]}`))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	kev := `{"catalogVersion":"2026.11.24","vulnerabilities":[{"cveID":"CVE-2026-0001","vendorProject":"Example",
"product":"Fetch","vulnerabilityName":"Fetch traversal","dateAdded":"2026-11-20","shortDescription":"x",
"requiredAction":"Patch","dueDate":"2026-12-11","knownRansomwareCampaignUse":"Unknown"}]}`
	bodies := map[string][]byte{"/go.zip": zb.Bytes(), "/kev.json": []byte(kev)}
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := bodies[r.URL.Path]; ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(feeds.Close)
	saved := advisory.Feeds
	advisory.Feeds = []advisory.Feed{
		{Name: "osv:Go", URL: feeds.URL + "/go.zip", Kind: advisory.OSV, Default: true},
		{Name: "kev", URL: feeds.URL + "/kev.json", Kind: advisory.KEV, Default: true},
	}
	t.Cleanup(func() { advisory.Feeds = saved })

	w0 := fixture(t)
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

	// Before a sync: no sources, an empty search with every severity key.
	var src securityv1.GetSourcesResponse
	f.rest(t, "/v1/security/sources", nil, &src)
	if len(src.GetSources()) != 0 || len(src.GetKnown()) != 2 {
		t.Fatalf("sources before a sync = %v", &src)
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

	// The sync is visible at once, with no restart.
	var page securityv1.SearchAdvisoriesResponse
	f.rest(t, "/v1/security/advisories", url.Values{"query": {"traversal"}, "severity_min": {"SEVERITY_HIGH"}, "page_size": {"1"}}, &page)
	if page.GetTotal() != 1 || page.GetKev() != 1 || len(page.GetAdvisories()) != 1 || page.GetNextPageToken() != "" {
		t.Fatalf("search = %v", &page)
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
		len(d.GetAffected()) != 1 || len(d.GetAffected()[0].GetRanges()[0].GetEvents()) != 2 ||
		d.GetReferences()[0].GetCommit() != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("detail = %v", &d)
	}
	if code, body := f.get(t, "/v1/security/advisories/GO-1999-0000"); code.StatusCode != http.StatusNotFound {
		t.Fatalf("a missing advisory: %d %s", code.StatusCode, body)
	}

	f.rest(t, "/v1/security/sources", nil, &src)
	if len(src.GetSources()) != 2 || src.GetManifestSeq() != report.GetManifestSeq() {
		t.Fatalf("sources after a sync = %v", &src)
	}
	for _, x := range src.GetSources() {
		if x.GetStatus() != "ok" || x.GetRecords() != 1 || x.GetFetched() == nil || !strings.HasPrefix(x.GetUrl(), feeds.URL) {
			t.Fatalf("source = %v", x)
		}
	}
}
