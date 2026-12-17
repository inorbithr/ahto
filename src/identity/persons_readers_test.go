package identity

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
)

// TestNetIndexAgreesWithSnapshot is the guard of the two readers of the membership log
// (RFC 0059, section 11, item 3): netIndex, which lists persons, and p2p's snapshot, which
// authorizes, must say alike who is live after every entry that changes it. A kind that one
// of them learns and the other does not fails here.
func TestNetIndexAgreesWithSnapshot(t *testing.T) {
	t.Cleanup(p2p.AllowReaderForTest())
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	admin, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	l := p2p.NewLogV2("acme", nil)
	_, gpub := p2ptest.Guardians(4)
	caKey, _ := p2p.KeyV2(ca)
	adminKey, _ := p2p.KeyV2(admin)
	add := func(k crypto.Signer, d p2p.Draft) []byte {
		t.Helper()
		raw, err := l.Add(k, d)
		if err != nil {
			t.Fatalf("kind %d: %v", d.Kind, err)
		}
		return raw
	}
	add(ca, p2p.Draft{Kind: p2p.KindGenesis, Arg: 3, F: [][]byte{caKey, gpub}})
	add(ca, p2p.Draft{Kind: p2p.KindDelegate, F: [][]byte{adminKey}})
	add(admin, p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.SsoReader})

	keys := map[string]crypto.Signer{}
	tagged := map[string][]byte{}
	adm := map[string][]byte{}
	person := func(id string) {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		tk, _ := p2p.KeyV2(k)
		raw := add(admin, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte(id), []byte(id)}})
		h := sha256.Sum256(raw)
		add(admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte(id), tk, nil, nil}})
		keys[id], tagged[id], adm[id] = k, tk, h[:]
	}
	for _, id := range []string{"a1", "h1", "h2", "h3", "h4", "m1", "m2"} {
		person(id)
	}
	add(admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(p2p.RoleAdmin), F: [][]byte{[]byte("a1"), nil}})
	var hashes []byte
	for _, id := range []string{"h1", "h2", "h3", "h4"} {
		h := p2p.HolderHash(tagged[id])
		hashes = append(hashes, h[:]...)
	}
	add(ca, p2p.Draft{Kind: p2p.KindHolders, Arg: 3, F: [][]byte{hashes}})

	var x netIndex
	agree := func(step string) {
		t.Helper()
		x.update(l)
		for id, tk := range tagged {
			_, live := l.Snapshot().Credential(tk)
			if row := x.persons[id]; row == nil || row.live != live {
				t.Fatalf("%s: %s is live=%v in the snapshot and %+v in the persons index", step, id, live, row)
			}
		}
	}
	suspend := func(id string) {
		add(admin, p2p.Draft{Kind: p2p.KindSuspend, F: [][]byte{[]byte(id), adm[id]}})
	}
	lift := func(id, by string) {
		s, ok := l.Snapshot().Suspension(id)
		if !ok {
			t.Fatalf("%s is not suspended", id)
		}
		sig, err := p2p.SignDomain(keys[by], p2p.LiftDomain, p2p.LiftPayload("acme", id, s.Admission, s.Entry))
		if err != nil {
			t.Fatal(err)
		}
		add(admin, p2p.Draft{Kind: p2p.KindLift, F: [][]byte{[]byte(id), s.Admission[:], tagged[by], sig}})
	}
	agree("start")
	suspend("h1")
	agree("a holder suspended")
	lift("h1", "h2")
	agree("lifted")
	suspend("m1")
	agree("a member suspended")
	add(admin, p2p.Draft{Kind: p2p.KindRevokePerson, F: [][]byte{[]byte("m1"), adm["m1"]}})
	agree("a suspended member removed")
	add(admin, p2p.Draft{Kind: p2p.KindRevokePerson, F: [][]byte{[]byte("m2"), adm["m2"]}})
	agree("a member removed")
}
