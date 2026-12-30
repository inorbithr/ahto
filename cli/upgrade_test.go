package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/bundle"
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
	// The release is signed with a throwaway key made here, which the client trusts.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	st, err := upgrade.BuildStatement(dir, "v0.1.2", upgrade.ChannelStable, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sig, err := bundle.Sign(priv, upgrade.DomainRelease, st.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	for n, b := range map[string][]byte{upgrade.StatementFile: st.Marshal(), upgrade.SignatureFile: sig} {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := upgrade.Client{API: srv.URL, Trust: upgrade.Trust{Keys: []ed25519.PublicKey{pub}, Floor: time.Now().Add(-48 * time.Hour)}}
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
		{what: "--version mismatch", current: "v0.1.1", want: "v0.1.3", from: dir, err: "not the v0.1.3"},
		{what: "downgrade refused", current: "v0.2.0", from: dir, err: "older than the running v0.2.0"},
	} {
		t.Run(k.what, func(t *testing.T) {
			reset()
			// --from points the download at the directory; without --version the newest
			// release comes from the fake API.
			want, from := k.want, k.from
			r, err := runUpgrade(t.Context(), c, dpkg, k.current, exe, runtime.GOOS, runtime.GOARCH, upgradeOpts{Want: want, From: from, Check: k.check, Force: k.force})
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

// The flags: --allow-downgrade installs the older signed release, --verify-only changes
// nothing, and --rollback puts the kept binary back.
func TestRunUpgradeFlags(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	name := upgrade.Asset(runtime.GOOS, runtime.GOARCH)
	mk := func(tag string) string {
		bin := []byte("#!/bin/sh\necho ahto version " + tag + "\n")
		var arc bytes.Buffer
		zw := gzip.NewWriter(&arc)
		tw := tar.NewWriter(zw)
		_ = tw.WriteHeader(&tar.Header{Name: upgrade.Entry(name), Mode: 0o755, Size: int64(len(bin))})
		_, _ = tw.Write(bin)
		_ = tw.Close()
		_ = zw.Close()
		h := sha256.Sum256(arc.Bytes())
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, name), arc.Bytes(), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(hex.EncodeToString(h[:])+"  "+name+"\n"), 0o644)
		st, err := upgrade.BuildStatement(dir, tag, upgrade.ChannelStable, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		sig, _ := bundle.Sign(priv, upgrade.DomainRelease, st.Marshal())
		_ = os.WriteFile(filepath.Join(dir, upgrade.StatementFile), st.Marshal(), 0o644)
		_ = os.WriteFile(filepath.Join(dir, upgrade.SignatureFile), sig, 0o644)
		return dir
	}
	c := upgrade.Client{Trust: upgrade.Trust{Keys: []ed25519.PublicKey{pub}, Floor: time.Now().Add(-48 * time.Hour)}}
	exe := filepath.Join(t.TempDir(), "ahto")
	_ = os.WriteFile(exe, []byte("old"), 0o755)
	dpkg := t.TempDir()
	run := func(current string, o upgradeOpts) (upgradeResult, error) {
		return runUpgrade(t.Context(), c, dpkg, current, exe, runtime.GOOS, runtime.GOARCH, o)
	}
	old := mk("v0.1.0")
	// --rollback is refused up front beside any flag that says read-only or another release,
	// and the binary is untouched (the refusal comes before anything is read or moved).
	for flag, o := range map[string]upgradeOpts{
		"--verify-only": {Rollback: true, VerifyOnly: true}, "--check": {Rollback: true, Check: true},
		"--version": {Rollback: true, Want: "v0.1.0"}, "--from": {Rollback: true, From: old},
		"--verify-with": {Rollback: true, VerifyWith: "/bin/true"},
	} {
		if _, err := run("v0.2.0", o); err == nil || !strings.Contains(err.Error(), "--rollback cannot be combined with "+flag) {
			t.Errorf("rollback with %s: %v", flag, err)
		}
	}
	if now, _ := os.ReadFile(exe); string(now) != "old" {
		t.Fatal("a refused --rollback changed the file")
	}
	if r, err := run("v0.2.0", upgradeOpts{From: old, VerifyOnly: true}); err != nil || r.Upgraded || !strings.Contains(r.Note, "nothing was installed") {
		t.Fatalf("verify-only: %+v, %v", r, err)
	}
	if now, _ := os.ReadFile(exe); string(now) != "old" {
		t.Fatal("verify-only changed the file")
	}
	r1, err := run("v0.2.0", upgradeOpts{From: old, AllowDowngrade: true})
	if r := r1; err != nil || !r.Upgraded || r.Version != "v0.1.0" {
		t.Fatalf("allow-downgrade: %+v, %v", r, err)
	}
	// The answer has the sum of the program put in place, for whoever starts it next.
	inPlace := func(r upgradeResult) {
		t.Helper()
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if sum := sha256.Sum256(b); r.BinarySHA256 != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: binary_sha256 = %q, the file's is %x", r.Note, r.BinarySHA256, sum)
		}
	}
	inPlace(r1)
	if _, err := run("v0.1.0", upgradeOpts{Rollback: true}); err == nil || !strings.Contains(err.Error(), "no kept signed statement") {
		t.Fatalf("rollback with nothing kept signed: %v", err)
	}
	if _, err := run("v0.1.0", upgradeOpts{From: mk("v0.1.5")}); err != nil {
		t.Fatal(err)
	}
	back, err := run("v0.1.5", upgradeOpts{Rollback: true})
	if err != nil || back.Version != "v0.1.0" || !strings.Contains(back.Note, "rolled back from v0.1.5 to v0.1.0") {
		t.Fatalf("rollback: %+v, %v", back, err)
	}
	inPlace(back)
	// A release candidate installed with --version is a release, not a build from source: --check
	// names the stable release after it, going back needs --allow-downgrade, and a plain upgrade
	// installs the stable one.
	const rc = "v0.2.11-rc.1"
	stable, older := mk("v0.2.11"), mk("v0.2.10")
	for want, note := range map[string]string{"v0.2.11": "a newer release exists", "v0.2.10": "up to date"} {
		if r, err := run(rc, upgradeOpts{Want: want, Check: true}); err != nil || !strings.Contains(r.Note, note) {
			t.Errorf("%s --check against %s: %q, %v; want %q", rc, want, r.Note, err, note)
		}
	}
	if _, err := run(rc, upgradeOpts{From: older}); err == nil || !strings.Contains(err.Error(), "--allow-downgrade") {
		t.Errorf("%s to v0.2.10: %v; want a refusal naming --allow-downgrade", rc, err)
	}
	if r, err := run(rc, upgradeOpts{From: older, AllowDowngrade: true}); err != nil || r.Version != "v0.2.10" {
		t.Errorf("%s to v0.2.10 with --allow-downgrade: %+v, %v", rc, r, err)
	}
	if r, err := run(rc, upgradeOpts{From: stable}); err != nil || r.Version != "v0.2.11" {
		t.Errorf("%s to v0.2.11: %+v, %v", rc, r, err)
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
			r, err := runUpgrade(t.Context(), upgrade.Client{}, dpkg, "v0.1.1", k.exe, runtime.GOOS, runtime.GOARCH, upgradeOpts{Want: "v0.1.2", From: "file:///none", Check: k.isCheck})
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
	if r, err := runUpgrade(t.Context(), c, t.TempDir(), "v0.1.1", exe, runtime.GOOS, runtime.GOARCH, upgradeOpts{Check: true}); err == nil {
		t.Errorf("check with an edge newest offered %+v", r)
	}
	r, err := runUpgrade(t.Context(), c, t.TempDir(), "v0.1.1", exe, runtime.GOOS, runtime.GOARCH, upgradeOpts{Want: "v0.2.0-edge.1", Check: true})
	if err != nil || r.Latest != "v0.2.0-edge.1" {
		t.Errorf("--version edge: %+v, %v", r, err)
	}
}

// The wrong pair, as scripts/verify-statement.sh meets it: a release signed with key A and an
// ahto that trusts key B only. `ahto upgrade --verify-only --from` returns an error (the process
// exits non-zero), and it says "is not from a key this ahto trusts", the text the script greps to
// call the pair wrong. The same release verifies under key A.
func TestVerifyOnlyWrongKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	pubA, privA, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	name := upgrade.Asset(runtime.GOOS, runtime.GOARCH)
	bin := []byte("#!/bin/sh\necho ahto version v0.1.0\n")
	var arc bytes.Buffer
	zw := gzip.NewWriter(&arc)
	tw := tar.NewWriter(zw)
	_ = tw.WriteHeader(&tar.Header{Name: upgrade.Entry(name), Mode: 0o755, Size: int64(len(bin))})
	_, _ = tw.Write(bin)
	_ = tw.Close()
	_ = zw.Close()
	h := sha256.Sum256(arc.Bytes())
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, name), arc.Bytes(), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(hex.EncodeToString(h[:])+"  "+name+"\n"), 0o644)
	st, err := upgrade.BuildStatement(dir, "v0.1.0", upgrade.ChannelStable, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := bundle.Sign(privA, upgrade.DomainRelease, st.Marshal())
	_ = os.WriteFile(filepath.Join(dir, upgrade.StatementFile), st.Marshal(), 0o644)
	_ = os.WriteFile(filepath.Join(dir, upgrade.SignatureFile), sig, 0o644)

	exe := filepath.Join(t.TempDir(), "ahto")
	_ = os.WriteFile(exe, []byte("old"), 0o755)
	run := func(trusted ed25519.PublicKey) error {
		c := upgrade.Client{Trust: upgrade.Trust{Keys: []ed25519.PublicKey{trusted}, Floor: time.Now().Add(-48 * time.Hour)}}
		_, err := runUpgrade(t.Context(), c, t.TempDir(), "v0.2.0", exe, runtime.GOOS, runtime.GOARCH, upgradeOpts{From: dir, Want: "v0.1.0", VerifyOnly: true})
		return err
	}
	if err := run(pubA); err != nil {
		t.Fatalf("the right pair was refused: %v", err)
	}
	err = run(pubB)
	if err == nil || !strings.Contains(err.Error(), "is not from a key this ahto trusts") {
		t.Fatalf("the wrong pair: %v", err)
	}
	if now, _ := os.ReadFile(exe); string(now) != "old" {
		t.Fatal("--verify-only changed the file")
	}
}

// TestUpgradeVersionTakesReleaseTags: --version takes every tag `ahto release sign` signs, a
// release candidate too (scripts/verify-statement.sh passes the tag of the release being signed),
// and refuses a source build's version before anything is read.
func TestUpgradeVersionTakesReleaseTags(t *testing.T) {
	const refusal = "is not a release version"
	for want, ok := range map[string]bool{
		"v0.2.10": true, "0.2.10": true, "v0.3.0-edge.1": true, "v0.2.10-rc.1": true, "0.2.10-rc.1": true,
		"v0.2.10-3-gb937550": false, "v0.2.10-3-gb937550-dirty": false, "main": false, "v0.2": false,
	} {
		// The empty directory has no statement, so an accepted version fails later, on that.
		_, err := runUpgrade(t.Context(), upgrade.Client{}, t.TempDir(), "v0.2.0", filepath.Join(t.TempDir(), "ahto"), runtime.GOOS, runtime.GOARCH,
			upgradeOpts{From: t.TempDir(), Want: want, VerifyOnly: true})
		if err == nil {
			t.Fatalf("%s: an empty directory verified", want)
		}
		if refused := strings.Contains(err.Error(), refusal); refused == ok {
			t.Errorf("--version %s: %v", want, err)
		}
	}
}
