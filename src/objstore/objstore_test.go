package objstore

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The GET Object example of AWS's Signature V4 documentation (docs.aws.amazon.com,
// sig-v4-header-based-auth): the signing code must produce its published signature.
func TestAuthorizationAWSVector(t *testing.T) {
	u, _ := url.Parse("https://examplebucket.s3.amazonaws.com/test.txt")
	h := http.Header{}
	h.Set("Range", "bytes=0-9")
	h.Set("X-Amz-Content-Sha256", emptySHA256)
	h.Set("X-Amz-Date", "20130524T000000Z")
	got := Authorization(Credentials{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"},
		"us-east-1", "s3", "GET", u, h, emptySHA256, time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, " +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, " +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got != want {
		t.Errorf("authorization =\n%s\nwant\n%s", got, want)
	}
}

func TestEscapePath(t *testing.T) {
	if got := escapePath("objects/ab/a b+c"); got != "objects/ab/a%20b%2Bc" {
		t.Errorf("escapePath = %q", got)
	}
	c := &Client{Endpoint: "https://x.test/", Bucket: "b"}
	if got := c.objectURL("a/b"); !strings.HasSuffix(got, "x.test/b/a/b") {
		t.Errorf("objectURL = %q", got)
	}
}

func TestRetryWaitStopsOnContextCancel(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := &Client{Endpoint: srv.URL, Bucket: "b", Region: "auto", Attempts: 3,
		Creds: Credentials{AccessKeyID: "AK", SecretAccessKey: "SK"}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for hits.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	_, _, err := c.Head(ctx, "k")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Errorf("cancel took %v; the retry wait ignored ctx", time.Since(start))
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("hits = %d, want 1", n)
	}
}
