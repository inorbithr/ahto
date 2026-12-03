package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// `ahto bundle publish --state-file` is what the demo's timer runs: it publishes when a tip
// moved and the minimum interval has passed, and keeps the last N manifests.
func TestBundlePublishSchedule(t *testing.T) {
	var mu sync.Mutex
	objects := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		key := strings.TrimPrefix(r.URL.Path, "/bkt/")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodHead:
			if !objects[key] {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodPut:
			objects[key] = true
		case http.MethodDelete:
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	has := func(k string) bool { mu.Lock(); defer mu.Unlock(); return objects[k] }

	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	lakeDir := filepath.Join(t.TempDir(), "lake")
	state := filepath.Join(t.TempDir(), "go.json")
	t.Setenv(envPublishEndpoint, srv.URL)
	t.Setenv(envPublishBucket, "bkt")
	t.Setenv(envPublishAccessKey, "AKIATEST")
	t.Setenv(envPublishSecretKey, "secret")
	t.Setenv(envPublishKeyFile, filepath.Join(t.TempDir(), "key"))
	ahto := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, "", append([]string{"--lake", lakeDir}, args...)...)
		if err != nil {
			t.Fatalf("ahto %s: %v", strings.Join(args, " "), err)
		}
		return out
	}
	ahto("bundle", "key")
	ahto("crawl", work)
	pub := func(id, interval string) string {
		return ahto("bundle", "publish", "--name", "go", "--id", id, "--state-file", state, "--min-interval", interval, "--keep", "1")
	}
	if out := pub("v1", "1h"); !strings.Contains(out, "published crawls/v1") || !has("crawls/v1/manifest.json") {
		t.Fatalf("first run:\n%s", out)
	}
	if out := pub("v2", "0s"); !strings.Contains(out, "skipped: no tip moved") || has("crawls/v2/manifest.json") {
		t.Fatalf("unchanged tip:\n%s", out)
	}
	gittest.Commit(t, work, "b.txt", "two\n", "two")
	ahto("crawl", work)
	if out := pub("v2", "1h"); !strings.Contains(out, "skipped: a tip moved, but") || has("crawls/v2/manifest.json") {
		t.Fatalf("too soon:\n%s", out)
	}
	if out := pub("v2", "0s"); !strings.Contains(out, "published crawls/v2") || !has("crawls/v2/manifest.json") {
		t.Fatalf("moved tip:\n%s", out)
	}
	if has("crawls/v1/manifest.json") || has("crawls/v1/manifest.sig") {
		t.Error("keep 1 left the first manifest")
	}
}
