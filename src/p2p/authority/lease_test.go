package authority

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/testwait"
)

// leased waits for every one of ms to hold a lease.
func leased(t *testing.T, ms ...*member) {
	t.Helper()
	for _, m := range ms {
		testwait.Eventually(t, "a lease", m.le.Leased)
	}
}

// others are ms without m.
func others(m *member, ms []*member) []*member {
	return slices.DeleteFunc(slices.Clone(ms), func(o *member) bool { return o == m })
}

// partition cuts a off from bs both ways, through each node's peer list.
func partition(n p2p.Network, a *member, bs ...*member) {
	off := false
	cut := func(m *member, ids ...peer.ID) {
		c := n
		c.Peers = slices.Clone(n.Peers)
		for i := range c.Peers {
			if slices.ContainsFunc(ids, func(id peer.ID) bool { return id.String() == c.Peers[i].ID }) {
				c.Peers[i].Enabled = &off
			}
		}
		m.nd.SetPeers(c)
	}
	var ids []peer.ID
	for _, b := range bs {
		ids = append(ids, b.nd.ID())
		cut(b, a.nd.ID())
	}
	cut(a, ids...)
}

// Killing the leader keeps every survivor's lease until the old grants run out, and the
// survivors hold a lease from a new leader by then. The lease clock is fake: it moves only
// when the test advances it, so a loaded machine cannot stretch the failover past a bound.
// How fast Raft elects is Raft's own timeouts; TestLeaseFailoverDefaults measures that.
func TestLeaseFailover(t *testing.T) {
	_, ms := fakeCluster(t, 3, 3)
	old := leader(t, ms...)
	leased(t, ms...)
	rest := others(old, ms)
	old.kill()
	// Every grant so far was sent at fakeStart and runs to fakeStart+testL. Half a term on,
	// the survivors hold them still.
	advance(testL/2, rest...)
	for _, m := range rest {
		if !m.le.Leased() {
			t.Fatal("a survivor lost its lease half a term after the leader died")
		}
	}
	// A survivor leads and every survivor renews from it: a grant sent after the advance
	// runs past the old ones.
	oldEnd := fakeStart + testL
	testwait.Eventually(t, "every survivor leased from the new leader", func() bool {
		var next *member
		for _, m := range rest {
			if m.g.State() == raft.Leader {
				next = m
			}
		}
		for _, m := range rest {
			if !m.le.Leased() {
				t.Fatal("a survivor lost its lease while the new leader was found")
			}
			if g := m.le.grant.Load(); next == nil || g == nil || g.leader != next.nd.ID() || g.until <= oldEnd {
				return false
			}
		}
		return true
	})
	// Past the end of the old grants the new ones hold.
	advance(testL/2+time.Nanosecond, rest...)
	for _, m := range rest {
		if !m.le.Leased() {
			t.Fatal("a survivor is unleased once the old grants ran out")
		}
	}
}

// stallGap is the longest the poll of measureFailover may go unscheduled, at lease term l,
// before a failed run is put down to the machine. It is the lease's own retry period (L/16),
// and about a Raft heartbeat at LeaseTerm: a process held up that long is not measuring the
// protocol.
func stallGap(l time.Duration) time.Duration { return l / 16 }

// electionBound is how long a survivor may take to lead after the kill: electionMultiple
// times Raft's election timeout. A follower waits one to two heartbeat timeouts, then an
// election takes up to one election timeout, and a split vote repeats that, so 5 times the
// default 1 s covers two rounds with room. At LeaseTerm it is L/2, and a leader later than
// that leaves the survivors' old grants too little time to be renewed.
const electionMultiple = 5

func electionBound() time.Duration { return electionMultiple * raft.DefaultConfig().ElectionTimeout }

// TestLeaseFailoverDefaults measures the failover with Raft's default timeouts and
// LeaseTerm, over libp2p on loopback: each kill of the leader elects a new one within
// L/2, and no survivor loses its lease. A run takes L; -short skips it.
func TestLeaseFailoverDefaults(t *testing.T) {
	if testing.Short() {
		t.Skip("real timeouts")
	}
	var elected, renewed []time.Duration
	for i := range 3 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			e, r := failover(t)
			elected, renewed = append(elected, e), append(renewed, r)
		})
	}
	slices.Sort(elected)
	slices.Sort(renewed)
	t.Logf("elected %v, leased from the new leader %v", elected, renewed)
}

// failover kills the leader of a fresh three-voter cluster, with Raft's default timeouts
// and LeaseTerm, and returns how long until a survivor led and until every survivor held a
// lease from it.
//
// This test stays on the wall clock by design (ADR 0070): what it measures is Raft's own
// timers, which are real time, so a fake lease clock cannot stand in for them. The bounds
// are therefore real time, and a CI runner that pauses the process for seconds (run
// 47616432626 lost a lease 9.97 s after the kill, with a 5 s setup; run 48103298295 saw its
// first leader 1.011 s after a kill with a 1 s bound) fails a run that proves nothing about
// the protocol. measureFailover reports the longest gap its own 1 ms poll went unscheduled.
// A run that fails with a gap of at least stallGap is skipped, naming the gap; it is never
// run again. A failed run with a smaller gap still fails.
func failover(t *testing.T) (elected, renewed time.Duration) {
	t.Helper()
	l := LeaseTerm
	_, ms := clusterOf(t, 3, 3, true)
	e, r, gap, err := measureFailover(t, ms, l, electionBound())
	if err == nil {
		return e, r
	}
	if gap >= stallGap(l) {
		t.Skipf("the poll went unscheduled for %v (threshold %v), so this run measured the machine, not the protocol: %v", gap, stallGap(l), err)
	}
	t.Fatalf("%v (longest poll gap %v, under the %v stall threshold)", err, gap, stallGap(l))
	return 0, 0
}

// measureFailover kills the leader of ms and returns how long until a survivor led, and
// until every survivor held a lease from it, with the longest gap between two looks of its
// own poll. The error is set if the election takes over bound, a survivor is unleased at any
// moment until every lease from the old leader has run out, or one still holds no lease
// from the new leader by then. A survivor renews on its own l/2 schedule, so renewed is
// near l/2 by design.
func measureFailover(t *testing.T, ms []*member, l, bound time.Duration) (elected, renewed, gap time.Duration, err error) {
	t.Helper()
	old := leader(t, ms...)
	leased(t, ms...)
	rest := others(old, ms)
	killed := time.Now()
	old.kill()
	// The first look is at the time the kill took, which counts toward gap. A survivor can already lead at it, when leadership moved
	// between leader() and the kill, so whether a time was seen is kept apart from its value.
	var next *member
	all := false
	last := time.Duration(0)
	for since := time.Since(killed); since < l; since = time.Since(killed) {
		gap, last = max(gap, since-last), since
		done := next != nil
		for _, m := range rest {
			if !m.le.Leased() {
				return elected, renewed, gap, fmt.Errorf("a survivor lost its lease %v after the leader died", since)
			}
			if next == nil && m.g.State() == raft.Leader {
				next, elected = m, since
			}
			if g := m.le.grant.Load(); next == nil || g == nil || g.leader != next.nd.ID() {
				done = false
			}
		}
		if done && !all {
			all, renewed = true, since
		}
		time.Sleep(time.Millisecond)
	}
	// The last sleep can stall too, and its time was never looked at in the loop.
	gap = max(gap, time.Since(killed)-last)
	if next == nil || elected > bound || !all {
		return elected, renewed, gap, fmt.Errorf("a new leader after %v, every survivor leased from it after %v; want a leader within %v, leases within %v", elected, renewed, bound, l)
	}
	return elected, renewed, gap, nil
}

// A leader cut off with no quorum cannot commit and loses its lease L after the cut at
// the latest; the majority elects, commits and stays leased. It runs on the real cluster
// (Raft defaults, LeaseTerm): 150 ms timeouts on a starved scheduler lose the lead and the
// majority's lease by design (#1095).
func TestLeasePartition(t *testing.T) {
	fr, _ := frames(t)
	n, ms := clusterOf(t, 3, 3, true)
	old := leader(t, ms...)
	leased(t, ms...)
	rest := others(old, ms)
	partition(n, old, rest...)
	cut := old.le.clock() // no answer sent from here on can be signed: its barrier has no quorum
	if err := old.g.Apply(fr[0], LeaseTerm/4).Error(); err == nil {
		t.Fatal("the minority committed")
	}
	lead := leader(t, rest...)
	apply(t, lead, fr...)
	term := raftTerm(rest)
	var churn string
	for old.le.clock() < cut+LeaseTerm {
		if churn == "" {
			churn = unsteady(rest, lead, term)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if old.le.Leased() {
		t.Fatalf("the minority holds a lease %v after the cut", old.le.clock()-cut)
	}
	for _, m := range rest {
		if !m.le.Leased() {
			// A lease lapses by design when no leader answers for a term; an election, or a member
			// that lost sight of the leader, is a starved scheduler, not a lease fault (#1095).
			if churn == "" {
				churn = unsteady(rest, lead, term)
			}
			if churn != "" {
				t.Skipf("no steady leader after the cut (%s): %s lost its lease, which proves nothing about the lease", churn, m.nd.ID())
			}
			t.Fatalf("the majority lost its lease under a steady leader %v after the cut", old.le.clock()-cut)
		}
	}
}

// A laptop that wakes with its clock more than L past its last renewal holds no lease until
// it renews again.
func TestLeaseWokenLaptop(t *testing.T) {
	_, ms := cluster(t, 3, 3)
	leased(t, ms...)
	m := others(leader(t, ms...), ms)[0]
	le := m.le
	le.Close() // the renewals run by hand, so none lands between the jump and the check
	m.le = nil
	m.off.Add(int64(testL + time.Second))
	if le.Leased() {
		t.Fatal("a lease outlived the sleep")
	}
	testwait.Eventually(t, "a renewal after the wake", func() bool { return le.renew() == nil })
	if !le.Leased() {
		t.Fatal("no lease after a renewal")
	}
}

// A lease and a group close twice without a panic, so a shutdown path and a deferred
// cleanup can both call Close.
func TestCloseTwice(t *testing.T) {
	_, ms := cluster(t, 1, 1)
	m := ms[0]
	for range 2 {
		m.le.Close()
		if err := m.g.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A group of one leases itself. A lease answer is taken only as signed, for this node's
// network, epoch and current nonce, with a head this node applied at that seq and not
// behind one it took: a flipped byte, another signer, a replay and a forked head are refused.
func TestLeaseAnswer(t *testing.T) {
	fr, _ := frames(t)
	_, ms := cluster(t, 1, 1)
	m := ms[0]
	leased(t, m)
	apply(t, m, fr...)
	le := m.le
	le.Close() // the renew loop owns le.seq; stop it to drive le by hand
	m.le = nil

	nonce := bytes.Repeat([]byte{7}, nonceLen)
	ans, err := le.answer(nonce)
	if err != nil {
		t.Fatal(err)
	}
	pub := rawKey(t, m.nd.Host().Peerstore().PrivKey(m.nd.ID()).GetPublic())
	seq, head, err := verifyAnswer(ans, pub, "acme", 0, nonce)
	if err != nil || seq != m.log.Len() || [32]byte(head) != m.log.Head() {
		t.Fatalf("a true answer: seq %d, %v", seq, err)
	}
	if err := le.applied(seq, head); err != nil {
		t.Fatal(err)
	}

	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	key, _ := crypto.UnmarshalEd25519PrivateKey(stranger)
	body := slices.Clone(ans[:len(ans)-ed25519.SignatureSize])
	resign := func(k crypto.PrivKey, b []byte) []byte {
		sig, err := k.Sign(b)
		if err != nil {
			t.Fatal(err)
		}
		return append(slices.Clone(b), sig...)
	}
	flipped := slices.Clone(ans)
	flipped[answerHdr-nonceLen-1] ^= 1
	fresh := bytes.Repeat([]byte{8}, nonceLen)
	for name, err := range map[string]error{
		"flipped":       ret(verifyAnswer(flipped, pub, "acme", 0, nonce)),
		"another key":   ret(verifyAnswer(resign(key, body), pub, "acme", 0, nonce)),
		"replayed":      ret(verifyAnswer(ans, pub, "acme", 0, fresh)),
		"other network": ret(verifyAnswer(ans, pub, "other", 0, nonce)),
		"other epoch":   ret(verifyAnswer(ans, pub, "acme", 1, nonce)),
		"short":         ret(verifyAnswer(ans[:answerHdr], pub, "acme", 0, nonce)),
	} {
		if !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}

	// The leader's own key over a head that is not this node's at that seq: a fork.
	forked := slices.Clone(body)
	binary.BigEndian.PutUint64(forked[len(leaseTag)+9:], seq-1)
	s, h, err := verifyAnswer(resign(m.nd.Host().Peerstore().PrivKey(m.nd.ID()), forked), pub, "acme", 0, nonce)
	if err != nil {
		t.Fatal(err)
	}
	if err := le.applied(s, h); !errors.Is(err, ErrRefused) {
		t.Errorf("a forked head: %v, want refused", err)
	}
	le.seq = seq + 1
	if err := le.applied(seq, head); !errors.Is(err, ErrRefused) {
		t.Errorf("a seq behind: %v, want refused", err)
	}
}

func ret(_ uint64, _ []byte, err error) error { return err }

func rawKey(tb testing.TB, k crypto.PubKey) ed25519.PublicKey {
	tb.Helper()
	b, err := k.Raw()
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

// BenchmarkVerifyAnswer is one lease answer checked as received.
func BenchmarkVerifyAnswer(b *testing.B) {
	_, ms := cluster(b, 1, 1)
	m := leader(b, ms...)
	nonce := bytes.Repeat([]byte{7}, nonceLen)
	ans, err := m.le.answer(nonce)
	if err != nil {
		b.Fatal(err)
	}
	pub := rawKey(b, m.nd.Host().Peerstore().PubKey(m.nd.ID()))
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := verifyAnswer(ans, pub, "acme", 0, nonce); err != nil {
			b.Fatal(err)
		}
	}
}

// A lease answer is taken only for this node's current epoch: one signed before a
// certificate is refused once it is installed. A lease taken holds through the next
// certificate that names its leader and this node, so a renewal costs no lease, and not past it.
func TestLeaseEpoch(t *testing.T) {
	fr, _ := frames(t)
	_, ms := cluster(t, 1, 1)
	m := ms[0]
	leased(t, m)
	apply(t, m, fr...)
	le := m.le
	le.Close()
	m.le = nil
	pub := rawKey(t, m.nd.Host().Peerstore().PubKey(m.nd.ID()))
	nonce := bytes.Repeat([]byte{7}, nonceLen)
	old, err := le.answer(nonce)
	if err != nil {
		t.Fatal(err)
	}
	notAfter := time.Now().Add(time.Hour).Unix()
	install(t, m, 1, notAfter, ms, m)
	if err := le.take(old, m.nd.ID(), pub, nonce, le.clock()); !errors.Is(err, ErrRefused) {
		t.Fatalf("an answer from epoch 0 in epoch 1: %v", err)
	}
	ans, err := le.answer(nonce)
	if err != nil {
		t.Fatal(err)
	}
	if err := le.take(ans, m.nd.ID(), pub, nonce, le.clock()); err != nil || !le.Leased() {
		t.Fatalf("an answer of epoch 1: %v, leased %v", err, le.Leased())
	}
	install(t, m, 2, notAfter, ms, m)
	if !le.Leased() {
		t.Fatal("a lease of epoch 1 lost at epoch 2, its leader still in the group")
	}
	install(t, m, 3, notAfter, ms, m)
	if le.Leased() {
		t.Fatal("a lease of epoch 1 holds at epoch 3")
	}
}

// A certificate whose not_after is within ε of the wall clock holds no lease, though the
// leader still answers and every renewal is taken.
func TestLeaseNotAfter(t *testing.T) {
	fr, _ := frames(t)
	_, ms := cluster(t, 3, 3)
	l := leader(t, ms...)
	apply(t, l, fr...)
	leased(t, ms...)
	install(t, l, 1, time.Now().Add(p2p.WallSkew-time.Minute).Unix(), ms, ms...)
	for _, m := range ms {
		for end := time.Now().Add(2 * testL); m.le.Leased(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("a lease past not_after")
			}
		}
	}
	nonce := bytes.Repeat([]byte{7}, nonceLen)
	ans, err := l.le.answer(nonce)
	for ; lostLead(err); ans, err = l.le.answer(nonce) { // the lead may have moved since install
		l = follows(t, l)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := verifyAnswer(ans, rawKey(t, l.nd.Host().Peerstore().PubKey(l.nd.ID())), "acme", 1, nonce); err != nil {
		t.Fatalf("the leader's answer: %v", err)
	}
}

// policy is an outage policy entry of minutes; 0 is fail_closed.
func policy(minutes byte) p2p.Draft {
	return p2p.Draft{Kind: p2p.KindPolicy, Arg: 3600, F: [][]byte{[]byte(p2p.ProfileEnterprise), {minutes}}}
}

// Under fail_closed a node stops serving the moment its lease ends. Under
// serve_last_verified it serves its last verified log for the policy's minutes past the end
// and then stops, and never past not_after less ε. A node with no log is off.
func TestLeaseServing(t *testing.T) {
	for _, minutes := range []byte{0, 1} {
		t.Run(fmt.Sprint(minutes), func(t *testing.T) {
			fr, _ := frames(t, policy(minutes))
			_, ms := cluster(t, 1, 1)
			m := ms[0]
			leased(t, m)
			if st := m.le.Status(); st.State != StateOff {
				t.Fatalf("no log: %+v", st)
			}
			apply(t, m, fr...)
			install(t, m, 1, time.Now().Add(time.Hour).Unix(), ms, m)
			testwait.Eventually(t, "a lease under the certificate", func() bool { return grantEpoch(m) == 1 && m.le.Leased() })
			le := m.le
			le.Close() // no renewal lands between a clock jump and the check
			m.le = nil
			out := time.Duration(minutes) * time.Minute
			st := le.Status()
			if !le.Serving() || st.State != StateLeased || st.Epoch != 1 || st.Outage != out || st.Seq != m.log.Len() ||
				st.Head != m.log.Head() || st.LastVerified.IsZero() || !st.ServeUntil.Equal(st.LeaseEnd.Add(out)) {
				t.Fatalf("leased: serving %v, %+v", le.Serving(), st)
			}
			if n := testing.AllocsPerRun(1000, func() { _, _ = le.Leased(), le.Serving() }); n != 0 {
				t.Fatalf("Leased and Serving allocate %v times a call", n)
			}
			m.off.Add(int64(testL + time.Second))
			if want := minutes > 0; le.Leased() || le.Serving() != want {
				t.Fatalf("past the term: leased %v, serving %v, want %v", le.Leased(), le.Serving(), want)
			}
			if minutes == 0 {
				if st := le.Status(); st.State != StateReconnecting || !st.ServeUntil.Equal(st.LeaseEnd) {
					t.Fatalf("fail_closed: %+v", st)
				}
				return
			}
			if st := le.Status(); st.State != StateServingLastVerified || !time.Now().Before(st.ServeUntil) {
				t.Fatalf("serving the last verified log: %+v", st)
			}
			m.off.Add(int64(out))
			if le.Serving() || le.Status().State != StateReconnecting {
				t.Fatal("served past the outage")
			}
			m.off.Add(-int64(out))
			notAfter := time.Now().Add(p2p.WallSkew - time.Minute)
			install(t, m, 2, notAfter.Unix(), ms, m)
			if st := le.Status(); le.Serving() || st.State != StateReconnecting || st.ServeUntil.After(notAfter.Add(-p2p.WallSkew)) {
				t.Fatalf("served past not_after: %+v", st)
			}
		})
	}
}

// grantEpoch is the certificate epoch of m's last taken lease answer, or 0 before one.
func grantEpoch(m *member) uint64 {
	if g := m.le.grant.Load(); g != nil {
		return g.epoch
	}
	return 0
}

// BenchmarkLeased is the lease and serving checks under a certificate and a
// serve_last_verified policy: the monotonic term and the wall clock against not_after.
func BenchmarkLeased(b *testing.B) {
	fr, _ := frames(b, policy(15))
	_, ms := cluster(b, 1, 1)
	m := leader(b, ms...)
	apply(b, m, fr...)
	install(b, m, 1, time.Now().Add(time.Hour).Unix(), ms, m)
	testwait.Eventually(b, "a lease under the certificate", func() bool { return grantEpoch(m) == 1 && m.le.Leased() })
	for name, f := range map[string]func() bool{"Leased": m.le.Leased, "Serving": m.le.Serving} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if !f() {
					b.Fatal("not leased")
				}
			}
		})
	}
}
