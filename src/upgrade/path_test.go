package upgrade

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fixture(t *testing.T, dir, version string) string {
	t.Helper()
	p := filepath.Join(dir, "ahto")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho \"ahto version "+version+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOnPathListsEveryAhtoOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixtures are shell scripts named ahto, not ahto.exe")
	}
	root := t.TempDir()
	a := fixture(t, filepath.Join(root, "a"), "v0.2.2-36-gabc1234-dirty")
	b := fixture(t, filepath.Join(root, "b"), "v0.2.0")
	if err := os.MkdirAll(filepath.Join(root, "c"), 0o755); err != nil { // a directory without ahto
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "b"), filepath.Join(root, "link")); err != nil { // the same file again
		t.Fatal(err)
	}
	path := strings.Join([]string{filepath.Join(root, "a"), filepath.Join(root, "c"), filepath.Join(root, "b"), filepath.Join(root, "link"), ""}, string(os.PathListSeparator))
	got := OnPath(path, BinaryVersion)
	want := []Found{{a, "v0.2.2-36-gabc1234-dirty"}, {b, "v0.2.0"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("OnPath = %+v, want %+v", got, want)
	}
}

func TestBinaryVersionUnknown(t *testing.T) {
	if v := BinaryVersion(filepath.Join(t.TempDir(), "missing")); v != "unknown" {
		t.Errorf("missing file: %q", v)
	}
}

func TestNotOurs(t *testing.T) {
	for _, c := range []struct {
		exe, version string
		not          bool
	}{
		{"/home/u/.local/bin/ahto", "v0.2.4", true},
		{"/home/u/.local/bin/ahto", "v0.2.2-36-gabc1234-dirty", false},
		{"/home/u/.local/bin/ahto", "v0.2.2-36-gabc1234", false},
		{"/opt/homebrew/Cellar/ahto/0.2.0/bin/ahto", "v0.2.0-1-gabc1234", true},
		{"/home/u/.local/bin/ahto", "unknown", false},
	} {
		if why, got := NotOurs(c.exe, c.version, t.TempDir()); got != c.not {
			t.Errorf("NotOurs(%s, %s) = %q, %v", c.exe, c.version, why, got)
		}
	}
}
