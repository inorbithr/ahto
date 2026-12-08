package objstore_test

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // Content-MD5 is md5
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/objstore"
	"github.com/inorbithr/ahto/src/objstore/objstoretest"
)

const mib = 1 << 20

func rig(t *testing.T) (*objstoretest.Fake, *objstore.Client) {
	t.Helper()
	f := objstoretest.New(t)
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, &objstore.Client{Endpoint: srv.URL, Bucket: objstoretest.Bucket, Region: "auto", Creds: objstoretest.Creds(),
		Sleep: func(time.Duration) {}, Attempts: 1, PartSize: 5 * mib}
}

func data(n int) ([]byte, string) {
	b := make([]byte, n)
	rand.New(rand.NewSource(7)).Read(b)
	s := sha256.Sum256(b)
	return b, hex.EncodeToString(s[:])
}

func put(c *objstore.Client, key string, b []byte, sum string, o objstore.PutOptions) error {
	return c.Put(context.Background(), key, int64(len(b)), sum, func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(b)), nil
	}, o)
}

func has(calls []string, s string) bool {
	for _, c := range calls {
		if c == s {
			return true
		}
	}
	return false
}

func TestMultipartUpload(t *testing.T) {
	f, c := rig(t)
	b, sum := data(11*mib + 3)
	if err := put(c, "objects/ab/big", b, sum, objstore.PutOptions{ContentType: "application/octet-stream"}); err != nil {
		t.Fatal(err)
	}
	got, ok := f.Obj("objects/ab/big")
	if !ok || !bytes.Equal(got, b) {
		t.Fatal("the object is missing or differs")
	}
	if sz := f.PartSizes("objects/ab/big"); len(sz) != 3 || sz[0] != 5*mib || sz[1] != 5*mib || sz[2] != mib+3 {
		t.Fatalf("part sizes = %v", sz)
	}
	calls := strings.Join(f.Calls(), ",")
	want := "create objects/ab/big,part objects/ab/big 1,part objects/ab/big 2,part objects/ab/big 3,complete objects/ab/big"
	if !strings.HasSuffix(calls, want) {
		t.Fatalf("calls = %s", calls)
	}
	// An object at or under the threshold is still one PUT.
	small, ssum := data(5 * mib)
	n := len(f.Calls())
	if err := put(c, "objects/ab/small", small, ssum, objstore.PutOptions{}); err != nil || len(f.Calls()) != n {
		t.Fatalf("small object went multipart: %v %v", err, f.Calls()[n:])
	}
}

func TestMultipartResumeSkipsMatchingParts(t *testing.T) {
	f, c := rig(t)
	b, sum := data(16 * mib)
	key := "objects/cd/resume"
	// A stopped run left part 1 right and part 2 wrong (a different file's bytes).
	f.SeedPart(key, 1, b[:5*mib])
	wrong, _ := data(5*mib + 1)
	f.SeedPart(key, 2, wrong[:5*mib])
	if err := put(c, key, b, sum, objstore.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	if has(calls, "create "+key) {
		t.Error("a new upload was created instead of resuming the open one")
	}
	if !has(calls, "list "+key) {
		t.Error("ListParts was not called")
	}
	if has(calls, "part "+key+" 1") {
		t.Error("part 1 matched its checksum and must be skipped")
	}
	if !has(calls, "part "+key+" 2") || !has(calls, "part "+key+" 4") {
		t.Errorf("wrong or missing parts were not sent: %v", calls)
	}
	if got, _ := f.Obj(key); !bytes.Equal(got, b) {
		t.Fatal("resumed object differs")
	}
	if f.OpenUploads() != 0 {
		t.Error("the upload is still open")
	}
}

func TestMultipartAbortsWhenFileChanged(t *testing.T) {
	f, c := rig(t)
	b, _ := data(12 * mib)
	// The manifest hash is of other bytes: the file changed after it was hashed.
	err := put(c, "objects/ef/changed", b, strings.Repeat("0", 64), objstore.PutOptions{})
	if err == nil {
		t.Fatal("want an error")
	}
	if _, ok := f.Obj("objects/ef/changed"); ok {
		t.Error("a changed file was stored")
	}
	if !has(f.Calls(), "abort objects/ef/changed") || f.OpenUploads() != 0 {
		t.Errorf("upload not aborted: %v", f.Calls())
	}
}

func TestMultipartAbortsWhenServerRefusesPart(t *testing.T) {
	f, c := rig(t)
	b, sum := data(12 * mib)
	f.SetFail(func(string) bool { return true })
	err := put(c, "objects/aa/refused", b, sum, objstore.PutOptions{})
	var he *objstore.Error
	if !errors.As(err, &he) || he.Status != 403 {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "\x00") || strings.Contains(err.Error(), objstoretest.Secret) {
		t.Errorf("error text is not clean: %q", err)
	}
	if !has(f.Calls(), "abort objects/aa/refused") || f.OpenUploads() != 0 {
		t.Errorf("upload not aborted: %v", f.Calls())
	}
}

func TestMultipartIfAbsent(t *testing.T) {
	f, c := rig(t)
	b, sum := data(11 * mib)
	if err := put(c, "objects/bb/x", b, sum, objstore.PutOptions{IfAbsent: true}); err != nil {
		t.Fatal(err)
	}
	if err := put(c, "objects/bb/x", b, sum, objstore.PutOptions{IfAbsent: true}); !errors.Is(err, objstore.ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if f.OpenUploads() != 0 {
		t.Error("the losing upload was left open")
	}
}

// A part whose listed ETag is not its md5 cannot be proven: it is sent again.
func TestMultipartResumeResendsWhenETagIsOpaque(t *testing.T) {
	f, c := rig(t)
	b, sum := data(11 * mib)
	key := "objects/cc/nosum"
	f.OpaqueETags(true)
	f.SeedPart(key, 1, b[:5*mib]) // right bytes, but the ETag will not say so
	if err := put(c, key, b, sum, objstore.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if !has(f.Calls(), "part "+key+" 1") {
		t.Errorf("part 1 was skipped without an md5 ETag to prove it: %v", f.Calls())
	}
	if got, _ := f.Obj(key); !bytes.Equal(got, b) {
		t.Fatal("object differs")
	}
}

// ListParts is read page by page: all three seeded parts are found with a page of two.
func TestMultipartListPartsPages(t *testing.T) {
	f, c := rig(t)
	b, sum := data(16 * mib)
	key := "objects/dd/pages"
	for n := 1; n <= 3; n++ {
		f.SeedPart(key, n, b[(n-1)*5*mib:n*5*mib])
	}
	f.SetPageSizes(2, 0)
	if err := put(c, key, b, sum, objstore.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	for n := 1; n <= 3; n++ {
		if has(calls, "part "+key+" "+string(rune('0'+n))) {
			t.Errorf("part %d is on the second page of the listing and was sent again", n)
		}
	}
	if !has(calls, "part "+key+" 4") {
		t.Errorf("part 4 was not sent: %v", calls)
	}
}

// The newest upload of the right key is chosen, among older ones and a longer key that
// starts with it, over several pages of the listing.
func TestMultipartFindsNewestUploadOfTheKey(t *testing.T) {
	f, c := rig(t)
	b, sum := data(11 * mib)
	key := "objects/ee/pick"
	decoy := f.NewUpload(key + "2") // starts with key, newest of all but is another object
	f.SeedPartIn(decoy, 1, b[:5*mib])
	older := f.NewUpload(key)
	_ = older // holds nothing
	newer := f.NewUpload(key)
	f.SeedPartIn(newer, 1, b[:5*mib])
	f.SeedPartIn(newer, 2, b[5*mib:10*mib])
	f.NewUpload(key + "3")
	f.SetPageSizes(0, 1) // one upload per page: the newest is on a later page
	if err := put(c, key, b, sum, objstore.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	if has(calls, "create "+key) || has(calls, "part "+key+" 1") || has(calls, "part "+key+" 2") {
		t.Errorf("the newest upload was not resumed: %v", calls)
	}
	if got, _ := f.Obj(key); !bytes.Equal(got, b) {
		t.Fatal("object differs")
	}
	if n := f.OpenUploads(); n != 3 { // the decoy, the older upload and the other decoy stay
		t.Errorf("open uploads = %d, want 3", n)
	}
}

// After a 5xx the upload is kept, and the next run resumes it instead of starting over.
func TestMultipartKeepsUploadAfterServerError(t *testing.T) {
	f, c := rig(t)
	b, sum := data(11 * mib)
	key := "objects/ff/kept"
	f.SetFailStatus(503, func(string) bool { return true })
	err := put(c, key, b, sum, objstore.PutOptions{})
	var he *objstore.Error
	if !errors.As(err, &he) || he.Status != 503 {
		t.Fatalf("err = %v", err)
	}
	if has(f.Calls(), "abort "+key) || f.OpenUploads() != 1 {
		t.Fatalf("the upload was not kept: %v", f.Calls())
	}
	f.SetFailStatus(0, nil)
	if err := put(c, key, b, sum, objstore.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(f.Calls(), ","), "create "+key); n != 1 {
		t.Errorf("created %d uploads, want 1 (the second run resumes)", n)
	}
}

// A 200 whose body is an <Error>: a server-side code keeps the upload, another aborts it.
func TestMultipartCompleteErrorInBody(t *testing.T) {
	for _, tc := range []struct {
		code      string
		wantAbort bool
	}{{"InternalError", false}, {"SlowDown", false}, {"ServiceUnavailable", false}, {"InvalidPart", true}} {
		f, c := rig(t)
		b, sum := data(11 * mib)
		key := "objects/gg/" + tc.code
		f.FailComplete(tc.code)
		err := put(c, key, b, sum, objstore.PutOptions{})
		var he *objstore.Error
		if !errors.As(err, &he) {
			t.Fatalf("%s: err = %v", tc.code, err)
		}
		if got := he.Status/100 == 5; got == tc.wantAbort {
			t.Errorf("%s: status %d", tc.code, he.Status)
		}
		if aborted := has(f.Calls(), "abort "+key); aborted != tc.wantAbort || (f.OpenUploads() == 0) != tc.wantAbort {
			t.Errorf("%s: aborted = %v, calls %v", tc.code, aborted, f.Calls())
		}
	}
}

// A file that grew after it was hashed stops at the first byte over: the extra data is not
// uploaded and the upload is aborted.
func TestMultipartStopsWhenFileGrows(t *testing.T) {
	f, c := rig(t)
	b, sum := data(11 * mib)
	grown := append(append([]byte{}, b...), make([]byte, 20*mib)...)
	key := "objects/hh/grown"
	err := c.Put(context.Background(), key, int64(len(b)), sum, func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(grown)), nil
	}, objstore.PutOptions{})
	if err == nil {
		t.Fatal("want an error")
	}
	calls := f.Calls()
	if has(calls, "part "+key+" 3") {
		t.Errorf("the part holding bytes over the size was sent: %v", calls)
	}
	if !has(calls, "abort "+key) || f.OpenUploads() != 0 {
		t.Errorf("upload not aborted: %v", calls)
	}
	if _, ok := f.Obj(key); ok {
		t.Error("a grown file was stored")
	}
}

// A transport error does not show the internal query separator.
func TestMultipartTransportErrorIsClean(t *testing.T) {
	_, c := rig(t)
	srv := httptest.NewServer(nil)
	c.Endpoint = srv.URL
	srv.Close()
	b, sum := data(11 * mib)
	err := put(c, "objects/ii/down", b, sum, objstore.PutOptions{})
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "\x00") || !strings.Contains(err.Error(), "GET ?prefix=") {
		t.Errorf("error text = %q", err)
	}
}

// Signature V4 against the AWS documentation's own vectors, with a query string, so the
// signer is checked by something other than the fake that reuses it.
func TestAuthorizationAWSVector(t *testing.T) {
	cr := objstore.Credentials{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
	ts := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for _, tc := range []struct{ path, rawQuery, sig string }{
		{"/", "lifecycle=", "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{"/", "max-keys=2&prefix=J", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	} {
		u := &url.URL{Host: "examplebucket.s3.amazonaws.com", Path: tc.path, RawQuery: tc.rawQuery}
		h := http.Header{}
		h.Set("X-Amz-Content-Sha256", empty)
		h.Set("X-Amz-Date", "20130524T000000Z")
		got := objstore.Authorization(cr, "us-east-1", "s3", "GET", u, h, empty, ts)
		if !strings.HasSuffix(got, "Signature="+tc.sig) {
			t.Errorf("?%s: %s", tc.rawQuery, got)
		}
	}
}

// The per-part md5 is checked by the server: a wrong Content-MD5 is BadDigest and a part
// without one is refused, so the guarantee does not rest on the client alone.
func TestMultipartPartContentMD5(t *testing.T) {
	_, c := rig(t)
	ctx := context.Background()
	key := "objects/ee/md5"
	id, err := c.CreateUploadForTest(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := data(5 * mib)
	m := md5.Sum(b) //nolint:gosec // Content-MD5 is md5
	good := base64.StdEncoding.EncodeToString(m[:])
	wrong := base64.StdEncoding.EncodeToString(make([]byte, md5.Size))
	var e *objstore.Error
	if _, err := c.SendPartForTest(ctx, key, id, 1, b, wrong); !errors.As(err, &e) || e.Status != 400 || !strings.Contains(e.Body, "BadDigest") {
		t.Errorf("wrong Content-MD5: err = %v, want 400 BadDigest", err)
	}
	if _, err := c.SendPartForTest(ctx, key, id, 1, b, ""); !errors.As(err, &e) || e.Status != 400 || !strings.Contains(e.Body, "InvalidRequest") {
		t.Errorf("no Content-MD5: err = %v, want 400 InvalidRequest", err)
	}
	if _, err := c.SendPartForTest(ctx, key, id, 1, b, good); err != nil {
		t.Errorf("right Content-MD5: %v", err)
	}
}
