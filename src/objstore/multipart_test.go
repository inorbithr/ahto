package objstore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand"
	"net/http/httptest"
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
