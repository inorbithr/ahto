package p2p

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/testwait"
)

const relayAddrA, relayAddrB = "/ip4/203.0.113.7/tcp/4100/p2p/12D3KooWRelayA", "/ip4/203.0.113.8/tcp/4100/p2p/12D3KooWRelayB"

// The hello and the status frame carry the relay addresses; with none, nothing is added.
func TestPhoneHubRelayAddrs(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"p1"}})
	c := mustAttach(t, h, "p1")
	if hello := phoneFrameOf(t, c).GetHello(); len(hello.GetRelayAddrs()) != 0 {
		t.Fatalf("hello with no relay = %v", hello.GetRelayAddrs())
	}
	phoneFrameOf(t, c) // the table
	noFrame(t, c)      // no relay, no status: nothing sent

	h.SetRelayAddrs([]string{relayAddrA}) // a change reaches the connected phone as a status frame
	st := phoneFrameOf(t, c).GetStatus()
	if st.GetStatus() != nil || len(st.GetRelayAddrs()) != 1 || st.GetRelayAddrs()[0] != relayAddrA || st.GetPublisherPeerId() != "gw" {
		t.Fatalf("status after a change = %v", st)
	}
	h.SetRelayAddrs([]string{relayAddrA}) // the same list: nothing
	noFrame(t, c)

	late := mustAttach(t, h, "p1")
	if hello := phoneFrameOf(t, late).GetHello(); len(hello.GetRelayAddrs()) != 1 || hello.GetRelayAddrs()[0] != relayAddrA {
		t.Fatalf("hello = %v", hello.GetRelayAddrs())
	}
	phoneFrameOf(t, late) // the table
	if st := phoneFrameOf(t, late).GetStatus(); len(st.GetRelayAddrs()) != 1 {
		t.Fatalf("a later phone's status = %v", st)
	}

	// The app's status and the relays travel together; clearing the status keeps the relays.
	watchApp(t, h)
	if err := h.PublishStatus(&p2pv1.PhoneStatus{State: "busy", Line: "two agents asking"}); err != nil {
		t.Fatal(err)
	}
	if st := phoneFrameOf(t, c).GetStatus(); st.GetStatus().GetState() != "busy" || len(st.GetRelayAddrs()) != 1 {
		t.Fatalf("status with both = %v", st)
	}
	if err := h.PublishStatus(nil); err != nil {
		t.Fatal(err)
	}
	if st := phoneFrameOf(t, c).GetStatus(); st.GetStatus() != nil || len(st.GetRelayAddrs()) != 1 {
		t.Fatalf("cleared status = %v", st)
	}
	h.SetRelayAddrs([]string{relayAddrB, relayAddrA}) // relays change again
	if st := phoneFrameOf(t, c).GetStatus(); len(st.GetRelayAddrs()) != 2 {
		t.Fatalf("status after a second change = %v", st)
	}
	h.SetRelayAddrs(nil) // no relay left: the phones are told once
	if st := phoneFrameOf(t, c).GetStatus(); st == nil || len(st.GetRelayAddrs()) != 0 || st.GetStatus() != nil {
		t.Fatalf("status with no relay = %v", st)
	}
}

// outsideDialable keeps what a phone on mobile data can dial and nothing else.
func TestOutsideDialable(t *testing.T) {
	for a, want := range map[string]bool{
		"/ip4/203.0.113.7/tcp/4100":             true,
		"/ip4/203.0.113.7/udp/4100/quic-v1":     true,
		"/ip6/2001:db8::1/tcp/4100":             true,
		"/dns4/relay.example.com/tcp/4100":      true,
		"/ip4/127.0.0.1/tcp/4100":               false,
		"/ip6/::1/tcp/4100":                     false,
		"/ip4/169.254.1.2/tcp/4100":             false,
		"/ip6/fe80::1/tcp/4100":                 false,
		"/ip4/10.0.0.5/tcp/4100":                false,
		"/ip4/172.16.9.1/tcp/4100":              false,
		"/ip4/192.168.1.20/tcp/4100":            false,
		"/ip6/fd00::5/tcp/4100":                 false,
		"/ip4/100.64.1.1/tcp/4100":              false, // carrier-grade NAT
		"/ip4/0.0.0.0/tcp/4100":                 false,
		"/dns4/localhost/tcp/4100":              false,
		"/dns4/printer.local/tcp/4100":          false,
		"/ip4/203.0.113.7/tcp/4100/p2p-circuit": false,
	} {
		if got := outsideDialable(ma.StringCast(a)); got != want {
			t.Errorf("outsideDialable(%s) = %v, want %v", a, got, want)
		}
	}
}

// RelayAddrs gives only the relays' own addresses a phone can dial, each ending in /p2p/<id>:
// private ones and a member that is no relay are left out, a configured address stays as set, the
// list is sorted, without duplicates and capped.
func TestPhoneRelayAddrsFilter(t *testing.T) {
	m := newRelayMesh(t, nil)
	nat, relay := m.nat, m.relay.ID()
	ps := nat.h.Peerstore()
	put := func(id peer.ID, addrs ...string) {
		for _, a := range addrs {
			ps.AddAddr(id, ma.StringCast(a), time.Hour)
		}
	}

	// The relay is configured in nat's bootstrap list (a loopback address): kept as the operator set it.
	got := nat.RelayAddrs()
	if want := addr(t, m.relay, "tcp"); len(got) != 1 || got[0] != want {
		t.Fatalf("configured relay = %v, want [%s]", got, want)
	}

	// With nothing configured, only what the peerstore learned counts, and only the public part of it.
	nat.mu.Lock()
	nat.n.Bootstrap = nil
	nat.mu.Unlock()
	ps.ClearAddrs(relay)
	if got := nat.RelayAddrs(); len(got) != 0 {
		t.Fatalf("a relay with no address = %v", got)
	}
	put(relay, "/ip4/127.0.0.1/tcp/4100", "/ip4/10.0.0.5/tcp/4100", "/ip4/192.168.1.20/tcp/4100", "/ip4/169.254.3.3/tcp/4100",
		"/ip4/100.64.0.9/tcp/4100", "/ip4/203.0.113.7/tcp/4100", "/ip4/203.0.113.7/tcp/4100", "/ip4/203.0.113.7/udp/4100/quic-v1",
		"/ip6/2001:db8::1/tcp/4100", "/ip4/198.51.100.9/tcp/4100/p2p-circuit")
	put(m.mem.ID(), "/ip4/203.0.113.50/tcp/4100") // a member that is no relay
	got = nat.RelayAddrs()
	want := []string{"/ip4/203.0.113.7/tcp/4100/p2p/" + relay.String(), "/ip4/203.0.113.7/udp/4100/quic-v1/p2p/" + relay.String(), "/ip6/2001:db8::1/tcp/4100/p2p/" + relay.String()}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("learned addresses = %v, want %v", got, want)
	}

	for i := range 12 { // the cap
		put(relay, fmt.Sprintf("/ip4/198.51.100.%d/tcp/4100", i+1))
	}
	if got := nat.RelayAddrs(); len(got) != phoneMaxRelayAddrs {
		t.Fatalf("%d addresses, want the cap of %d", len(got), phoneMaxRelayAddrs)
	}
}

// A phone that got the field on the LAN reaches the gateway through the relay afterwards, with no
// other address of it: the circuit is built from the relay address in the hello (RFC 0051).
func TestPhoneReachesGatewayThroughRelayFromHello(t *testing.T) {
	m := newRelayMesh(t, nil)
	link := NewPhoneLink([]*Node{m.nat}) // the gateway is the node behind the relay; kid is the phone
	hub := link.Hub("acme")
	watchApp(t, hub)
	publish(t, hub, &p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{m.kid.ID().String()}})
	testwait.Eventually(t, "nat holds a reservation", m.reserved)

	// On the LAN: nat's own listen address.
	lan := peer.AddrInfo{ID: m.nat.ID(), Addrs: m.nat.Self().Listen} // not the announced one: nothing listens there
	ctx, cancel := ctxTimeout(t, 10*time.Second)
	defer cancel()
	s, err := DialPhone(ctx, m.kid.h, "acme", lan, "install-1", 0, DialPhoneOpts{})
	if err != nil {
		t.Fatal(err)
	}
	relays := s.Hello().GetRelayAddrs()
	_ = s.Close()
	if len(relays) != 1 {
		t.Fatalf("hello relay_addrs = %v", relays)
	}

	// Away from home: the gateway's LAN address does not answer, there is no LAN connection and no
	// LAN address. Without the closed listener a dial that identify's re-added address started before
	// the clear below could finish as a direct connection, and the stream would take it over the circuit.
	nw := m.nat.h.Network()
	closer, ok := nw.(interface{ ListenClose(...ma.Multiaddr) })
	if !ok {
		t.Fatalf("%T cannot close its listeners", nw)
	}
	var homeAddrs []ma.Multiaddr // the circuit listeners stay: they are the way home that is left
	for _, a := range nw.ListenAddresses() {
		if _, err := a.ValueForProtocol(ma.P_CIRCUIT); err != nil {
			homeAddrs = append(homeAddrs, a)
		}
	}
	closer.ListenClose(homeAddrs...)
	_ = m.kid.h.Network().ClosePeer(m.nat.ID())
	m.kid.h.Peerstore().ClearAddrs(m.nat.ID())
	circuit, err := ma.NewMultiaddr(relays[0] + "/p2p-circuit/p2p/" + m.nat.ID().String())
	if err != nil {
		t.Fatal(err)
	}
	// Hold the circuit address for longer than a dial does. When the connection closes, libp2p's
	// identify handler runs in the background: it re-adds the addresses it saw before the clear above
	// and then drops every address with the temporary TTL, which is what the dial would give this one.
	// A handler that ran after this point left only the announced address nobody listens on.
	m.kid.h.Peerstore().AddAddr(m.nat.ID(), circuit, time.Hour)
	ctx2, cancel2 := ctxTimeout(t, 10*time.Second)
	defer cancel2()
	s2, err := DialPhone(ctx2, m.kid.h, "acme", peer.AddrInfo{ID: m.nat.ID(), Addrs: []ma.Multiaddr{circuit}}, "install-1", 0, DialPhoneOpts{})
	if err != nil {
		t.Fatalf("the phone did not reach the gateway through the relay: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if !s2.Relayed() {
		t.Fatal("the second session was not relayed")
	}
}

// BenchmarkPhoneStatusFrameRelays is BenchmarkPhoneStatusFrame with the most relay addresses a phone is given.
func BenchmarkPhoneStatusFrameRelays(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	var addrs []string
	for i := range phoneMaxRelayAddrs {
		addrs = append(addrs, fmt.Sprintf("/ip4/203.0.113.%d/tcp/4100/p2p/12D3KooWRelay%d", i+1, i))
	}
	h.relayAddrs = addrs
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}}); err != nil {
		b.Fatal(err)
	}
	h.watch = &phoneWatcher{ch: make(chan *p2pv1.WatchLinkResponse, phoneWatchQueue), taken: make(chan struct{})}
	c, err := h.Attach("phone", "phone", "ios", false, 0)
	if err != nil {
		b.Fatal(err)
	}
	for len(c.out) > 0 {
		<-c.out
	}
	st := [2]*p2pv1.PhoneStatus{{State: "busy", Line: "two agents asking"}, {State: "busy", Line: "three agents asking"}}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if err := h.PublishStatus(st[i&1]); err != nil {
			b.Fatal(err)
		}
		<-c.out
	}
}

// RelayAddrs is the one list the phone link and the mobile app read: nil before the host is made,
// and the relay a log sync taught the node (a mesh member that was never configured with it) after.
func TestRelayAddrsExported(t *testing.T) {
	if got := (&Node{}).RelayAddrs(); got != nil {
		t.Fatalf("before the host is made: %v, want nil", got)
	}
	m := newRelayMesh(t, nil)
	m.mem.mu.Lock()
	m.mem.n.Bootstrap = nil // no configured address: the relay is known from the log and the peerstore
	m.mem.mu.Unlock()
	m.mem.h.Peerstore().AddAddr(m.relay.ID(), ma.StringCast("/ip4/203.0.113.7/tcp/4100"), time.Hour)
	want := "/ip4/203.0.113.7/tcp/4100/p2p/" + m.relay.ID().String()
	if got := m.mem.RelayAddrs(); len(got) != 1 || got[0] != want {
		t.Fatalf("RelayAddrs = %v, want [%s]", got, want)
	}
}

// SetRelayAddrs logs one line per change, with counts and never the addresses.
func TestPhoneHubRelayAddrsLog(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	h := NewPhoneHub("acme", "gw")
	h.setRelayAddrsCounted(nil, 1, 1) // empty, but why: logged once
	h.setRelayAddrsCounted(nil, 1, 1)
	h.SetRelayAddrs([]string{relayAddrA})
	h.SetRelayAddrs([]string{relayAddrA}) // equal: silent
	got := out.String()
	if n := strings.Count(got, "p2p: phone relay addresses"); n != 2 {
		t.Fatalf("%d lines, want 2:\n%s", n, got)
	}
	for _, want := range []string{"network=acme", "count=0", "before=0", "relays=1", "skipped=1", "count=1"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "203.0.113") || strings.Contains(got, "RelayA") {
		t.Fatalf("an address was logged:\n%s", got)
	}
}
