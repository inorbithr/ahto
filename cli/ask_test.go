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
	signed := fmt.Sprintf(`{"ask":"apr_x","expires_at":%d,"head":%q,"nonce":"AAECAwQFBgcICQoLDA0ODw","option":"Merge #7","pr":7,"repo":"o/r","signed_at":%d,"v":1}`,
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

	dir := t.TempDir()
	recPath, keys := filepath.Join(dir, "rec.json"), filepath.Join(dir, "keys")
	if err := os.WriteFile(recPath, rec, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keys, []byte("# paired phone\n"+base64.RawURLEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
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
