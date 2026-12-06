package debug

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
)

// workload makes a node key and its peer id.
func workload(t *testing.T) (ed25519.PrivateKey, peer.ID) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := crypto.UnmarshalEd25519PublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(pk)
	if err != nil {
		t.Fatal(err)
	}
	return priv, id
}

// TestSenderToken: the intake takes a token signed by an admitted workload next to the
// shared token, and refuses an expired one, one from a key the log does not name, a
// revoked workload, one with a lifetime past MaxTokenTTL, a tampered one and a person's
// device key.
func TestSenderToken(t *testing.T) {
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	_, adminKey, _ := ed25519.GenerateKey(rand.Reader)
	log := p2p.NewLogV2("acme", nil, map[string]p2p.RoleSet{"read": 2})
	_, gpub := p2ptest.Guardians(4)
	caKey, _ := p2p.KeyV2(ca)
	adminPub, _ := p2p.KeyV2(adminKey)
	add := func(k ed25519.PrivateKey, d p2p.Draft) []byte {
		raw, err := log.Add(k, d)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	add(ca, p2p.Draft{Kind: p2p.KindGenesis, Arg: 3, F: [][]byte{caKey, gpub}})
	add(ca, p2p.Draft{Kind: p2p.KindDelegate, F: [][]byte{adminPub}})

	wk, wid := workload(t)
	admit := add(adminKey, p2p.Draft{Kind: p2p.KindAdmit, F: [][]byte{[]byte(wid), []byte("svc"), nil}})
	dk, did := workload(t)
	add(adminKey, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	add(adminKey, p2p.Draft{Kind: p2p.KindAdmit, Arg: 1, F: [][]byte{[]byte(did), []byte("laptop"), []byte("p1")}})
	stranger, _ := workload(t)

	now := time.Now()
	snap := log.Snapshot
	check := func(k ed25519.PrivateKey, ttl time.Duration, at time.Time) error {
		tok, err := MintToken(k, ttl, at)
		if err != nil {
			t.Fatal(err)
		}
		return VerifyToken(tok, snap, now)
	}
	if err := check(wk, time.Minute, now); err != nil {
		t.Fatalf("valid token: %v", err)
	}
	if check(wk, time.Minute, now.Add(-time.Hour)) == nil {
		t.Error("expired token accepted")
	}
	if check(stranger, time.Minute, now) == nil {
		t.Error("token of a key that is not admitted accepted")
	}
	if check(dk, time.Minute, now) == nil {
		t.Error("token of a person's device accepted")
	}
	tok, _ := MintToken(wk, time.Minute, now)
	// Flip one signature character to a different one. A constant tail ("AA") is a no-op when
	// the token already ends in it (#950), and the last base64 chars hold padding bits that
	// decode the same, so tamper a character inside the signature instead.
	at, repl := len(tok)-10, byte('A')
	if tok[at] == repl {
		repl = 'B'
	}
	tampered := tok[:at] + string(repl) + tok[at+1:]
	if VerifyToken(tampered, snap, now) == nil || VerifyToken("ahto1.x.y", snap, now) == nil || VerifyToken("plain", snap, now) == nil {
		t.Error("a tampered or malformed token accepted")
	}
	if VerifyToken(tok, nil, now) == nil {
		t.Error("a token accepted with no snapshot")
	}
	if VerifyToken(tok, snap, now.Add(-2*MaxTokenTTL)) == nil {
		t.Error("a token that lives longer than MaxTokenTTL accepted")
	}

	// Over HTTP: the shared token and the sender token both pass, a wrong one does not, and
	// after the revoke the sender token is refused while the shared token still passes.
	hs := httptest.NewServer(openStore(t).IngestHandler("s3cret-token-0123456", func(s string) bool { return VerifyToken(s, snap, time.Now()) == nil }))
	t.Cleanup(hs.Close)
	if code := remotePost(t, hs.URL, "/v1/traces", "Bearer "+tok); code != http.StatusOK {
		t.Fatalf("sender token over HTTP: %d", code)
	}
	if code := remotePost(t, hs.URL, "/v1/traces", "Bearer s3cret-token-0123456"); code != http.StatusOK {
		t.Fatalf("shared token with the sender check on: %d", code)
	}
	if code := remotePost(t, hs.URL, "/v1/traces", "Bearer "+TokenPrefix+"x.y"); code != http.StatusUnauthorized {
		t.Fatalf("bad sender token: %d", code)
	}
	h := sha256.Sum256(admit)
	add(adminKey, p2p.Draft{Kind: p2p.KindRevokeNode, F: [][]byte{[]byte(wid), h[:]}})
	if check(wk, time.Minute, now) == nil {
		t.Error("revoked workload accepted")
	}
	if code := remotePost(t, hs.URL, "/v1/traces", "Bearer "+tok); code != http.StatusUnauthorized {
		t.Fatalf("revoked sender over HTTP: %d", code)
	}
	if code := remotePost(t, hs.URL, "/v1/traces", "Bearer s3cret-token-0123456"); code != http.StatusOK {
		t.Fatalf("shared token after the revoke: %d", code)
	}
}

// A node key that is not ed25519 cannot sign a sender token the intake would accept, so
// minting refuses it with a clear error instead of leaving the 401 to the gateway.
func TestMintTokenRefusesNonEd25519(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := MintToken(k, time.Minute, time.Now()); err == nil || tok != "" || !strings.Contains(err.Error(), "not ed25519") {
		t.Fatalf("p256 key: token %q, err %v", tok, err)
	}
}
