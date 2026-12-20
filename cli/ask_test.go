package cli

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/p2p"
)

func TestAskVerifyCommand(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := p2p.KeyV2(key)
	if err != nil {
		t.Fatal(err)
	}
	head := "0123456789abcdef0123456789abcdef01234567"
	now := time.Now()
	signed := fmt.Sprintf(`{"ask":"apr_x","code":"merge","expires_at":%d,"head":%q,"nonce":"AAECAwQFBgcICQoLDA0ODw","option":"Merge #7","pr":7,"repo":"o/r","signed_at":%d,"v":1}`,
		now.Add(time.Minute).UnixMilli(), head, now.UnixMilli())
	dg := p2p.DomainDigest(p2p.PhoneAnswerDomain, []byte(signed))
	r, s, _ := ecdsa.Sign(rand.Reader, key, dg[:])
	if n := key.Curve.Params().N; s.Cmp(new(big.Int).Rsh(n, 1)) > 0 {
		s.Sub(n, s)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	rec, _ := json.Marshal(p2p.AskRecord{Signed: signed, Signature: base64.RawURLEncoding.EncodeToString(sig), KeyID: p2p.AskKeyID(pub)})

	// The good-path keys file lives in a folder of its own at 0700, so the test does not depend on the
	// mode of the host's temporary folder (ReadTrustFile refuses a parent that group or others can write).
	dir := t.TempDir()
	safe := filepath.Join(dir, "safe")
	if err := os.Mkdir(safe, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(safe, 0o700); err != nil {
		t.Fatal(err)
	}
	recPath, keys := filepath.Join(dir, "rec.json"), filepath.Join(safe, "keys")
	if err := os.WriteFile(recPath, rec, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keys, []byte("# paired phone\n"+base64.RawURLEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// the keys file is the trust root: a link, or a file others can write, is refused
	link := filepath.Join(dir, "keys-link")
	if err := os.Symlink(keys, link); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(dir, "keys-open")
	if err := os.WriteFile(open, []byte(base64.RawURLEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o664); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"a link": link, "a group-writable file": open} {
		if _, err := runCLI(t, "", "ask", "verify", "--record", recPath, "--keys", path, "--pr", "o/r#7", "--head", head); err == nil {
			t.Errorf("%s as the keys file was accepted", name)
		}
	}
	// a keys file in a folder others can write is refused
	loose := filepath.Join(dir, "loose")
	if err := os.Mkdir(loose, 0o700); err != nil {
		t.Fatal(err)
	}
	inLoose := filepath.Join(loose, "keys")
	if err := os.WriteFile(inLoose, []byte(base64.RawURLEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, "", "ask", "verify", "--record", recPath, "--keys", inLoose, "--pr", "o/r#7", "--head", head); err == nil {
		t.Error("a keys file in a folder others can write was accepted")
	}
	verify := func(pr, head string) (string, error) {
		return runCLI(t, "", "ask", "verify", "--record", recPath, "--keys", keys, "--pr", pr, "--head", head)
	}
	if out, err := verify("o/r#7", head); err != nil || !strings.Contains(out, "ok: apr_x") {
		t.Fatalf("a good go: %q %v", out, err)
	}
	for name, c := range map[string]struct{ pr, head, want string }{
		"another head": {"o/r#7", strings.Repeat("a", 40), "another head"},
		"another pr":   {"o/r#8", head, "pull request 7, not 8"},
		"bad --pr":     {"o/r", head, "owner/repo#number"},
	} {
		if _, err := verify(c.pr, c.head); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}
