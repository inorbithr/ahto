package authority

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"testing"

	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/0x19/ahto/src/p2p"
)

var methods = map[string]p2p.RoleSet{"read": 1}

// guardianKeys are the 4 guardians every test network's genesis names, 3 of them to sign.
var guardians, guardianKeys = testGuardians(4)

// testGuardians is n guardian keys from fixed seeds and their public keys back to back.
func testGuardians(n int) ([]ed25519.PrivateKey, []byte) {
	var keys []ed25519.PrivateKey
	var pub []byte
	for i := range n {
		k := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{byte(i + 1)}, ed25519.SeedSize))
		keys, pub = append(keys, k), append(pub, k.Public().(ed25519.PublicKey)...)
	}
	return keys, pub
}

// founded is a log holding only a genesis by ca naming the guardian keys, k of them to
// sign, written by Found as a network's founding is.
func founded(tb testing.TB, ca ed25519.PrivateKey, keys []byte, k uint64) *p2p.LogV2 {
	tb.Helper()
	l := p2p.NewLogV2("acme", nil, methods)
	if err := Found(l, Founding{CA: ca, Guardians: keys, K: k}); err != nil {
		tb.Fatal(err)
	}
	return l
}

// cert is a certificate of epoch, lasting until notAfter, whose group is ms, signed by
// guardians 0 to 2.
func cert(tb testing.TB, epoch uint64, notAfter int64, ms ...*member) []byte {
	return certBy(tb, guardians[:3], epoch, notAfter, ms...)
}

// certBy is cert signed by signers, the genesis's first guardians in order.
func certBy(tb testing.TB, signers []ed25519.PrivateKey, epoch uint64, notAfter int64, ms ...*member) []byte {
	tb.Helper()
	keys := make([]ed25519.PrivateKey, len(ms))
	for i, m := range ms {
		keys[i] = nodeKey(tb, m)
	}
	body := certBody(tb, "acme", epoch, notAfter, keys...)
	sigs := make([][]byte, len(signers))
	for i, g := range signers {
		sigs[i] = ed25519.Sign(g, body)
	}
	return p2p.SignedCert(body, sigs)
}

// nodeKey is m's libp2p key as an Ed25519 key.
func nodeKey(tb testing.TB, m *member) ed25519.PrivateKey {
	tb.Helper()
	key, err := hostKey(m.nd.Host())
	if err != nil {
		tb.Fatalf("node key: %v", err)
	}
	return key
}

// frames signs a genesis, a person, a node admitted for the person, a read grant and then
// extra, and returns them in order with the node's ID.
func frames(t testing.TB, extra ...p2p.Draft) ([][]byte, peer.ID) {
	t.Helper()
	return framesOf(t, guardianKeys, 3, extra...)
}

// framesOf is frames under a genesis naming the guardian keys, k of them to sign.
func framesOf(t testing.TB, keys []byte, k uint64, extra ...p2p.Draft) ([][]byte, peer.ID) {
	t.Helper()
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, pub, _ := crypto.GenerateEd25519Key(rand.Reader)
	id, _ := peer.IDFromPublicKey(pub)
	src := founded(t, ca, keys, k)
	out := src.Since(0)
	for _, d := range append([]p2p.Draft{
		{Kind: p2p.KindPerson, F: [][]byte{[]byte("ana"), []byte("person")}},
		{Kind: p2p.KindAdmit, F: [][]byte{[]byte(id), []byte("node"), []byte("ana")}},
		{Kind: p2p.KindGrant, Arg: 1, F: [][]byte{[]byte("ana"), nil}},
	}, extra...) {
		raw, err := src.Add(ca, d)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, raw)
	}
	return out, id
}

func sameLog(t *testing.T, got, want *p2p.LogV2) {
	t.Helper()
	if got.Len() != want.Len() || got.Head() != want.Head() || !bytes.Equal(got.Encode(), want.Encode()) {
		t.Fatalf("logs differ: %d entries, want %d", got.Len(), want.Len())
	}
}

func TestFSMApply(t *testing.T) {
	fr, id := frames(t)
	fsm := FSM{Log: p2p.NewLogV2("acme", nil, methods)}
	for i, f := range fr {
		if fsm.Log.Authorize(id, "read") {
			t.Fatalf("authorized before the grant, at %d", i)
		}
		if r := fsm.Apply(&raft.Log{Index: uint64(i + 1), Data: f}); r != nil {
			t.Fatalf("apply %d: %v", i, r)
		}
	}
	if !fsm.Log.Authorize(id, "read") {
		t.Fatal("the granted node is denied")
	}
	if r := fsm.Apply(&raft.Log{Data: fr[1]}); r != nil {
		t.Fatalf("a held entry: %v", r)
	}
	if r := fsm.Apply(&raft.Log{Data: []byte("junk")}); r == nil {
		t.Fatal("junk applied")
	}
}

func TestFSMSnapshotRestore(t *testing.T) {
	fr, id := frames(t)
	a := FSM{Log: p2p.NewLogV2("acme", nil, methods)}
	for _, f := range fr {
		a.Apply(&raft.Log{Data: f})
	}
	snaps, err := OpenSnapshots(openRoot(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := a.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	sink, _ := snaps.Create(1, 4, 1, raft.Configuration{}, 0, nil)
	if err := snap.Persist(sink); err != nil {
		t.Fatal(err)
	}
	snap.Release()

	b := FSM{Log: p2p.NewLogV2("acme", nil, methods)}
	b.Apply(&raft.Log{Data: fr[0]}) // a restore replaces what was there
	_, rc, err := snaps.Open(sinkID(t, snaps))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Restore(rc); err != nil {
		t.Fatal(err)
	}
	sameLog(t, b.Log, a.Log)
	if !b.Log.Authorize(id, "read") {
		t.Fatal("the restored log denies the granted node")
	}
	if err := b.Restore(io.NopCloser(bytes.NewReader([]byte{0, 0, 0, 3, 1}))); err == nil {
		t.Fatal("a torn snapshot restored")
	}
	sameLog(t, b.Log, a.Log)
}

func sinkID(t *testing.T, s *Snapshots) string {
	t.Helper()
	list, err := s.List()
	if err != nil || len(list) == 0 {
		t.Fatalf("no snapshot: %v", err)
	}
	return list[0].ID
}
