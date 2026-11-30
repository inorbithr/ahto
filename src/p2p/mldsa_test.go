package p2p

import (
	"bytes"
	"crypto"
	"crypto/mldsa"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/p2p/p2ptest"
)

func mldsaKey(t testing.TB) *mldsa.PrivateKey {
	t.Helper()
	k, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// RFC 0014 chunk i: an ML-DSA-65 key signs entries as key type 3 and travels in a field. An
// entry that carries one, or a field over maxFieldV2, is wide: a reader before mldsaReader
// cannot parse it, so the log refuses it until KindMinReader 3 has stopped those readers.
func TestV2MLDSA(t *testing.T) {
	f := newV2(t)
	pq := mldsaKey(t)
	key, err := KeyV2(pq)
	if err != nil || key[0] != KeyMLDSA65 || len(key) != 1+mldsa.MLDSA65PublicKeySize || !SigningKey(key) {
		t.Fatalf("KeyV2 of an ML-DSA-65 key: %d bytes, %v", len(key), err)
	}
	gated := func(name string, k crypto.Signer, d Draft) {
		t.Helper()
		if _, err := f.log.Add(k, d); err == nil || !strings.Contains(err.Error(), "KindMinReader 3") {
			t.Fatalf("%s before reader 3: %v", name, err)
		}
	}
	gated("an ML-DSA key", f.ca, Draft{Kind: KindDelegate, F: [][]byte{key}})
	gated("a 1025-byte field", f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p0"), make([]byte, maxFieldV2+1)}})

	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: mldsaReader})
	f.add(t, f.ca, Draft{Kind: KindDelegate, F: [][]byte{key}})
	raw := f.add(t, pq, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	e, err := ParseV2(raw)
	if err != nil || !bytes.Equal(e.Signer, key) || len(e.Sig) != mldsa.MLDSA65SignatureSize || !e.wide {
		t.Fatalf("an ML-DSA-signed entry: %+v, %v", e, err)
	}
	dom := newDomainV2("acme")
	if err := dom.verify(e); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{len(raw) - 1, len(raw) - mldsa.MLDSA65SignatureSize, hdrLen + 2} {
		b := bytes.Clone(raw)
		b[i] ^= 1
		if e, err := ParseV2(b); err == nil && dom.verify(e) == nil {
			t.Fatalf("flipping byte %d still verifies", i)
		}
	}
	if _, err := ParseV2(raw[:len(raw)-1]); err == nil {
		t.Fatal("a short ML-DSA signature parsed")
	}
	if VerifyKey(key, dom.digest(e.body), e.Sig[:sigLen]) {
		t.Fatal("a 64-byte signature verifies against an ML-DSA key")
	}
	replica := NewLogV2("acme", nil, testMethods)
	for i, raw := range f.log.Since(0) {
		if _, err := replica.Append(raw); err != nil {
			t.Fatalf("a replica refuses entry %d: %v", i, err)
		}
	}
}

// A genesis signed by an ML-DSA-65 CA is wide itself, so no older reader parses the log; it
// starts at reader 3 and needs no KindMinReader entry.
func TestV2MLDSAGenesis(t *testing.T) {
	pq := mldsaKey(t)
	key, _ := KeyV2(pq)
	_, gpub := p2ptest.Guardians(4)
	l := NewLogV2("pq", nil, testMethods)
	if _, err := l.Add(pq, Draft{Kind: KindGenesis, Arg: 3, F: [][]byte{key, gpub}}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(pq, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), make([]byte, maxFieldV2+1)}}); err != nil {
		t.Fatalf("a wide entry after a wide genesis: %v", err)
	}
	if l.Snapshot().blocked {
		t.Fatal("a reader-3 log blocks this reader")
	}
}
