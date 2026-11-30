//go:build unix

package datadir

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPrivate proves a missing folder is made 0700, a 0700 folder passes, and a folder
// that its group or others can read or write is refused.
func TestPrivate(t *testing.T) {
	base := t.TempDir()
	made := filepath.Join(base, "a", "b")
	if err := Private(made); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(made); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("made %v, %v; want 0700", fi.Mode(), err)
	}
	for _, mode := range []os.FileMode{0o777, 0o770, 0o755, 0o750, 0o701} {
		dir := filepath.Join(base, mode.String())
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if err := Private(dir); err == nil || !strings.Contains(err.Error(), "open to others") {
			t.Errorf("mode %v: %v, want refused", mode, err)
		}
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Private(file); err == nil {
		t.Error("a file passed as a folder")
	}
}

// TestWithin proves a path below a folder, or behind a link into it, is within it,
// and a sibling with the same prefix is not.
func TestWithin(t *testing.T) {
	base := t.TempDir()
	lake := filepath.Join(base, "lake")
	if err := os.Mkdir(lake, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(lake, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		want bool
	}{
		{filepath.Join(lake, "runs.duckdb"), true},
		{filepath.Join(lake, "a", "b", "runs.duckdb"), true},
		{lake, true},
		{filepath.Join(lake, "..", "lake", "x"), true},
		{filepath.Join(link, "runs", "runs.duckdb"), true},
		{filepath.Join(base, "lake2", "runs.duckdb"), false},
		{filepath.Join(base, "runs.duckdb"), false},
		{"", false},
	} {
		if got := Within(c.path, lake); got != c.want {
			t.Errorf("Within(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}
