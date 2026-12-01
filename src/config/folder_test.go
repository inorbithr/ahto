package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// With no roots LocalFolder resolves any absolute path as before; with roots a path must
// lie within one of them, segment-wise, and a symlink cannot reach past a root.
func TestLocalFolderRoots(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "lake")
	inside := filepath.Join(root, "repo")
	outside := filepath.Join(base, "secrets")
	sibling := filepath.Join(base, "lake-of-secrets") // shares the prefix but is not under root
	for _, d := range []string{inside, outside, sibling} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// No roots: every absolute path passes (unchanged behaviour).
	for _, p := range []string{inside, outside, sibling, "~/x"} {
		if _, err := LocalFolder(p, nil); err != nil {
			t.Errorf("no roots, %s: %v, want nil", p, err)
		}
	}

	roots := []string{root}
	// Inside the root (the root itself and a child) passes.
	for _, p := range []string{root, inside} {
		if got, err := LocalFolder(p, roots); err != nil || got != p {
			t.Errorf("in root, %s: got %q err %v", p, got, err)
		}
	}
	// Outside, and a sibling that only shares the textual prefix, are refused.
	for _, p := range []string{outside, sibling} {
		if _, err := LocalFolder(p, roots); !errors.Is(err, ErrOutsideRoots) {
			t.Errorf("outside root, %s: %v, want ErrOutsideRoots", p, err)
		}
	}

	// A symlink inside the root pointing outside it is judged by where it really leads.
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := LocalFolder(link, roots); !errors.Is(err, ErrOutsideRoots) {
		t.Errorf("symlink escaping the root: %v, want ErrOutsideRoots", err)
	}

	// A relative path is still refused before the root check even runs.
	if _, err := LocalFolder("some/where", roots); err == nil || errors.Is(err, ErrOutsideRoots) {
		t.Errorf("relative path: %v, want the absolute-path refusal", err)
	}
}
