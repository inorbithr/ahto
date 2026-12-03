package bundle

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/objstore"
	"github.com/inorbithr/ahto/src/objstore/objstoretest"
)

func aptRepo(t *testing.T, pool string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"pool/main/a/ahto/ahto_1_amd64.deb":          pool,
		"dists/stable/Release":                       "release",
		"dists/stable/Release.gpg":                   "relgpg",
		"dists/stable/InRelease":                     "inrelease",
		"dists/stable/main/binary-amd64/Packages":    "packages",
		"dists/stable/main/binary-amd64/Packages.gz": "packagesgz",
		"dists/stable/main/Contents-amd64":           "contents",
		"ahto.gpg":                                   "key",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func aptClient(t *testing.T, f *objstoretest.Fake) *objstore.Client {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &objstore.Client{Endpoint: srv.URL, Bucket: "bkt", Region: "auto", Creds: objstoretest.Creds(),
		Sleep: func(time.Duration) {}, Attempts: 1}
}

func TestUploadAPTOrderAndKeptPool(t *testing.T) {
	f := objstoretest.New(t)
	c := aptClient(t, f)
	dir := aptRepo(t, "deb-bytes")
	var out bytes.Buffer
	if err := UploadAPT(context.Background(), c, dir, &out); err != nil {
		t.Fatal(err)
	}
	_, puts := f.Keys()
	want := []string{
		"apt/pool/main/a/ahto/ahto_1_amd64.deb",
		"apt/dists/stable/main/Contents-amd64",
		"apt/dists/stable/main/binary-amd64/Packages",
		"apt/dists/stable/main/binary-amd64/Packages.gz",
		"apt/dists/stable/Release",
		"apt/dists/stable/Release.gpg",
		"apt/ahto.gpg",
		"apt/dists/stable/InRelease",
	}
	if strings.Join(puts, "\n") != strings.Join(want, "\n") {
		t.Fatalf("put order:\n%s\nwant:\n%s", strings.Join(puts, "\n"), strings.Join(want, "\n"))
	}
	// A rerun with the same bytes keeps the pool file.
	if err := UploadAPT(context.Background(), c, dir, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "kept apt/pool/main/a/ahto/ahto_1_amd64.deb") {
		t.Errorf("rerun output: %s", out.String())
	}
	// A rerun with other bytes under the same name fails and leaves the stored file.
	other := aptRepo(t, "rebuilt-bytes")
	err := UploadAPT(context.Background(), c, other, &out)
	if err == nil || !strings.Contains(err.Error(), "different content") {
		t.Fatalf("changed pool file: %v", err)
	}
	if b, _ := f.Obj("apt/pool/main/a/ahto/ahto_1_amd64.deb"); string(b) != "deb-bytes" {
		t.Errorf("stored pool file replaced: %q", b)
	}
}

func TestUploadAPTRejectsBadEntries(t *testing.T) {
	for name, mod := range map[string]func(dir string) error{
		"symlink": func(dir string) error {
			return os.Symlink("/etc/passwd", filepath.Join(dir, "pool", "main", "a", "ahto", "link.deb"))
		},
		"outside the repository": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "evil.txt"), []byte("x"), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := objstoretest.New(t)
			dir := aptRepo(t, "deb")
			if err := mod(dir); err != nil {
				t.Skip(err)
			}
			if err := UploadAPT(context.Background(), aptClient(t, f), dir, &bytes.Buffer{}); err == nil {
				t.Fatal("accepted")
			}
			if _, puts := f.Keys(); len(puts) != 0 {
				t.Errorf("uploaded before rejecting: %v", puts)
			}
		})
	}
}
