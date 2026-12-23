package p2p

import (
	"context"
	"os"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/testwait"
)

// With p2p off the service lists no networks, and a network it does not run is NOT_FOUND,
// an empty one INVALID_ARGUMENT, for GetSelf and ListPeers alike.
func TestServerWithoutNetworks(t *testing.T) {
	s := NewServer(nil, nil)
	res, err := s.ListNetworks(t.Context(), &p2pv1.ListNetworksRequest{})
	if err != nil || len(res.GetNetworks()) != 0 {
		t.Fatalf("list networks: %v %v", res, err)
	}
	for _, c := range []struct {
		network string
		want    codes.Code
	}{{"", codes.InvalidArgument}, {"acme", codes.NotFound}} {
		_, err := s.GetSelf(t.Context(), &p2pv1.GetSelfRequest{Network: c.network})
		if status.Code(err) != c.want {
			t.Errorf("GetSelf(%q): %v, want %s", c.network, err, c.want)
		}
		_, err = s.ListPeers(t.Context(), &p2pv1.ListPeersRequest{Network: c.network})
		if status.Code(err) != c.want {
			t.Errorf("ListPeers(%q): %v, want %s", c.network, err, c.want)
		}
	}
}

// A network the saved settings hold and no node runs is listed with restart_required, its
// peer ID from its key file and counts of 0; a running one is not.
func TestServerListNetworksStopped(t *testing.T) {
	s := testSettings(t, ModeServer)
	keyFor(t, s) // acme.key
	_, stoppedID, err := LoadKey(s.KeyPath(Network{ID: "beta"}), true)
	if err != nil {
		t.Fatal(err)
	}
	a := start(t, s, Network{ID: "acme"})
	saved := s
	saved.Networks = []Network{{ID: "acme"}, {ID: "beta"}}
	srv := NewServer([]*Node{a}, nil).WithOps(Ops{Saved: func(context.Context) (Settings, error) { return saved, nil }})
	res, err := srv.ListNetworks(t.Context(), &p2pv1.ListNetworksRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ns := res.GetNetworks()
	if len(ns) != 2 || ns[0].GetId() != "acme" || ns[1].GetId() != "beta" {
		t.Fatalf("networks: %v", ns)
	}
	if ns[0].GetRestartRequired() || ns[0].GetPeerId() != a.Self().ID.String() {
		t.Errorf("the running network: %v", ns[0])
	}
	if b := ns[1]; !b.GetRestartRequired() || b.GetPeerId() != stoppedID.String() || b.GetMembers() != 0 || b.GetConnected() != 0 {
		t.Errorf("the stopped network: %v", b)
	}
}

// A stopped network holds the CA key when its key file is in the node's folder and the network
// admits by members: a founder before its first start, not a waiting node or a list network.
func TestListNetworksStoppedHoldsCAKey(t *testing.T) {
	s := testSettings(t, ModeServer)
	_, ca, _ := testMeshCA(t)
	if err := os.WriteFile(s.CAKeyPath(Network{ID: "founder"}), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := s
	saved.Networks = []Network{
		{ID: "founder", CA: ca},
		{ID: "waiting", CA: ca},
		{ID: "listed", Admission: AdmitList},
	}
	got := map[string]bool{}
	srv := NewServer(nil, nil).WithOps(Ops{Saved: func(context.Context) (Settings, error) { return saved, nil }})
	res, err := srv.ListNetworks(t.Context(), &p2pv1.ListNetworksRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range res.GetNetworks() {
		got[n.GetId()] = n.GetHoldsCaKey()
		if !n.GetRestartRequired() || n.GetIsMember() {
			t.Errorf("%s: %v", n.GetId(), n)
		}
	}
	if len(got) != 3 || !got["founder"] || got["waiting"] || got["listed"] {
		t.Errorf("holds_ca_key of the stopped networks: %v", got)
	}
}

// BenchmarkServerListNetworks is ListNetworks over one running node, with the saved
// settings (one more network, not running) and without.
func BenchmarkServerListNetworks(b *testing.B) {
	s := testSettings(b, ModeServer)
	keyFor(b, s)
	_, _, err := LoadKey(s.KeyPath(Network{ID: "beta"}), true)
	if err != nil {
		b.Fatal(err)
	}
	a := start(b, s, Network{ID: "acme"})
	s.Networks = []Network{{ID: "acme"}, {ID: "beta"}}
	ctx := b.Context()
	req := &p2pv1.ListNetworksRequest{}
	for name, srv := range map[string]*Server{
		"running": NewServer([]*Node{a}, nil),
		"saved":   NewServer([]*Node{a}, nil).WithOps(Ops{Saved: func(context.Context) (Settings, error) { return s, nil }}),
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := srv.ListNetworks(ctx, req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// watchStream is a server stream that hands each message to a channel.
type watchStream struct {
	grpc.ServerStream
	ctx context.Context
	out chan *p2pv1.WatchPeersResponse
}

func (w *watchStream) Context() context.Context { return w.ctx }
func (w *watchStream) Send(m *p2pv1.WatchPeersResponse) error {
	w.out <- m
	return nil
}

// A member that joins appears in the WatchPeers stream, and one that leaves is gone from
// it; the stream ends when the caller goes away. A network it does not run is NOT_FOUND.
func TestServerWatchPeers(t *testing.T) {
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeClient)
	b := keyFor(t, sb)
	keyFor(t, sa)
	a := start(t, sa, Network{ID: "acme", Peers: []Peer{{ID: b.String(), Name: "laptop-1"}}})
	srv := NewServer([]*Node{a}, nil)
	srv.WatchEvery = 20 * time.Millisecond

	if err := srv.WatchPeers(&p2pv1.WatchPeersRequest{Network: "nope"}, &watchStream{ctx: t.Context()}); status.Code(err) != codes.NotFound {
		t.Fatalf("an unknown network: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st := &watchStream{ctx: ctx, out: make(chan *p2pv1.WatchPeersResponse, 16)}
	done := make(chan error, 1)
	go func() { done <- srv.WatchPeers(&p2pv1.WatchPeersRequest{Network: "acme"}, st) }()
	next := func(what string, ok func(*p2pv1.WatchPeersResponse) bool) {
		t.Helper()
		for {
			select {
			case m := <-st.out:
				if ok(m) {
					return
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("no message: %s", what)
			}
		}
	}
	next("the first, empty list", func(m *p2pv1.WatchPeersResponse) bool { return len(m.GetPeers()) == 0 })

	nb := start(t, sb, Network{ID: "acme", Bootstrap: []string{addr(t, a, "tcp")}})
	if err := nb.Start(ctx); err != nil {
		t.Fatal(err)
	}
	next("b joins", func(m *p2pv1.WatchPeersResponse) bool {
		p := m.GetPeers()
		return len(p) == 1 && p[0].GetPeerId() == b.String() && p[0].GetName() == "laptop-1"
	})
	_ = nb.Close()
	next("b leaves", func(m *p2pv1.WatchPeersResponse) bool { return len(m.GetPeers()) == 0 })

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the stream ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end when the caller went away")
	}
}

// ListMembers lists a member that is offline, a revoked one and an expired one, and marks
// the one that is connected; an open network has none.
func TestServerListMembers(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeClient)
	a, b, off1, gone, expired := keyFor(t, sa), keyFor(t, sb), randomID(t), randomID(t), randomID(t)
	admit(t, l, key, a, "bootstrap-1")
	admit(t, l, key, b, "laptop-b")
	admit(t, l, key, off1, "offline-1")
	admit(t, l, key, gone, "gone")
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: gone.String()}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: expired.String(), Name: "old", Expires: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	srv := NewServer([]*Node{na}, nil)
	list := func() map[string]*p2pv1.Member {
		t.Helper()
		res, err := srv.ListMembers(t.Context(), &p2pv1.ListMembersRequest{Network: "acme"})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*p2pv1.Member{}
		for _, m := range res.GetMembers() {
			out[m.GetName()] = m
		}
		return out
	}
	ms := list()
	if len(ms) != 5 {
		t.Fatalf("members: %v", ms)
	}
	if m := ms["offline-1"]; m == nil || m.GetPeerId() != off1.String() || !m.GetLive() || m.GetConnected() || m.GetExpires() != nil {
		t.Errorf("an offline member: %v", m)
	}
	if m := ms["gone"]; !m.GetRevoked() || m.GetLive() {
		t.Errorf("a revoked member: %v", m)
	}
	if m := ms["old"]; m.GetLive() || m.GetExpires() == nil {
		t.Errorf("an expired member: %v", m)
	}
	if ms["laptop-b"].GetConnected() {
		t.Error("laptop-b is not connected yet")
	}
	if ms["laptop-b"].GetLastSeen() != nil {
		t.Error("laptop-b was never connected and has a last_seen")
	}

	nb := start(t, sb, Network{ID: "acme", CA: ca, Bootstrap: []string{addr(t, na, "tcp")}})
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m := list()["laptop-b"]; !m.GetConnected() || m.GetLastSeen() != nil {
		t.Errorf("laptop-b is connected, so it has no last_seen: %v", m)
	}

	// Its last connection ends: the member says when. One never connected says nothing, and a
	// peer the log does not name is not recorded.
	before := time.Now()
	if err := nb.Close(); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "laptop-b has a last_seen", func() bool { return list()["laptop-b"].GetLastSeen() != nil })
	if m := list()["laptop-b"]; m.GetConnected() || m.GetLastSeen().AsTime().Before(before) || m.GetLastSeen().AsTime().After(time.Now()) {
		t.Errorf("laptop-b after it left: %v", m)
	}
	if m := list()["offline-1"]; m.GetLastSeen() != nil {
		t.Errorf("a member never connected: %v", m)
	}
	stranger := randomID(t)
	na.sawLeave(stranger, time.Now())
	if _, ok := na.lastSeen(stranger); ok {
		t.Error("a peer the log does not name was recorded")
	}

	so := testSettings(t, ModeClient)
	keyFor(t, so)
	open := NewServer([]*Node{start(t, so, Network{ID: "acme", KeyFile: "acme.key"})}, nil)
	res, err := open.ListMembers(t.Context(), &p2pv1.ListMembersRequest{Network: "acme"})
	if err != nil || len(res.GetMembers()) != 0 {
		t.Errorf("an open network: %v %v", res, err)
	}
	if _, err := srv.ListMembers(t.Context(), &p2pv1.ListMembersRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("an empty network: %v", err)
	}
}

// GetSelf and ListNetworks say whether this node is a live member of the log and whether it
// holds the CA key, so a client tells a founder (holds the key, no entry names it) from a node
// waiting to be admitted (neither) and from a member (issue #1583).
func TestSelfSaysMemberAndCAKey(t *testing.T) {
	r := newPairRig(t)
	for name, c := range map[string]struct {
		nd         *Node
		ca, member bool
	}{"founder": {r.admin, true, false}, "waiting": {r.joiner, false, false}} {
		got, err := NewServer([]*Node{c.nd}, nil).GetSelf(t.Context(), &p2pv1.GetSelfRequest{Network: "acme"})
		if err != nil || got.GetHoldsCaKey() != c.ca || got.GetIsMember() != c.member {
			t.Errorf("%s: GetSelf holds_ca_key=%v is_member=%v, want %v %v (%v)", name, got.GetHoldsCaKey(), got.GetIsMember(), c.ca, c.member, err)
		}
		list, err := NewServer([]*Node{c.nd}, nil).ListNetworks(t.Context(), &p2pv1.ListNetworksRequest{})
		if err != nil || len(list.GetNetworks()) != 1 || list.GetNetworks()[0].GetHoldsCaKey() != c.ca || list.GetNetworks()[0].GetIsMember() != c.member {
			t.Errorf("%s: ListNetworks %v %v", name, list, err)
		}
	}
	// The log decides membership: admitted is live, revoked is not.
	key, _, l := testMeshCA(t)
	id := randomID(t)
	if l.liveMember(id, time.Now()) {
		t.Error("a peer no entry names is a member")
	}
	admit(t, l, key, id, "m")
	if !l.liveMember(id, time.Now()) {
		t.Error("an admitted peer is not a member")
	}
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: id.String()}); err != nil {
		t.Fatal(err)
	}
	if l.liveMember(id, time.Now()) || (*Log)(nil).liveMember(id, time.Now()) {
		t.Error("a revoked peer or a missing log is a member")
	}
}
