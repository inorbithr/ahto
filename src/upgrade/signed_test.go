package upgrade

import (
	"context"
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
	"github.com/inorbithr/ahto/src/internal/sign"
)

var t0 = time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)

// newKey is a throwaway key made inside the test.
func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

// rel describes a release directory; zero fields take the happy values.
type rel struct {
	tag, channel string
	issued       time.Time
	bin          []byte
	name         string
	arc          []byte // the archive; nil packs bin
	priv         ed25519.PrivateKey
	domain       string
	tamper       func(dir string)
}

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// make writes the release files, signed, and returns the directory.
func (r rel) make(t *testing.T) string {
	t.Helper()
	if r.tag == "" {
		r.tag = "v9.9.9"
	}
	if r.channel == "" {
		r.channel = ChannelStable
	}
	if r.issued.IsZero() {
		r.issued = t0
	}
	if r.bin == nil {
		r.bin = fakeBinary(r.tag)
	}
	if r.name == "" {
		r.name = Asset(runtime.GOOS, runtime.GOARCH)
	}
	if r.arc == nil {
		r.arc = archive(t, r.name, r.bin)
	}
	if r.domain == "" {
		r.domain = DomainRelease
	}
	dir := t.TempDir()
	sums := []byte(sha(r.arc) + "  " + r.name + "\n")
	st := Statement{Tag: r.tag, Channel: r.channel, IssuedAt: r.issued, SumsSHA256: sha(sums), Binaries: map[string]string{PlatformKey(r.name): sha(r.bin)}}
	body := st.Marshal()
	sig, err := sign.Sign(r.priv, r.domain, body)
	if err != nil {
		t.Fatal(err)
	}
	for n, b := range map[string][]byte{r.name: r.arc, SumsFile: sums, StatementFile: body, SignatureFile: sig} {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r.tamper != nil {
		r.tamper(dir)
	}
	return dir
}

// fx is a trusted key, a client that trusts it, and a target running v0.1.1.
type fx struct {
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	c      Client
	target string
}

func newFx(t *testing.T) fx {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake binary is a shell script")
	}
	pub, priv := newKey(t)
	c := Client{Trust: Trust{Keys: []ed25519.PublicKey{pub}, Floor: t0.Add(-24 * time.Hour), Now: func() time.Time { return t0.Add(time.Hour) }}, Current: "v0.1.1"}
	return fx{pub, priv, c, target(t)}
}

func (f fx) install(t *testing.T, r rel, want string) (string, error) {
	t.Helper()
	if r.priv == nil {
		r.priv = f.priv
	}
	name := r.name
	if name == "" {
		name = Asset(runtime.GOOS, runtime.GOARCH)
	}
	in, err := f.c.Install(t.Context(), r.make(t), name, f.target, want)
	return in.Version, err
}

func (f fx) unchanged(t *testing.T) {
	t.Helper()
	if now, _ := os.ReadFile(f.target); string(now) != string(fakeBinary("v0.1.1")) {
		t.Error("the old binary was replaced after a refusal")
	}
	leftovers(t, f.target)
}

func TestInstallSigned(t *testing.T) {
	f := newFx(t)
	var said []string
	f.c.Report = func(phase string, _, _ int64) {
		if len(said) == 0 || said[len(said)-1] != phase {
			said = append(said, phase)
		}
	}
	got, err := f.install(t, rel{}, "v9.9.9")
	if err != nil || got != "v9.9.9" {
		t.Fatalf("Install = %q, %v", got, err)
	}
	if now, _ := os.ReadFile(f.target); string(now) != string(fakeBinary("v9.9.9")) {
		t.Error("not replaced")
	}
	if fi, _ := os.Stat(f.target); fi.Mode().Perm() != 0o755 {
		t.Errorf("mode %v", fi.Mode())
	}
	if prev, _ := os.ReadFile(f.target + PreviousSuffix); string(prev) != string(fakeBinary("v0.1.1")) {
		t.Error("the old binary was not kept as .previous")
	}
	if want := "verify download verify unpack check replace"; strings.Join(said, " ") != want {
		t.Errorf("phases = %v, want %s", said, want)
	}
	leftovers(t, f.target)
	// A second upgrade keeps one generation and moves the statement it was installed under.
	if _, err := f.install(t, rel{tag: "v9.9.10", issued: t0.Add(time.Minute)}, "v9.9.10"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(f.target + PreviousSuffix + ReleaseSuffix)
	if !strings.Contains(string(raw), "tag: v9.9.9\n") {
		t.Errorf("previous statement = %q", raw)
	}
}

func TestInstallRefusals(t *testing.T) {
	otherPub, otherPriv := newKey(t)
	_ = otherPub
	cases := []struct {
		what string
		r    rel
		want string
		err  string
		cfg  func(*fx)
	}{
		{"bad signature (other key)", rel{priv: otherPriv}, "", "not from a key this ahto trusts", nil},
		{"truncated download", rel{tamper: func(d string) {
			p := filepath.Join(d, Asset(runtime.GOOS, runtime.GOARCH))
			b, _ := os.ReadFile(p)
			_ = os.WriteFile(p, b[:len(b)/2], 0o644)
		}}, "", "does not match SHA256SUMS", nil},
		{"tampered sums", rel{tamper: func(d string) {
			_ = os.WriteFile(filepath.Join(d, SumsFile), []byte(strings.Repeat("0", 64)+"  "+Asset(runtime.GOOS, runtime.GOARCH)+"\n"), 0o644)
		}}, "", "not the file the statement signed", nil},
		{"replay of an older signed release", rel{issued: t0.Add(-48 * time.Hour)}, "", "before this ahto was built", func(f *fx) { f.c.Trust.Floor = t0 }},
		{"channel swap", rel{channel: "edge"}, "", "edge channel, not stable", nil},
		{"tag mismatch", rel{}, "v9.9.8", "not the v9.9.8 that was asked for", nil},
		{"revoked key", rel{}, "", "lists as revoked", func(f *fx) { f.c.Trust.Revoked = []string{sign.KeyID(f.pub)} }},
		{"bundle signature as a release", rel{domain: bundle.DomainManifest}, "", "not from a key this ahto trusts", nil},
		{"downgrade without the flag", rel{tag: "v0.1.0", issued: t0}, "", "older than the running v0.1.1", nil},
		{"stale newest", rel{issued: t0.Add(-100 * 24 * time.Hour)}, "", "mirror looks frozen", func(f *fx) { f.c.Newest = true; f.c.Trust.Floor = t0.Add(-200 * 24 * time.Hour) }},
		{"build with no replay floor", rel{}, "", "without a date", func(f *fx) { f.c.Trust.Floor = time.Time{} }},
		{"invite signature as a release (the prefix of src/p2p/invite, which upgrade cannot import)", rel{domain: "ahto/p2p-invite/v1\n"}, "", "not from a key this ahto trusts", nil},
	}
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			f := newFx(t)
			if c.cfg != nil {
				c.cfg(&f)
			}
			_, err := f.install(t, c.r, c.want)
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err = %v, want %q", err, c.err)
			}
			f.unchanged(t)
		})
	}
	t.Run("a release signed by a release key is not a bundle signature", func(t *testing.T) {
		f := newFx(t)
		r := rel{priv: f.priv}
		dir := r.make(t)
		body, _ := os.ReadFile(filepath.Join(dir, StatementFile))
		sig, _ := os.ReadFile(filepath.Join(dir, SignatureFile))
		if err := bundle.Verify([]ed25519.PublicKey{f.pub}, bundle.DomainManifest, body, sig); err == nil {
			t.Fatal("a release signature verified as a crawl bundle manifest")
		}
	})
	t.Run("no key in this build", func(t *testing.T) {
		f := newFx(t)
		f.c.Trust.Keys = nil
		if _, err := f.install(t, rel{}, ""); err == nil || !strings.Contains(err.Error(), "carries no release key") {
			t.Fatalf("err = %v", err)
		}
		f.unchanged(t)
	})
	t.Run("release without a statement", func(t *testing.T) {
		f := newFx(t)
		_, err := f.install(t, rel{tamper: func(d string) {
			_ = os.Remove(filepath.Join(d, StatementFile))
			_ = os.Remove(filepath.Join(d, SignatureFile))
		}}, "")
		if err == nil || !strings.Contains(err.Error(), "no signed statement") || !strings.Contains(err.Error(), "v0.2.4") {
			t.Fatalf("err = %v", err)
		}
		f.unchanged(t)
	})
	t.Run("wrong version run by the new binary", func(t *testing.T) {
		f := newFx(t)
		_, err := f.install(t, rel{bin: fakeBinary("v9.9.8")}, "")
		if err == nil || !strings.Contains(err.Error(), "says it is v9.9.8, not v9.9.9") {
			t.Fatalf("err = %v", err)
		}
		f.unchanged(t)
	})
	t.Run("archive holds another binary than the statement", func(t *testing.T) {
		f := newFx(t)
		name := Asset(runtime.GOOS, runtime.GOARCH)
		_, err := f.install(t, rel{bin: fakeBinary("v9.9.9"), arc: archive(t, name, []byte("#!/bin/sh\necho ahto version v9.9.9\n# other\n"))}, "")
		if err == nil || !strings.Contains(err.Error(), "does not match the signed statement") {
			t.Fatalf("err = %v", err)
		}
		f.unchanged(t)
	})
}

// A file swapped in the temporary place after the --version run is caught by the hash taken
// just before the move: the fake binary appends to itself while it runs.
func TestInstallSwappedTemporaryFile(t *testing.T) {
	f := newFx(t)
	bin := []byte("#!/bin/sh\necho ahto version v9.9.9\nprintf x >> \"$0\"\nexit 0\n")
	_, err := f.install(t, rel{bin: bin}, "")
	if err == nil || !strings.Contains(err.Error(), "just before it replaces the old one") {
		t.Fatalf("err = %v", err)
	}
	f.unchanged(t)
}

func TestInstallKeys(t *testing.T) {
	f := newFx(t)
	newPub, newPriv := newKey(t)
	f.c.Trust.Keys = []ed25519.PublicKey{f.pub, newPub} // the current and the next, for one release
	if _, err := f.install(t, rel{priv: newPriv}, ""); err != nil {
		t.Fatalf("new key: %v", err)
	}
	if _, err := f.install(t, rel{priv: f.priv, tag: "v9.9.10", issued: t0.Add(time.Minute)}, ""); err != nil {
		t.Fatalf("old key: %v", err)
	}
}

func TestInstallAllowDowngrade(t *testing.T) {
	f := newFx(t)
	f.c.AllowDowngrade = true
	f.c.Trust.Floor = t0.Add(time.Hour) // below the floor too: the flag is the way past it
	got, err := f.install(t, rel{tag: "v0.1.0"}, "v0.1.0")
	if err != nil || got != "v0.1.0" {
		t.Fatalf("Install = %q, %v", got, err)
	}
}

func TestRollback(t *testing.T) {
	f := newFx(t)
	goos, goarch := runtime.GOOS, runtime.GOARCH
	if _, err := f.install(t, rel{tag: "v0.1.0"}, ""); err == nil { // downgrade refused: need allow
		t.Fatal("expected refusal")
	}
	// v0.0.9 -> v0.1.1 (the target) is the state "previous"; build it with two installs.
	f.target = target(t)
	if err := os.WriteFile(f.target, fakeBinary("v0.2.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.c.Current = "v0.2.0"
	if _, err := f.install(t, rel{tag: "v0.2.1"}, ""); err != nil {
		t.Fatal(err)
	}
	// No statement was kept for v0.2.0 (it was not installed by a signed upgrade): refuse.
	if _, err := f.c.Trust.Rollback(f.target, goos, goarch); err == nil || !strings.Contains(err.Error(), "no kept signed statement") {
		t.Fatalf("rollback without a kept statement: %v", err)
	}
	// Now a signed v0.2.1 is current; upgrade to v0.2.2 so v0.2.1 is previous with its statement.
	f.c.Current = "v0.2.1"
	if _, err := f.install(t, rel{tag: "v0.2.2", issued: t0.Add(time.Minute)}, ""); err != nil {
		t.Fatal(err)
	}
	// A failed --version run leaves target and previous untouched, and rollback still works.
	f.c.Current = "v0.2.2"
	if _, err := f.install(t, rel{tag: "v0.2.3", bin: []byte("#!/bin/sh\nexit 1\n")}, ""); err == nil {
		t.Fatal("expected a failed run")
	}
	// Tampered previous: refused.
	prev := f.target + PreviousSuffix
	orig, _ := os.ReadFile(prev)
	if err := os.WriteFile(prev, append(append([]byte{}, orig...), []byte("# evil\n")...), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := f.c.Trust.Rollback(f.target, goos, goarch); err == nil || !strings.Contains(err.Error(), "does not match the signed statement") {
		t.Fatalf("tampered previous: %v", err)
	}
	if now, _ := os.ReadFile(f.target); string(now) != string(fakeBinary("v0.2.2")) {
		t.Error("target changed by a refused rollback")
	}
	// A revoked key refuses the kept statement too.
	if err := os.WriteFile(prev, orig, 0o755); err != nil {
		t.Fatal(err)
	}
	rev := f.c.Trust
	rev.Revoked = []string{sign.KeyID(f.pub)}
	if _, err := rev.Rollback(f.target, goos, goarch); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("revoked: %v", err)
	}
	// The real thing.
	tag, err := f.c.Trust.Rollback(f.target, goos, goarch)
	if err != nil || tag.Version != "v0.2.1" {
		t.Fatalf("Rollback = %+v, %v", tag, err)
	}
	if now, _ := os.ReadFile(f.target); string(now) != string(fakeBinary("v0.2.1")) {
		t.Errorf("target = %q", now)
	}
	if _, err := os.Stat(prev); err == nil {
		t.Error(".previous still there after a rollback")
	}
}

func TestVerifyOnly(t *testing.T) {
	f := newFx(t)
	r := rel{priv: f.priv}
	dir := r.make(t)
	if s, err := f.c.Verify(t.Context(), dir, "", nil); err != nil || s.Tag != "v9.9.9" {
		t.Fatalf("Verify = %+v, %v", s, err)
	}
	p := filepath.Join(dir, Asset(runtime.GOOS, runtime.GOARCH))
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, b[:len(b)-3], 0o644)
	if _, err := f.c.Verify(t.Context(), dir, "", nil); err == nil || !strings.Contains(err.Error(), "does not match its line of SHA256SUMS") {
		t.Fatalf("tampered archive: %v", err)
	}
	if now, _ := os.ReadFile(f.target); string(now) != string(fakeBinary("v0.1.1")) {
		t.Error("--verify-only changed the target")
	}
}

func TestBuildStatementRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture packs a .tar.gz; the zip path is TestInstallZipSigned")
	}
	r := rel{priv: func() ed25519.PrivateKey { _, p := newKey(t); return p }()}
	dir := r.make(t)
	s, err := BuildStatement(dir, "v9.9.9", ChannelStable, t0)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, StatementFile))
	if string(s.Marshal()) != string(raw) {
		t.Errorf("BuildStatement differs from the statement the fixture signed:\n%s\nvs\n%s", s.Marshal(), raw)
	}
	if _, err := ParseStatement(raw); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(string(raw), "channel: stable\n", "", 1),
		string(raw) + "extra: line\n",
		strings.Replace(string(raw), "tag: v9.9.9", "tag:  v9.9.9", 1),
		strings.Replace(string(raw), "\n", "\r\n", 1),
	} {
		if _, err := ParseStatement([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if ChannelOf("v1.2.3-edge.4") != "edge" || ChannelOf("v1.2.3") != "stable" || ChannelOf("v1.2.3-rc.1") != "prerelease" {
		t.Error("ChannelOf")
	}
}

func TestInstallHTTP(t *testing.T) {
	f := newFx(t)
	dir := rel{priv: f.priv}.make(t)
	name := Asset(runtime.GOOS, runtime.GOARCH)
	srv := httptest.NewServer(http.StripPrefix("/download/v9.9.9/", http.FileServer(http.Dir(dir))))
	defer srv.Close()
	if got, err := f.c.Install(t.Context(), srv.URL+"/download/v9.9.9", name, f.target, "v9.9.9"); err != nil || got.Version != "v9.9.9" {
		t.Fatalf("Install = %q, %v", got, err)
	}
	if _, err := f.c.Install(t.Context(), srv.URL+"/download/v9.9.9", name, f.target, "v9.9.8"); err == nil {
		t.Error("a release served under another tag passed")
	}
	if _, err := f.c.Install(t.Context(), "http://example.com/x", name, f.target, ""); err == nil || !strings.Contains(err.Error(), "https only") {
		t.Errorf("plain http off loopback: %v", err)
	}
	// A 404 on RELEASE.txt reads as an unsigned release.
	none := httptest.NewServer(http.NotFoundHandler())
	defer none.Close()
	if _, err := f.c.Install(t.Context(), none.URL, name, f.target, ""); err == nil || !strings.Contains(err.Error(), "no signed statement") {
		t.Errorf("404: %v", err)
	}
}

func TestInstallZipSigned(t *testing.T) {
	f := newFx(t)
	name := Asset("windows", "amd64")
	good := fakeBinary("v9.9.9")
	z := zipArchive(t, map[string][]byte{"ahto-windows-amd64/ahto.exe": good})
	dir := rel{priv: f.priv, name: name, arc: z, bin: good}.make(t)
	if got, err := f.c.Install(t.Context(), dir, name, f.target, "v9.9.9"); err != nil || got.Version != "v9.9.9" {
		t.Fatalf("Install = %q, %v", got, err)
	}
	f.target = target(t)
	noexe := zipArchive(t, map[string][]byte{"x/ahto": good})
	dir = rel{priv: f.priv, name: name, arc: noexe, bin: good}.make(t)
	if _, err := f.c.Install(t.Context(), dir, name, f.target, ""); err == nil || !strings.Contains(err.Error(), "no ahto.exe file") {
		t.Fatalf("err = %v", err)
	}
	f.unchanged(t)
}

// The real release files (windows.yml's smoke step): the built archive and its SHA256SUMS in
// AHTO_SMOKE_DIST get a statement signed with a throwaway key, and Install replaces a copy of
// the built ahto with the one in the archive, which is run with --version. It proves the real
// archive, the real binary and, on Windows, the rename aside of a running exe's path.
func TestInstallRealDist(t *testing.T) {
	dist, want := os.Getenv("AHTO_SMOKE_DIST"), os.Getenv("AHTO_SMOKE_WANT")
	if dist == "" {
		t.Skip("AHTO_SMOKE_DIST is not set (windows.yml sets it)")
	}
	name := Asset(runtime.GOOS, runtime.GOARCH)
	dir := t.TempDir()
	for _, n := range []string{name, SumsFile} {
		b, err := os.ReadFile(filepath.Join(dist, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pub, priv := newKey(t)
	tag := want
	if !IsTag(tag) { // a build from a branch says v0.2.4-51-g...: sign as a tag the test makes up
		tag = "v0.0.2"
	}
	st, err := BuildStatement(dir, tag, ChannelOf(tag), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sig, err := sign.Sign(priv, DomainRelease, st.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, StatementFile), st.Marshal(), 0o644)
	_ = os.WriteFile(filepath.Join(dir, SignatureFile), sig, 0o644)
	exe := "ahto"
	if runtime.GOOS == "windows" {
		exe = "ahto.exe"
	}
	target := filepath.Join(t.TempDir(), exe)
	old, err := os.ReadFile(filepath.Join(dist, "ahto-"+PlatformKey(name)+filepath.Ext(exe)))
	if err != nil {
		t.Skip("no raw binary beside the archive to stand in for the old ahto:", err)
	}
	if err := os.WriteFile(target, old, 0o755); err != nil {
		t.Fatal(err)
	}
	c := Client{Trust: Trust{Keys: []ed25519.PublicKey{pub}}, Current: "v0.0.1", AllowDowngrade: true}
	c.versionOf = func(ctx context.Context, bin string) (string, error) {
		v, err := version(ctx, bin) // the real exe must run and answer --version
		if err != nil {
			return "", err
		}
		if v != want {
			t.Errorf("the built ahto says %q, want %q", v, want)
		}
		return tag, nil
	}
	got, err := c.Install(t.Context(), dir, name, target, tag)
	if err != nil || got.Version != tag {
		t.Fatalf("Install = %+v, %v (want %q)", got, err, tag)
	}
}

// An edge release asked for by name installs on its own channel; the same file offered when
// no name was given (the newest stable) is the channel swap.
func TestInstallEdgeByName(t *testing.T) {
	f := newFx(t)
	if got, err := f.install(t, rel{tag: "v9.9.9-edge.1", channel: "edge"}, "v9.9.9-edge.1"); err != nil || got != "v9.9.9-edge.1" {
		t.Fatalf("Install = %q, %v", got, err)
	}
}

// A build that does not know its date refuses a release, but the person can still say they
// want it (--allow-downgrade).
func TestInstallNoFloorAllowedOnPurpose(t *testing.T) {
	f := newFx(t)
	f.c.Trust.Floor = time.Time{}
	f.c.AllowDowngrade = true
	if _, err := f.install(t, rel{}, ""); err != nil {
		t.Fatal(err)
	}
}

func TestParseStatementStrict(t *testing.T) {
	good := Statement{Tag: "v1.2.3", Channel: "stable", IssuedAt: t0, SumsSHA256: sha([]byte("s")), Binaries: map[string]string{"linux-amd64": sha([]byte("b"))}}
	ok := string(good.Marshal())
	if _, err := ParseStatement([]byte(ok)); err != nil {
		t.Fatal(err)
	}
	line := "binary-sha256 linux-amd64: " + sha([]byte("b")) + "\n"
	for what, in := range map[string]string{
		"duplicate platform": ok + line,
		"unknown platform":   ok + "binary-sha256 LINUX: " + sha([]byte("b")) + "\n",
		"no final newline":   strings.TrimSuffix(ok, "\n"),
		"non-UTF-8":          strings.Replace(ok, "stable", "st\xffble", 1),
		"overlong line":      ok + "binary-sha256 linux-arm64: " + strings.Repeat("a", 70000) + "\n",
		"empty":              "",
		"extra header":       strings.Replace(ok, "channel: stable\n", "channel: stable\nnote: x\n", 1),
	} {
		if _, err := ParseStatement([]byte(in)); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
}

// keepPrevious undone: the old previous and the statement files of the target come back as
// they were when the move over the target fails.
func TestKeepPreviousUndo(t *testing.T) {
	tg := target(t)
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(tg, "current")
	write(tg+ReleaseSuffix, "cur-statement")
	write(tg+SigSuffix, "cur-sig")
	write(tg+PreviousSuffix, "old-previous")
	write(tg+PreviousSuffix+ReleaseSuffix, "old-statement")
	write(tg+PreviousSuffix+SigSuffix, "old-sig")
	k, err := keepPrevious(tg)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(tg + PreviousSuffix); string(b) != "current" {
		t.Fatalf("previous = %q", b)
	}
	k.undo()
	for p, want := range map[string]string{
		tg: "current", tg + ReleaseSuffix: "cur-statement", tg + SigSuffix: "cur-sig",
		tg + PreviousSuffix: "old-previous", tg + PreviousSuffix + ReleaseSuffix: "old-statement", tg + PreviousSuffix + SigSuffix: "old-sig",
	} {
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Errorf("%s = %q after undo, want %q", filepath.Base(p), b, want)
		}
	}
	if m, _ := filepath.Glob(tg + "*.old"); len(m) != 0 {
		t.Errorf("aside files left: %v", m)
	}
}

// A previous that is a link, not a regular file, is not restored.
func TestRollbackRefusesALinkedPrevious(t *testing.T) {
	f := newFx(t)
	real := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(real, fakeBinary("v0.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, f.target+PreviousSuffix); err != nil {
		t.Skip("no symlinks here")
	}
	_, err := f.c.Trust.Rollback(f.target, runtime.GOOS, runtime.GOARCH)
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("err = %v", err)
	}
	f.unchanged(t)
}
