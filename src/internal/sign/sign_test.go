package sign

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

func key(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestSignVerify(t *testing.T) {
	pub, priv := key(t)
	other, _ := key(t)
	body := []byte("tag: v1\n")
	sig, err := Sign(priv, "ahto/test/v1\n", body)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify([]ed25519.PublicKey{other, pub}, "ahto/test/v1\n", body, sig); err != nil {
		t.Fatalf("good signature: %v", err)
	}
	if err := Verify([]ed25519.PublicKey{pub}, "ahto/other/v1\n", body, sig); !errors.Is(err, ErrBad) {
		t.Errorf("another domain: %v", err)
	}
	if err := Verify([]ed25519.PublicKey{pub}, "ahto/test/v1\n", append(body, 'x'), sig); !errors.Is(err, ErrBad) {
		t.Errorf("another body: %v", err)
	}
	if err := Verify([]ed25519.PublicKey{other}, "ahto/test/v1\n", body, sig); !errors.Is(err, ErrBad) {
		t.Errorf("another key: %v", err)
	}
	if err := Verify([]ed25519.PublicKey{pub}, "ahto/test/v1\n", body, []byte("{")); !errors.Is(err, ErrUnreadable) {
		t.Errorf("garbage signature file: %v", err)
	}
}

// A domain is a line of its own: a verifier never accepts one without the newline, so a
// future caller cannot check a raw signature (no domain at all).
func TestVerifyRejectsDomainWithoutNewline(t *testing.T) {
	pub, priv := key(t)
	body := []byte("x")
	raw, _ := Sign(priv, "", body) // signed with the empty domain
	for _, d := range []string{"", "ahto/test/v1"} {
		if err := Verify([]ed25519.PublicKey{pub}, d, body, raw); !errors.Is(err, ErrDomain) {
			t.Errorf("domain %q: %v", d, err)
		}
	}
}

func TestParseRevoked(t *testing.T) {
	got, err := ParseRevoked(" 0123456789ABCDEF,fedcba9876543210\n")
	if err != nil || len(got) != 2 || got[0] != "0123456789abcdef" || got[1] != "fedcba9876543210" {
		t.Fatalf("got %v, %v", got, err)
	}
	if got, err := ParseRevoked(""); err != nil || len(got) != 0 {
		t.Fatalf("empty list: %v, %v", got, err)
	}
	for _, bad := range []string{"0123", "0123456789abcdeg", "0123456789abcdef0"} {
		if _, err := ParseRevoked(bad); err == nil || !strings.Contains(err.Error(), "16 hex") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestUnrevoked(t *testing.T) {
	a, _ := key(t)
	b, _ := key(t)
	got := Unrevoked([]ed25519.PublicKey{a, b}, []string{KeyID(a)})
	if len(got) != 1 || !got[0].Equal(b) {
		t.Fatalf("got %d keys", len(got))
	}
}
