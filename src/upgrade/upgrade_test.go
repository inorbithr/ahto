package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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
		{"v0.1.2", "v0.1.3-edge.1", false},
		{"v0.1.2-edge.1", "v0.1.3-edge.2", false},
		{"v0.1.2-edge.1", "v0.1.2", true},
		{"v0.1.2-edge.1", "v0.1.3", true},
	} {
		if Newer(c.cur, c.latest) != c.want {
			t.Errorf("Newer(%s, %s) = %v", c.cur, c.latest, !c.want)
		}
	}
}

func TestIsStable(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.1.2": true, "v10.20.30": true,
		"v0.1.2-edge.3": false, "v0.1.2-3-gb937550": false, "v0.1.2-dirty": false, "dev": false, "": false,
	} {
		if IsStable(v) != want {
			t.Errorf("IsStable(%q) = %v", v, !want)
		}
	}
}

// A listing whose newest release is an edge tag offers nothing: Latest refuses it.
func TestLatestRefusesEdge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v0.1.3-edge.1","published_at":"2026-11-30T12:00:00Z","assets":[]}`))
	}))
	defer srv.Close()
	if rel, err := (Client{API: srv.URL}).Latest(t.Context()); err == nil {
		t.Errorf("Latest = %+v, want an error", rel)
	}
}

// fakeBinary is a script that answers --version like ahto does.
func fakeBinary(version string) []byte {
	return []byte("#!/bin/sh\necho ahto version " + version + "\n")
}

// archive packs bin the way scripts/build.sh does: one file, <name minus .tar.gz>/ahto.
func archive(t *testing.T, name string, bin []byte) []byte {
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

// release serves a release directory: the archive name holding bin, and SHA256SUMS.
func release(t *testing.T, name string, bin []byte, sums string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), archive(t, name, bin), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// sumLine is the SHA256SUMS line for the archive of b.
func sumLine(t *testing.T, b []byte, name string) string {
	t.Helper()
	h := sha256.Sum256(archive(t, name, b))
	return hex.EncodeToString(h[:]) + "  " + name + "\n"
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

func TestInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	name := Asset(runtime.GOOS, runtime.GOARCH)
	good := fakeBinary("v9.9.9")
	other := "0000000000000000000000000000000000000000000000000000000000000000  ahto-plan9-mips\n"

	for _, c := range []struct {
		what, sums, want, err string
		bin                   []byte
	}{
		{"installs", other + sumLine(t, good, name), "v9.9.9", "", good},
		{"binary-mode sum", strings.Replace(sumLine(t, good, name), "  ", " *", 1), "", "", good},
		{"sum differs", sumLine(t, []byte("other"), name), "", "does not match SHA256SUMS", good},
		{"no sum", other, "", "has no sum for", good},
		{"wrong version", sumLine(t, good, name), "v9.9.8", "says it is v9.9.9, not v9.9.8", good},
		{"not ahto", sumLine(t, []byte("#!/bin/sh\necho hello\n"), name), "", "--version printed", []byte("#!/bin/sh\necho hello\n")},
	} {
		t.Run(c.what, func(t *testing.T) {
			dir := release(t, name, c.bin, c.sums)
			p := target(t)
			got, err := Client{}.Install(t.Context(), dir, name, p, c.want)
			leftovers(t, p)
			now, _ := os.ReadFile(p)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v, want %q", err, c.err)
				}
				if string(now) != string(fakeBinary("v0.1.1")) {
					t.Error("the old binary was replaced after a failure")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != "v9.9.9" || string(now) != string(good) {
				t.Errorf("got %q, file %q", got, now)
			}
			if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o755 {
				t.Errorf("mode %v", fi.Mode())
			}
		})
	}
}

// Over HTTP: the GitHub API for Latest, a release server for Install; plain http only on
// loopback.
func TestLatestAndInstallHTTP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	name := Asset(runtime.GOOS, runtime.GOARCH)
	bin := fakeBinary("v0.1.2")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			_, _ = w.Write([]byte(`{"tag_name":"v0.1.2","published_at":"2026-11-30T12:00:00Z","assets":[{"name":"` + name + `"},{"name":"SHA256SUMS"}]}`))
		case "/download/v0.1.2/" + name:
			_, _ = w.Write(archive(t, name, bin))
		case "/download/v0.1.2/SHA256SUMS":
			_, _ = w.Write([]byte(sumLine(t, bin, name)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := Client{API: srv.URL}
	rel, err := c.Latest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if rel.Tag != "v0.1.2" || !rel.Has(name) || rel.Time.Format("2006-01-02") != "2026-11-30" {
		t.Fatalf("release = %+v", rel)
	}
	p := target(t)
	if got, err := c.Install(t.Context(), srv.URL+"/download/v0.1.2", name, p, "v0.1.2"); err != nil || got != "v0.1.2" {
		t.Fatalf("Install = %q, %v", got, err)
	}
	if _, err := c.Install(t.Context(), srv.URL+"/download/v0.1.3", name, p, ""); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("missing release: %v", err)
	}
	if _, err := c.Install(t.Context(), "http://example.com/x", name, p, ""); err == nil || !strings.Contains(err.Error(), "https only") {
		t.Errorf("plain http off loopback: %v", err)
	}
	leftovers(t, p)

	none := httptest.NewServer(http.NotFoundHandler())
	defer none.Close()
	if _, err := (Client{API: none.URL}).Latest(t.Context()); err == nil || !strings.Contains(err.Error(), "no ahto release") {
		t.Errorf("no release: %v", err)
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

// The .zip branch, which Windows uses: checked against SHA256SUMS, ahto.exe taken from the
// archive by its base name, run with --version, and moved over the old file. The fake binary
// is a shell script, so this runs where there is a sh; the Windows build job runs the real
// thing (`ahto upgrade --from dist`).
func TestInstallZip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	name := Asset("windows", "amd64")
	good := fakeBinary("v9.9.9")
	write := func(t *testing.T, z []byte, sums string) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), z, 0o644); err != nil {
			t.Fatal(err)
		}
		if sums == "" {
			h := sha256.Sum256(z)
			sums = hex.EncodeToString(h[:]) + "  " + name + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	t.Run("installs", func(t *testing.T) {
		dir := write(t, zipArchive(t, map[string][]byte{"ahto-windows-amd64/ahto.exe": good}), "")
		p := target(t)
		got, err := Client{}.Install(t.Context(), dir, name, p, "v9.9.9")
		if err != nil {
			t.Fatal(err)
		}
		now, _ := os.ReadFile(p)
		if got != "v9.9.9" || string(now) != string(good) {
			t.Errorf("got %q, file %q", got, now)
		}
		leftovers(t, p)
	})
	for _, c := range []struct {
		what, sums, err string
		entries         map[string][]byte
	}{
		{"sum differs", strings.Repeat("0", 64) + "  " + name + "\n", "does not match SHA256SUMS", map[string][]byte{"x/ahto.exe": good}},
		{"no ahto.exe", "", "no ahto.exe file", map[string][]byte{"x/ahto": good, "x/readme.txt": []byte("hi")}},
		{"not a zip", "", "zip", nil},
	} {
		t.Run(c.what, func(t *testing.T) {
			z := []byte("not a zip")
			if c.entries != nil {
				z = zipArchive(t, c.entries)
			}
			dir := write(t, z, c.sums)
			p := target(t)
			_, err := Client{}.Install(t.Context(), dir, name, p, "")
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err = %v, want %q", err, c.err)
			}
			if now, _ := os.ReadFile(p); string(now) != string(fakeBinary("v0.1.1")) {
				t.Error("the old binary was replaced after a failure")
			}
			leftovers(t, p)
		})
	}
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

// Report hears each step in order, and the download's bytes end at the file's size.
func TestInstallReports(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	name := Asset(runtime.GOOS, runtime.GOARCH)
	good := fakeBinary("v9.9.9")
	dir := release(t, name, good, sumLine(t, good, name))
	var phases []string
	var done, total int64
	c := Client{Report: func(phase string, d, tot int64) {
		if len(phases) == 0 || phases[len(phases)-1] != phase {
			phases = append(phases, phase)
		}
		if phase == "download" {
			done, total = d, tot
		}
	}}
	if _, err := c.Install(t.Context(), dir, name, target(t), "v9.9.9"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(phases, ","); got != "download,verify,unpack,check,replace" {
		t.Errorf("phases = %s", got)
	}
	fi, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if done != fi.Size() || total != fi.Size() {
		t.Errorf("download %d of %d, want %d of %d", done, total, fi.Size(), fi.Size())
	}
}

// A download cut short (the server promises more than it sends) is an error, nothing is
// replaced, and Report never says the download finished.
func TestInstallReportsMidDownloadError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	name := Asset(runtime.GOOS, runtime.GOARCH)
	good := fakeBinary("v9.9.9")
	dir := release(t, name, good, sumLine(t, good, name))
	arc, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "SHA256SUMS") {
			_, _ = w.Write([]byte(sumLine(t, good, name)))
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(arc)))
		_, _ = w.Write(arc[:len(arc)/2])
	}))
	defer srv.Close()
	var phases []string
	var done, total int64
	c := Client{Report: func(phase string, d, tot int64) {
		phases = append(phases, phase)
		done, total = d, tot
	}}
	tg := target(t)
	if err := os.WriteFile(tg, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Install(t.Context(), srv.URL, name, tg, ""); err == nil {
		t.Fatal("a cut download installed")
	}
	if got, _ := os.ReadFile(tg); string(got) != "old" {
		t.Errorf("target replaced: %q", got)
	}
	for _, p := range phases {
		if p != "download" {
			t.Errorf("phase %s after a cut download", p)
		}
	}
	if total == 0 || done >= total {
		t.Errorf("last report %d of %d: a cut download looks finished", done, total)
	}
	leftovers(t, tg)
}

// BenchmarkDownloadCopy is the per-chunk path of a download: a 64 MiB file copied, hashed as Install does, with no
// reporter (what main does) and with one (a clock read per 32 KiB write, a report each 50 ms).
func BenchmarkDownloadCopy(b *testing.B) {
	dir := b.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "blob"), make([]byte, 64<<20), 0o644); err != nil {
		b.Fatal(err)
	}
	for _, k := range []struct {
		name string
		c    Client
	}{
		{"no reporter", Client{}},
		{"reporter", Client{Report: func(string, int64, int64) {}}},
	} {
		b.Run(k.name, func(b *testing.B) {
			b.SetBytes(64 << 20)
			for b.Loop() {
				if err := k.c.copy(b.Context(), dir, "blob", io.MultiWriter(io.Discard, sha256.New())); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
