package upgrade

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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

func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ahto")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBinaryVersionUnknown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixtures are shell scripts")
	}
	if v := BinaryVersion(filepath.Join(t.TempDir(), "missing")); v != Unknown {
		t.Errorf("missing file: %q", v)
	}
	for name, body := range map[string]string{
		"non-zero exit": `echo "ahto version v0.2.4"; exit 3`,
		"no output":     `exit 0`,
		"not runnable":  `exec /nonexistent/ahto-binary`,
	} {
		if v := BinaryVersion(script(t, body)); v != Unknown {
			t.Errorf("%s: %q", name, v)
		}
	}
}

func TestBinaryVersionBounded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixtures are shell scripts")
	}
	// A child that keeps the pipe open must not hold the caller past WaitDelay.
	start := time.Now()
	v := BinaryVersion(script(t, `echo "ahto version v0.2.4"; sleep 30 &`))
	if v != "v0.2.4" || time.Since(start) > 4*time.Second {
		t.Errorf("version %q after %s", v, time.Since(start))
	}
	// A flood is cut at the cap, and control characters never reach the version.
	flood := BinaryVersion(script(t, `printf 'ahto version v0.2.4\033[2J'; head -c 5000000 /dev/zero | tr '\0' x`))
	if len(flood) > maxVersionOutput || strings.ContainsRune(flood, 0x1b) {
		t.Errorf("flood: %d bytes, %q", len(flood), flood[:min(40, len(flood))])
	}
	if got := Clean("a\x1b[31mb\nc"); got != "a[31mbc" {
		t.Errorf("Clean = %q", got)
	}
}

func TestIsRelease(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.2.4":                   true,
		"v10.20.30":                true,
		"v0.3.0-edge.1":            true,
		"v0.3.0-edge.12":           true,
		"v0.3.0-edge":              false,
		"v0.3.0-rc.1":              false,
		"v0.2.2-36-gabc1234":       false,
		"v0.2.2-36-gabc1234-dirty": false,
		"v0.3.0-edge.1-2-gabc1234": false,
		"v0.3.0-edge.1-dirty":      false,
		"v0.2.2-dirty":             false,
		"abc1234":                  false,
		"unknown":                  false,
		"":                         false,
		"0.2.4":                    false,
		"(devel)":                  false,
	} {
		if got := IsRelease(v); got != want {
			t.Errorf("IsRelease(%q) = %v", v, got)
		}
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
		{"/home/u/.local/bin/ahto", "v0.3.0-edge.2", true},
		{"/home/u/.local/bin/ahto", "v0.3.0-edge.2-3-gabc1234-dirty", false},
		{"/home/u/.local/bin/ahto", "v0.2.4-3-gabc1234", false},
		{"/home/u/.local/bin/ahto", "unknown", true}, // cannot tell what it is: fail closed
		{"/home/u/.local/bin/ahto", "", true},
	} {
		if why, got := NotOurs(c.exe, c.version, t.TempDir()); got != c.not {
			t.Errorf("NotOurs(%s, %s) = %q, %v", c.exe, c.version, why, got)
		}
	}
}
