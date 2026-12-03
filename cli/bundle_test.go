package cli

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/objstore/objstoretest"
)

// `ahto bundle publish --state-file` is what the demo's timer runs: it publishes when a tip
// moved and the minimum interval has passed, and keeps the last N manifests.
func TestBundlePublishSchedule(t *testing.T) {
	bucket := objstoretest.New(t)
	bucket.RequireToken("sess-tok")
	srv := httptest.NewServer(bucket)
	defer srv.Close()
	// The Cloudflare API fake: hands out the credentials the bucket fake accepts.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := objstoretest.Creds()
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"accessKeyId":"` + c.AccessKeyID +
			`","secretAccessKey":"` + c.SecretAccessKey + `","sessionToken":"sess-tok"}}`))
	}))
	defer api.Close()
	publishAPIBase = api.URL
	defer func() { publishAPIBase = "" }()
	has := func(k string) bool { _, ok := bucket.Obj(k); return ok }

	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	lakeDir := filepath.Join(t.TempDir(), "lake")
	state := filepath.Join(t.TempDir(), "go.json")
	t.Setenv(envPublishEndpoint, srv.URL)
	t.Setenv(envPublishBucket, objstoretest.Bucket)
	t.Setenv(envPublishAPIToken, "cf-token")
	t.Setenv(envPublishAccountID, "acct")
	t.Setenv(envPublishParentKey, "parent")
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
	if bucket.Seen() == 0 {
		t.Error("no request carried the temporary session token")
	}
}

func TestPublishSettings(t *testing.T) {
	all := map[string]string{
		envPublishEndpoint: "https://example.invalid", envPublishBucket: "bkt", envPublishKeyFile: "key-file-value",
		envPublishAPIToken: "tok-secret-1", envPublishAccountID: "acct-value-2", envPublishParentKey: "parent-value-3",
	}
	read := func(env map[string]string) error { return publishSettings(func(k string) string { return env[k] }) }
	if err := read(all); err != nil {
		t.Fatalf("all set: %v", err)
	}
	// Each variable missing in turn: the error names it and holds no value of the others.
	for name := range all {
		env := map[string]string{}
		for k, v := range all {
			if k != name {
				env[k] = v
			}
		}
		err := read(env)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s missing: err %v", name, err)
			continue
		}
		for _, v := range env {
			if strings.Contains(err.Error(), v) {
				t.Errorf("%s missing: error %q holds a value", name, err)
			}
		}
	}
	// Nothing set: all six named. The old key pair is not a way in.
	err := read(map[string]string{"AHTO_PUBLISH_S3_ACCESS_KEY_ID": "a", "AHTO_PUBLISH_S3_SECRET_ACCESS_KEY": "b"})
	if err == nil {
		t.Fatal("the old key pair satisfied the settings")
	}
	for name := range all {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
}
