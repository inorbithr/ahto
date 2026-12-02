package p2p

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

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
