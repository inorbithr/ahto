package p2p

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

// cosign is body signed by the guardians at the given indices.
func cosign(body []byte, guardians []ed25519.PrivateKey, by ...int) []byte {
	sigs := make([][]byte, len(guardians))
	for _, i := range by {
		sigs[i] = ed25519.Sign(guardians[i], body)
	}
	return SignedCert(body, sigs)
}

// groupKey is a node's Ed25519 key from a fixed seed, raw.
func groupKey(i byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x80 | i}, ed25519.SeedSize))
}

func testBody(t testing.TB, network string, epoch uint64, notAfter int64, keys ...ed25519.PrivateKey) []byte {
	t.Helper()
	var raw []byte
	for _, k := range keys {
		raw = append(raw, k.Public().(ed25519.PublicKey)...)
	}
	b, err := NewCert(network, epoch, notAfter, raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCertVerify(t *testing.T) {
	g, gpub := p2ptest.Guardians(4)
	body := testBody(t, "acme", 7, 4102444800, groupKey(1), groupKey(2))
	good := cosign(body, g, 0, 2, 3)

	c, err := VerifyCert(good, "acme", gpub, 3)
	if err != nil {
		t.Fatal(err)
	}
	if c.Epoch != 7 || c.NotAfter != 4102444800 || string(c.Network) != "acme" || len(c.Keys) != 64 || !bytes.Equal(c.Body, body) {
		t.Fatalf("parsed %+v", c)
	}
	if _, err := VerifyCert(cosign(body, g, 0, 1, 2, 3), "acme", gpub, 3); err != nil {
		t.Fatalf("4 of 4 for k 3: %v", err)
	}

	forged := bytes.Clone(good)
	forged[len(forged)-1] ^= 1
	// Guardian 0 signs twice, in its own slot and in guardian 2's: two signers, not three.
	twice := cosign(body, g, 0, 2, 3)
	copy(twice[len(body)+4+64:], ed25519.Sign(g[0], body))
	beyond := cosign(body, g, 0, 1, 2)
	binary.BigEndian.PutUint32(beyond[len(body):], 1<<0|1<<1|1<<4) // no guardian 4
	otherNet := cosign(testBody(t, "evil", 7, 4102444800, groupKey(1)), g, 0, 1, 2)
	small := make([]byte, keySize) // the identity point, of small order: it verifies a forged signature
	small[0] = 1
	weakBody, err := NewCert("acme", 7, 4102444800, append(bytes.Clone(groupKey(1).Public().(ed25519.PublicKey)), small...))
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"k-1 signatures":   cosign(body, g, 0, 3),
		"forged signature": forged,
		"duplicate signer": twice,
		"bit past n":       beyond,
		"wrong network":    otherNet,
		"trailing byte":    append(bytes.Clone(good), 0),
		"no signers":       cosign(body, g),
		"weak group key":   cosign(weakBody, g, 0, 1, 2),
	} {
		if _, err := VerifyCert(b, "acme", gpub, 3); !errors.Is(err, ErrCert) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for n := range len(good) {
		if _, err := VerifyCert(good[:n], "acme", gpub, 3); !errors.Is(err, ErrCert) {
			t.Fatalf("truncated to %d: got %v", n, err)
		}
	}
}

func TestCertNext(t *testing.T) {
	g, gpub := p2ptest.Guardians(1)
	c, err := VerifyCert(cosign(testBody(t, "acme", 1, 100, groupKey(1)), g, 0), "acme", gpub, 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Next(0)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := ParseCert(b)
	if err != nil || n.Epoch != 2 || n.NotAfter != 100+int64(EpochLifetime/time.Second) || !bytes.Equal(n.Keys, c.Keys) {
		t.Fatalf("next %+v, %v", n, err)
	}
	if again, _ := c.Next(0); !bytes.Equal(again, b) {
		t.Fatal("a retried renewal is not the same body")
	}
	if _, err := c.Next(MaxEpochLifetime + time.Second); !errors.Is(err, ErrCert) {
		t.Fatalf("a lifetime past 7 days: %v", err)
	}
}

// Renewal is Next(0) while the certificate holds; once it lapsed, the next whole lifetime
// past its end still ahead of now, the same bytes for any now within one lifetime.
func TestCertRenewal(t *testing.T) {
	g, gpub := p2ptest.Guardians(1)
	c, err := VerifyCert(cosign(testBody(t, "acme", 1, 100, groupKey(1)), g, 0), "acme", gpub, 1)
	if err != nil {
		t.Fatal(err)
	}
	day := int64(EpochLifetime / time.Second)
	next, _ := c.Next(0)
	for now, end := range map[int64]int64{
		50:            100 + day,
		100 + day - 1: 100 + day,
		100 + day:     100 + 2*day,
		100 + day + 1: 100 + 2*day,
		100 + 5*day:   100 + 6*day,
	} {
		b, err := c.Renewal(now)
		if err != nil {
			t.Fatal(err)
		}
		n, _, err := ParseCert(b)
		if err != nil || n.Epoch != 2 || n.NotAfter != end || !bytes.Equal(n.Keys, c.Keys) {
			t.Fatalf("renewal at %d: %+v %v, want not_after %d", now, n, err, end)
		}
		if end == 100+day && !bytes.Equal(b, next) {
			t.Fatalf("renewal at %d is not Next(0)", now)
		}
	}
}

func TestCertHolds(t *testing.T) {
	g, gpub := p2ptest.Guardians(1)
	c, err := VerifyCert(cosign(testBody(t, "acme", 1, 100, groupKey(1), groupKey(2)), g, 0), "acme", gpub, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Holds(peerOf(t, groupKey(2))) || c.Holds(peerOf(t, groupKey(3))) || c.Holds(randomID(t)) || (Cert{}).Holds(peerOf(t, groupKey(1))) {
		t.Fatal("Holds")
	}
	if k, ok := IDKey(peerOf(t, groupKey(2))); !ok || k != string(groupKey(2).Public().(ed25519.PublicKey)) {
		t.Fatal("IDKey of an Ed25519 peer")
	}
	_, secp, err := crypto.GenerateSecp256k1Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := peer.IDFromPublicKey(secp)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := IDKey(other); ok {
		t.Fatal("IDKey of a peer ID that holds no Ed25519 key")
	}
}

// Fresh is the not_after window both the guardian and the log check: (t, t + T max + ε].
func TestCertFresh(t *testing.T) {
	const at = 1_000_000
	top := at + int64((MaxEpochLifetime+WallSkew)/time.Second)
	for na, want := range map[int64]bool{at - 1: false, at: false, at + 1: true, top: true, top + 1: false} {
		if (Cert{NotAfter: na}).Fresh(at) != want {
			t.Errorf("not_after %d at %d: want %v", na, at, want)
		}
	}
}

func peerOf(t testing.TB, k ed25519.PrivateKey) peer.ID {
	t.Helper()
	pk, err := crypto.UnmarshalEd25519PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(pk)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEpochEntry(t *testing.T) {
	f := newV2(t)
	now := time.Now().Unix()
	member, outsider := groupKey(1), groupKey(9)
	cert := func(epoch uint64, notAfter int64) []byte {
		return cosign(testBody(t, "acme", epoch, notAfter, member, groupKey(2)), f.guardians, 1, 2, 3)
	}
	refuse := func(name string, key ed25519.PrivateKey, c []byte) {
		t.Helper()
		if _, err := f.log.Add(key, Draft{Kind: KindEpoch, Time: uint64(now), F: [][]byte{c}}); !errors.Is(err, ErrBadEntry) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	refuse("epoch 2 first", member, cert(2, now+3600))
	refuse("proposed by a key outside the group", outsider, cert(1, now+3600))
	refuse("proposed by the CA", f.ca, cert(1, now+3600))
	refuse("already past not_after", member, cert(1, now))
	refuse("past T max", member, cert(1, now+int64((MaxEpochLifetime+WallSkew)/time.Second)+1))
	refuse("2 of 4 guardians", member, cosign(testBody(t, "acme", 1, now+3600, member), f.guardians, 0, 1))
	// Backdated behind the previous entry, an expired certificate would look fresh.
	if _, err := f.log.Add(member, Draft{Kind: KindEpoch, Time: uint64(now - 3600), F: [][]byte{cert(1, now-60)}}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("a backdated entry: got %v", err)
	}
	if f.log.Snapshot().Cert().Epoch != 0 {
		t.Fatal("a refused certificate was installed")
	}

	f.add(t, member, Draft{Kind: KindEpoch, F: [][]byte{cert(1, now+3600)}})
	refuse("epoch 1 again", member, cert(1, now+7200))
	f.add(t, groupKey(2), Draft{Kind: KindEpoch, F: [][]byte{cert(2, now+7200)}})
	if c := f.log.Snapshot().Cert(); c.Epoch != 2 || c.NotAfter != now+7200 || !c.Holds(peerOf(t, member)) {
		t.Fatalf("cert %+v", c)
	}

	// The certificate is part of the log: a restore rebuilds it.
	r := NewLogV2("acme", nil, testMethods)
	if err := r.Restore(f.log.Encode()); err != nil {
		t.Fatal(err)
	}
	if r.Snapshot().Cert().Epoch != 2 {
		t.Fatal("restore lost the certificate")
	}
}

func TestGenesisGuardians(t *testing.T) {
	_, ca, _ := ed25519.GenerateKey(nil)
	caKey, _ := KeyV2(ca)
	_, gpub := p2ptest.Guardians(2)
	_, gpub4 := p2ptest.Guardians(4)
	for name, d := range map[string]Draft{
		"k half n":           {Kind: KindGenesis, Arg: 2, F: [][]byte{caKey, gpub4}},
		"k 1 of 2":           {Kind: KindGenesis, Arg: 1, F: [][]byte{caKey, gpub}},
		"a key twice":        {Kind: KindGenesis, Arg: 2, F: [][]byte{caKey, append(gpub[:keySize:keySize], gpub[:keySize]...)}},
		"no guardians":       {Kind: KindGenesis, Arg: 1, F: [][]byte{caKey, nil}},
		"k 0":                {Kind: KindGenesis, Arg: 0, F: [][]byte{caKey, gpub}},
		"k past n":           {Kind: KindGenesis, Arg: 3, F: [][]byte{caKey, gpub}},
		"a key cut short":    {Kind: KindGenesis, Arg: 1, F: [][]byte{caKey, gpub[:40]}},
		"the c2 form, no F1": {Kind: KindGenesis, F: [][]byte{caKey}},
	} {
		if _, err := NewLogV2("acme", nil, testMethods).Add(ca, d); !errors.Is(err, ErrBadEntry) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := NewLogV2("acme", nil, testMethods).Add(ca, Draft{Kind: KindGenesis, Arg: 2, F: [][]byte{caKey, gpub}}); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkVerifyCert(b *testing.B) {
	g, gpub := p2ptest.Guardians(4)
	c := cosign(testBody(b, "acme", 7, 4102444800, groupKey(1), groupKey(2), groupKey(3)), g, 0, 2, 3)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := VerifyCert(c, "acme", gpub, 3); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCertHolds(b *testing.B) {
	g, gpub := p2ptest.Guardians(1)
	c, err := VerifyCert(cosign(testBody(b, "acme", 7, 4102444800, groupKey(1), groupKey(2), groupKey(3)), g, 0), "acme", gpub, 1)
	if err != nil {
		b.Fatal(err)
	}
	id := peerOf(b, groupKey(3))
	b.ReportAllocs()
	for b.Loop() {
		if !c.Holds(id) {
			b.Fatal("not held")
		}
	}
}
