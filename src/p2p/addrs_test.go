package p2p

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/internal/container"
	"github.com/inorbithr/ahto/src/testwait"
)

func savedAddrs(t *testing.T, s Settings, n Network) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(s.AddrsPath(n))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string][]string
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A node that restarts while every bootstrap peer is down still reaches the members it
// knew: C, a client nobody can dial, saves B's address on Close, and after a restart
// with A gone it dials B from that file. kad-dht keeps no routing table across restarts,
// so without the file C would have nobody to ask.
func TestSavedAddrsReachMember(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeServer), testSettings(t, ModeClient)
	a, b, c := keyFor(t, sa), keyFor(t, sb), keyFor(t, sc)
	admit(t, l, key, a, "bootstrap")
	admit(t, l, key, b, "server-b")
	admit(t, l, key, c, "laptop-c")
	net := Network{ID: "acme", CA: ca}
	for _, s := range []Settings{sa, sb, sc} {
		if err := l.Save(s.LogPath(net)); err != nil {
			t.Fatal(err)
		}
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "tcp")}
	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	nc := start(t, sc, onA)
	if err := nc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "c connects to b", func() bool { return connected(nc, b) })
	const learned = "/ip4/127.0.0.1/tcp/1" // learned after the last dial run, so only Close saves it
	nc.h.Peerstore().AddAddr(b, ma.StringCast(learned), time.Hour)
	if err := nc.Close(); err != nil {
		t.Fatal(err)
	}
	saved := savedAddrs(t, sc, net)
	if !slices.Contains(saved[b.String()], learned) {
		t.Fatalf("c saved %v for b, want %s among them", saved[b.String()], learned)
	}
	if _, ok := saved[c.String()]; ok {
		t.Fatal("c saved its own address")
	}

	if err := na.Close(); err != nil {
		t.Fatal(err)
	}
	nc2 := start(t, sc, onA)
	if err := nc2.Start(t.Context()); err == nil {
		t.Fatal("Start returned nil with the only bootstrap peer down")
	}
	testwait.Eventually(t, "c reaches b from its saved addresses", func() bool { return connected(nc2, b) })
}

// Only live members' addresses are loaded and kept, the last-known ones too once the
// peerstore forgets them: a revoked member, a stranger, the
// node itself, a bad peer id and a bad address are skipped, a member revoked later
// leaves the file, and an unreadable file is ignored and then replaced.
func TestSavedAddrsLiveOnly(t *testing.T) {
	key, ca, l := testMeshCA(t)
	s := testSettings(t, ModeClient)
	self, live, revoked, stranger := keyFor(t, s), randomID(t), randomID(t), randomID(t)
	admit(t, l, key, self, "self")
	admit(t, l, key, live, "live")
	admit(t, l, key, revoked, "revoked")
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: revoked.String()}); err != nil {
		t.Fatal(err)
	}
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(s.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	const good = "/ip4/127.0.0.1/tcp/4001"
	file := map[string][]string{
		live.String():     {good, "not-an-address"},
		revoked.String():  {"/ip4/127.0.0.1/tcp/4002"},
		stranger.String(): {"/ip4/127.0.0.1/tcp/4003"},
		self.String():     {"/ip4/127.0.0.1/tcp/4004"},
		"not-a-peer-id":   {"/ip4/127.0.0.1/tcp/4005"},
	}
	b, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFile(s.AddrsPath(net), b); err != nil {
		t.Fatal(err)
	}

	nd := start(t, s, net) // not started: Start would load the file and dial
	nd.loadAddrs()
	for id, want := range map[peer.ID]int{live: 1, revoked: 0, stranger: 0} {
		if got := len(nd.h.Peerstore().Addrs(id)); got != want {
			t.Errorf("%s: %d addresses in the peerstore, want %d", id, got, want)
		}
	}
	nd.saveAddrs()
	if got := savedAddrs(t, s, net); len(got) != 1 || !slices.Equal(got[live.String()], []string{good}) {
		t.Fatalf("saved %v, want only %s at %s", got, live, good)
	}
	nd.h.Peerstore().ClearAddrs(live) // the peerstore forgot it while it was offline
	nd.saveAddrs()
	if got := savedAddrs(t, s, net); !slices.Equal(got[live.String()], []string{good}) {
		t.Fatalf("saved %v once the peerstore forgot %s, want its last-known address kept", got, live)
	}

	if _, err := nd.Log().Add(key, Entry{Action: ActRevoke, Peer: live.String()}); err != nil {
		t.Fatal(err)
	}
	nd.saveAddrs()
	if got := savedAddrs(t, s, net); len(got) != 0 {
		t.Fatalf("saved %v after the last member was revoked, want none", got)
	}

	if err := writeFile(s.AddrsPath(net), []byte("not json")); err != nil {
		t.Fatal(err)
	}
	nd2 := start(t, s, net)
	nd2.loadAddrs()
	if nd2.known != nil {
		t.Fatalf("loaded %v from an unreadable file", nd2.known)
	}
	nd2.saveAddrs()
	savedAddrs(t, s, net) // valid JSON again
}

func mas(t *testing.T, ss ...string) []ma.Multiaddr {
	t.Helper()
	out := make([]ma.Multiaddr, len(ss))
	for i, s := range ss {
		a, err := ma.NewMultiaddr(s)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = a
	}
	return out
}

// Loopback, link-local and unspecified addresses are local only; private and public ones are not.
func TestLocalOnly(t *testing.T) {
	for s, want := range map[string]bool{
		"/ip4/127.0.0.1/tcp/4100":             true,
		"/ip4/169.254.10.2/tcp/4100":          true,
		"/ip4/0.0.0.0/tcp/4100":               true,
		"/ip6/::1/tcp/4100":                   true,
		"/ip6/fe80::1/udp/4100/quic-v1":       true,
		"/ip4/10.42.1.33/udp/4100/quic-v1":    false,
		"/ip4/192.0.2.7/tcp/4100":             false,
		"/dns4/ahto.example.com/tcp/4100":     false,
		"/ip6/2001:db8::1/tcp/4100":           false,
		"/ip4/127.0.0.1/tcp/4100/p2p-circuit": true,
	} {
		if got := localOnly(mas(t, s)[0]); got != want {
			t.Errorf("localOnly(%s) = %v, want %v", s, got, want)
		}
	}
}

// A node with a non-local address of its own never dials loopback or link-local addresses
// a peer reports, nor its own addresses; a node with only loopback (a test, a laptop) may
// dial loopback, but still not itself.
func TestDialableFor(t *testing.T) {
	podOwn := mas(t, "/ip4/127.0.0.1/tcp/4100", "/ip4/10.0.0.5/tcp/4100")
	ok := dialableFor(func() []ma.Multiaddr { return podOwn }, nil)
	for s, want := range map[string]bool{
		"/ip4/127.0.0.1/tcp/4100":         false, // loopback of a peer, or of this node
		"/ip4/127.0.0.1/tcp/5000":         false,
		"/ip4/169.254.1.1/tcp/4100":       false,
		"/ip4/10.0.0.5/tcp/4100":          false, // this node's own address
		"/ip4/10.0.0.6/tcp/4100":          true,
		"/ip4/192.0.2.7/udp/4100/quic-v1": true,
	} {
		if got := ok(mas(t, s)[0]); got != want {
			t.Errorf("dialable(%s) = %v, want %v", s, got, want)
		}
	}
	lo := dialableFor(func() []ma.Multiaddr { return mas(t, "/ip4/127.0.0.1/tcp/4100") }, nil)
	if !lo(mas(t, "/ip4/127.0.0.1/tcp/4200")[0]) {
		t.Error("a loopback-only node refused another loopback port")
	}
	if lo(mas(t, "/ip4/127.0.0.1/tcp/4100")[0]) {
		t.Error("a node dialed its own address")
	}
	if got := dialable(mas(t, "/ip4/127.0.0.1/tcp/1", "/ip4/10.0.0.6/tcp/1"), ok); len(got) != 1 || got[0].String() != "/ip4/10.0.0.6/tcp/1" {
		t.Errorf("dialable = %v", got)
	}
}

func TestWithoutLocalAndPrivateOnly(t *testing.T) {
	mixed := mas(t, "/ip4/127.0.0.1/tcp/4100", "/ip4/10.42.1.33/tcp/4100")
	if got := withoutLocal(mixed); len(got) != 1 || got[0].String() != "/ip4/10.42.1.33/tcp/4100" {
		t.Errorf("withoutLocal = %v", got)
	}
	lo := mas(t, "/ip4/127.0.0.1/tcp/4100")
	if got := withoutLocal(lo); len(got) != 1 {
		t.Errorf("a loopback-only node lost its only address: %v", got)
	}
	if !privateOnly(mixed) || privateOnly(nil) || privateOnly(mas(t, "/ip4/10.0.0.5/tcp/1", "/ip4/8.8.8.8/tcp/1")) {
		t.Error("privateOnly is wrong")
	}
}

func TestHostOnly(t *testing.T) {
	own := []net.Addr{
		&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)},
		&net.IPNet{IP: net.IPv4(172, 17, 0, 2), Mask: net.CIDRMask(16, 32)},
		&net.IPNet{IP: net.IPv4(203, 0, 113, 9), Mask: net.CIDRMask(24, 32)},
	}
	inside, outside := insideOf(own, nil), insideOf(nil, nil)
	announced := insideOf(own, []string{"/ip4/172.17.0.2/tcp/4100"})
	const relayID = "12D3KooWG452YVwV1Hs7jUoQREyEBnyEXhv4gZKtzUaX2Qz5zRpX"
	for _, c := range []struct {
		name  string
		in    func(netip.Addr) bool
		addrs []string
		want  bool
	}{
		{"none", inside, nil, false},
		{"loopback and link-local", outside, []string{"/ip4/127.0.0.1/tcp/4100", "/ip6/::1/tcp/4100", "/ip4/169.254.1.1/tcp/4100"}, true},
		{"the container's own address", inside, []string{"/ip4/127.0.0.1/tcp/4100", "/ip4/172.17.0.2/udp/4100/quic-v1"}, true},
		{"the same address, announced", announced, []string{"/ip4/172.17.0.2/tcp/4100"}, false},
		{"the same address, no container", outside, []string{"/ip4/172.17.0.2/tcp/4100"}, false},
		{"a LAN address of another host", inside, []string{"/ip4/172.17.0.2/tcp/4100", "/ip4/192.168.1.20/tcp/4100"}, false},
		{"the container's public address", inside, []string{"/ip4/203.0.113.9/tcp/4100"}, false},
		{"a DNS name", inside, []string{"/dns4/node.example.com/tcp/4100"}, false},
		{"a relay", inside, []string{"/ip4/172.17.0.2/tcp/4100", "/ip4/203.0.113.10/tcp/4100/p2p/" + relayID + "/p2p-circuit"}, false},
	} {
		if got := hostOnly(mas(t, c.addrs...), c.in); got != c.want {
			t.Errorf("%s: hostOnly(%v) = %v, want %v", c.name, c.addrs, got, c.want)
		}
	}
	if HostOnly([]string{"not a multiaddr"}, nil) {
		t.Error("an address that does not parse is host only")
	}
}

// The same address of this machine is host only inside a container and not outside one.
func TestHostOnlyReadsTheContainer(t *testing.T) {
	as, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(as, func(a net.Addr) bool {
		p, err := netip.ParsePrefix(a.String())
		return err == nil && p.Addr().Is4() && p.Addr().IsPrivate()
	})
	if i < 0 {
		t.Skip("this machine has no private IPv4 address")
	}
	own := "/ip4/" + netip.MustParsePrefix(as[i].String()).Addr().String() + "/tcp/4100"
	if container.Kind() == "" && HostOnly([]string{own}, nil) {
		t.Errorf("outside a container %s is host only", own)
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", "192.0.2.1")
	if !HostOnly([]string{own}, nil) {
		t.Errorf("inside a container %s is not host only", own)
	}
	if HostOnly([]string{own}, []string{own}) {
		t.Errorf("%s is announced and still host only", own)
	}
}

// A node that only its own host can dial says so at start and names the setting; one with
// an address other hosts can dial says nothing.
func TestStartWarnsHostOnly(t *testing.T) {
	const want = "set announce on this network"
	run := func(listen, announce string) string {
		var buf testwait.Buffer
		old := log.Logger
		log.Logger = zerolog.New(&buf)
		defer func() { log.Logger = old }()
		s := testSettings(t, ModeServer)
		id := keyFor(t, s)
		startOnFixedPort(t, s, Network{ID: "acme", Peers: []Peer{{ID: id.String(), Name: "a"}}}, listen, announce)
		return buf.String()
	}
	if out := run("/ip4/127.0.0.1/tcp/%d", "/ip4/127.0.0.1/tcp/%d"); !strings.Contains(out, want) || !strings.Contains(out, "/ip4/127.0.0.1/tcp/") {
		t.Errorf("a node on loopback only started with no warning: %q", out)
	}
	if out := run("/ip4/127.0.0.1/tcp/%d", "/ip4/192.0.2.7/tcp/%d"); strings.Contains(out, want) {
		t.Errorf("a node that announces a reachable address was warned about: %q", out)
	}
}

// tcpPort is the TCP port a started node bound. Tests listen on port 0 and read the port
// back here, so no other node can take it between the pick and the bind.
func tcpPort(t *testing.T, nd *Node) int {
	t.Helper()
	for _, m := range nd.Self().Listen {
		if v, err := m.ValueForProtocol(ma.P_TCP); err == nil {
			port, err := strconv.Atoi(v)
			if err != nil {
				t.Fatal(err)
			}
			return port
		}
	}
	t.Fatalf("node bound no tcp address: %v", nd.Self().Listen)
	return 0
}

// startOnFixedPort starts a server whose settings name a port before the node runs, which
// only an announced address needs (it must carry the listen port). A port taken between
// the pick and the bind is retried with a new one for a bounded time; libp2p starts a node
// that bound none of its addresses, so an empty listen set counts as a failed bind.
func startOnFixedPort(t *testing.T, s Settings, n Network, listen, announce string) (*Node, int) {
	t.Helper()
	var last error
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		s.Listen = []string{fmt.Sprintf(listen, port)}
		s.Announce = []string{fmt.Sprintf(announce, port)}
		s.Networks = []Network{n}
		s.SetDefaults()
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		nd, err := New(s, s.Networks[0])
		if err == nil && len(nd.Self().Listen) == 0 {
			err = fmt.Errorf("port %d was not bound", port)
		}
		if err == nil {
			t.Cleanup(func() { _ = nd.Close() })
			return nd, port
		}
		if nd != nil {
			_ = nd.Close()
		}
		last = err
	}
	t.Fatalf("no free port bound within 5s: %v", last)
	return nil, 0
}

// A node that listens on every interface and announces one address tells other members
// only that address, not its listen or loopback ones, and a peer that dials what it was
// told reaches it there (127.0.0.2 stands in for the Service address). Without announce
// the node's own loopback address is the one thing it does not give away when it has
// another.
func TestAnnounceOverridesListen(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs the 127.0.0.0/8 block on loopback, which Linux has")
	}
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeClient)
	a, b := keyFor(t, sa), keyFor(t, sb)
	nw := Network{ID: "acme", Peers: []Peer{{ID: a.String(), Name: "pod"}, {ID: b.String(), Name: "far"}}}
	na, port := startOnFixedPort(t, sa, nw, "/ip4/0.0.0.0/tcp/%d", "/ip4/127.0.0.2/tcp/%d")
	nb := start(t, sb, nw)
	announce := fmt.Sprintf("/ip4/127.0.0.2/tcp/%d", port)

	got := na.Self().Addrs
	if len(got) != 1 || got[0].String() != announce {
		t.Fatalf("a advertises %v, want only %v", got, announce)
	}
	if !na.Self().PrivateOnly {
		t.Error("a loopback announce should count as private only")
	}
	ai := peer.AddrInfo{ID: a, Addrs: got}
	if err := nb.connect(t.Context(), ai); err != nil {
		t.Fatal(err)
	}
	for _, c := range nb.h.Network().ConnsToPeer(a) {
		if c.RemoteMultiaddr().String() != announce {
			t.Errorf("b reached a at %s, want the announced %s", c.RemoteMultiaddr(), announce)
		}
	}
	if len(nb.DialableAddrs(a)) == 0 {
		t.Error("b holds no dialable address for a")
	}
}

// A member whose only known addresses are loopback or the node's own is not dialed, its
// addresses are not stored, and DialableAddrs says it has none.
func TestPeerLoopbackAddrsDropped(t *testing.T) {
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeServer)
	a, b := keyFor(t, sa), keyFor(t, sb)
	nw := Network{ID: "acme", Peers: []Peer{{ID: a.String(), Name: "a"}, {ID: b.String(), Name: "b"}}}
	nb := start(t, sb, nw)
	// Make nb a node with a non-loopback address of its own, as a pod or a LAN host is.
	nb.setDialOK(dialableFor(func() []ma.Multiaddr { return mas(t, "/ip4/127.0.0.1/tcp/1", "/ip4/10.0.0.5/tcp/1") }, nil))
	nb.h.Peerstore().AddAddrs(a, mas(t, "/ip4/127.0.0.1/tcp/4100", "/ip4/10.0.0.5/tcp/1"), time.Hour)
	if n := nb.pruneAddrs(a); n != 0 {
		t.Fatalf("pruneAddrs kept %d addresses: %v", n, nb.h.Peerstore().Addrs(a))
	}
	if len(nb.h.Peerstore().Addrs(a)) != 0 {
		t.Errorf("peerstore still holds %v", nb.h.Peerstore().Addrs(a))
	}
	nb.h.Peerstore().AddAddrs(a, mas(t, "/ip4/192.0.2.7/tcp/4100"), time.Hour)
	if n := nb.pruneAddrs(a); n != 1 {
		t.Errorf("pruneAddrs = %d, want 1", n)
	}
}

// A configured (bootstrap) loopback address stays dialable on a node with a LAN address of
// its own; the same address learned from a peer is refused, and so is the node itself.
func TestDialableForConfigured(t *testing.T) {
	own := mas(t, "/ip4/127.0.0.1/tcp/4100", "/ip4/10.0.0.5/tcp/4100")
	cfg := mas(t, "/ip4/127.0.0.1/tcp/4200", "/ip4/127.0.0.1/tcp/4100")
	ok := dialableFor(func() []ma.Multiaddr { return own }, func() []ma.Multiaddr { return cfg })
	if !ok(mas(t, "/ip4/127.0.0.1/tcp/4200")[0]) {
		t.Error("a configured loopback address was refused")
	}
	if ok(mas(t, "/ip4/127.0.0.1/tcp/4300")[0]) {
		t.Error("a peer-reported loopback address was accepted")
	}
	if ok(mas(t, "/ip4/127.0.0.1/tcp/4100")[0]) {
		t.Error("a configured address equal to the node's own was dialed")
	}
}

// Two servers on one host listen on 0.0.0.0; B bootstraps to A's loopback address, as a
// local container with a published port does. They connect, and a loopback address A is
// reported to have is still refused. The node's own addresses are injected so the test
// does not depend on the host having a LAN address.
func TestBootstrapLoopbackWithLANNode(t *testing.T) {
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeServer)
	sa.Listen = []string{"/ip4/0.0.0.0/tcp/0"}
	sb.Listen = []string{"/ip4/0.0.0.0/tcp/0"}
	a, b := keyFor(t, sa), keyFor(t, sb)
	peers := []Peer{{ID: a.String(), Name: "a"}, {ID: b.String(), Name: "b"}}
	na := start(t, sa, Network{ID: "acme", Peers: peers})
	pa := tcpPort(t, na)
	boot := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", pa, a)
	nb := start(t, sb, Network{ID: "acme", Peers: peers, Bootstrap: []string{boot}})
	pb := tcpPort(t, nb)
	lan := mas(t, "/ip4/10.0.0.5/tcp/1") // the host's LAN address, whether or not it has one
	nb.setDialOK(dialableFor(func() []ma.Multiaddr { return append(lan, mas(t, "/ip4/127.0.0.1/tcp/"+fmt.Sprint(pb))...) },
		func() []ma.Multiaddr { return mas(t, "/ip4/127.0.0.1/tcp/"+fmt.Sprint(pa)) }))
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !connected(nb, a) || !connected(na, b) {
		t.Fatal("b did not connect to a through the loopback bootstrap address")
	}
	if nb.dialOK(mas(t, "/ip4/127.0.0.1/tcp/9")[0]) {
		t.Error("a peer-reported loopback address is not refused")
	}
}
