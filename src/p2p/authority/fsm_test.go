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

// frames signs a genesis, a person, a node admitted for the person and a read grant, and
// returns them in order with the node's ID.
func frames(t *testing.T) ([][]byte, peer.ID) {
	t.Helper()
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caKey, _ := p2p.KeyV2(ca)
	_, pub, _ := crypto.GenerateEd25519Key(rand.Reader)
	id, _ := peer.IDFromPublicKey(pub)
	src := p2p.NewLogV2("acme", nil, methods)
	var out [][]byte
	for _, d := range []p2p.Draft{
		{Kind: p2p.KindGenesis, F: [][]byte{caKey}},
		{Kind: p2p.KindPerson, F: [][]byte{[]byte("ana"), []byte("person")}},
		{Kind: p2p.KindAdmit, F: [][]byte{[]byte(id), []byte("node"), []byte("ana")}},
		{Kind: p2p.KindGrant, Arg: 1, F: [][]byte{[]byte("ana")}},
	} {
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
