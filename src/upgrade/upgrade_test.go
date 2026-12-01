package upgrade

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

// release serves a release directory: name and SHA256SUMS (sum of sumOf, or a bad sum).
func release(t *testing.T, name string, bin []byte, sums string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), bin, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func sumLine(b []byte, name string) string {
	h := sha256.Sum256(b)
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
		{"installs", other + sumLine(good, name), "v9.9.9", "", good},
		{"binary-mode sum", strings.Replace(sumLine(good, name), "  ", " *", 1), "", "", good},
		{"sum differs", sumLine([]byte("other"), name), "", "does not match SHA256SUMS", good},
		{"no sum", other, "", "has no sum for", good},
		{"wrong version", sumLine(good, name), "v9.9.8", "says it is v9.9.9, not v9.9.8", good},
		{"not ahto", sumLine([]byte("#!/bin/sh\necho hello\n"), name), "", "--version printed", []byte("#!/bin/sh\necho hello\n")},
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
			if got.Version != "v9.9.9" || string(now) != string(good) {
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
			_, _ = w.Write(bin)
		case "/download/v0.1.2/SHA256SUMS":
			_, _ = w.Write([]byte(sumLine(bin, name)))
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
	if got, err := c.Install(t.Context(), srv.URL+"/download/v0.1.2", name, p, "v0.1.2"); err != nil || got.Version != "v0.1.2" {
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

// fakeGH is a gh that prints a line and exits with code.
func fakeGH(t *testing.T, code string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "gh")
	script := "#!/bin/sh\necho \"$1 $2 $4 $5 $6 $7\" >\"$(dirname \"$0\")/args\"\necho 'Error: no attestation for this digest' >&2\nexit " + code + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// The build provenance check: gh decides, a missing or signed-out gh is said (or refused
// under require), and a failed check never replaces the old binary.
func TestAttest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake gh is a shell script")
	}
	name := Asset(runtime.GOOS, runtime.GOARCH)
	good := fakeBinary("v9.9.9")
	missing := filepath.Join(t.TempDir(), "no-gh")
	for _, c := range []struct {
		what, mode, gh, provenance, err string
	}{
		{"checked", AttestRequire, fakeGH(t, "0"), "checked", ""},
		{"fails", AttestRequire, fakeGH(t, "1"), "", "does not check against " + Workflow + " (gh attestation verify: Error: no attestation for this digest)"},
		{"signed out", AttestRequire, fakeGH(t, "4"), "", "attestation require, but gh is not signed in"},
		{"no gh", AttestRequire, missing, "", "attestation require, but the GitHub CLI (gh) is not installed"},
		{"auto off GitHub", AttestAuto, fakeGH(t, "1"), "not checked: not a GitHub release (attestation require checks it)", ""},
		{"default off GitHub", "", fakeGH(t, "1"), "not checked: not a GitHub release (attestation require checks it)", ""},
		{"skip", AttestSkip, fakeGH(t, "1"), "not checked (attestation skip)", ""},
		{"bad mode", "maybe", fakeGH(t, "0"), "", "not auto, require or skip"},
	} {
		t.Run(c.what, func(t *testing.T) {
			dir := release(t, name, good, sumLine(good, name))
			p := target(t)
			got, err := Client{Attestation: c.mode, GH: c.gh}.Install(t.Context(), dir, name, p, "")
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
			if err != nil || got.Provenance != c.provenance || string(now) != string(good) {
				t.Fatalf("got %+v, %v; want provenance %q", got, err, c.provenance)
			}
		})
	}
	// gh is asked about the downloaded file, by this repository's release workflow; in auto
	// a missing or signed-out gh only says so.
	gh := fakeGH(t, "0")
	if _, err := (Client{GH: gh}).attest(t.Context(), "/x/ahto", false); err != nil {
		t.Fatal(err)
	}
	if args, _ := os.ReadFile(filepath.Join(filepath.Dir(gh), "args")); strings.TrimSpace(string(args)) != "attestation verify --repo "+Repo+" --signer-workflow "+Workflow {
		t.Errorf("gh args %q", args)
	}
	for code, why := range map[string]string{"4": "not checked: gh is not signed in (gh auth login)"} {
		if got, err := (Client{GH: fakeGH(t, code)}).attest(t.Context(), "/x/ahto", false); err != nil || got != why {
			t.Errorf("exit %s: %q, %v", code, got, err)
		}
	}
	if got, err := (Client{GH: missing}).attest(t.Context(), "/x/ahto", false); err != nil || got != "not checked: the GitHub CLI (gh) is not installed" {
		t.Errorf("no gh: %q, %v", got, err)
	}
}
