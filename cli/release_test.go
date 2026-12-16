package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/upgrade"
)

// `ahto release sign` writes a statement that a client holding the public half accepts, and
// the key file is only read: a missing one is not created.
func TestReleaseSign(t *testing.T) {
	dir := t.TempDir()
	name := upgrade.Asset("linux", "amd64")
	var arc bytes.Buffer
	zw := gzip.NewWriter(&arc)
	tw := tar.NewWriter(zw)
	bin := []byte("binary")
	_ = tw.WriteHeader(&tar.Header{Name: upgrade.Entry(name), Mode: 0o755, Size: int64(len(bin))})
	_, _ = tw.Write(bin)
	_ = tw.Close()
	_ = zw.Close()
	h := sha256.Sum256(arc.Bytes())
	_ = os.WriteFile(filepath.Join(dir, name), arc.Bytes(), 0o644)
	_ = os.WriteFile(filepath.Join(dir, upgrade.SumsFile), []byte(hex.EncodeToString(h[:])+"  "+name+"\n"), 0o644)

	keyPath := filepath.Join(t.TempDir(), "k")
	t.Setenv(envPublishKeyFile, keyPath)
	run := func() (string, error) {
		var out bytes.Buffer
		root := &ucli.Command{Name: "ahto", Writer: &out, Commands: []*ucli.Command{ReleaseCommand()}}
		err := root.Run(t.Context(), []string{"ahto", "release", "sign", "--dir", dir, "--tag", "v1.2.3"})
		return out.String(), err
	}
	if _, err := run(); err == nil {
		t.Fatal("signed with a key file that does not exist")
	}
	if _, err := os.Stat(keyPath); err == nil {
		t.Fatal("release sign created the key")
	}
	priv, _, err := p2p.LoadEd25519(keyPath, true) // a throwaway key made by the test
	if err != nil {
		t.Fatal(err)
	}
	out, err := run()
	if err != nil || !strings.Contains(out, "signed v1.2.3 (stable channel, 1 platforms)") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	stmt, _ := os.ReadFile(filepath.Join(dir, upgrade.StatementFile))
	sig, _ := os.ReadFile(filepath.Join(dir, upgrade.SignatureFile))
	sums, _ := os.ReadFile(filepath.Join(dir, upgrade.SumsFile))
	tr := upgrade.Trust{Keys: []ed25519.PublicKey{priv.Public().(ed25519.PublicKey)}, Floor: time.Now().Add(-48 * time.Hour), Now: time.Now}
	if _, _, err := tr.Check(stmt, sig, sums, upgrade.Want{Tag: "v1.2.3"}); err != nil {
		t.Fatal(err)
	}
}
