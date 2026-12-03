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

func TestPublishSettingsNamesMissingR2Variables(t *testing.T) {
	base := map[string]string{
		envPublishEndpoint: "https://example.invalid", envPublishBucket: "bkt", envPublishKeyFile: "key-file-value",
	}
	cases := []struct {
		name    string
		set     map[string]string
		missing []string
	}{
		{"token only", map[string]string{envPublishAPIToken: "tok-secret-1"}, []string{envPublishAccountID, envPublishParentKey}},
		{"account only", map[string]string{envPublishAccountID: "acct-value-2"}, []string{envPublishAPIToken, envPublishParentKey}},
		{"parent only", map[string]string{envPublishParentKey: "parent-value-3"}, []string{envPublishAPIToken, envPublishAccountID}},
		{"token and account", map[string]string{envPublishAPIToken: "tok-secret-1", envPublishAccountID: "acct-value-2"}, []string{envPublishParentKey}},
		{"token and parent", map[string]string{envPublishAPIToken: "tok-secret-1", envPublishParentKey: "parent-value-3"}, []string{envPublishAccountID}},
	}
	for _, c := range cases {
		env := map[string]string{}
		for k, v := range base {
			env[k] = v
		}
		for k, v := range c.set {
			env[k] = v
		}
		temp, err := publishSettings(func(k string) string { return env[k] })
		if !temp || err == nil {
			t.Errorf("%s: temp=%v err=%v", c.name, temp, err)
			continue
		}
		for _, m := range c.missing {
			if !strings.Contains(err.Error(), m) {
				t.Errorf("%s: error %q does not name %s", c.name, err, m)
			}
		}
		for k, v := range env {
			if _, missing := c.set[k]; (missing || base[k] != "") && strings.Contains(err.Error(), v) {
				t.Errorf("%s: error %q holds the value of %s", c.name, err, k)
			}
		}
	}
	// All three set: no error, and the key pair is not asked for.
	env := map[string]string{envPublishAPIToken: "a", envPublishAccountID: "b", envPublishParentKey: "c"}
	for k, v := range base {
		env[k] = v
	}
	if temp, err := publishSettings(func(k string) string { return env[k] }); !temp || err != nil {
		t.Errorf("all three: temp=%v err=%v", temp, err)
	}
}
