package p2p

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func inTable(nd *Node, id peer.ID) bool {
	return slices.Contains(nd.dht.RoutingTable().ListPeers(), id)
}

// Members find each other through the network's private DHT: C knows only the bootstrap
// node A and is never given B's address, yet finds B and connects to it directly.
func TestDHTFindsMembers(t *testing.T) {
	key, ca, l := testCA(t)
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeServer), testSettings(t, ModeClient)
	a, b, c := keyFor(t, sa), keyFor(t, sb), keyFor(t, sc)
	admit(t, l, key, a, "bootstrap")
	admit(t, l, key, b, "server-b")
	admit(t, l, key, c, "laptop-c")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "tcp")}

	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a holds b in its routing table", func() bool { return inTable(na, b) })

	nc := start(t, sc, onA)
	if len(nc.h.Peerstore().Addrs(b)) != 0 {
		t.Fatal("c knew b's address before it asked")
	}
	if err := nc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "c fetches the log", func() bool { return nc.Log().Len() == l.Len() })

	ctx := t.Context()
	var ai peer.AddrInfo
	eventually(t, "c finds b through the dht", func() bool {
		var err error
		ai, err = nc.FindPeer(ctx, b)
		return err == nil && len(ai.Addrs) > 0
	})
	if ai.ID != b {
		t.Fatalf("found %s, want %s", ai.ID, b)
	}
	// Start looks every live member up the same way, so C ends up connected to B.
	eventually(t, "c connects to b directly", func() bool { return connected(nc, b) })
	if nc.Self().Routing == 0 || na.Self().Routing == 0 {
		t.Errorf("routing tables: c %d, a %d", nc.Self().Routing, na.Self().Routing)
	}
}

// A stranger never enters the routing table, a revoked member leaves it, and a node of
// another network, though its keys are valid here, gets no DHT answer.
func TestDHTAdmission(t *testing.T) {
	key, ca, l := testCA(t)
	sa, sb, sx, so := testSettings(t, ModeServer), testSettings(t, ModeServer), testSettings(t, ModeServer), testSettings(t, ModeServer)
	a, b, x, o := keyFor(t, sa), keyFor(t, sb), keyFor(t, sx), keyFor(t, so)
	admit(t, l, key, a, "bootstrap")
	admit(t, l, key, b, "server-b")
	admit(t, l, key, o, "other-net")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "tcp")}

	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a holds b", func() bool { return inTable(na, b) })

	// X holds valid keys but is no member: A refuses it and the table stays without it.
	if err := start(t, sx, onA).Start(t.Context()); err == nil {
		t.Error("a stranger got in")
	}
	if inTable(na, x) {
		t.Error("a stranger is in the routing table")
	}

	// O is a member, but its DHT is another network's: it connects, yet shares no DHT
	// protocol with A, so nothing is exchanged either way.
	other := Network{ID: "other", KeyFile: "acme.key", Bootstrap: onA.Bootstrap, Peers: []Peer{{ID: a.String()}, {ID: b.String()}}}
	no := start(t, so, other)
	if err := no.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := no.FindPeer(t.Context(), b); err == nil {
		t.Error("a node of another network got a dht answer")
	}
	if no.RoutingTableSize() != 0 || inTable(na, o) {
		t.Errorf("tables mixed: other %d, a holds o %v", no.RoutingTableSize(), inTable(na, o))
	}
	for _, p := range na.Host().Mux().Protocols() {
		if strings.Contains(string(p), "/ahto/other/") {
			t.Errorf("a speaks %s", p)
		}
	}

	// Revoking B drops it from A's table, not only from its connections.
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if _, err := na.ReloadLog(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "b leaves a's routing table", func() bool { return !inTable(na, b) })
	time.Sleep(200 * time.Millisecond)
	if inTable(na, b) {
		t.Error("b came back into the routing table")
	}
}

// With dht: false the node starts no DHT: it speaks no DHT protocol and FindPeer says so.
func TestDHTOff(t *testing.T) {
	s := testSettings(t, ModeServer)
	s.DHT = off()
	keyFor(t, s)
	nd := start(t, s, Network{ID: "acme"})
	if nd.dht != nil || nd.RoutingTableSize() != 0 || nd.Self().Routing != 0 {
		t.Error("a dht is running")
	}
	if _, err := nd.FindPeer(t.Context(), randomID(t)); err == nil {
		t.Error("FindPeer worked with the dht off")
	}
	for _, p := range nd.Host().Mux().Protocols() {
		if strings.Contains(string(p), "kad") {
			t.Errorf("speaks %s", p)
		}
	}
	on := testSettings(t, ModeServer)
	if on.DHT == nil || !*on.DHT {
		t.Error("dht is not on by default")
	}
}
