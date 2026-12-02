package p2p

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"io"
	"math/big"
	"strings"
	"testing"
)

const (
	roleAdmin         = RoleAdmin
	roleRead  RoleSet = 2
)

var testMethods = map[string]RoleSet{"read": roleRead, "admin": roleRead | roleAdmin}

// v2Fixture is a log with a genesis signed by an ed25519 CA naming 3 of 4 guardians, a P-256
// admin it delegated to, and the method table the tests use.
type v2Fixture struct {
	log       *LogV2
	ca        ed25519.PrivateKey
	admin     *ecdsa.PrivateKey
	guardians []ed25519.PrivateKey
	gpub      []byte
}

func newV2(t testing.TB) *v2Fixture {
	t.Helper()
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &v2Fixture{log: NewLogV2("acme", nil, testMethods), ca: ca, admin: admin}
	f.guardians, f.gpub = p2ptest.Guardians(4)
	caKey, _ := KeyV2(ca)
	adminKey, _ := KeyV2(admin)
	f.add(t, ca, Draft{Kind: KindGenesis, Arg: 3, F: [][]byte{caKey, f.gpub}})
	f.add(t, ca, Draft{Kind: KindDelegate, F: [][]byte{adminKey}})
	return f
}

func (f *v2Fixture) add(t testing.TB, key crypto.Signer, d Draft) []byte {
	t.Helper()
	raw, err := f.log.Add(key, d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// person adds a person, a node of theirs and the read role, signed by the admin.
func (f *v2Fixture) person(t testing.TB, id string, node []byte) {
	t.Helper()
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte(id), []byte("Ada")}})
	f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{node, []byte("laptop"), []byte(id)}})
	f.add(t, f.admin, Draft{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte(id), nil}})
}

func TestV2RoundTrip(t *testing.T) {
	f := newV2(t)
	node := []byte(randomID(t))
	raw := f.add(t, f.admin, Draft{Kind: KindAdmit, Arg: 3, Expires: 4102444800, F: [][]byte{node, []byte("laptop"), nil}})
	e, err := ParseV2(raw)
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindAdmit || e.Index != 2 || e.Arg != 3 || e.Expires != 4102444800 || e.N != 3 ||
		!bytes.Equal(e.F[0], node) || string(e.F[1]) != "laptop" || len(e.F[2]) != 0 || e.Signer[0] != KeyP256 || len(e.Sig) != sigLen {
		t.Fatalf("parsed %+v", e)
	}
	if !bytes.Equal(e.Prev, f.log.raws()[1][:0:0]) && sha256.Sum256(f.log.raws()[1]) != [32]byte(e.Prev) {
		t.Fatal("prev is not the hash of the entry before")
	}
	// The fields are views of the input, not copies.
	raw[hdrLen+2] ^= 0xff
	if e.F[0][0] == node[0] && bytes.Equal(e.F[0], node) {
		t.Fatal("a field was copied")
	}
	if err := newDomainV2("acme").verify(e); err == nil {
		t.Fatal("a changed byte still verifies")
	}
}

func TestV2Malformed(t *testing.T) {
	f := newV2(t)
	raw := f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	if _, err := ParseV2(raw); err != nil {
		t.Fatal(err)
	}
	for n := range raw {
		if _, err := ParseV2(raw[:n]); err == nil {
			t.Fatalf("a %d-byte prefix parsed", n)
		}
	}
	mut := func(name string, fn func(b []byte) []byte) {
		t.Helper()
		if _, err := ParseV2(fn(bytes.Clone(raw))); err == nil {
			t.Errorf("%s parsed", name)
		}
	}
	mut("trailing byte", func(b []byte) []byte { return append(b, 0) })
	mut("version 1", func(b []byte) []byte { b[0] = 1; return b })
	mut("reserved flag", func(b []byte) []byte { b[2] = 2; return b })
	mut("four fields", func(b []byte) []byte { b[67] = 4; return b })
	mut("field past the end", func(b []byte) []byte { b[hdrLen], b[hdrLen+1] = 0xff, 0xff; return b })
	mut("oversize", func(b []byte) []byte { return append(b, make([]byte, maxEntry)...) })
	mut("unknown key type", func(b []byte) []byte { b[len(b)-sigLen-66] = 9; return b })
	if _, err := ParseV2(nil); err == nil {
		t.Fatal("nil parsed")
	}
	if _, err := f.log.dom.seal(f.admin, 0, [32]byte{}, Draft{Kind: KindPerson, F: [][]byte{make([]byte, maxField+1), nil}}); err == nil {
		t.Fatal("an oversize field sealed")
	}
}

// Flipping any byte of an entry, in any bit, must stop it from verifying: the signature
// covers the exact bytes on the wire.
func TestV2SignatureCoversEveryByte(t *testing.T) {
	f := newV2(t)
	for _, raw := range [][]byte{
		f.log.raws()[0], // ed25519 signer
		f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}}), // P-256 signer
	} {
		dom := newDomainV2("acme")
		if e, err := ParseV2(raw); err != nil || dom.verify(e) != nil {
			t.Fatalf("the original does not verify: %v", err)
		}
		for i := range raw {
			for bit := byte(1); bit != 0; bit <<= 1 {
				b := bytes.Clone(raw)
				b[i] ^= bit
				if e, err := ParseV2(b); err == nil && dom.verify(e) == nil {
					t.Fatalf("flipping bit %#x of byte %d still verifies", bit, i)
				}
			}
		}
		if e, _ := ParseV2(raw); newDomainV2("other").verify(e) == nil {
			t.Fatal("an entry verifies in another network")
		}
	}
}

func FuzzParseV2(f *testing.F) {
	fx := newV2(f)
	node := []byte(randomID(f))
	fx.person(f, "p1", node)
	fx.add(f, fx.admin, Draft{Kind: KindRevokeNode, F: [][]byte{node, make([]byte, 32)}})
	fx.add(f, fx.admin, Draft{Kind: KindPolicy, Arg: 3600, F: [][]byte{[]byte("enterprise"), {15}}})
	pq := mldsaKey(f)
	pqKey, _ := KeyV2(pq)
	fx.add(f, fx.admin, Draft{Kind: KindMinReader, Arg: mldsaReader})
	fx.add(f, fx.ca, Draft{Kind: KindDelegate, F: [][]byte{pqKey}})
	fx.add(f, pq, Draft{Kind: KindPerson, F: [][]byte{[]byte("p2"), make([]byte, maxField)}})
	for _, r := range fx.log.raws() {
		f.Add(r)
	}
	dom := newDomainV2("acme")
	f.Fuzz(func(t *testing.T, b []byte) {
		e, err := ParseV2(b)
		if err != nil {
			return
		}
		// Whatever parses is a view inside b, whose fields and signature are bounded.
		if len(b) > maxEntry || e.N > maxFields || !validKey(e.Signer) || len(e.Sig) != sigLenOf(e.Signer[0]) {
			t.Fatalf("parsed an out-of-bounds entry: %d bytes", len(b))
		}
		for i := 0; i < e.N; i++ {
			if len(e.F[i]) > maxField {
				t.Fatal("field too long")
			}
		}
		_ = dom.verify(e)
		// A fresh log must refuse it or take it, never panic.
		l := NewLogV2("acme", nil, testMethods)
		_, _ = l.Append(b)
	})
}

// A P-256 signature has a twin, (r, n-s), that verifies the same body. Only the low-s one is
// valid, or anyone could re-sign a held entry into different bytes and make a false fork.
func TestV2P256HighSRejected(t *testing.T) {
	f := newV2(t)
	raw := f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	b := bytes.Clone(raw)
	sig := b[len(b)-sigLen:]
	s := new(big.Int).SetBytes(sig[32:])
	new(big.Int).Sub(elliptic.P256().Params().N, s).FillBytes(sig[32:])
	e, err := ParseV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if newDomainV2("acme").verify(e) == nil {
		t.Fatal("the high-s twin of a P-256 signature verifies")
	}
}

// Free text is short, valid UTF-8 with no control characters. (gRPC refuses invalid
// UTF-8 in a string field before the handler; the REST gateway's JSON may not.)
func TestText(t *testing.T) {
	for v, want := range map[string]bool{
		"": true, "left the team": true, "Zoë Ünal": true, strings.Repeat("x", 16): true,
		strings.Repeat("x", 17): false, "a\nb": false, "a\x7fb": false, "\u0085": false, "\xff": false,
	} {
		if got := Text(v, 16); got != want {
			t.Errorf("Text(%q) = %v", v, got)
		}
	}
}

// enclaveKey is a key the process never holds, as the Secure Enclave or a TPM gives it: a
// public key and a Sign that returns ASN.1 DER, nothing else. highS turns each signature
// into its high-s twin, which the hardware may return; bad returns no signature at all.
type enclaveKey struct {
	k          *ecdsa.PrivateKey
	highS, bad bool
}

func (e enclaveKey) Public() crypto.PublicKey { return e.k.Public() }

func (e enclaveKey) Sign(r io.Reader, dg []byte, o crypto.SignerOpts) ([]byte, error) {
	if e.bad {
		return []byte{0x30, 0x00}, nil
	}
	der, err := e.k.Sign(r, dg, o)
	if err != nil || !e.highS {
		return der, err
	}
	var rs struct{ R, S *big.Int }
	if _, err := asn1.Unmarshal(der, &rs); err != nil {
		return nil, err
	}
	if rs.S.Cmp(p256HalfN) <= 0 {
		rs.S.Sub(elliptic.P256().Params().N, rs.S)
	}
	return asn1.Marshal(rs)
}

// RFC 0014 chunk h: a P-256 key in the Secure Enclave or a TPM signs entries through
// crypto.Signer alone, high s or low, and every node takes them.
func TestV2HardwareSigner(t *testing.T) {
	f := newV2(t)
	for _, hw := range []enclaveKey{{}, {highS: true}} {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		hw.k = k
		key, err := KeyV2(hw)
		if err != nil || key[0] != KeyP256 {
			t.Fatalf("KeyV2 of a hardware key: %x, %v", key, err)
		}
		f.add(t, f.ca, Draft{Kind: KindDelegate, F: [][]byte{key}})
		for i := range 3 {
			raw := f.add(t, hw, Draft{Kind: KindPerson, F: [][]byte{[]byte(randomID(t)), []byte("Ada")}})
			e, err := ParseV2(raw)
			if err != nil || !bytes.Equal(e.Signer, key) || new(big.Int).SetBytes(e.Sig[32:]).Cmp(p256HalfN) > 0 {
				t.Fatalf("entry %d of the hardware key: %v", i, err)
			}
		}
	}
	replica := NewLogV2("acme", nil, testMethods)
	for i, raw := range f.log.Since(0) {
		if _, err := replica.Append(raw); err != nil {
			t.Fatalf("a replica refuses entry %d: %v", i, err)
		}
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if _, err := f.log.Add(enclaveKey{k: k, bad: true}, Draft{Kind: KindPerson, F: [][]byte{[]byte("p9"), []byte("Bo")}}); err == nil {
		t.Fatal("a signer that returns no signature sealed an entry")
	}
}
