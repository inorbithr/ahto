package upgrade

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"github.com/inorbithr/ahto/src/internal/sign"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// BenchmarkInstall compares the upgrade as it was before RFC 0054 (sum check only) with the
// signed one, on a ~50 MB archive served by a local httptest server (RFC 0054 PR 1: the
// difference is expected to be below the noise of a real download). Run it with
//
//	go test ./src/upgrade -run '^$' -bench Install -benchtime 5x -count 5
func BenchmarkInstall(b *testing.B) {
	if runtime.GOOS == "windows" {
		b.Skip("the fake binary is a shell script")
	}
	name := Asset(runtime.GOOS, runtime.GOARCH)
	// A script that answers --version and exits, then ~50 MB that no compression shrinks.
	pad := make([]byte, 50<<20)
	if _, err := rand.Read(pad); err != nil {
		b.Fatal(err)
	}
	bin := append([]byte("#!/bin/sh\necho ahto version v9.9.9\nexit 0\n"), pad...)
	arc := archive(b, name, bin)
	pub, priv := benchKey(b)
	dir := b.TempDir()
	sums := []byte(sha(arc) + "  " + name + "\n")
	st := Statement{Tag: "v9.9.9", Channel: ChannelStable, IssuedAt: t0, SumsSHA256: sha(sums), Binaries: map[string]string{PlatformKey(name): sha(bin)}}
	body := st.Marshal()
	sig, err := sign.Sign(priv, DomainRelease, body)
	if err != nil {
		b.Fatal(err)
	}
	for n, c := range map[string][]byte{name: arc, SumsFile: sums, StatementFile: body, SignatureFile: sig} {
		if err := os.WriteFile(filepath.Join(dir, n), c, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	c := Client{Trust: Trust{Keys: []ed25519.PublicKey{pub}, Now: func() time.Time { return t0 }}}

	run := func(b *testing.B, install func(target string) error) {
		b.SetBytes(int64(len(arc)))
		b.ReportAllocs()
		for b.Loop() {
			b.StopTimer()
			d := b.TempDir()
			target := filepath.Join(d, "ahto")
			if err := os.WriteFile(target, fakeBinary("v0.1.1"), 0o755); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			if err := install(target); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.Run("present", func(b *testing.B) {
		run(b, func(target string) error { return legacyInstall(b, c, srv.URL, name, target) })
	})
	b.Run("signed", func(b *testing.B) {
		run(b, func(target string) error {
			_, err := c.Install(b.Context(), srv.URL, name, target, "v9.9.9")
			return err
		})
	})
}

// legacyInstall is Install as it was before RFC 0054: the sum of SHA256SUMS, the archive
// hashed while it downloads, unpack, --version, rename. Kept here only to measure against.
func legacyInstall(b *testing.B, c Client, from, name, target string) error {
	ctx := b.Context()
	sums, err := c.read(ctx, from, SumsFile, maxSums)
	if err != nil {
		return err
	}
	sum, err := sumFor(sums, name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	arc, err := os.CreateTemp(dir, ".ahto-upgrade-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(arc.Name()) }()
	h := sha256.New()
	err = c.copy(ctx, from, name, io.MultiWriter(arc, h))
	_ = arc.Close()
	if err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return os.ErrInvalid
	}
	tmp, err := unpack(arc.Name(), dir, binaryName(name))
	if err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o755)
	if _, err := version(ctx, tmp); err != nil {
		return err
	}
	return replace(tmp, target)
}

func benchKey(b *testing.B) (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	return pub, priv
}
