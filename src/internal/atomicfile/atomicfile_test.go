package atomicfile

import (
	"fmt"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.json")
	if err := Write(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("two")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "two" {
		t.Errorf("file = %q, want two", b)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", st.Mode().Perm())
	}
	boom := errors.New("boom")
	err := WriteFunc(path, func(w io.Writer) error {
		_, _ = w.Write([]byte("half"))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "two" {
		t.Errorf("a failed write changed the file to %q", b)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("a failed write left %d files, want 1", len(entries))
	}
	if err := Write(filepath.Join(dir, "no", "f"), nil); err == nil {
		t.Error("a write into a missing folder did not fail")
	}
}

// WriteOnce writes a new name, refuses one already there and leaves no temporary file.
func TestWriteOnce(t *testing.T) {
	root := openRoot(t)
	if err := WriteOnce(root, "lock", []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := WriteOnce(root, "lock", []byte("b")); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second: %v", err)
	}
	if b, err := root.ReadFile("lock"); err != nil || string(b) != "a" {
		t.Fatalf("lock %q: %v", b, err)
	}
	if names, _ := fs.Glob(root.FS(), "*"); len(names) != 1 {
		t.Fatalf("files %v", names)
	}
	if fi, err := root.Stat("lock"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("a file WriteOnce makes has mode %v, want 0600: %v", fi, err)
	}
}

// A File in a subfolder is hidden while it is written, appears only at Commit, and
// Abort leaves nothing behind; a second finish is refused.
func TestFile(t *testing.T) {
	root := openRoot(t)
	if err := root.Mkdir("d", 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := Create(root, "d/x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("one"); err != nil {
		t.Fatal(err)
	}
	names, _ := fs.Glob(root.FS(), "d/*")
	if len(names) != 1 || !strings.HasPrefix(names[0], "d/.x.") || !strings.HasSuffix(names[0], ".tmp") {
		t.Fatalf("while writing: %v", names)
	}
	if _, err := root.Stat("d/x"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("name before Commit: %v", err)
	}
	if err := f.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := f.Commit(); err == nil {
		t.Error("a second Commit did not fail")
	}
	if err := f.Abort(); err != nil {
		t.Errorf("Abort after Commit: %v", err)
	}
	if b, _ := root.ReadFile("d/x"); string(b) != "one" {
		t.Errorf("d/x = %q", b)
	}

	g, err := Create(root, "d/y")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Abort(); err != nil {
		t.Fatal(err)
	}
	if names, _ := fs.Glob(root.FS(), "d/*"); len(names) != 1 || names[0] != "d/x" {
		t.Errorf("after Abort: %v", names)
	}
}

// Two writers of one name never share a temporary file: both commit and one wins whole.
func TestWriteInConcurrent(t *testing.T) {
	root := openRoot(t)
	var wg sync.WaitGroup
	for _, s := range []string{"aaaa", "bbbb"} {
		wg.Go(func() {
			if err := WriteIn(root, "f", []byte(s)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if b, _ := root.ReadFile("f"); string(b) != "aaaa" && string(b) != "bbbb" {
		t.Errorf("f = %q", b)
	}
	if names, _ := fs.Glob(root.FS(), "*"); len(names) != 1 {
		t.Errorf("files %v", names)
	}
}

func openRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func TestSecret(t *testing.T) {
	root := openRoot(t)
	a, err := Secret(root, "k", 32)
	if err != nil || len(a) != 32 {
		t.Fatalf("create: %v, %d bytes", err, len(a))
	}
	if fi, err := root.Stat("k"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", fi, err)
	}
	b, err := Secret(root, "k", 32)
	if err != nil || string(a) != string(b) {
		t.Errorf("reread differs: %v", err)
	}
	if _, err := Secret(root, "k", 16); !errors.Is(err, ErrSecretSize) {
		t.Errorf("wrong size: %v", err)
	}
	if got, _ := root.ReadFile("k"); string(got) != string(a) {
		t.Error("a wrong-size secret was replaced")
	}
}

func TestSecretRace(t *testing.T) {
	root := openRoot(t)
	const n = 16
	got := make([][]byte, n)
	var wg sync.WaitGroup
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], _ = Secret(root, "k", 32)
		}()
	}
	wg.Wait()
	for i := range got {
		if len(got[i]) != 32 || string(got[i]) != string(got[0]) {
			t.Fatalf("caller %d got a different secret", i)
		}
	}
}

func TestSecretTextRace(t *testing.T) {
	root := openRoot(t)
	const n = 16
	type res struct {
		text string
		made bool
		err  error
	}
	got := make([]res, n)
	var wg sync.WaitGroup
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i].text, got[i].made, got[i].err = SecretText(root, "k", func() string { return fmt.Sprintf("tok%d", i) })
		}()
	}
	wg.Wait()
	made := 0
	for i, r := range got {
		if r.err != nil || r.text == "" || r.text != got[0].text {
			t.Fatalf("caller %d got %q, %v; want %q", i, r.text, r.err, got[0].text)
		}
		if r.made {
			made++
		}
	}
	if made != 1 {
		t.Errorf("%d callers report minted, want 1", made)
	}
}

func TestSecretTextBlank(t *testing.T) {
	root := openRoot(t)
	if err := WriteIn(root, "k", []byte(" \n")); err != nil {
		t.Fatal(err)
	}
	text, made, err := SecretText(root, "k", func() string { return "fresh" })
	if err != nil || text != "fresh" || !made {
		t.Fatalf("blank: %q, %v, %v", text, made, err)
	}
	if b, _ := root.ReadFile("k"); string(b) != "fresh\n" {
		t.Errorf("file = %q", b)
	}
	text, made, err = SecretText(root, "k", func() string { return "other" })
	if err != nil || text != "fresh" || made {
		t.Fatalf("again: %q, %v, %v", text, made, err)
	}
}
