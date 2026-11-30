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
