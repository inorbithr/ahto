package lake

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestOpenRelativeDir: a lake given as a relative path reports an absolute directory, so
// git, which runs in other folders, finds the repositories below it.
func TestOpenRelativeDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	s := settings(t)
	s.Dir = "lake"
	l := OpenWrite(t, s)
	defer func() { _ = l.Close() }()
	want, err := filepath.EvalSymlinks(filepath.Join(dir, "lake"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := filepath.EvalSymlinks(l.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(l.Dir()) || got != want {
		t.Errorf("Dir() = %q, want %q", l.Dir(), want)
	}
}

// TestOpenNotMadeYet: read, a lake folder that has only the cache a gateway makes before
// the first crawl is no lake yet (ErrNoLake), like a missing one; with data and no LAKE
// marker it is a broken lake, which Write refuses to start over.
func TestOpenNotMadeYet(t *testing.T) {
	s := settings(t)
	if err := os.MkdirAll(filepath.Join(s.Dir, "cache", "wasm"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), s, Read); !errors.Is(err, ErrNoLake) {
		t.Fatalf("Open(Read) of a folder with only cache/: %v, want ErrNoLake", err)
	}
	if err := os.MkdirAll(filepath.Join(s.Dir, "data", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []Mode{Read, Write} {
		if _, err := Open(t.Context(), s, mode); err == nil || errors.Is(err, ErrNoLake) {
			t.Errorf("Open(%v) of data/ with no LAKE marker: %v, want a broken lake", mode, err)
		}
	}
}
