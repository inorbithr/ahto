package p2p

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"

	"github.com/inorbithr/ahto/src/testwait"
)

func off() *bool { f := false; return &f }

// testSettings is a node in its own directory that listens on loopback only, with NAT
// help off so nothing leaves the machine.
func testSettings(t testing.TB, mode string) Settings {
	t.Helper()
	s := Settings{Enabled: true, Mode: mode, Dir: t.TempDir(), NAT: NAT{PortMap: off(), AutoNAT: off(), HolePunching: off()}}
	if mode == ModeServer {
		s.Listen = []string{"/ip4/127.0.0.1/udp/0/quic-v1", "/ip4/127.0.0.1/tcp/0"}
	}
	s.SetDefaults()
	return s
}

func keyFor(t testing.TB, s Settings) peer.ID {
	t.Helper()
	_, id, err := LoadKey(s.KeyPath(Network{ID: "acme", KeyFile: "acme.key"}), true)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func start(t testing.TB, s Settings, n Network) *Node {
	t.Helper()
	s.Networks = []Network{n}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	nd, err := New(s, s.Networks[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nd.Close() })
	return nd
}

// addr is a's listen address on the given transport with its peer ID.
func addr(t testing.TB, a *Node, transport string) string {
	t.Helper()
	for _, m := range a.Self().Listen {
		if strings.Contains(m.String(), "/"+transport) {
			return m.String() + "/p2p/" + a.ID().String()
		}
	}
	t.Fatalf("no %s address in %v", transport, a.Self().Listen)
	return ""
}

func connected(nd *Node, id peer.ID) bool {
	for _, p := range nd.Peers() {
		if p.ID == id {
			return true
		}
	}
	return false
}

// Only the peers a node's list enables, and its bootstrap peers, get in: over QUIC and
// TCP, from a server and a client; a stranger and a disabled peer are refused; a peer
// disabled by a reload is cut off at once and cannot come back.
func TestPeerList(t *testing.T) {
	sa, sb, sc, sd := testSettings(t, ModeServer), testSettings(t, ModeClient), testSettings(t, ModeClient), testSettings(t, ModeServer)
	b, c, d := keyFor(t, sb), keyFor(t, sc), keyFor(t, sd)
	keyFor(t, sa)
	listA := Network{ID: "acme", Peers: []Peer{{ID: b.String(), Name: "laptop-1"}, {ID: d.String(), Name: "old", Enabled: off()}}}
	a := start(t, sa, listA)

	for _, tr := range []string{"quic-v1", "tcp"} {
		nb := start(t, sb, Network{ID: "acme", Bootstrap: []string{addr(t, a, tr)}})
		if err := nb.Start(t.Context()); err != nil {
			t.Fatalf("%s: the enabled peer did not get in: %v", tr, err)
		}
		if !connected(a, b) || a.Peers()[0].Name != "laptop-1" || !nb.Self().Bootstrap[a.ID()] {
			t.Errorf("%s: a sees %v, b's bootstraps %v", tr, a.Peers(), nb.Self().Bootstrap)
		}
		if st := nb.Self(); st.ID != b || st.Mode != ModeClient || len(st.Listen) != 0 || st.Peers != 1 {
			t.Errorf("%s: client status %+v", tr, st)
		}
		_ = nb.Close()
	}

	for name, s := range map[string]Settings{"a stranger": sc, "a disabled peer": sd} {
		n := start(t, s, Network{ID: "acme", Bootstrap: []string{addr(t, a, "tcp")}})
		if err := n.Start(t.Context()); err == nil || connected(a, n.ID()) {
			t.Errorf("%s got in: %v", name, err)
		}
	}
	if connected(a, c) || connected(a, d) {
		t.Errorf("a has %v", a.Peers())
	}

	// b's own list disables its bootstrap peer: b does not dial it.
	nb := start(t, sb, Network{ID: "acme", Bootstrap: []string{addr(t, a, "tcp")}, Peers: []Peer{{ID: a.ID().String(), Enabled: off()}}})
	if err := nb.Start(t.Context()); err == nil {
		t.Error("b dialed a bootstrap peer its list disables")
	}
	_ = nb.Close()

	// A reload that disables b cuts it off and keeps it out.
	nb = start(t, sb, Network{ID: "acme", Bootstrap: []string{addr(t, a, "quic-v1")}})
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	listA.Peers[0].Enabled = off()
	if cut := a.SetPeers(listA); len(cut) != 1 || cut[0] != b || connected(a, b) {
		t.Errorf("SetPeers cut %v, a still has %v", cut, a.Peers())
	}
	testwait.Eventually(t, "b sees the cut", func() bool { return !connected(nb, a.ID()) })
	if err := nb.Start(t.Context()); err == nil {
		t.Error("b got back in after it was disabled")
	}
}

// The key is made once, 0600, the same on every load, and refused when others can read it.
func TestKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "p2p", "acme.key")
	if _, _, err := LoadKey(p, false); err == nil || !strings.Contains(err.Error(), "ahto p2p init") {
		t.Errorf("a missing key: %v", err)
	}
	_, id1, err := LoadKey(p, true)
	if err != nil {
		t.Fatal(err)
	}
	_, id2, err := LoadKey(p, true)
	if err != nil || id1 != id2 {
		t.Errorf("the key changed: %s %s %v", id1, id2, err)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key mode %v %v", fi.Mode(), err)
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadKey(p, false); err == nil {
		t.Error("a key others can read was used")
	}

	// Processes starting at once agree on one key, and none reads a half-written one.
	q := filepath.Join(t.TempDir(), "race.key")
	ids := make([]peer.ID, 16)
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() { _, ids[i], errs[i] = LoadKey(q, true) })
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("start %d: %s %v, want %s", i, ids[i], errs[i], ids[0])
		}
	}
	if es, _ := os.ReadDir(filepath.Dir(q)); len(es) != 1 {
		t.Errorf("the key directory holds %d files, want the key alone", len(es))
	}

	// The CA's public key is the CA key's own, and only an Ed25519 key is one.
	if _, err := PublicCA(nil); err == nil {
		t.Error("a nil CA key was formatted")
	}
	sk, _, _ := crypto.GenerateSecp256k1Key(nil)
	if _, err := PublicCA(sk); err == nil {
		t.Error("a secp256k1 CA key was formatted")
	}
}

// Defaults are filled, and every mistake names its field.
func TestSettings(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/data")
	var s Settings
	s.Networks = []Network{{ID: "acme"}}
	s.SetDefaults()
	if s.Mode != ModeServer || s.Dir != "/data/ahto/p2p" || len(s.Listen) != 2 || !*s.NAT.AutoNAT || s.NAT.RelayService != RelayOff ||
		s.Limits.MaxPeers != 200 || s.Limits.MaxConnsPerIP != 8 || s.Networks[0].Admission != AdmitList ||
		s.KeyPath(s.Networks[0]) != "/data/ahto/p2p/acme.key" || s.AuthorityDir(s.Networks[0]) != "/data/ahto/p2p/acme.authority" {
		t.Errorf("defaults %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Errorf("defaults do not validate: %v", err)
	}
	var c Settings
	c.Mode = ModeClient
	c.SetDefaults()
	if len(c.Listen) != 0 {
		t.Errorf("a client listens on %v", c.Listen)
	}

	good := "12D3KooWDpJ7As7BWAwRMfu1VU2WCqNjvq387JEYKDBj4kx6nXTN"
	for _, tc := range []struct {
		change func(*Settings)
		field  string
	}{
		{func(s *Settings) { s.Mode = "peer" }, "p2p.mode"},
		{func(s *Settings) { s.Mode = ModeClient; s.NAT.RelayService = RelayOn }, "p2p.nat.relay_service"},
		{func(s *Settings) { s.Listen = []string{"0.0.0.0:4100"} }, "p2p.listen[0]"},
		{func(s *Settings) { s.Networks[0].ID = "Acme Corp" }, "p2p.networks[0].id"},
		{func(s *Settings) { s.Networks = append(s.Networks, s.Networks[0]) }, "p2p.networks[1].id"},
		// Several networks (RFC 0034): each listens on its own addresses, announces its own,
		// and at most one runs the authority member.
		{func(s *Settings) { s.Networks = append(s.Networks, Network{ID: "beta"}) }, "p2p.networks[1].listen"}, // one network may use p2p.listen; the second sets its own (issue #1583)
		{func(s *Settings) {
			s.Networks[0].Listen = []string{"/ip4/0.0.0.0/tcp/4101"}
			s.Networks = append(s.Networks, Network{ID: "beta", Listen: []string{"/ip4/0.0.0.0/tcp/4101"}})
		}, "p2p.networks[1].listen[0]"},
		{func(s *Settings) {
			s.Announce = []string{"/ip4/192.0.2.1/tcp/4100"}
			s.Networks[0].Listen = []string{"/ip4/0.0.0.0/tcp/4101"}
			s.Networks = append(s.Networks, Network{ID: "beta", Listen: []string{"/ip4/0.0.0.0/tcp/4102"}})
		}, "p2p.announce"},
		{func(s *Settings) { s.Networks[0].Listen = []string{"0.0.0.0:4101"} }, "p2p.networks[0].listen[0]"},
		{func(s *Settings) { s.Networks[0].Announce = []string{"192.0.2.1"} }, "p2p.networks[0].announce[0]"},
		{func(s *Settings) {
			s.Networks[0].Listen = []string{"/ip4/0.0.0.0/tcp/4101"}
			s.Networks[0].Authority.Member = true
			s.Networks = append(s.Networks, Network{ID: "beta", Listen: []string{"/ip4/0.0.0.0/tcp/4102"}})
			s.Networks[1].Authority.Member = true
		}, "p2p.networks[1].authority.member"},
		{func(s *Settings) { s.Networks[0].Share = []Share{{Repo: "", Access: "read"}} }, "p2p.networks[0].share[0].repo"},
		{func(s *Settings) { s.Networks[0].Share = []Share{{Repo: "https://github.com/acme/*", Access: "read"}} }, "p2p.networks[0].share[0].repo"},
		{func(s *Settings) { s.Networks[0].Share = []Share{{Repo: "github.com/acme/[", Access: "read"}} }, "p2p.networks[0].share[0].repo"},
		{func(s *Settings) { s.Networks[0].Share = []Share{{Repo: "github.com/acme/*", Access: "write"}} }, "p2p.networks[0].share[0].access"},
		{func(s *Settings) { s.Networks = nil }, "p2p.networks"},
		{func(s *Settings) { s.Networks[0].Admission = "open" }, "p2p.networks[0].admission"},
		{func(s *Settings) { s.Networks[0].Admission = AdmitMembers }, "p2p.networks[0].ca"},
		{func(s *Settings) {
			s.Networks[0].PSKFile = "acme.psk"
			s.Listen = []string{"/ip4/0.0.0.0/udp/4100/quic-v1"}
		}, "p2p.networks[0].psk_file"},
		{func(s *Settings) {
			s.Networks[0].PSKFile = "acme.psk"
			s.Networks[0].Bootstrap = []string{"/ip4/192.0.2.1/udp/4100/quic-v1/p2p/" + good}
		}, "p2p.networks[0].bootstrap[0]"},
		{func(s *Settings) { s.Networks[0].CA = "rsa:AAAA" }, "p2p.networks[0].ca"},
		{func(s *Settings) { s.Networks[0].Bootstrap = []string{"/ip4/192.0.2.1/tcp/4100"} }, "p2p.networks[0].bootstrap[0]"},
		{func(s *Settings) { s.Networks[0].Peers = []Peer{{ID: "laptop"}} }, "p2p.networks[0].peers[0].id"},
		{func(s *Settings) { s.Networks[0].Peers = []Peer{{ID: good}, {ID: good, Enabled: off()}} }, "p2p.networks[0].peers[1].id"},
		{func(s *Settings) { s.Networks[0].Authority.Voters = []string{good, "laptop"} }, "p2p.networks[0].authority.voters[1]"},
		{func(s *Settings) { s.Networks[0].Audit.Retention = time.Hour }, "p2p.networks[0].audit.retention"},
	} {
		s := Settings{Enabled: true, Networks: []Network{{ID: "acme"}}}
		s.SetDefaults()
		tc.change(&s)
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), tc.field+":") {
			t.Errorf("%s: %v", tc.field, err)
		}
	}
	// With a CA and no admission, the network admits the members of its log.
	s = Settings{Networks: []Network{{ID: "acme", CA: "ed25519:" + strings.Repeat("A", 43) + "="}}}
	s.SetDefaults()
	if s.Networks[0].Admission != AdmitMembers || s.Validate() != nil {
		t.Errorf("a CA network: %s %v", s.Networks[0].Admission, s.Validate())
	}
	// A psk network listens on TCP alone by default, since a psk works over TCP only.
	s = Settings{Networks: []Network{{ID: "acme", PSKFile: "acme.psk"}}}
	s.SetDefaults()
	if len(s.Listen) != 1 || !strings.Contains(s.Listen[0], "/tcp/") || s.Validate() != nil {
		t.Errorf("a psk network: %v %v", s.Listen, s.Validate())
	}
	s.Networks[0].Admission = AdmitList
	if err := s.Validate(); err != nil {
		t.Errorf("a CA network on the list: %v", err)
	}
	// Two networks with their own listen and announce addresses and shares validate, and
	// each node takes its network's addresses, not the global ones.
	s = Settings{Announce: nil, Networks: []Network{
		{ID: "acme", Listen: []string{"/ip4/0.0.0.0/udp/4101/quic-v1", "/ip4/0.0.0.0/tcp/4101"},
			Announce: []string{"/ip4/192.0.2.1/tcp/4101"},
			Share:    []Share{{Repo: "github.com/acme/*", Access: "read"}}},
		{ID: "beta", Listen: []string{"/ip4/0.0.0.0/tcp/4102"}, Share: []Share{{Repo: "github.com/beta/tools", Access: "run"}}},
	}}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Errorf("two networks: %v", err)
	}
	if got := s.ListenFor(s.Networks[1]); len(got) != 1 || got[0] != "/ip4/0.0.0.0/tcp/4102" {
		t.Errorf("beta listens on %v", got)
	}
	if got := s.AnnounceFor(s.Networks[1]); len(got) != 0 {
		t.Errorf("beta announces %v", got)
	}
	// Port 0 picks a free port per network, so two networks may both ask for it.
	s = Settings{Networks: []Network{
		{ID: "acme", Listen: []string{"/ip4/127.0.0.1/tcp/0"}},
		{ID: "beta", Listen: []string{"/ip4/127.0.0.1/tcp/0"}},
	}}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Errorf("two networks on port 0: %v", err)
	}
}

// A key written the way the first release wrote it (libp2p protobuf, 0600) loads for the
// node and the CA alike, and a key others can read is refused.
func TestLoadKeyReadsStoredFormat(t *testing.T) {
	k, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := crypto.MarshalPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := peer.IDFromPrivateKey(k)
	path := filepath.Join(t.TempDir(), "acme.ca.key")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, id, err := LoadKey(path, false); err != nil || id != want {
		t.Fatalf("id %v, err %v; want %v", id, err, want)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadKey(path, false); err == nil {
		t.Fatal("a key readable by others loaded")
	}
}

// A refused node's Start fails every time, over QUIC and TCP, and an enabled one's never
// does. The refusing peer closes the connection after the handshake, while the DHT's own
// bootstrap dial may open another one to it, so neither a dial that succeeded nor the
// peer's connectedness is an answer.
func TestStartRefused(t *testing.T) {
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeClient), testSettings(t, ModeClient)
	b := keyFor(t, sb)
	keyFor(t, sa)
	keyFor(t, sc)
	a := start(t, sa, Network{ID: "acme", Peers: []Peer{{ID: b.String()}}})
	for _, tr := range []string{"quic-v1", "tcp"} {
		on := Network{ID: "acme", Bootstrap: []string{addr(t, a, tr)}}
		for i := range 15 {
			nc := start(t, sc, on)
			if err := nc.Start(t.Context()); !errors.Is(err, errRefused) {
				t.Fatalf("%s try %d: a stranger's Start returned %v, want a refusal", tr, i, err)
			}
			nb := start(t, sb, on)
			if err := nb.Start(t.Context()); err != nil {
				t.Fatalf("%s try %d: the enabled peer was refused: %v", tr, i, err)
			}
			_ = nc.Close()
			_ = nb.Close()
		}
	}
}

// staleHost shows a connection the peer already closed as still open, as a QUIC
// connection does for a moment after the peer closed it: its Connect finds the peer
// connected and dials nothing, and identify on the connection is long over.
type staleHost struct {
	host.Host
	c network.Conn
}

type staleNet struct {
	network.Network
	c network.Conn
}

type staleConn struct{ network.Conn }

type doneIDs struct{ identify.IDService }

func (h staleHost) Network() network.Network                     { return staleNet{h.Host.Network(), h.c} }
func (h staleHost) Connect(context.Context, peer.AddrInfo) error { return nil }
func (h staleHost) IDService() identify.IDService {
	return doneIDs{h.Host.(interface{ IDService() identify.IDService }).IDService()}
}
func (n staleNet) ConnsToPeer(id peer.ID) []network.Conn {
	if id != n.c.RemotePeer() {
		return n.Network.ConnsToPeer(id)
	}
	return []network.Conn{staleConn{n.c}}
}
func (staleConn) IsClosed() bool { return false }
func (doneIDs) IdentifyWait(network.Conn) <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

// A connection that was open before connect, such as the routing table's first dial to a
// bootstrap peer, counts only once the peer answers on it. A peer that refused this node
// closed it, though the connection may still report itself open, and a peer that admits
// this node answers.
func TestConnectOldConnection(t *testing.T) {
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeClient), testSettings(t, ModeClient)
	b := keyFor(t, sb)
	keyFor(t, sa)
	keyFor(t, sc)
	a := start(t, sa, Network{ID: "acme", Peers: []Peer{{ID: b.String()}}})
	ai, err := peer.AddrInfoFromString(addr(t, a, "quic-v1"))
	if err != nil {
		t.Fatal(err)
	}
	onlyA := Network{ID: "acme", Peers: []Peer{{ID: ai.ID.String()}}} // no bootstrap: nothing dials early
	open := func(nd *Node) network.Conn {
		t.Helper()
		nd.h.Peerstore().AddAddrs(ai.ID, ai.Addrs, time.Hour)
		c, err := nd.h.Network().DialPeer(t.Context(), ai.ID)
		if err != nil {
			t.Fatal(err)
		}
		<-nd.h.(interface{ IDService() identify.IDService }).IDService().IdentifyWait(c)
		return c
	}

	nb := start(t, sb, onlyA)
	open(nb)
	if err := nb.connect(t.Context(), *ai); err != nil {
		t.Errorf("the admitted peer's open connection was refused: %v", err)
	}

	nc := start(t, sc, onlyA)
	c := open(nc)
	testwait.Eventually(t, "a closes the stranger's connection", c.IsClosed)
	nc.h = staleHost{nc.h, c}
	if err := nc.connect(t.Context(), *ai); !errors.Is(err, errRefused) {
		t.Errorf("connect over a connection the peer closed returned %v, want a refusal", err)
	}
}

// A key file LoadKey makes, the new CA key of a rekey among them, is readable by its owner
// alone, and a copy that others can read is refused.
func TestLoadKeyCreatesOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys", "new-ca.key")
	if _, _, err := LoadKey(path, true); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600: %v", fi, err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadKey(path, false); err == nil {
		t.Fatal("a key file others can read was loaded")
	}
}

// A node made from an in-memory key has that key's peer id and never touches the key path:
// the directory is missing, so a read or a write would fail or show.
func TestNewWithKeyInMemory(t *testing.T) {
	k, _, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := peer.IDFromPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	s := testSettings(t, ModeClient)
	s.Dir = filepath.Join(t.TempDir(), "missing", "never-made")
	n := Network{ID: "acme"}
	s.Networks = []Network{n}
	s.SetDefaults()
	nd, err := NewWithKey(s, s.Networks[0], k)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nd.Close() })
	if nd.ID() != want {
		t.Fatalf("id %s, want %s", nd.ID(), want)
	}
	if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
		t.Fatalf("the node dir was touched: %v", err)
	}
}

func TestNewWithKeyRefusesOtherTypes(t *testing.T) {
	s := testSettings(t, ModeClient)
	n := Network{ID: "acme"}
	k, _, err := crypto.GenerateECDSAKeyPair(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, key := range map[string]crypto.PrivKey{"ecdsa": k, "nil": nil} {
		if _, err := NewWithKey(s, n, key); err == nil || !strings.Contains(err.Error(), "not ed25519") {
			t.Errorf("%s: err = %v, want not ed25519", name, err)
		}
	}
}

// FreeListen picks ports no network of the settings listens on, and one network may share
// p2p.listen while a second must set its own (issue #1583).
func TestFreeListenAndSharedListen(t *testing.T) {
	s := Settings{Networks: []Network{{ID: "a"}, {ID: "b", Listen: []string{"/ip4/0.0.0.0/tcp/4301"}}}}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Errorf("one network on p2p.listen and one on its own: %v", err)
	}
	s.Networks = append(s.Networks, Network{ID: "c"})
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "its own listen") {
		t.Errorf("two networks on p2p.listen: %v", err)
	}
	both, err := s.FreeListen(false)
	if err != nil || len(both) != 2 || !strings.Contains(both[0], "/udp/") || !strings.Contains(both[1], "/tcp/") {
		t.Errorf("FreeListen: %v %v", both, err)
	}
	tcp, err := s.FreeListen(true)
	if err != nil || len(tcp) != 1 || !strings.Contains(tcp[0], "/tcp/") || len(TCPOnly(both)) != 1 {
		t.Errorf("FreeListen tcp only: %v %v", tcp, err)
	}
}

// A network on p2p.listen and a second with an explicit listen on the same port is refused at
// Validate, in either order, and the same port number on another protocol is not (issue #1583).
func TestValidateSharedListenPortCollides(t *testing.T) {
	const quic, tcp = "/ip4/0.0.0.0/udp/4301/quic-v1", "/ip4/0.0.0.0/tcp/4301"
	for name, c := range map[string]struct {
		nets    []Network
		wantErr string
	}{
		"explicit after shared":  {[]Network{{ID: "a"}, {ID: "b", Listen: []string{tcp}}}, "networks[1].listen[0]"},
		"explicit before shared": {[]Network{{ID: "b", Listen: []string{quic}}, {ID: "a"}}, "networks[1].listen"},
		"other port":             {[]Network{{ID: "a"}, {ID: "b", Listen: []string{"/ip4/0.0.0.0/tcp/4399"}}}, ""},
	} {
		s := Settings{Listen: []string{quic, tcp}, Networks: c.nets}
		s.SetDefaults()
		err := s.Validate()
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr) || !strings.Contains(err.Error(), "is also")):
			t.Errorf("%s: err = %v, want %q", name, err, c.wantErr)
		}
	}
}

// FreeListen gives a TCP port and the same UDP port, skips a port another network lists, p2p.listen
// lists or another process holds on UDP, and changes no setting.
func TestFreeListenSkipsTakenPorts(t *testing.T) {
	hold := func() (net.Listener, int) {
		l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "0.0.0.0:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l, l.Addr().(*net.TCPAddr).Port
	}
	l1, otherNet := hold()
	l2, viaListen := hold()
	l3, udpBusy := hold()
	l4, free := hold()
	_ = l1.Close()
	_ = l2.Close()
	_ = l3.Close()
	_ = l4.Close()
	u, err := new(net.ListenConfig).ListenPacket(t.Context(), "udp", "0.0.0.0:"+strconv.Itoa(udpBusy)) // another process holds this UDP port
	if err != nil {
		t.Skipf("udp port %d taken: %v", udpBusy, err)
	}
	t.Cleanup(func() { _ = u.Close() })

	// The probe offers the taken ports first, then the free one, as the OS would by chance.
	offer := []int{otherNet, viaListen, udpBusy, free}
	old := probeTCP
	t.Cleanup(func() { probeTCP = old })
	probeTCP = func(ctx context.Context) (net.Listener, error) {
		p := offer[0]
		offer = offer[1:]
		return new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(p))
	}
	s := Settings{
		Listen: []string{"/ip4/0.0.0.0/tcp/" + strconv.Itoa(viaListen)},
		Networks: []Network{
			{ID: "a"},
			{ID: "b", Listen: []string{"/ip4/0.0.0.0/udp/" + strconv.Itoa(otherNet) + "/quic-v1"}},
		},
	}
	before := slices.Clone(s.Networks[1].Listen)
	got, err := s.FreeListen(false)
	if err != nil || len(got) != 2 {
		t.Fatalf("FreeListen = %v, %v", got, err)
	}
	fp := strconv.Itoa(free)
	if got[0] != "/ip4/0.0.0.0/udp/"+fp+"/quic-v1" || got[1] != "/ip4/0.0.0.0/tcp/"+fp {
		t.Errorf("FreeListen = %v, want the TCP and UDP port %s", got, fp)
	}
	if len(s.Networks) != 2 || len(s.Networks[0].Listen) != 0 || !slices.Equal(s.Networks[1].Listen, before) || len(s.Listen) != 1 {
		t.Errorf("FreeListen changed the settings: %+v", s)
	}
}

// A node that started while its bootstrap peer was down connects to it once it is up, with
// no restart: the dial loop tries a bootstrap peer that is not connected again, and a
// bootstrap peer reached stays out of the loop's dials (issue 1904).
func TestBootstrapRetriedAfterStart(t *testing.T) {
	sa, sc := testSettings(t, ModeServer), testSettings(t, ModeClient)
	c := keyFor(t, sc)
	a := keyFor(t, sa)
	first := start(t, sa, Network{ID: "acme", Peers: []Peer{{ID: c.String()}}})
	listen := strings.Split(addr(t, first, "tcp"), "/p2p/")[0] // the fixed address a restarted peer takes
	_ = first.Close()

	nc := start(t, sc, Network{ID: "acme", Bootstrap: []string{listen + "/p2p/" + a.String()}})
	nc.bootMin = 10 * time.Millisecond
	if err := nc.Start(t.Context()); err == nil {
		t.Fatal("Start succeeded with the bootstrap peer down")
	}
	nc.mu.Lock()
	seeded := nc.bootTried[a].fails // Start's failed dial starts the backoff, so the loop does not dial again at once
	nc.mu.Unlock()
	if seeded == 0 {
		t.Fatal("Start left no backoff for the bootstrap peer it failed to reach")
	}
	testwait.Eventually(t, "the first dial run ends", func() bool { return !nc.dialing.Load() })

	sa.Listen = []string{listen}
	up := start(t, sa, Network{ID: "acme", Peers: []Peer{{ID: c.String()}}})
	testwait.Eventually(t, "the node reaches its bootstrap peer after Start", func() bool {
		nc.goDialMembers() // what each expire tick does
		return connected(nc, up.ID())
	})

	testwait.Eventually(t, "the dial loop is idle", func() bool { return !nc.dialing.Load() })
	// With the peer connected a run dials nothing.
	before := len(up.h.Network().ConnsToPeer(c))
	nc.dialBootstrap(t.Context(), time.Now().Add(time.Hour))
	if n := len(up.h.Network().ConnsToPeer(c)); n != before {
		t.Errorf("a connected bootstrap peer was dialed again: %d connections, want %d", n, before)
	}
}

// BenchmarkDialBootstrapConnected is the expire tick's bootstrap work when every bootstrap
// peer is connected: a parse and a connectedness check each, no dial.
func BenchmarkDialBootstrapConnected(b *testing.B) {
	sa, sc := testSettings(b, ModeServer), testSettings(b, ModeClient)
	c := keyFor(b, sc)
	keyFor(b, sa)
	a := start(b, sa, Network{ID: "acme", Peers: []Peer{{ID: c.String()}}})
	nc := start(b, sc, Network{ID: "acme", Bootstrap: []string{addr(b, a, "tcp")}})
	if err := nc.Start(b.Context()); err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		nc.dialBootstrap(b.Context(), now)
	}
}
