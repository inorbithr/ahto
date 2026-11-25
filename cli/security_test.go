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
	bodies := map[string][]byte{"/linux.zip": zb.Bytes(), "/kev.json": []byte(kev)}
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(bodies[r.URL.Path]) }))
	t.Cleanup(feeds.Close)
	saved := advisory.Feeds
	advisory.Feeds = []advisory.Feed{
		{Name: "osv:Linux", URL: feeds.URL + "/linux.zip", Kind: advisory.OSV, Default: true},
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
	if _, err := runCLI(t, "", "--lake", filepath.Join(t.TempDir(), "x"), "security", "sync", "nope"); err == nil {
		t.Fatal("an unknown feed synced")
	}
}
