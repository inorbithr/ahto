package p2p

import (
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// A v2 admit that holds bootstrap, relay and member together (what a public relay node
// needs, and what AdmitWorkload writes for several roles) is a relay candidate and a member
// node; the same bits with client are neither.
func TestRelaysSeveralRoles(t *testing.T) {
	f := newV2(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	all := 1 | uint64(roleBit(RoleBootstrap)) | uint64(roleBit(RoleRelay))
	edge, plain := randomID(t), randomID(t)
	f.add(t, f.admin, Draft{Kind: KindAdmit, Arg: all, F: [][]byte{[]byte(edge), []byte("edge"), nil}})
	f.add(t, f.admin, Draft{Kind: KindAdmit, Arg: 1, F: [][]byte{[]byte(plain), []byte("plain"), nil}})
	p := NewPolicy(randomID(t), Network{ID: "acme"}, nil)
	p.v2 = f.log
	if got := p.relays(); !slices.Equal(got, []peer.ID{edge}) {
		t.Fatalf("relays = %v, want only %s", got, edge)
	}
	now := time.Now()
	if !p.memberNode(edge, now) || !p.memberNode(plain, now) {
		t.Fatal("a node holding member with other roles is a member node")
	}
}
