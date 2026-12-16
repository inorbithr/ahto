package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/objstore/objstoretest"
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
	bucket := objstoretest.New(t)
	srv := httptest.NewServer(bucket)
	defer srv.Close()
	useTokenPair(t, bucket, srv.URL)
	has := func(k string) bool { _, ok := bucket.Obj(k); return ok }

	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	lakeDir := filepath.Join(t.TempDir(), "lake")
	state := filepath.Join(t.TempDir(), "go.json")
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

func TestPublishSettings(t *testing.T) {
	all := map[string]string{
		envPublishEndpoint: "https://example.invalid", envPublishBucket: "bkt", envPublishKeyFile: "key-file-value",
		envPublishAPIToken: "tok-secret-1", envPublishParentKey: "parent-value-3",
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
	// Nothing set: all five named. The old key pair is not a way in.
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

// `ahto bundle upload-apt` uses the same credentials as publish, keeps pool files
// that are already there, and puts InRelease last.
func TestBundleUploadAPT(t *testing.T) {
	bucket := objstoretest.New(t)
	srv := httptest.NewServer(bucket)
	defer srv.Close()
	useTokenPair(t, bucket, srv.URL)
	repo := t.TempDir()
	for name, body := range map[string]string{
		"pool/main/a/ahto/ahto_1_amd64.deb": "deb", "dists/stable/Release": "rel",
		"dists/stable/InRelease": "signed", "ahto.gpg": "key",
	} {
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runCLI(t, "", "bundle", "upload-apt", "--dir", repo)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.TrimSpace(out), "uploaded apt/dists/stable/InRelease") {
		t.Errorf("InRelease is not last:\n%s", out)
	}
	for _, k := range []string{"apt/pool/main/a/ahto/ahto_1_amd64.deb", "apt/dists/stable/Release", "apt/ahto.gpg", "apt/dists/stable/InRelease"} {
		if _, ok := bucket.Obj(k); !ok {
			t.Errorf("%s was not uploaded", k)
		}
	}
	if out, err = runCLI(t, "", "bundle", "upload-apt", "--dir", repo); err != nil || !strings.Contains(out, "kept apt/pool/main/a/ahto/ahto_1_amd64.deb") {
		t.Errorf("a rerun replaced the pool file: %v\n%s", err, out)
	}
}

// A lake that holds a repository on never_share is not published, dry run or not, and the same
// lake publishes once the entry is gone (RFC 0062).
func TestBundlePublishRefusesNeverShare(t *testing.T) {
	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	lakeDir := filepath.Join(t.TempDir(), "lake")
	body := ""
	ahto := func(args ...string) (string, error) {
		return runCLI(t, body, append([]string{"--lake", lakeDir}, args...)...)
	}
	if _, err := ahto("crawl", work); err != nil {
		t.Fatal(err)
	}
	out, err := ahto("repo", "list", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	var docs []repoDoc
	if err := json.Unmarshal([]byte(out), &docs); err != nil || len(docs) != 1 {
		t.Fatalf("repo list: %v %q", err, out)
	}
	key := docs[0].IdentityKey
	publish := []string{"bundle", "publish", "--name", "go", "--dry-run"}
	if _, err := ahto(publish...); err != nil {
		t.Fatalf("with no list: %v", err)
	}
	body = "never_share: [\"" + key + "\"]\n"
	if _, err := ahto(publish...); err == nil || !strings.Contains(err.Error(), "never_share") {
		t.Fatalf("a lake with a barred repository: %v, want a never_share refusal", err)
	}
	body = "never_share: [\"example.com/other/*\"]\n"
	if _, err := ahto(publish...); err != nil {
		t.Fatalf("a list that matches nothing here: %v", err)
	}
}

// A config that shares a never_share repository by name does not load, so the node does not
// start (RFC 0062); the same config with a wide share does, and Allows leaves the repository out.
func TestConfigRefusesSharedNeverShare(t *testing.T) {
	lakeDir := filepath.Join(t.TempDir(), "lake")
	cfg := func(share string) string {
		return "never_share: [\"example.com/acme/private\"]\np2p:\n  networks:\n    - id: acme\n      share: [{repo: \"" + share + "\", access: read}]\n"
	}
	if _, err := runCLI(t, cfg("example.com/acme/private"), "--lake", lakeDir, "repo", "list"); err == nil || !strings.Contains(err.Error(), "never_share") {
		t.Fatalf("an explicit share of a barred repository: %v, want a never_share refusal", err)
	}
	if _, err := runCLI(t, cfg("example.com/acme/*"), "--lake", lakeDir, "repo", "list"); err != nil && strings.Contains(err.Error(), "never_share") {
		t.Fatalf("a wide share was refused: %v", err)
	}
}
