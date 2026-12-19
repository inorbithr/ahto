package cli

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/testwait"
)

// loopNode is one node of the loopback network: its directory, the settings and network
// it runs with, and the node while it is up.
type loopNode struct {
	cfg  string // the config file the CLI runs with
	s    p2p.Settings
	n    p2p.Network
	id   peer.ID
	node *p2p.Node
}

// bindError says which of the requested listen addresses the node did not bind. libp2p
// starts a node that bound only some of them and logs the rest as a warning, so a node whose
// QUIC or TCP address was taken starts without it; the test must see that at once.
func bindError(want []string, got []ma.Multiaddr) error {
	for _, w := range want {
		kind := "/tcp/"
		if strings.Contains(w, "/udp/") {
			kind = "/udp/"
		}
		if !slices.ContainsFunc(got, func(m ma.Multiaddr) bool { return strings.Contains(m.String(), kind) }) {
			return fmt.Errorf("listen address %s was not bound; bound %v", w, got)
		}
	}
	return nil
}

// up starts the node and fails the test at once if it cannot start or did not bind every
// address it asked for. A first start asks for port 0 and learns the address after the bind;
// it keeps the addresses it bound, so a restarted node listens where its peers last dialed
// it. That port is not ours alone any more, so a restart retries for a moment (the old
// sockets close in the background) and then fails with the bind error.
func (ln *loopNode) up(t *testing.T) {
	t.Helper()
	want := ln.s.Listen
	restart := ln.node != nil
	var nd *p2p.Node
	var err error
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if nd, err = p2p.New(ln.s, ln.n); err == nil && ln.s.Mode == p2p.ModeServer {
			err = bindError(want, nd.Self().Listen)
			if err != nil {
				_ = nd.Close()
			}
		}
		if err == nil {
			break
		}
		if !restart || time.Now().After(deadline) {
			t.Fatalf("node did not start: %v", err)
		}
	}
	t.Cleanup(func() { _ = nd.Close() })
	ln.node = nd
	if ln.s.Mode == p2p.ModeServer {
		ln.s.Listen = nil
		for _, m := range nd.Self().Listen {
			ln.s.Listen = append(ln.s.Listen, m.String())
		}
	}
}

func (ln *loopNode) addr(t *testing.T) string {
	t.Helper()
	for _, m := range ln.node.Self().Listen {
		if strings.Contains(m.String(), "/tcp/") {
			return m.String() + "/p2p/" + ln.id.String()
		}
	}
	t.Fatalf("no tcp address in %v", ln.node.Self().Listen)
	return ""
}

func (ln *loopNode) sees(id peer.ID) bool {
	for _, p := range ln.node.Peers() {
		if p.ID == id {
			return true
		}
	}
	return false
}

// Three nodes on loopback run together: the admin node a founds the network and invites
// b and c, which join from the invite and are admitted; they trade the log and see each
// other; a restarted node is dialed at once and the first connect succeeds; a revoke closes
// the open connections of the revoked node and refuses its new ones.
func TestP2PMultiNode(t *testing.T) {
	f := newInviteFixture(t) // the admin's directory with the network founded
	mk := func(name string, listen ...string) *loopNode {
		dir := filepath.Join(f.dir, name)
		s := p2p.Settings{Enabled: true, Mode: p2p.ModeServer, Dir: dir, Listen: listen,
			NAT: p2p.NAT{PortMap: new(false), AutoNAT: new(false), HolePunching: new(false)}}
		s.SetDefaults()
		return &loopNode{s: s}
	}
	a := mk("admin", "/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1")
	a.cfg = f.adminCfg
	out, err := ahtoAt(t, a.cfg, "init", "--network", "acme")
	if err != nil {
		t.Fatal(err)
	}
	a.id, err = peer.Decode(regexp.MustCompile(`12D3\S+`).FindString(out))
	if err != nil {
		t.Fatalf("init printed %q: %v", out, err)
	}
	if _, err := ahtoAt(t, a.cfg, "admit", a.id.String(), "--network", "acme", "--name", "admin"); err != nil {
		t.Fatal(err)
	}
	caKey, _, err := p2p.LoadKey(a.s.CAKeyPath(p2p.Network{ID: "acme"}), false)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := p2p.PublicCA(caKey)
	if err != nil {
		t.Fatal(err)
	}
	a.n = p2p.Network{ID: "acme", CA: ca}
	a.up(t)

	// b and c join from an invite that names a as the bootstrap peer.
	invite, fingerprint := inviteFrom(t, a.cfg, "--bootstrap", a.addr(t))
	join := func(name string) *loopNode {
		ln := mk(name, "/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1")
		ln.cfg = filepath.Join(f.dir, name+".yaml")
		writeConfig(t, ln.cfg, fmt.Sprintf("p2p:\n  dir: %s\n", ln.s.Dir))
		t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, name+"-saved.yaml"))
		out, err := ahtoAt(t, ln.cfg, "join", invite, "--fingerprint", fingerprint, "--p2p-listen", "/ip4/127.0.0.1/tcp/0")
		m := regexp.MustCompile(`(?m)^peer id: (\S+)$`).FindStringSubmatch(out)
		if err != nil || m == nil {
			t.Fatalf("join %s: %q %v", name, out, err)
		}
		if ln.id, err = peer.Decode(m[1]); err != nil {
			t.Fatal(err)
		}
		ln.n = p2p.Network{ID: "acme", CA: ca, Bootstrap: []string{a.addr(t)}}
		if _, err := ahtoAt(t, a.cfg, "admit", m[1], "--network", "acme", "--name", name); err != nil {
			t.Fatal(err)
		}
		return ln
	}
	b, c := join("b"), join("c")
	if n, err := a.node.ReloadLog(); err != nil || n != 2 {
		t.Fatalf("a reloads its log: %d new entries, %v; want 2", n, err)
	}
	for _, ln := range []*loopNode{b, c} {
		ln.up(t)
		if err := ln.node.Start(t.Context()); err != nil {
			t.Fatalf("%s did not get in: %v", ln.id, err)
		}
	}

	// Members see each other: all three hold the same log, and b and c reach each other.
	want := a.node.Log().Fingerprint()
	for _, ln := range []*loopNode{b, c} {
		if got := ln.node.Log().Fingerprint(); got != want {
			t.Errorf("%s holds log %s, want %s", ln.id, got, want)
		}
		if !a.sees(ln.id) || !ln.sees(a.id) {
			t.Errorf("a and %s do not see each other", ln.id)
		}
	}
	testwait.Eventually(t, "b and c connect", func() bool { return b.sees(c.id) && c.sees(b.id) })

	// The bootstrap node restarts with the same key and directory; b dials it at once.
	if err := a.node.Close(); err != nil {
		t.Fatal(err)
	}
	a.up(t)
	if err := b.node.Start(t.Context()); err != nil {
		t.Fatalf("the first connect after a restart: %v", err)
	}
	if !a.sees(b.id) {
		t.Error("the restarted node does not see b after its connect")
	}

	// Revoking c closes its open connections and refuses its new ones.
	testwait.Eventually(t, "c connects to a again", func() bool { return a.sees(c.id) || c.node.Start(t.Context()) == nil })
	if _, err := ahtoAt(t, a.cfg, "revoke", c.id.String(), "--network", "acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.node.ReloadLog(); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a closes c", func() bool { return !a.sees(c.id) })
	testwait.Eventually(t, "b closes c", func() bool { return !b.sees(c.id) })
	testwait.Eventually(t, "c sees the close", func() bool { return !c.sees(a.id) && !c.sees(b.id) })
	if err := c.node.Start(t.Context()); err == nil {
		t.Error("the revoked node got back in")
	}
	if a.sees(c.id) || b.sees(c.id) {
		t.Error("a revoked node stayed connected")
	}
	if !a.sees(b.id) {
		t.Error("the revoke cut a member that was not revoked")
	}
}
