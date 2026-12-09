package authority

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/testwait"
)

// synced holds the name of every log file the tests' Store "synced", for TestStoreSyncsEachBatch.
var synced sync.Map

// TestMain takes the disk out of the Raft commit path. Each lease round waits for a Barrier
// that commits through two fsyncs of the log, and on a loaded machine one fsync took up to
// 1.6 s, longer than the L/4 a round gets: the test then saw a lapse that no lease logic
// causes (#1094, #1095). The lease and Raft tests prove timing, not durability; the Store's
// sync is proved by TestStoreSyncsEachBatch.
func TestMain(m *testing.M) {
	syncLog = func(f *os.File) error { synced.Store(f.Name(), true); return nil }
	os.Exit(m.Run())
}

// member is one node of a test group on a real libp2p host on loopback.
type member struct {
	nd     *p2p.Node
	ly     *Layer
	tr     *raft.NetworkTransport
	g      *Group
	log    *p2p.LogV2
	le     *Lease
	off    atomic.Int64 // added to the member's clock
	fake   bool         // the clock is fakeStart plus off alone: time moves only when a test adds to off
	once   sync.Once
	voters []*member // the cluster's voters, m among them
	real   bool      // Raft's default timeouts and LeaseTerm, not the fast test ones
}

// testL is the lease term in tests.
const testL = 2 * time.Second

// fakeStart is where a fake lease clock begins.
const fakeStart = time.Hour

// clock is the member's lease clock: the boot clock moved by off, or under fake only off.
func (m *member) clock() time.Duration {
	if m.fake {
		return fakeStart + time.Duration(m.off.Load())
	}
	return Boottime() + time.Duration(m.off.Load())
}

// advance moves the fake lease clock of every one of ms by d.
func advance(d time.Duration, ms ...*member) {
	for _, m := range ms {
		m.off.Add(int64(d))
	}
}

// kill stops the member as a crash would look to its peers.
func (m *member) kill() {
	m.once.Do(func() {
		_ = m.nd.Close()
		if m.le != nil {
			m.le.Close()
		}
		if m.g != nil {
			_ = m.g.Close()
			_ = m.tr.Close()
		}
	})
}

// cluster starts n nodes on one list network that admits all of them, and an authority
// group of the first voters, each holding a lease on its own clock. The rest are admitted
// peers outside the voter set.
func cluster(tb testing.TB, n, voters int) (p2p.Network, []*member) {
	tb.Helper()
	return clusterOf(tb, n, voters, false)
}

// clusterOf is cluster, with Raft's default timeouts and LeaseTerm when real.
func clusterOf(tb testing.TB, n, voters int, real bool) (p2p.Network, []*member) {
	tb.Helper()
	return clusterClock(tb, n, voters, real, false)
}

// fakeCluster is cluster with a fake lease clock: it stays at fakeStart until advance.
func fakeCluster(tb testing.TB, n, voters int) (p2p.Network, []*member) {
	tb.Helper()
	return clusterClock(tb, n, voters, false, true)
}

// clusterClock is clusterOf, with the lease clocks fake when fake.
func clusterClock(tb testing.TB, n, voters int, real, fake bool) (p2p.Network, []*member) {
	tb.Helper()
	off := false
	net := p2p.Network{ID: "acme", KeyFile: "acme.key"}
	ss := make([]p2p.Settings, n)
	for i := range ss {
		ss[i] = p2p.Settings{Enabled: true, Mode: p2p.ModeServer, Dir: tb.TempDir(),
			Listen: []string{"/ip4/127.0.0.1/tcp/0"}, NAT: p2p.NAT{PortMap: &off, AutoNAT: &off, HolePunching: &off}}
		_, id, err := p2p.LoadKey(ss[i].KeyPath(net), true)
		if err != nil {
			tb.Fatal(err)
		}
		net.Peers = append(net.Peers, p2p.Peer{ID: id.String(), Name: fmt.Sprint(i)})
	}
	ms := make([]*member, n)
	for i, s := range ss {
		s.Networks = []p2p.Network{net}
		s.SetDefaults()
		if err := s.Validate(); err != nil {
			tb.Fatal(err)
		}
		nd, err := p2p.New(s, s.Networks[0])
		if err != nil {
			tb.Fatal(err)
		}
		ms[i] = &member{nd: nd, real: real, fake: fake}
		tb.Cleanup(ms[i].kill)
	}
	var servers []raft.Server
	for i, m := range ms {
		for _, o := range ms {
			if o != m {
				m.nd.Host().Peerstore().AddAddrs(o.nd.ID(), o.nd.Self().Listen, peerstore.PermanentAddrTTL)
			}
		}
		if i < voters {
			servers = append(servers, raft.Server{ID: raft.ServerID(m.nd.ID().String()), Address: raft.ServerAddress(m.nd.ID().String())})
		}
	}
	ids := make([]peer.ID, voters)
	for i := range ids {
		ids[i] = ms[i].nd.ID()
	}
	for _, m := range ms[:voters] {
		m.voters = ms[:voters]
		m.open(tb, net.ID, ids, servers)
	}
	return net, ms
}

// open starts m's layer, group and lease on network, with boot as the bootstrap voters,
// bootstrapped with servers, or none for a member that joins once the leader adds it.
func (m *member) open(tb testing.TB, network string, boot []peer.ID, servers []raft.Server) {
	tb.Helper()
	m.log = p2p.NewLogV2("acme", nil)
	ly, err := Listen(m.nd.Host(), network, m.log, boot...)
	if err != nil {
		tb.Fatal(err)
	}
	conf := raft.DefaultConfig()
	conf.LocalID = raft.ServerID(m.nd.ID().String())
	conf.LogOutput = io.Discard
	l := LeaseTerm
	if !m.real {
		conf.HeartbeatTimeout = 150 * time.Millisecond
		conf.ElectionTimeout = 150 * time.Millisecond
		conf.LeaderLeaseTimeout = 100 * time.Millisecond
		conf.CommitTimeout = 5 * time.Millisecond
		l = testL
	}
	m.ly, m.tr = ly, raft.NewNetworkTransport(ly, 3, 2*time.Second, io.Discard)
	if m.g, err = Open(tb.TempDir(), conf, m.tr, servers, m.log); err != nil {
		tb.Fatal(err)
	}
	m.le = StartLease(m.g, ly, l, m.clock)
}

// leader waits for one of ms to lead and returns it.
func leader(tb testing.TB, ms ...*member) *member {
	tb.Helper()
	var lead *member
	testwait.Eventually(tb, "a leader", func() bool {
		for _, m := range ms {
			if m.g.State() == raft.Leader {
				lead = m
				return true
			}
		}
		return false
	})
	return lead
}

// apply commits fr on m, the leader. A frame whose commit is lost with the lead is sent
// again through the voter m then follows: a frame already in the log is taken as a no-op.
func apply(tb testing.TB, m *member, fr ...[]byte) {
	tb.Helper()
	for i, f := range fr {
		for err := m.g.commit(f, 2*time.Second); err != nil; err = m.g.commit(f, 2*time.Second) {
			if !lostLead(err) {
				tb.Fatalf("apply %d: %v", i, err)
			}
			m = follows(tb, m)
		}
	}
}

// lostLead reports whether err is a commit that failed because its node lost the lead, the
// entry committed or not.
func lostLead(err error) bool {
	return errors.Is(err, raft.ErrLeadershipLost) || errors.Is(err, raft.ErrNotLeader)
}

// follows waits for m to hear of a voter that leads and returns it, m itself included.
func follows(tb testing.TB, m *member) *member {
	tb.Helper()
	var lead *member
	testwait.Eventually(tb, "a voter that leads", func() bool {
		addr, _ := m.g.LeaderWithID()
		for _, o := range m.voters {
			if string(addr) == o.nd.ID().String() && o.g.State() == raft.Leader {
				lead = o
				return true
			}
		}
		return false
	})
	return lead
}

// converge waits for every member to hold want's log.
func converge(t *testing.T, want *p2p.LogV2, ms ...*member) {
	t.Helper()
	for _, m := range ms {
		for end := time.Now().Add(5 * time.Second); m.log.Len() < want.Len() && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
		}
		sameLog(t, m.log, want)
	}
}

// Three voters over libp2p elect a leader and commit; every one applies the same log.
// A group of one commits too.
func TestGroupOverLibp2p(t *testing.T) {
	for _, n := range []int{3, 1} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			fr, id := frames(t)
			_, ms := cluster(t, n, n)
			apply(t, leader(t, ms...), fr...)
			want := p2p.NewLogV2("acme", nil)
			for _, f := range fr {
				if _, err := want.Append(f); err != nil {
					t.Fatal(err)
				}
			}
			converge(t, want, ms...)
			for _, m := range ms {
				if !reads(m.log, id) {
					t.Fatal("the granted node is denied")
				}
			}
		})
	}
}

// A peer the gater admits but that is not a voter gets no authority or lease stream: it is
// reset before Raft or the lease reads a byte, while a voter's stays open.
func TestNonVoterRefused(t *testing.T) {
	net, ms := cluster(t, 3, 2)
	leader(t, ms[:2]...)
	var timeout interface{ Timeout() bool }
	if err := talk(ms[1], ms[0], p2p.Proto(net.ID, "authority")); !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("a voter's stream: %v, want it open until the deadline", err)
	}
	for _, p := range []protocol.ID{p2p.Proto(net.ID, "authority"), p2p.Proto(net.ID, "lease")} {
		if err := talk(ms[2], ms[0], p); !errors.Is(err, network.ErrReset) {
			t.Fatalf("a non-voter's %s stream: %v, want a reset", p, err)
		}
	}
}

// propose commits the signed certificate c through l, the leader, proposed by key. One
// whose commit is lost with the lead is looked for on the voter l then follows, once that
// voter has applied all it committed, and proposed again only if it is not there.
func propose(tb testing.TB, l *member, key ed25519.PrivateKey, c []byte) {
	tb.Helper()
	want, _, err := p2p.ParseCert(c)
	if err != nil {
		tb.Fatal(err)
	}
	for {
		_, err := l.g.Add(key, p2p.Draft{Kind: p2p.KindEpoch, F: [][]byte{c}}, time.Second)
		if err == nil {
			return
		}
		if !lostLead(err) {
			tb.Fatal(err)
		}
		for l = follows(tb, l); lostLead(l.g.Barrier(time.Second).Error()); l = follows(tb, l) {
		}
		if l.log.Snapshot().Cert().Epoch == want.Epoch {
			return
		}
	}
}

// install commits a certificate of epoch, lasting until notAfter, for the group ms, proposed
// by the first of ms through l, and waits for every member of all to hold it.
func install(t testing.TB, l *member, epoch uint64, notAfter int64, all []*member, ms ...*member) {
	t.Helper()
	propose(t, l, nodeKey(t, ms[0]), cert(t, epoch, notAfter, ms...))
	installed(t, epoch, 5*time.Second, all...)
}

// installed waits up to wait for every member of all to hold the certificate of epoch.
func installed(t testing.TB, epoch uint64, wait time.Duration, all ...*member) {
	t.Helper()
	for _, m := range all {
		for end := time.Now().Add(wait); m.log.Snapshot().Cert().Epoch != epoch; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("epoch %d not installed", epoch)
			}
		}
	}
}

// A voter whose dial failed once is dialed again at once: the swarm's backoff for it, 5 s after
// one failure and more after more, bars no stream of the authority, the lease or the co-sign.
func TestDialAfterFailure(t *testing.T) {
	_, ms := cluster(t, 2, 2)
	a, b := ms[0], ms[1]
	leader(t, a, b)
	bo := a.nd.Host().Network().(*swarm.Swarm).Backoff()
	for _, ad := range b.nd.Host().Addrs() {
		bo.AddBackoff(b.nd.ID(), ad) // what a failed dial leaves behind
	}
	if err := a.nd.Host().Network().ClosePeer(b.nd.ID()); err != nil {
		t.Fatal(err)
	}
	// b's Raft may dial a back at the same moment and fail this dial the way the first one
	// failed; callers retry that. What must never come back is the backoff itself.
	c, err := a.ly.Dial(raft.ServerAddress(b.nd.ID().String()), time.Second)
	if errors.Is(err, swarm.ErrDialBackoff) {
		t.Fatalf("dial a voter that failed once: %v", err)
	}
	if err == nil {
		_ = c.Close()
	}
}

// Once a certificate is installed it is the voter set: a bootstrap voter it leaves out is
// reset on the authority and the lease protocol, a member it names is not.
func TestCertVoterSet(t *testing.T) {
	fr, _ := frames(t)
	net, ms := cluster(t, 3, 3)
	l := leader(t, ms...)
	apply(t, l, fr...)
	in, out := others(l, ms)[0], others(l, ms)[1]
	var timeout interface{ Timeout() bool }
	if err := talk(out, l, p2p.Proto(net.ID, "authority")); !errors.As(err, &timeout) {
		t.Fatalf("a bootstrap voter before the certificate: %v, want it open", err)
	}
	install(t, l, 1, time.Now().Add(time.Hour).Unix(), []*member{l, in}, l, in) // out may be cut before it hears of its removal
	for _, p := range []protocol.ID{p2p.Proto(net.ID, "authority"), p2p.Proto(net.ID, "lease")} {
		if err := talk(out, l, p); !errors.Is(err, network.ErrReset) {
			t.Fatalf("a voter the certificate leaves out, on %s: %v, want a reset", p, err)
		}
		if err := talk(in, l, p); errors.Is(err, network.ErrReset) {
			t.Fatalf("a voter the certificate names, on %s: reset", p)
		}
	}
}

// A stream a voter opened before a certificate removed it is reset on its next use, not
// only at the lease's next cut: every lease is closed so no cut can run.
func TestStreamEndsWithVoter(t *testing.T) {
	fr, _ := frames(t)
	net, ms := cluster(t, 3, 3)
	l := leader(t, ms...)
	apply(t, l, fr...)
	in, out := others(l, ms)[0], others(l, ms)[1]
	for _, m := range ms {
		m.le.Close()
	}
	s, err := out.nd.Host().NewStream(context.Background(), l.nd.ID(), p2p.Proto(net.ID, "authority"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Reset() }()
	// The protocol is negotiated on first use: read once so the leader has accepted the stream.
	_ = s.SetDeadline(time.Now().Add(testL / 8))
	var timeout interface{ Timeout() bool }
	if _, err := s.Read(make([]byte, 1)); !errors.As(err, &timeout) {
		t.Fatalf("a voter's open stream: %v, want it open until the deadline", err)
	}
	install(t, l, 1, time.Now().Add(time.Hour).Unix(), []*member{l, in}, l, in)
	_ = s.SetDeadline(time.Now().Add(testL / 8))
	_, _ = s.Write([]byte{0})
	if _, err := s.Read(make([]byte, 1)); !errors.Is(err, network.ErrReset) {
		t.Fatalf("an open stream of a removed voter: %v, want a reset", err)
	}
}

// A 3-node group renewed to a certificate that swaps one voter for a new node ends with
// raft's configuration equal to the certificate's group, and the new node replicates.
func TestCertConfig(t *testing.T) {
	fr, _ := frames(t)
	net, ms := cluster(t, 4, 3)
	ids := []peer.ID{ms[0].nd.ID(), ms[1].nd.ID(), ms[2].nd.ID()}
	ms[3].open(t, net.ID, ids, nil)
	l := leader(t, ms[:3]...)
	apply(t, l, fr...)
	install(t, l, 1, time.Now().Add(time.Hour).Unix(), ms[:3], ms[:3]...)
	group := append(others(others(l, ms[:3])[0], ms[:3]), ms[3])
	install(t, l, 2, time.Now().Add(time.Hour).Unix(), group, group...)

	want := make([]string, len(group))
	for i, m := range group {
		want[i] = m.nd.ID().String()
	}
	slices.Sort(want)
	var got []string
	for end := time.Now().Add(10 * time.Second); !slices.Equal(got, want); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("raft's configuration is %v, want %v", got, want)
		}
		f := leader(t, group...).g.GetConfiguration()
		if f.Error() != nil {
			continue
		}
		got = got[:0]
		for _, s := range f.Configuration().Servers {
			got = append(got, string(s.ID))
		}
		slices.Sort(got)
	}
}

// BenchmarkVoter is the voter check of an authority or lease stream against an installed
// certificate of three keys.
func BenchmarkVoter(b *testing.B) {
	fr, _ := frames(b)
	_, ms := cluster(b, 3, 3)
	l := leader(b, ms...)
	apply(b, l, fr...)
	install(b, l, 1, time.Now().Add(time.Hour).Unix(), ms, ms...)
	id := ms[2].nd.ID()
	b.ReportAllocs()
	for b.Loop() {
		if !l.ly.voter(id) {
			b.Fatal("not a voter")
		}
	}
}

// talk opens a stream from a to b on p, writes a byte and reads, for an eighth of a lease
// term: less than the quarter term the lease handler waits for a request, so that a stream
// the voter check let through ends here by the deadline and never by the handler's reset.
func talk(a, b *member, p protocol.ID) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	s, err := a.nd.Host().NewStream(ctx, b.nd.ID(), p)
	if err != nil {
		return err
	}
	defer func() { _ = s.Reset() }()
	_ = s.SetDeadline(time.Now().Add(testL / 8))
	if _, err := s.Write([]byte{0}); err != nil {
		return err
	}
	_, err = s.Read(make([]byte, 1))
	return err
}

// BenchmarkCommit3 is one entry committed by three voters over libp2p on loopback,
// measured at the leader from Apply to its commit.
func BenchmarkCommit3(b *testing.B) {
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	src := founded(b, ca, guardianKeys, 3)
	fr := append(src.Since(0), make([][]byte, b.N)...)
	for i := 1; i < len(fr); i++ {
		d := p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{fmt.Appendf(nil, "p%d", i), []byte("person")}}
		var err error
		if fr[i], err = src.Add(ca, d); err != nil {
			b.Fatal(err)
		}
	}
	_, ms := cluster(b, 3, 3)
	l := leader(b, ms...)
	apply(b, l, fr[0])
	b.ResetTimer()
	apply(b, l, fr[1:]...)
}

// streams are the open streams on p that m holds with from.
func streams(m, from *member, p protocol.ID) []network.Stream {
	var ss []network.Stream
	for _, c := range m.nd.Host().Network().ConnsToPeer(from.nd.ID()) {
		for _, s := range c.GetStreams() {
			if s.Protocol() == p {
				ss = append(ss, s)
			}
		}
	}
	return ss
}

// A certificate that leaves the leader out cuts it off within one renewal: it holds no lease,
// the authority streams it had open to the group are reset, no voter dials it again, and the
// two it names elect and lease among themselves.
func TestRemovedLeader(t *testing.T) {
	fr, _ := frames(t)
	net, ms := cluster(t, 3, 3)
	l := leader(t, ms...)
	apply(t, l, fr...)
	leased(t, ms...)
	rest, p := others(l, ms), p2p.Proto(net.ID, "authority")
	var open []network.Stream
	for _, m := range rest {
		open = append(open, streams(m, l, p)...)
	}
	if len(open) == 0 {
		t.Fatal("no authority stream from the leader")
	}
	install(t, l, 1, time.Now().Add(time.Hour).Unix(), ms, rest...)
	for end := time.Now().Add(testL / 2); l.le.Leased(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the removed leader still holds a lease")
		}
	}
	for end := time.Now().Add(testL); ; time.Sleep(5 * time.Millisecond) {
		var left int
		for _, m := range rest {
			for _, s := range streams(m, l, p) {
				if slices.ContainsFunc(open, func(o network.Stream) bool { return o.ID() == s.ID() }) {
					left++
				}
			}
		}
		if left == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d of the removed leader's %d authority streams still open", left, len(open))
		}
	}
	if c, err := rest[0].ly.Dial(raft.ServerAddress(l.nd.ID().String()), time.Second); err == nil {
		_ = c.Close()
		t.Fatal("a voter dialled the removed leader")
	}
	leader(t, rest...)
	leased(t, rest...)
	if l.le.Leased() {
		t.Fatal("the removed leader holds a lease")
	}
}
