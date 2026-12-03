package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/p2p"
)

func bundleTestKey(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, p2p.FormatCA(pub)
}

// bundleKeys trusts the flag keys first, then the environment's, then the build's.
func TestBundleKeysOrder(t *testing.T) {
	f1, f1s := bundleTestKey(t)
	e1, e1s := bundleTestKey(t)
	e2, e2s := bundleTestKey(t)
	c1, c1s := bundleTestKey(t)
	t.Setenv(envBundleKeys, e1s+", "+e2s)
	old := publisherKey
	publisherKey = c1s
	t.Cleanup(func() { publisherKey = old })

	got, err := bundleKeys([]string{f1s})
	if err != nil {
		t.Fatal(err)
	}
	want := []ed25519.PublicKey{f1, e1, e2, c1}
	if len(got) != len(want) {
		t.Fatalf("got %d keys, want %d", len(got), len(want))
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Errorf("key %d is out of order", i)
		}
	}
}

// A key compiled in with -ldflags -X makes a plain `ahto bundle fetch` work with no argument,
// and a malformed one is refused rather than ignored.
func TestBundleKeysFromTheBuild(t *testing.T) {
	t.Setenv(envBundleKeys, "")
	old := publisherKey
	t.Cleanup(func() { publisherKey = old })
	pub, s := bundleTestKey(t)
	publisherKey = s
	got, err := bundleKeys(nil)
	if err != nil || len(got) != 1 || !got[0].Equal(pub) {
		t.Fatalf("keys = %v, err = %v", got, err)
	}
	publisherKey = "ed25519:!!!"
	if _, err := bundleKeys(nil); err == nil {
		t.Error("a malformed compiled-in key was accepted")
	}
}

func TestBundleKeysRefusals(t *testing.T) {
	t.Setenv(envBundleKeys, "")
	old := publisherKey
	publisherKey = ""
	t.Cleanup(func() { publisherKey = old })

	if _, err := bundleKeys([]string{"not-a-key"}); err == nil {
		t.Error("a malformed key was accepted")
	}
	t.Setenv(envBundleKeys, "ed25519:!!!")
	if _, err := bundleKeys(nil); err == nil {
		t.Error("a malformed environment key was accepted")
	}
	t.Setenv(envBundleKeys, "")
	_, err := bundleKeys(nil)
	if err == nil || !strings.Contains(err.Error(), "--key") || !strings.Contains(err.Error(), "AHTO_BUNDLE_TRUSTED_KEYS") {
		t.Fatalf("no-key error = %v, want a hint naming --key and AHTO_BUNDLE_TRUSTED_KEYS", err)
	}
}

// With no --dir the lake lands under the data folder's bundles directory, one folder per
// prefix, and with no data folder the command asks for --dir.
func TestBundleDefaultDir(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	want := filepath.Join(data, "ahto", "bundles", "crawls", "ahto")
	if got := lakedir.Bundles("crawls/ahto"); got != want {
		t.Fatalf("default dir = %q, want %q", got, want)
	}
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	if got := lakedir.Bundles("crawls/ahto"); got != "" {
		t.Fatalf("with no data folder the default dir = %q, want empty (the command asks for --dir)", got)
	}
}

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
