package cli

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0x19/ahto/src/advisory"
	"github.com/0x19/ahto/src/git/gittest"
)

// TestSecurityCommand syncs an OSV and a KEV feed into an empty lake, then searches it and shows one
// advisory, as text and as JSON.
func TestSecurityCommand(t *testing.T) {
	kev := `{"catalogVersion":"2026.11.24","vulnerabilities":[{"cveID":"CVE-2026-0002","vendorProject":"Example",
"product":"Router","vulnerabilityName":"Router command injection","dateAdded":"2026-11-20","shortDescription":"Command injection in the web UI",
"requiredAction":"Patch","dueDate":"2026-12-11","knownRansomwareCampaignUse":"Known"}]}`
	var zb bytes.Buffer
	z := zip.NewWriter(&zb)
	w, _ := z.Create("CVE-2026-0002.json")
	_, _ = w.Write([]byte(`{"id":"CVE-2026-0002","summary":"Router command injection","modified":"2026-11-21T10:00:00Z",
"affected":[{"package":{"ecosystem":"Linux","name":"Kernel"},"ranges":[{"type":"GIT","repo":"https://example.com/linux","events":[{"introduced":"0"}]}]}]}`))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	var gb bytes.Buffer
	z = zip.NewWriter(&gb)
	w, _ = z.Create("GO-2026-0001.json")
	_, _ = w.Write([]byte(`{"id":"GO-2026-0001","aliases":["CVE-2026-0002"],"summary":"Path traversal in fetcher","modified":"2026-11-01T10:00:00Z",
"affected":[{"package":{"ecosystem":"Go","name":"example.com/fetch"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.4.2"}]}]}]}`))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	bodies := map[string][]byte{"/linux.zip": zb.Bytes(), "/go.zip": gb.Bytes(), "/kev.json": []byte(kev)}
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(bodies[r.URL.Path]) }))
	t.Cleanup(feeds.Close)
	saved := advisory.Feeds
	advisory.Feeds = []advisory.Feed{
		{Name: "osv:Linux", URL: feeds.URL + "/linux.zip", Kind: advisory.OSV, Default: true},
		{Name: "osv:Go", URL: feeds.URL + "/go.zip", Kind: advisory.OSV, Default: true},
		{Name: "kev", URL: feeds.URL + "/kev.json", Kind: advisory.KEV, Default: true},
	}
	t.Cleanup(func() { advisory.Feeds = saved })

	ahto := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	if out := ahto("security", "sync"); !strings.Contains(out, "manifest") {
		t.Fatalf("sync: %s", out)
	}
	if out := ahto("security", "sources"); !strings.Contains(out, "kev") || !strings.Contains(out, "ok") {
		t.Fatalf("sources: %s", out)
	}
	out := ahto("security", "search", "--kev", "-o", "json", "injection")
	var page struct {
		Total      int64
		Advisories []struct {
			ID  string
			KEV bool
		}
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil || page.Total != 1 || page.Advisories[0].ID != "CVE-2026-0002" || !page.Advisories[0].KEV {
		t.Fatalf("search (%v): %s", err, out)
	}
	if out := ahto("security", "show", "CVE-2026-0002"); !strings.Contains(out, "due 2026-12-11") {
		t.Fatalf("show: %s", out)
	}

	// A crawled repository whose go.mod pins the affected version.
	work := gittest.Init(t)
	gittest.Commit(t, work, "go.mod", "module x\n\ngo 1.25\n\nrequire (\n\texample.com/fetch v1.4.0\n\texample.com/safe v0.2.0 // indirect\n)\n", "deps")
	ahto("crawl", work)
	if out := ahto("security", "posture"); !strings.Contains(out, "grade      F") && !strings.Contains(out, "F: 1 of 1 findings are known exploited") {
		t.Fatalf("posture: %s", out)
	}
	var posture struct {
		Grade      string
		BySeverity map[string]int `json:"by_severity"`
		Packages   int
		Direct     int
	}
	out = ahto("security", "posture", "-o", "json")
	if err := json.Unmarshal([]byte(out), &posture); err != nil || posture.Grade != "F" || len(posture.BySeverity) != 6 ||
		posture.Packages != 2 || posture.Direct != 1 {
		t.Fatalf("posture json (%v): %s", err, out)
	}
	if out := ahto("security", "deps", "--vulnerable"); !strings.Contains(out, "example.com/fetch") || strings.Contains(out, "example.com/safe") {
		t.Fatalf("deps: %s", out)
	}
	if out := ahto("security", "findings", "--fixable", "fetch"); !strings.Contains(out, "GO-2026-0001") || !strings.Contains(out, "1.4.2") {
		t.Fatalf("findings: %s", out)
	}
	if out := ahto("security", "findings", "--kev", "nothing-like-this"); strings.Contains(out, "GO-2026-0001") {
		t.Fatalf("findings with words that match nothing: %s", out)
	}
	if _, err := runCLI(t, "", "--lake", filepath.Join(t.TempDir(), "x"), "security", "findings", "--severity", "bad"); err == nil {
		t.Fatal("a bad severity was taken")
	}
	if _, err := runCLI(t, "", "--lake", filepath.Join(t.TempDir(), "x"), "security", "sync", "nope"); err == nil {
		t.Fatal("an unknown feed synced")
	}
}
