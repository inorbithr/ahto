package p2p

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/host/autorelay"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	circuitv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	relayv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/rs/zerolog"
	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/testwait"
)

const echoProto protocol.ID = "/ahto/test/echo"

// relayMesh is a members network of four in-process nodes on loopback: relay (relay role,
// the hop started with `always`), nat (member, relay client, its reachability forced
// private as a node behind a router has it), mem (a member that dials through relays), and
// kid (a member with the client role). stranger is pinned in the relay's bootstrap list, so
// the gater lets it connect, but no log names it.
type relayMesh struct {
	key                         crypto.PrivKey
	ca                          string
	log                         *Log
	relay, nat, mem, kid, outsd *Node
	crowd                       []*Node
}

func tcpOnly(s *Settings) { s.Listen = []string{"/ip4/127.0.0.1/tcp/0"} }

// newRelayMesh starts the mesh. tune changes the relay's settings before it starts.
func newRelayMesh(t *testing.T, tune func(*Settings)) *relayMesh { return newRelayMeshN(t, tune, 0) }

// newRelayMeshN also starts crowd more member clients, for a run with many circuits.
func newRelayMeshN(t *testing.T, tune func(*Settings), crowd int) *relayMesh {
	return newRelayMeshNAT(t, tune, crowd, func(*Settings) {}, libp2p.ForceReachabilityPrivate())
}

// newRelayMeshNAT starts the mesh with natTune applied to the NAT node's settings and
// natOpts as its extra libp2p options (the other tests force it private to skip AutoNAT).
func newRelayMeshNAT(t *testing.T, tune func(*Settings), crowd int, natTune func(*Settings), natOpts ...libp2p.Option) *relayMesh {
	return newRelayMeshRoles(t, tune, crowd, natTune, []string{RoleMember, RoleBootstrap, RoleRelay}, natOpts...)
}

// newRelayMeshRoles is newRelayMeshNAT with the roles the log gives the relay node.
func newRelayMeshRoles(t *testing.T, tune func(*Settings), crowd int, natTune func(*Settings), relayRoles []string, natOpts ...libp2p.Option) *relayMesh {
	t.Helper()
	key, ca, l := testMeshCA(t)
	sr, sn := testSettings(t, ModeServer), testSettings(t, ModeServer)
	for _, s := range []*Settings{&sr, &sn} {
		tcpOnly(s)
	}
	// nat announces an address nobody can dial, so members reach it only through the relay;
	// the other three are clients, which dial out and never listen, as a phone does.
	sn.Announce = []string{"/ip4/127.0.0.1/tcp/1"}
	sm, sk, so := testSettings(t, ModeClient), testSettings(t, ModeClient), testSettings(t, ModeClient)
	rid, nid, mid, kid, oid := keyFor(t, sr), keyFor(t, sn), keyFor(t, sm), keyFor(t, sk), keyFor(t, so)
	for id, roles := range map[peer.ID][]string{rid: relayRoles, nid: {RoleMember}, mid: {RoleMember}, kid: {RoleMember, RoleClient}} {
		if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: id.String()[:8], Roles: roles}); err != nil {
			t.Fatal(err)
		}
	}
	var sc []Settings
	for range crowd {
		c := testSettings(t, ModeClient)
		sc = append(sc, c)
		if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: keyFor(t, c).String(), Name: "crowd", Roles: []string{RoleMember}}); err != nil {
			t.Fatal(err)
		}
	}
	net := Network{ID: "acme", CA: ca}
	for _, s := range append([]Settings{sr, sn, sm, sk, so}, sc...) {
		if err := l.Save(s.LogPath(net)); err != nil {
			t.Fatal(err)
		}
	}
	sr.NAT.RelayService = RelayAlways
	sr.NAT.RelayLimits = RelayLimits{MemberSession: true}
	if tune != nil {
		tune(&sr)
	}
	// The stranger is on the relay's bootstrap pin without a log entry.
	netR := net
	netR.Bootstrap = []string{"/ip4/127.0.0.1/tcp/1/p2p/" + oid.String()}
	m := &relayMesh{key: key, ca: ca, log: l}
	m.relay = start(t, sr, netR)
	onR := net
	onR.Bootstrap = []string{addr(t, m.relay, "tcp")}
	for _, s := range []*Settings{&sn, &sm, &sk, &so} {
		s.NAT.AutoNAT, s.NAT.RelayClient = new(true), true
	}
	natTune(&sn)
	m.nat = startOpts(t, sn, onR, natOpts...)
	m.mem = start(t, sm, onR)
	m.kid = start(t, sk, onR)
	m.outsd = start(t, so, onR)
	for _, c := range sc {
		c.NAT.AutoNAT, c.NAT.RelayClient = new(true), true
		m.crowd = append(m.crowd, start(t, c, onR))
	}
	for _, n := range append([]*Node{m.nat, m.mem, m.kid, m.outsd}, m.crowd...) {
		if err := n.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// startOpts is start with extra libp2p options.
func startOpts(t *testing.T, s Settings, n Network, extra ...libp2p.Option) *Node {
	t.Helper()
	s.Networks = []Network{n}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	nd, err := New(s, s.Networks[0], extra...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nd.Close() })
	return nd
}

// circuit is the address that reaches nat through the relay.
func (m *relayMesh) circuit(t *testing.T) peer.AddrInfo {
	t.Helper()
	ra := ma.StringCast(addr(t, m.relay, "tcp") + "/p2p-circuit/p2p/" + m.nat.ID().String())
	return peer.AddrInfo{ID: m.nat.ID(), Addrs: []ma.Multiaddr{ra}}
}

func (m *relayMesh) reserved() bool { return m.relay.RelayStats().Reservations == 1 }

// relaySource replaces the node's AutoRelay peer source with one the test can switch off (src
// holds nil), and sets how often AutoRelay asks it. The candidate age is set to the same: it is
// what keeps AutoRelay's timer firing when a request outlasts the interval (its schedule
// otherwise waits up to a minute). Extra options are applied after the node's own, whose first
// is the peer source; if that changes, libp2p refuses a second one.
func relaySource(src *atomic.Pointer[Node], every time.Duration) libp2p.Option {
	return func(c *libp2p.Config) error {
		peers := autorelay.WithPeerSource(func(ctx context.Context, num int) <-chan peer.AddrInfo {
			if nd := src.Load(); nd != nil {
				return nd.relayPeers(ctx, num)
			}
			none := make(chan peer.AddrInfo)
			close(none)
			return none
		})
		c.AutoRelayOpts = append(append([]autorelay.Option{peers}, c.AutoRelayOpts[1:]...), autorelay.WithMinInterval(every), autorelay.WithMaxCandidateAge(every))
		return nil
	}
}

func echo(m *Node) {
	m.h.SetStreamHandler(echoProto, func(s network.Stream) {
		defer func() { _ = s.Close() }()
		_, _ = io.Copy(s, s)
	})
}

// A node that is not publicly reachable keeps a reservation on the network's relay (a live
// member with the relay role, found in the log), another member dials it through the
// circuit, and the membership sync runs over it: a stream without the limited-connection
// option fails with ErrLimitedConn, which ahto's own streams set.
func TestRelayClientReservesAndMemberDials(t *testing.T) {
	m := newRelayMesh(t, nil)
	testwait.Eventually(t, "nat holds a reservation on the relay", m.reserved)
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatalf("a member could not dial nat through the relay: %v", err)
	}
	var limited bool
	for _, c := range m.mem.h.Network().ConnsToPeer(m.nat.ID()) {
		limited = limited || c.Stat().Limited
	}
	if !limited {
		t.Fatal("the connection to nat is not a relayed (limited) one")
	}
	short, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	if _, err := m.mem.h.NewStream(short, m.nat.ID(), Proto("acme", "members")); err == nil {
		t.Fatal("a stream without the limited-connection option opened over a circuit")
	}
	if _, _, err := m.mem.Sync(t.Context(), m.nat.ID()); err != nil {
		t.Fatalf("membership sync over the circuit: %v", err)
	}
}

// The relay link drops after the node is running (a router reset, a relay restart that keeps
// its address): the relay forgets the reservation with the connection, and the node must get a
// new one without a restart (issue 1904). The dial loop is driven the way an expire tick does
// it, with a short bootstrap backoff; AutoRelay does its own re-reservation.
//
// Both waits are on nat's own view as well as the relay's: the relay counts a reservation
// before nat has read the answer, and a link closed in that gap is a failed request, which
// AutoRelay retries only after its one minute backoff. AutoRelay asks for relays every
// 200ms here (10s in a node, as long as a wait), and is given none while the link is down.
func TestRelayReservationRenewedAfterLinkDrops(t *testing.T) {
	var src atomic.Pointer[Node] // whose relays AutoRelay is given; nil is none
	m := newRelayMeshNAT(t, nil, 0, func(*Settings) {}, libp2p.ForceReachabilityPrivate(), relaySource(&src, 200*time.Millisecond))
	m.nat.mu.Lock()
	m.nat.bootMin = 10 * time.Millisecond // the running dial loop reads it under mu
	m.nat.mu.Unlock()
	held := func() bool { return m.reserved() && len(m.nat.heldRelays()) == 1 }
	src.Store(m.nat)
	testwait.Eventually(t, "nat holds a reservation on the relay", held)
	src.Store(nil)
	for _, c := range m.nat.h.Network().ConnsToPeer(m.relay.ID()) {
		_ = c.Close()
	}
	testwait.Eventually(t, "the relay drops the reservation with the link", func() bool { return m.relay.RelayStats().Reservations == 0 })
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err == nil {
		t.Fatal("nat was still reachable through the relay after its link dropped")
	}

	src.Store(m.nat)
	testwait.Eventually(t, "nat reserves on the relay again, with no restart", func() bool {
		m.nat.goDialMembers() // what each expire tick does
		return held()
	})
	// The refused dial above is in the swarm's dial backoff (5s); this one stands alone.
	m.mem.h.Network().(*swarm.Swarm).Backoff().Clear(m.nat.ID())
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatalf("a member could not dial nat through the new reservation: %v", err)
	}
}

// A non-member is refused a reservation and a circuit. The stranger connects (the relay's
// bootstrap pin lets it), so the refusal is the relay ACL's; a member with the client role
// may dial but not reserve.
func TestRelayRefusesNonMembers(t *testing.T) {
	m := newRelayMesh(t, nil)
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	relay := peer.AddrInfo{ID: m.relay.ID(), Addrs: m.relay.h.Addrs()}
	if _, err := circuitv2.Reserve(t.Context(), m.outsd.h, relay); err == nil {
		t.Fatal("a peer no log names got a reservation")
	}
	if _, err := circuitv2.Reserve(t.Context(), m.kid.h, relay); err == nil {
		t.Fatal("a member with the client role got a reservation")
	}
	if err := m.outsd.h.Connect(t.Context(), m.circuit(t)); err == nil {
		t.Fatal("a peer no log names was given a circuit to a member")
	}
	if err := m.kid.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatalf("a client member could not dial through the relay: %v", err)
	}
	if got := m.relay.RelayStats().Reservations; got != 1 {
		t.Fatalf("%d reservations, want only nat's", got)
	}
}

// The limits bite: a circuit carries at most the bytes setting each way and lives at most
// the duration setting.
func TestRelayLimitsEnforced(t *testing.T) {
	m := newRelayMesh(t, func(s *Settings) {
		s.NAT.RelayLimits.Bytes, s.NAT.RelayLimits.Duration = 4096, 1500*time.Millisecond
	})
	echo(m.nat)
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatal(err)
	}
	open := func() network.Stream {
		s, err := m.mem.h.NewStream(m.mem.streamCtx(t.Context(), "members"), m.nat.ID(), echoProto)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	_ = s.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = s.Write(make([]byte, 64<<10))
	_ = s.CloseWrite()
	got, _ := io.Copy(io.Discard, s)
	if got > 4096 {
		t.Fatalf("%d bytes came back through a circuit limited to 4096", got)
	}

	// Hold the circuit address for longer than a dial does. When the limited connection ends,
	// libp2p's identify handler runs in the background and drops every address with the
	// temporary TTL, which is what Connect gives this one (the cause of #1883, Study 0128):
	// a handler that ran after the dial's AddAddrs left only nat's announced address, which
	// nobody listens on.
	circuit := m.circuit(t)
	m.mem.h.Peerstore().AddAddrs(m.nat.ID(), circuit.Addrs, time.Hour)
	if err := m.mem.h.Connect(t.Context(), circuit); err != nil {
		t.Fatal(err)
	}
	s = open()
	_ = s.SetDeadline(time.Now().Add(10 * time.Second))
	time.Sleep(2 * time.Second)
	_, werr := s.Write([]byte("late"))
	if _, rerr := s.Read(make([]byte, 4)); werr == nil && rerr == nil {
		t.Fatal("a circuit past its duration still carries data")
	}
}

// Revoking a member closes its reservation and its circuits at once, and nobody can use
// them again.
func TestRelayCleansUpOnRevoke(t *testing.T) {
	m := newRelayMesh(t, nil)
	echo(m.nat)
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatal(err)
	}
	s, err := m.mem.h.NewStream(m.mem.streamCtx(t.Context(), "members"), m.nat.ID(), echoProto)
	if err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a circuit is open", func() bool { return m.relay.RelayStats().Circuits == 1 })

	if _, err := m.log.Add(m.key, Entry{Action: ActRevoke, Peer: m.nat.ID().String()}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.relay.log.Merge(m.log.Since(0)); err != nil {
		t.Fatal(err)
	}
	m.relay.enforce()
	testwait.Eventually(t, "the reservation and the circuit are gone", func() bool {
		st := m.relay.RelayStats()
		return st.Reservations == 0 && st.Circuits == 0
	})
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := s.Write([]byte("x")); err == nil {
		if _, err = s.Read(make([]byte, 1)); err == nil {
			t.Fatal("a revoked member's circuit still carries data")
		}
	}
	for _, n := range []*Node{m.mem, m.outsd} {
		if err := n.h.Connect(t.Context(), m.circuit(t)); err == nil {
			t.Fatal("a circuit to a revoked member was opened")
		}
	}
}

// With every relay setting off, the node behaves as before: no hop, no relay client, no
// limited-connection streams, no access check, the library's defaults.
func TestRelayOffByDefault(t *testing.T) {
	var s Settings
	s.Networks = []Network{{ID: "acme"}}
	s.SetDefaults()
	if s.NAT.RelayService != RelayOff || s.NAT.RelayClient || s.NAT.RelayLimits != (RelayLimits{}) {
		t.Fatalf("relay settings are on by default: %+v", s.NAT)
	}
	n := startOpts(t, withKey(t, testSettings(t, ModeServer)), Network{ID: "acme"})
	if n.relay != nil || n.relayed {
		t.Fatal("a default node runs a relay or marks its streams")
	}
	ctx := t.Context()
	if n.streamCtx(ctx, "members") != ctx {
		t.Fatal("a default node changes its stream context")
	}
	if slicesContains(n.h.Mux().Protocols(), "/libp2p/circuit/relay/0.2.0/hop") {
		t.Fatal("a default node serves the relay hop")
	}
	// relay_service: true keeps libp2p's own gate: no hop until AutoNAT says public.
	on := withKey(t, testSettings(t, ModeServer))
	on.NAT.RelayService = RelayOn
	if n := startOpts(t, on, Network{ID: "acme"}); n.relay != nil || slicesContains(n.h.Mux().Protocols(), "/libp2p/circuit/relay/0.2.0/hop") {
		t.Fatal("relay_service: true started the hop with no AutoNAT result")
	}
	if len(relayOptions(RelayLimits{}, nil, &relayStats{})) != 1 {
		t.Fatal("limits and the access check apply with member_session off")
	}
}

func slicesContains(ps []protocol.ID, p protocol.ID) bool {
	for _, q := range ps {
		if q == p {
			return true
		}
	}
	return false
}

// The settings read false, true and always, and refuse what cannot work.
func TestRelaySettings(t *testing.T) {
	for in, want := range map[string]RelayService{"false": RelayOff, "true": RelayOn, "always": RelayAlways} {
		var n NAT
		if err := yaml.Unmarshal([]byte("relay_service: "+in), &n); err != nil || n.RelayService != want {
			t.Errorf("relay_service: %s read as %v, %v", in, n.RelayService, err)
		}
	}
	var n NAT
	if err := yaml.Unmarshal([]byte("relay_service: sometimes"), &n); err == nil {
		t.Error("relay_service: sometimes was read")
	}
	if err := yaml.Unmarshal([]byte("relay_client: true\nrelay_limits: {member_session: true, bytes: 100, duration: 5s}"), &n); err != nil || !n.RelayClient || n.RelayLimits.Duration != 5*time.Second || n.RelayLimits.Bytes != 100 {
		t.Errorf("read %+v, %v", n, err)
	}
	base := func() Settings { var s Settings; s.Networks = []Network{{ID: "acme"}}; s.SetDefaults(); return s }
	for field, change := range map[string]func(*Settings){
		"p2p.nat.relay_client":  func(s *Settings) { s.NAT.RelayClient, s.NAT.AutoNAT = true, new(false) },
		"p2p.nat.relay_limits":  func(s *Settings) { s.NAT.RelayLimits.Bytes = 5 },
		"p2p.nat.relay_service": func(s *Settings) { s.Mode, s.NAT.RelayService = ModeClient, RelayAlways },
		"member_session":        func(s *Settings) { s.NAT.RelayService = RelayAlways },                              // no ACL: any pinned peer may reserve
		"p2p.nat.reachability":  func(s *Settings) { s.NAT.RelayService, s.NAT.Reachability = RelayOn, ReachPublic }, // public starts the no-ACL hop at once
	} {
		s := base()
		change(&s)
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("%s: %v", field, err)
		}
	}
	// member_session sizes the hop: without one it is a mistake; with a list network it
	// cannot work, as the log says who is a member.
	s := base()
	s.NAT.RelayLimits.MemberSession = true
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "relay_limits") {
		t.Errorf("member_session without a hop: %v", err)
	}
	s.NAT.RelayService = RelayAlways
	if err := s.Validate(); err != nil {
		t.Error(err)
	}
	if _, err := New(s, s.Networks[0]); err == nil {
		t.Error("member_session started on a network with no membership log")
	}
}

// Many reserve, connect, drop and limit cycles, a slow reader among them, leave the node's
// goroutines at their baseline and the heap flat after a collection.
func TestRelaySoak(t *testing.T) {
	cycles := 150
	if testing.Short() {
		cycles = 10
	}
	m := newRelayMesh(t, func(s *Settings) { s.NAT.RelayLimits.Bytes, s.NAT.RelayLimits.Duration = 32<<10, 3*time.Second })
	m.nat.h.SetStreamHandler(echoProto, func(s network.Stream) {
		defer func() { _ = s.Close() }()
		buf := make([]byte, 1024)
		for {
			n, err := s.Read(buf)
			if n > 0 {
				time.Sleep(time.Millisecond) // a slow reader
				if _, err := s.Write(buf[:n]); err != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	})
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	failed := 0
	cycle := func(i int) {
		// The relay frees a dropped circuit a moment later; a cycle that starts before then
		// would hit the per-peer circuit limit, which is the limit working, not the test.
		for range 200 {
			if m.relay.RelayStats().Circuits < 2 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		// A dial can lose a race with the previous cycle's abrupt close; the soak is about what
		// the relay leaves behind, so count it and go on.
		if err := m.mem.h.Connect(ctx, m.circuit(t)); err != nil {
			failed++
			return
		}
		s, err := m.mem.h.NewStream(m.mem.streamCtx(ctx, "members"), m.nat.ID(), echoProto)
		if err != nil {
			failed++
			return
		}
		_ = s.SetDeadline(time.Now().Add(5 * time.Second))
		switch i % 4 {
		case 0: // a clean round trip
			_, _ = s.Write([]byte("hello"))
			_, _ = io.ReadFull(s, make([]byte, 5))
			_ = s.Close()
		case 1: // the peer drops abruptly
			_, _ = s.Write(make([]byte, 4096))
			_ = m.mem.h.Network().ClosePeer(m.nat.ID())
		case 2: // the limit is hit
			_, _ = s.Write(make([]byte, 64<<10))
			_, _ = io.Copy(io.Discard, s)
		case 3: // the reader goes away without a word
			_ = s.Reset()
		}
		for _, c := range m.mem.h.Network().ConnsToPeer(m.nat.ID()) {
			_ = c.Close()
		}
	}
	for i := range 8 { // warm up: pools, yamux, the identify cache
		cycle(i)
	}
	settle := func() (int, uint64) {
		time.Sleep(500 * time.Millisecond)
		runtime.GC()
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return runtime.NumGoroutine(), ms.HeapAlloc
	}
	g0, h0 := settle()
	for i := range cycles {
		cycle(i)
	}
	testwait.Eventually(t, "the circuits are gone", func() bool { return m.relay.RelayStats().Circuits == 0 })
	g1, h1 := settle()
	// Streams of the last cycles end with their timeouts (the circuit's own is 3 s): give them
	// time, since the claim is that goroutines return, not how fast.
	for range 30 {
		if g1 <= g0+4 {
			break
		}
		g1, h1 = settle()
	}
	t.Logf("goroutines %d -> %d, heap %d KiB -> %d KiB after %d cycles", g0, g1, h0>>10, h1>>10, cycles)
	if failed > cycles/4 {
		t.Errorf("%d of %d cycles could not open a circuit", failed, cycles+8)
	}
	if g1 > g0+4 && testing.Verbose() {
		_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
	}
	if g1 > g0+4 {
		t.Errorf("goroutines grew from %d to %d", g0, g1)
	}
	if h1 > h0+h0/4+2<<20 {
		t.Errorf("the heap grew from %d KiB to %d KiB", h0>>10, h1>>10)
	}
	if got := m.relay.RelayStats().Reservations; got != 1 {
		t.Errorf("%d reservations, want nat's one", got)
	}
}

// withKey makes the node key start needs.
func withKey(t *testing.T, s Settings) Settings {
	keyFor(t, s)
	return s
}

// aclFixture is one policy per log version with a relay, a plain member, a client and a
// stranger, so the ACL test and its bench read the same answers.
func aclFixture(t testing.TB) map[string]struct {
	p                               *Policy
	relay, member, client, outsider peer.ID
} {
	t.Helper()
	type fx = struct {
		p                               *Policy
		relay, member, client, outsider peer.ID
	}
	out := map[string]fx{}
	// v1
	key, _, l := testMeshCA(t)
	r1, m1, c1 := randomID(t), randomID(t), randomID(t)
	for id, roles := range map[peer.ID][]string{r1: {RoleMember, RoleRelay}, m1: {RoleMember}, c1: {RoleMember, RoleClient}} {
		if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: "n", Roles: roles}); err != nil {
			t.Fatal(err)
		}
	}
	out["v1"] = fx{NewPolicy(randomID(t), Network{ID: "acme"}, l), r1, m1, c1, randomID(t)}
	// v2: the transport roles are the Arg of the admit, bits of Roles
	f := newV2(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	var ids [3]peer.ID
	for i, bits := range []uint64{1 | uint64(roleBit(RoleRelay)), 1, 1 | uint64(roleBit(RoleClient))} {
		ids[i] = randomID(t)
		f.add(t, f.admin, Draft{Kind: KindAdmit, Arg: bits, F: [][]byte{[]byte(ids[i]), []byte("n"), []byte("p1")}})
	}
	p := NewPolicy(randomID(t), Network{ID: "acme"}, nil)
	p.v2 = f.log
	out["v2"] = fx{p, ids[0], ids[1], ids[2], randomID(t)}
	return out
}

// The relay ACL, on both log versions: a live member that is not a client may reserve, any
// live member may open a circuit to another, and nobody the log does not name may do either.
func TestRelayACL(t *testing.T) {
	for name, f := range aclFixture(t) {
		now := time.Now()
		for who, want := range map[string]struct {
			id            peer.ID
			reserve, dial bool
		}{"relay": {f.relay, true, true}, "member": {f.member, true, true}, "client": {f.client, false, true}, "outsider": {f.outsider, false, false}} {
			if got := f.p.allowReserve(want.id, now); got != want.reserve {
				t.Errorf("%s %s: reserve %v, want %v", name, who, got, want.reserve)
			}
			if got := f.p.allowCircuit(want.id, f.member, now); got != want.dial {
				t.Errorf("%s %s: circuit %v, want %v", name, who, got, want.dial)
			}
		}
		if f.p.allowCircuit(f.member, f.outsider, now) {
			t.Errorf("%s: a circuit to a peer the log does not name", name)
		}
		if got := f.p.relays(); len(got) != 1 || got[0] != f.relay {
			t.Errorf("%s: relay candidates %v, want only %s", name, got, f.relay)
		}
	}
}

// The ACL runs once per reservation and once per circuit: it must not allocate.
func BenchmarkRelayACL(b *testing.B) {
	for name, f := range aclFixture(b) {
		now := time.Now()
		b.Run(name+"/reserve", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				f.p.allowReserve(f.member, now)
			}
		})
		b.Run(name+"/circuit", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				f.p.allowCircuit(f.client, f.relay, now)
			}
		})
	}
}

// BenchmarkRelayCounter is the per-chunk call ahto adds to the relay's copy loop.
func BenchmarkRelayCounter(b *testing.B) {
	st := &relayStats{}
	b.ReportAllocs()
	for b.Loop() {
		st.BytesTransferred(2048)
	}
}

// A reservation is checked at the grant, so a member whose role becomes client keeps it and
// its circuits until enforce: then the reservation and the circuits are gone.
func TestRelayEnforceEndsReservationOnRoleChange(t *testing.T) {
	m := newRelayMesh(t, nil)
	echo(m.nat)
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.mem.h.NewStream(m.mem.streamCtx(t.Context(), "members"), m.nat.ID(), echoProto); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a circuit is open", func() bool { return m.relay.RelayStats().Circuits == 1 })
	m.relay.enforce()
	if st := m.relay.RelayStats(); st.Reservations != 1 || st.Circuits != 1 {
		t.Fatalf("enforce cut a member that still passes the ACL: %+v", st)
	}

	id := m.nat.ID()
	if _, err := m.log.Add(m.key, Entry{Action: ActAdmit, Peer: id.String(), Name: id.String()[:8], Roles: []string{RoleMember, RoleClient}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.relay.log.Merge(m.log.Since(0)); err != nil {
		t.Fatal(err)
	}
	m.relay.enforce()
	testwait.Eventually(t, "the reservation and its circuits are gone", func() bool {
		st := m.relay.RelayStats()
		return st.Reservations == 0 && st.Circuits == 0
	})
	if !m.relay.g.policy.Load().Allowed(id) {
		t.Fatal("the client member is still a member")
	}
}

// The v2 log decides over v1 for relay candidates: a v2 revoke drops a peer v1 still lists,
// and a disabled peer is never one.
func TestRelaysV2PrecedenceAndDisabled(t *testing.T) {
	key, _, l := testMeshCA(t)
	f := newV2(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	bits := 1 | uint64(roleBit(RoleRelay))
	a, b, c := randomID(t), randomID(t), randomID(t)
	var adm []byte
	for _, id := range []peer.ID{a, b} {
		raw := f.add(t, f.admin, Draft{Kind: KindAdmit, Arg: bits, F: [][]byte{[]byte(id), []byte("n"), []byte("p1")}})
		if id == a {
			adm = raw
		}
	}
	for _, id := range []peer.ID{a, b, c} { // v1 lists all three as relays
		if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: "n", Roles: []string{RoleMember, RoleRelay}}); err != nil {
			t.Fatal(err)
		}
	}
	p := NewPolicy(randomID(t), Network{ID: "acme"}, l)
	p.v2 = f.log
	has := func(id peer.ID) bool { return slices.Contains(p.relays(), id) }
	if !has(a) || !has(b) || !has(c) {
		t.Fatalf("before the revoke: %v", p.relays())
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(a), hashOf(adm)}})
	if has(a) {
		t.Error("a peer the v2 log revoked is still a relay candidate through v1")
	}
	if !has(b) || !has(c) {
		t.Errorf("live peers dropped: %v", p.relays())
	}
	p.disabled = map[peer.ID]string{b: "off"}
	if has(b) {
		t.Error("a disabled peer is a relay candidate")
	}
	if n := len(p.relays()); n != 1 {
		t.Errorf("%d candidates, want 1", n)
	}
}

// A hop that fails to start leaves nothing running: no goroutine, no open host.
func TestNewRelayFailureLeavesNothing(t *testing.T) {
	old := newRelay
	newRelay = func(host.Host, ...relayv2.Option) (*relayv2.Relay, error) { return nil, errors.New("forced") }
	t.Cleanup(func() { newRelay = old })
	s := withKey(t, testSettings(t, ModeServer))
	s.NAT.RelayService, s.NAT.RelayLimits = RelayAlways, RelayLimits{MemberSession: true}
	key, ca, l := testMeshCA(t)
	_ = key
	id := keyFor(t, s)
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: "n", Roles: []string{RoleMember, RoleRelay}}); err != nil {
		t.Fatal(err)
	}
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(s.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	s.Networks = []Network{net}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	settle := func() int {
		time.Sleep(300 * time.Millisecond)
		runtime.GC()
		return runtime.NumGoroutine()
	}
	for range 2 { // warm up package-level goroutines
		_, _ = New(s, s.Networks[0])
	}
	g0 := settle()
	for range 5 {
		if nd, err := New(s, s.Networks[0]); err == nil {
			_ = nd.Close()
			t.Fatal("New succeeded with a forced hop failure")
		}
	}
	var g1 int
	for range 20 {
		if g1 = settle(); g1 <= g0 {
			break
		}
	}
	if g1 > g0 {
		_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
		t.Fatalf("goroutines %d -> %d after failed starts", g0, g1)
	}
}

// A member past the reservation cap is refused, and the refusal writes the alert line with
// the count and no peer or address. The cap is a setting (default relayReservations, 32), so
// the test sets 2: nat holds the first, one crowd member the second, the next is the refused.
func TestRelayRefusesMemberPastTheCap(t *testing.T) {
	if relayReservations != 32 {
		t.Fatalf("the default cap is %d, the RFC says 32", relayReservations)
	}
	m := newRelayMeshN(t, func(s *Settings) { s.NAT.RelayLimits.Reservations = 2 }, 2)
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	relay := peer.AddrInfo{ID: m.relay.ID(), Addrs: m.relay.h.Addrs()}
	if _, err := circuitv2.Reserve(t.Context(), m.crowd[0].h, relay); err != nil {
		t.Fatalf("a live member under the cap was refused: %v", err)
	}
	if _, err := circuitv2.Reserve(t.Context(), m.crowd[1].h, relay); err == nil {
		t.Fatal("a member past the cap got a reservation")
	}
	if got := m.relay.RelayStats().Reservations; got != 2 {
		t.Fatalf("%d reservations, want the cap of 2", got)
	}
}

// The cap alert line is written for a refused reservation only, and holds no peer or address.
func TestRelayCapAlertLine(t *testing.T) {
	var buf strings.Builder
	st := &relayStats{lg: zerolog.New(&buf)}
	st.ReservationAllowed(false)
	st.ReservationRequestHandled(pbv2.Status_OK)
	st.ReservationRequestHandled(pbv2.Status_PERMISSION_DENIED)
	if buf.Len() != 0 {
		t.Fatalf("a granted or ACL-refused request wrote %q", buf.String())
	}
	st.ReservationRequestHandled(pbv2.Status_RESERVATION_REFUSED)
	got := buf.String()
	if !strings.Contains(got, "relay reservations at the cap") || !strings.Contains(got, `"reservations":1`) || strings.Contains(got, "peer") || strings.Contains(got, "/ip") {
		t.Fatalf("alert line %q", got)
	}
	(&relayStats{}).ReservationRequestHandled(pbv2.Status_RESERVATION_REFUSED) // zero logger: silent
}

// A member past the cap that retries writes one line per interval, not one per request.
func TestRelayCapAlertRateLimit(t *testing.T) {
	var buf strings.Builder
	st := &relayStats{lg: zerolog.New(&buf)}
	for range 1000 {
		st.ReservationRequestHandled(pbv2.Status_RESERVATION_REFUSED)
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Fatalf("1000 refusals wrote %d lines, want 1", n)
	}
	// The interval passes (the last write moves back): the next refusal writes one more.
	st.capLast.Add(-int64(capAlertEvery))
	st.ReservationRequestHandled(pbv2.Status_RESERVATION_REFUSED)
	if n := strings.Count(buf.String(), "\n"); n != 2 {
		t.Fatalf("after the interval %d lines, want 2", n)
	}
}

// BenchmarkRelayRefused is a refused reservation through the tracer: the rate-limited path
// (the logger is silent, as when the line is suppressed) and, as a control, a granted one.
func BenchmarkRelayRefused(b *testing.B) {
	st := &relayStats{lg: zerolog.New(io.Discard)}
	st.ReservationRequestHandled(pbv2.Status_RESERVATION_REFUSED) // the one line is written here
	b.Run("refused", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			st.ReservationRequestHandled(pbv2.Status_RESERVATION_REFUSED)
		}
	})
	b.Run("granted", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			st.ReservationRequestHandled(pbv2.Status_OK)
		}
	})
}

// With reachability: private and no forced option in the test, the NAT node reserves on a
// member relay; public does not, and auto keeps go-libp2p's rule (AutoNAT with no peer to
// ask stays unknown, so no reservation).
func TestReachabilitySetting(t *testing.T) {
	for _, c := range []struct {
		r    Reachability
		want bool
	}{{ReachPrivate, true}, {ReachPublic, false}, {ReachAuto, true}} { // auto: AutoNAT stays Unknown with few peers, and a relay client reserves while it does
		m := newRelayMeshNAT(t, nil, 0, func(s *Settings) { s.NAT.Reachability = c.r })
		if c.want {
			testwait.Eventually(t, "nat reserves with reachability: "+reachNames[c.r], m.reserved)
			continue
		}
		time.Sleep(3 * time.Second) // the first reservation round starts at once when it will happen
		if m.relay.RelayStats().Reservations != 0 {
			t.Errorf("reachability: %s reserved", reachNames[c.r])
		}
	}
}

func TestReachabilityParse(t *testing.T) {
	for in, want := range map[string]Reachability{"": ReachAuto, "auto": ReachAuto, "private": ReachPrivate, "public": ReachPublic} {
		var n NAT
		if err := yaml.Unmarshal([]byte("reachability: "+in), &n); err != nil || n.Reachability != want {
			t.Errorf("reachability: %q read as %v, %v", in, n.Reachability, err)
		}
		if out, err := yaml.Marshal(NAT{Reachability: want}); err != nil || !strings.Contains(string(out), "reachability: "+reachNames[want]) {
			t.Errorf("wrote %q, %v", out, err)
		}
	}
	var n NAT
	if err := yaml.Unmarshal([]byte("reachability: sometimes"), &n); err == nil || !strings.Contains(err.Error(), "p2p.nat.reachability") {
		t.Errorf("reachability: sometimes was read: %v", err)
	}
	if len(ReachAuto.option()) != 0 {
		t.Error("auto adds a libp2p option")
	}
}

// The phone protocol is on the limited-connection list: a stream of it opens over a circuit
// and the handler on the other end sees the path as limited. A protocol off the list is
// refused with ErrLimitedConn even through streamCtx, and the members test above is the
// other listed protocol (RFC 0052 step 1).
func TestRelayPhoneProtocolCrossesCircuit(t *testing.T) {
	m := newRelayMesh(t, nil)
	phone := Proto("acme", "phone")
	saw := make(chan bool, 1)
	m.nat.h.SetStreamHandler(phone, func(s network.Stream) {
		defer func() { _ = s.Close() }()
		saw <- limitedPath(s)
		_, _ = io.Copy(s, s)
	})
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatal(err)
	}

	s, err := m.mem.h.NewStream(m.mem.streamCtx(t.Context(), "phone"), m.nat.ID(), phone)
	if err != nil {
		t.Fatalf("the phone protocol did not cross a circuit: %v", err)
	}
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := s.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(s, buf); err != nil || string(buf) != "hi" {
		t.Fatalf("echo over the circuit: %q %v", buf, err)
	}
	_ = s.Close()
	if !<-saw {
		t.Fatal("the handler did not see a limited path")
	}

	// The host would wait for a direct path; the connection itself answers at once.
	conns := m.mem.h.Network().ConnsToPeer(m.nat.ID())
	if len(conns) == 0 {
		t.Fatal("no connection to nat")
	}
	for _, c := range conns {
		if _, err := c.NewStream(m.mem.streamCtx(t.Context(), "fetch")); !errors.Is(err, network.ErrLimitedConn) {
			t.Fatalf("an unlisted protocol over a circuit: %v, want ErrLimitedConn", err)
		}
	}
}

// No signing domain in the tree is a prefix of another: a signature under one cannot be
// replayed as a signature over a message under another. The domains are read from the source
// (every string constant named Domain... or ...Context, such as identity.SignContext) plus the phone link's, which RFC 0052 names.
// DomainDigest has no length prefix, so this is what keeps it collision-free.
func TestSigningDomainsArePrefixFree(t *testing.T) {
	re := regexp.MustCompile(`(?m)^\s*(?:const\s+)?\w*(?:[Dd]omain|Context)\w*\s*(?:string)?\s*=\s*"([^"]+)"`)
	doms := map[string]string{
		"ahto-phone-answer-v1": "RFC 0052 answer", "ahto-phone-pair-v1": "RFC 0052 pair", "ahto-phone-request-v1": "RFC 0052 request",
	}
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range re.FindAllSubmatch(b, -1) {
			v, uerr := strconv.Unquote(`"` + string(m[1]) + `"`)
			if uerr == nil && v != "ahto" && strings.ContainsAny(v, "-/.") && !strings.Contains(p, "/query/") {
				doms[v] = p
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ahto/p2p-pair/v1\n", "ahto/p2p-invite/v1\n", "ahto-ceremony-cred", "ahto/signin/v2\n", domainApprove, domainRequest} {
		if _, ok := doms[want]; !ok {
			t.Fatalf("the scan missed %q", want)
		}
	}
	for a, pa := range doms {
		for b, pb := range doms {
			if a != b && strings.HasPrefix(b, a) {
				t.Errorf("signing domain %q (%s) is a prefix of %q (%s)", a, pa, b, pb)
			}
		}
	}
}
