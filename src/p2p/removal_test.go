package p2p

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/testwait"
	"github.com/libp2p/go-libp2p/core/peer"
)

// OnChange is a list: each hook runs after every publish, in the order added, and a remover
// takes only its own hook away (RFC 0059, D5).
func TestOnChangeIsAList(t *testing.T) {
	f := newV2(t)
	var order []int
	rm1 := f.log.OnChange(func() { order = append(order, 1) })
	rm2 := f.log.OnChange(func() { order = append(order, 2) })
	f.log.OnChange(nil) // ignored
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("hooks ran %v, want [1 2]", order)
	}
	rm1()
	order = nil
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p2"), []byte("Bo")}})
	if len(order) != 1 || order[0] != 2 {
		t.Fatalf("after removing the first, hooks ran %v, want [2]", order)
	}
	rm2()
	rm2() // twice is harmless
	order = nil
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p3"), []byte("Cy")}})
	if len(order) != 0 {
		t.Fatalf("a removed hook ran: %v", order)
	}
}

// A node that follows a log takes one hook: following another takes the first away.
func TestFollowReplacesItsHook(t *testing.T) {
	s := testSettings(t, ModeServer)
	keyFor(t, s)
	nd := start(t, s, Network{ID: "acme"})
	a, b := newV2(t), newV2(t)
	nd.Follow(a.log)
	nd.Follow(b.log)
	if p := a.log.changed.Load(); p != nil && len(*p) != 0 {
		t.Fatalf("the log the node stopped following still holds %d hooks", len(*p))
	}
	if p := b.log.changed.Load(); p == nil || len(*p) != 1 {
		t.Fatal("the log the node follows holds no hook")
	}
}

// A removal ack travels the removal stream, signed by the sender's node key, and is taken only
// from a peer the log names live. The send and receive time of 100 acks is measured: one clock,
// the same machine, no network (RFC 0059, section 7, the "ack back" part of the budget).
func TestRemovalAck(t *testing.T) {
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeClient)
	b := keyFor(t, sb)
	keyFor(t, sa)
	a := start(t, sa, Network{ID: "acme"})
	f := newV2(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	adm := f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(b), []byte("laptop"), []byte("p1")}})
	a.Follow(f.log)
	type got struct {
		from peer.ID
		ack  RemovalAck
	}
	acks := make(chan got, 128)
	a.OnRemovalAck(func(from peer.ID, ack RemovalAck) { acks <- got{from, ack} })

	nb := start(t, sb, Network{ID: "acme", Bootstrap: []string{addr(t, a, "tcp")}})
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "b is connected", func() bool { return connected(a, b) })

	var lat []time.Duration
	for i := range 100 {
		want := RemovalAck{ID: [32]byte{byte(i)}, Head: [32]byte{9}, AppliedMs: 1000 + int64(i), CutMs: 1010 + int64(i), LocalMs: 10}
		t0 := time.Now()
		if err := nb.SendRemovalAck(context.Background(), a.ID(), want); err != nil {
			t.Fatal(err)
		}
		select {
		case g := <-acks:
			lat = append(lat, time.Since(t0))
			if g.from != nb.ID() || g.ack != want {
				t.Fatalf("ack %d: from %v %+v, want %v %+v", i, g.from, g.ack, nb.ID(), want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("ack %d did not arrive", i)
		}
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	t.Logf("removal ack, send to receive, 100 runs: p50 %v p95 %v max %v", lat[49], lat[94], lat[99])
	if lat[94] > 300*time.Millisecond {
		t.Fatalf("p95 of the ack back is %v, the budget is 300ms", lat[94])
	}

	// A peer the log revokes is not heard: its ack is dropped.
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(b), hashOf(adm)}})
	testwait.Eventually(t, "a drops b", func() bool { return !connected(a, b) })
	_ = nb.SendRemovalAck(context.Background(), a.ID(), RemovalAck{ID: [32]byte{200}})
	select {
	case g := <-acks:
		t.Fatalf("an ack from a revoked peer was taken: %+v", g)
	case <-time.After(300 * time.Millisecond):
	}
}
