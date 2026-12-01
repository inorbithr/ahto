package p2p

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"testing"
)

// TestSignDomainGolden pins SignDomain for ed25519 to the bytes the signers it replaced
// made: ed25519 over SHA-256(domain || msg), so a signature made before the fold still
// verifies after it.
func TestSignDomainGolden(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	const domain, msg = "ahto/node-stats/v1\n", `{"measured_at":"2026-12-01T15:00:00Z"}`

	sig, err := SignDomain(priv, domain, []byte(msg))
	if err != nil {
		t.Fatal(err)
	}
	dg := sha256.Sum256([]byte(domain + msg))
	if want := ed25519.Sign(priv, dg[:]); hex.EncodeToString(sig) != hex.EncodeToString(want) {
		t.Fatalf("SignDomain = %x, the old signer made %x", sig, want)
	}
	const golden = "bc4d0593719338885c575c8012e3623db7c390cd9f2b3a5ff4ea1706ff896f2e012a6e901dbef21e438b7022c64cb2426db5bfedfaa0465919fe17c6eeaa020c"
	if got := hex.EncodeToString(sig); got != golden {
		t.Fatalf("SignDomain = %s, want %s", got, golden)
	}
	key, err := KeyV2(priv)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyDomain(key, domain, []byte(msg), sig) {
		t.Fatal("VerifyDomain refuses SignDomain's signature")
	}
}

// TestSignDomainKeys signs with each key type a node may hold and checks the answer is in
// VerifyKey's form: a P-256 signer answers 64 bytes of r || s with the low s, not DER.
func TestSignDomainKeys(t *testing.T) {
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ml, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const domain = "ahto/signin/v2\n"
	msg := []byte("fingerprint\nnonce\norigin\naudience")
	signers := map[string]crypto.Signer{"ed25519": ed, "p256": p256, "mldsa65": ml}
	for name, k := range signers {
		t.Run(name, func(t *testing.T) {
			key, err := KeyV2(k)
			if err != nil {
				t.Fatal(err)
			}
			sig, err := SignDomain(k, domain, msg)
			if err != nil {
				t.Fatal(err)
			}
			if !VerifyDomain(key, domain, msg, sig) {
				t.Fatal("VerifyDomain refuses SignDomain's signature")
			}
			if VerifyDomain(key, "ahto/node-stats/v1\n", msg, sig) {
				t.Fatal("a signature verifies under another domain")
			}
			if VerifyDomain(key, domain, append(msg, 'x'), sig) {
				t.Fatal("a signature verifies over another message")
			}
			if name == "p256" {
				if len(sig) != 64 {
					t.Fatalf("P-256 signature is %d bytes, want r || s in 64", len(sig))
				}
				if new(big.Int).SetBytes(sig[32:]).Cmp(p256HalfN) > 0 {
					t.Fatal("P-256 signature has the high s")
				}
			}
		})
	}
}

// TestLogDomains pins the membership log's two signing contexts to the copies in the
// cli's distinct-domain test, which cannot read them.
func TestLogDomains(t *testing.T) {
	if signContext != "ahto/members/v1\n" || signContextV2 != "ahto/members/v2\x00" {
		t.Fatal("a membership log context changed: update TestSignatureDomainsDistinct in cli")
	}
}
