package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/upgrade"
)

// The decisions of `ahto upgrade` against a fake GitHub whose newest release is v0.1.2.
func TestRunUpgrade(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	name := upgrade.Asset(runtime.GOOS, runtime.GOARCH)
	bin := []byte("#!/bin/sh\necho ahto version v0.1.2\n")
	var arc bytes.Buffer
	zw := gzip.NewWriter(&arc)
	tw := tar.NewWriter(zw)
	for _, e := range []error{
		tw.WriteHeader(&tar.Header{Name: upgrade.Entry(name), Mode: 0o755, Size: int64(len(bin))}),
		func() error { _, err := tw.Write(bin); return err }(),
		tw.Close(), zw.Close(),
	} {
		if e != nil {
			t.Fatal(e)
		}
	}
	h := sha256.Sum256(arc.Bytes())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			_, _ = w.Write([]byte(`{"tag_name":"v0.1.2","published_at":"2026-11-30T12:00:00Z","assets":[{"name":"` + name + `"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), arc.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(hex.EncodeToString(h[:])+"  "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := upgrade.Client{API: srv.URL}
	exe := filepath.Join(t.TempDir(), "ahto")
	old := []byte("old")
	dpkg := t.TempDir() // no ahto.list: no package manager owns exe
	reset := func() {
		if err := os.WriteFile(exe, old, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, k := range []struct {
		what, current, want, from string
		check, force              bool
		note, err                 string
		upgraded                  bool
	}{
		{what: "check newer", current: "v0.1.1", check: true, note: "a newer release exists"},
		{what: "check same", current: "v0.1.2", check: true, note: "up to date"},
		{what: "check source", current: "v0.1.1-3-gabc1234", check: true, note: "build from source"},
		{what: "same release", current: "v0.1.2", note: "up to date"},
		{what: "source refused", current: "dev", err: "is a build from source"},
		{what: "bad version", current: "v0.1.1", want: "latest", err: "not a release version"},
		{what: "upgrades", current: "v0.1.1", from: dir, upgraded: true},
		{what: "source forced", current: "v0.1.1-3-gabc1234", from: dir, force: true, upgraded: true},
		{what: "--version without v", current: "v0.1.1", want: "0.1.2", from: dir, upgraded: true},
		{what: "--version mismatch", current: "v0.1.1", want: "v0.1.3", from: dir, err: "not v0.1.3"},
	} {
		t.Run(k.what, func(t *testing.T) {
			reset()
			// --from points the download at the directory; without --version the newest
			// release comes from the fake API.
			want, from := k.want, k.from
			r, err := runUpgrade(t.Context(), c, dpkg, k.current, exe, runtime.GOOS, runtime.GOARCH, want, from, k.check, k.force)
			if k.err != "" {
				if err == nil || !strings.Contains(err.Error(), k.err) {
					t.Fatalf("err = %v, want %q", err, k.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if k.note != "" && !strings.Contains(r.Note, k.note) {
				t.Errorf("note = %q, want %q", r.Note, k.note)
			}
			now, _ := os.ReadFile(exe)
			if r.Upgraded != k.upgraded || (string(now) == string(bin)) != k.upgraded {
				t.Errorf("upgraded = %v, file replaced = %v, want %v", r.Upgraded, string(now) == string(bin), k.upgraded)
			}
			if k.upgraded && r.Version != "v0.1.2" {
				t.Errorf("version = %q", r.Version)
			}
		})
	}
}

// A binary a package manager owns is not replaced, except with --force.
func TestRunUpgradePackageManaged(t *testing.T) {
	cellar := filepath.Join(t.TempDir(), "Cellar", "ahto", "0.1.1", "bin", "ahto")
	listed := filepath.Join(t.TempDir(), "usr", "bin", "ahto")
	dpkg := t.TempDir()
	if err := os.WriteFile(filepath.Join(dpkg, "ahto.list"), []byte(listed+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, k := range []struct {
		what, exe, check, hint string
		isCheck                bool
	}{
		{"brew", cellar, "", "brew upgrade ahto", false},
		{"apt", listed, "", "sudo apt upgrade ahto", false},
		{"brew check", cellar, "", "brew upgrade ahto", true},
	} {
		t.Run(k.what, func(t *testing.T) {
			// The refusal comes before any download, so no server is needed.
			r, err := runUpgrade(t.Context(), upgrade.Client{}, dpkg, "v0.1.1", k.exe, runtime.GOOS, runtime.GOARCH, "v0.1.2", "file:///none", k.isCheck, false)
			if k.isCheck {
				if err != nil || !strings.Contains(r.Note, k.hint) {
					t.Fatalf("note = %q, err = %v, want %q", r.Note, err, k.hint)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), k.hint) || r.Upgraded {
				t.Fatalf("err = %v, upgraded = %v, want a refusal naming %q", err, r.Upgraded, k.hint)
			}
		})
	}
}

// With an edge tag as the newest release a stable build is offered nothing, and asking for
// an edge version by name still resolves it.
func TestRunUpgradeEdge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v0.2.0-edge.1","published_at":"2026-11-30T12:00:00Z","assets":[]}`))
	}))
	defer srv.Close()
	c := upgrade.Client{API: srv.URL}
	exe := filepath.Join(t.TempDir(), "ahto")
	if r, err := runUpgrade(t.Context(), c, t.TempDir(), "v0.1.1", exe, runtime.GOOS, runtime.GOARCH, "", "", true, false); err == nil {
		t.Errorf("check with an edge newest offered %+v", r)
	}
	r, err := runUpgrade(t.Context(), c, t.TempDir(), "v0.1.1", exe, runtime.GOOS, runtime.GOARCH, "v0.2.0-edge.1", "", true, false)
	if err != nil || r.Latest != "v0.2.0-edge.1" {
		t.Errorf("--version edge: %+v, %v", r, err)
	}
}
