package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/objstore"
	"github.com/inorbithr/ahto/src/objstore/objstoretest"
)

// useTokenPair makes the fake bucket accept the key pair derived from a fake R2 token and
// sets the publish environment to match. The token and its id are fake values.
func useTokenPair(t *testing.T, bucket *objstoretest.Fake, endpoint string) {
	t.Helper()
	c, err := objstore.TokenCredentials("fake-token-id", testToken)
	if err != nil {
		t.Fatal(err)
	}
	bucket.SetCreds(c)
	t.Setenv(envPublishEndpoint, endpoint)
	t.Setenv(envPublishBucket, objstoretest.Bucket)
	t.Setenv(envPublishAPIToken, testToken)
	t.Setenv(envPublishParentKey, "fake-token-id")
}

const testToken = "fake-r2-token-value-for-tests"

// `ahto bundle probe` prints one line per question and fails when an answer is not yes. It signs
// with the pair derived from the token (no Cloudflare API call), writes, reads and deletes.
func TestBundleProbe(t *testing.T) {
	bucket := objstoretest.New(t)
	srv := httptest.NewServer(bucket)
	defer srv.Close()
	// Any call to the Cloudflare API is a failure: publishing must not make one.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Cloudflare API call %s", r.URL.Path)
	}))
	defer api.Close()
	publishAPIBase = api.URL
	defer func() { publishAPIBase = "" }()
	useTokenPair(t, bucket, srv.URL)

	out, err := runCLI(t, "", "bundle", "probe")
	if err != nil {
		t.Fatalf("probe: %v\n%s", err, out)
	}
	for _, want := range []string{
		"ListParts returns each part's md5 as its ETag: yes",
		"honours If-None-Match: *: yes",
		"InvalidPart",
		"probe objects removed: yes",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	c, _ := objstore.TokenCredentials("fake-token-id", testToken)
	if strings.Contains(out, testToken) || strings.Contains(out, c.SecretAccessKey) {
		t.Errorf("output holds the token or the derived secret:\n%s", out)
	}

	bucket.OpaqueETags(true)
	// Opaque ETags only slow resume: the answer is "no" and the probe still passes.
	if out, err := runCLI(t, "", "bundle", "probe"); err != nil || !strings.Contains(out, "md5 as its ETag: no") {
		t.Errorf("a bucket with opaque ETags: err=%v\n%s", err, out)
	}

	t.Setenv(envPublishParentKey, "")
	if _, err := runCLI(t, "", "bundle", "probe"); err == nil || !strings.Contains(err.Error(), envPublishParentKey) {
		t.Errorf("a missing setting: err=%v", err)
	}
}

// A refused request (a wrong token) names the status and holds neither the token, its key id's
// secret nor the derived secret.
func TestBundleProbeRefusedHidesSecrets(t *testing.T) {
	bucket := objstoretest.New(t)
	srv := httptest.NewServer(bucket)
	defer srv.Close()
	useTokenPair(t, bucket, srv.URL)
	t.Setenv(envPublishAPIToken, "fake-other-token-value")
	wrong, _ := objstore.TokenCredentials("fake-token-id", "fake-other-token-value")
	out, err := runCLI(t, "", "bundle", "probe")
	if err == nil {
		t.Fatal("a wrong token was accepted")
	}
	for _, v := range []string{"fake-other-token-value", wrong.SecretAccessKey, testToken} {
		if strings.Contains(out+err.Error(), v) {
			t.Errorf("output or error holds a secret value %q", v)
		}
	}
}
