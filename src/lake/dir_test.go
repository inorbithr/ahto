package lake

import (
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
