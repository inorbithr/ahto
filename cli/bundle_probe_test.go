package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/objstore/objstoretest"
)

// `ahto bundle probe` prints one line per question and fails when an answer is not yes. Run
// against the fake with temporary credentials that cannot delete, as R2 issues them.
func TestBundleProbe(t *testing.T) {
	bucket := objstoretest.New(t)
	bucket.RequireToken("sess-tok")
	bucket.DenyDelete(true)
	srv := httptest.NewServer(bucket)
	defer srv.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := objstoretest.Creds()
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"accessKeyId":"` + c.AccessKeyID +
			`","secretAccessKey":"` + c.SecretAccessKey + `","sessionToken":"sess-tok"}}`))
	}))
	defer api.Close()
	publishAPIBase = api.URL
	defer func() { publishAPIBase = "" }()
	t.Setenv(envPublishEndpoint, srv.URL)
	t.Setenv(envPublishBucket, objstoretest.Bucket)
	t.Setenv(envPublishAPIToken, "cf-token")
	t.Setenv(envPublishAccountID, "acct")
	t.Setenv(envPublishParentKey, "parent")

	out, err := runCLI(t, "", "bundle", "probe")
	if err != nil {
		t.Fatalf("probe: %v\n%s", err, out)
	}
	for _, want := range []string{
		"ListParts returns ChecksumSHA256: yes",
		"honours If-None-Match: *: yes",
		"InvalidPart",
		"probe objects removed: no (left for a lifecycle rule or the owner: objects/probe-",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if bucket.Seen() == 0 {
		t.Error("no request carried the session token")
	}

	bucket.OmitListChecksums(true)
	if out, err := runCLI(t, "", "bundle", "probe"); err == nil || !strings.Contains(out, "ListParts returns ChecksumSHA256: no") {
		t.Errorf("a bucket without checksums: err=%v\n%s", err, out)
	}

	t.Setenv(envPublishParentKey, "")
	if _, err := runCLI(t, "", "bundle", "probe"); err == nil || !strings.Contains(err.Error(), envPublishParentKey) {
		t.Errorf("a missing setting: err=%v", err)
	}
}
