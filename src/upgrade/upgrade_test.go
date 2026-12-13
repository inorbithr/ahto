package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestIsReleaseNewer(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.1.2": true, "v10.20.30": true,
		"v0.1.2-3-gb937550": false, "v0.1.2-dirty": false, "b937550": false, "dev": false, "0.1.2": false, "": false,
	} {
		if IsRelease(v) != want {
			t.Errorf("IsRelease(%q) = %v", v, !want)
		}
	}
	for _, c := range []struct {
		cur, latest string
		want        bool
	}{
		{"v0.1.1", "v0.1.2", true},
		{"v0.1.9", "v0.1.10", true},
		{"v0.1.2", "v0.1.2", false},
		{"v0.2.0", "v0.1.9", false},
		{"v0.1.1-3-gabc1234", "v0.1.2", false},
		{"dev", "v0.1.2", false},
	} {
		if Newer(c.cur, c.latest) != c.want {
			t.Errorf("Newer(%s, %s) = %v", c.cur, c.latest, !c.want)
		}
	}
}

// fakeBinary is a script that answers --version like ahto does.
func fakeBinary(version string) []byte {
	return []byte("#!/bin/sh\necho ahto version " + version + "\n")
}

// archive packs bin the way scripts/build.sh does: one file, <name minus .tar.gz>/ahto.
func archive(t testing.TB, name string, bin []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: Entry(name), Mode: 0o755, Size: int64(len(bin))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(bin); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// target is the binary being replaced, in a directory of its own.
func target(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ahto")
	if err := os.WriteFile(p, fakeBinary("v0.1.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func leftovers(t *testing.T, p string) {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".ahto-upgrade-*"))
	if len(m) > 0 {
		t.Errorf("temp files left: %v", m)
	}
}

func TestAsset(t *testing.T) {
	for _, c := range []struct{ os, arch, want string }{
		{"linux", "amd64", "ahto-linux-amd64.tar.gz"},
		{"darwin", "arm64", "ahto-darwin-arm64.tar.gz"},
		{"windows", "amd64", "ahto-windows-amd64.zip"},
	} {
		if got := Asset(c.os, c.arch); got != c.want {
			t.Errorf("Asset(%s, %s) = %s, want %s", c.os, c.arch, got, c.want)
		}
	}
}

// zipArchive packs files the way scripts/build.sh does for Windows: <name minus .zip>/ahto.exe.
func zipArchive(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// removeOld deletes exe+".old" and is fine when it is missing (issue #625).
func TestRemoveOld(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "ahto.exe")
	if err := os.WriteFile(exe, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	removeOld(exe) // no .old file: no panic, nothing else touched
	if err := os.WriteFile(exe+OldSuffix, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	removeOld(exe)
	if _, err := os.Stat(exe + OldSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".old still there: %v", err)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Errorf("exe removed: %v", err)
	}
}

// resolve follows symlinks, so the .old file is removed next to the real exe, and it falls
// back to the raw path when the links cannot be resolved.
func TestResolveSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.WriteFile(real, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks not allowed:", err)
	}
	want, _ := filepath.EvalSymlinks(real)
	got := resolve(link)
	if got != want {
		t.Fatalf("resolve(link) = %q, want %q", got, want)
	}
	if err := os.WriteFile(got+OldSuffix, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	removeOld(resolve(link))
	if _, err := os.Stat(want + OldSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".old still there: %v", err)
	}
	missing := filepath.Join(dir, "nope")
	if resolve(missing) != missing {
		t.Errorf("no fallback to the raw path")
	}
}
