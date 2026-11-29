package authority

import (
	"crypto/ed25519"
	"fmt"
	"math"
	"math/bits"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
)

// The model: three nodes of one group with drifting lease clocks and skewed wall clocks, a
// log of plain and certificate entries, a leader that answers renewals behind a Barrier,
// partitions, failover, rekeys that revoke a node, and an attacker that holds a key of a
// node's old group. Every reachable state is checked against the revocation bounds of RFC
// 0014 with the rule the nodes run, leaseHolds, on real certificates and peer IDs.

const (
	mN      = 3
	mLog    = 16
	mBase   = 1_800_000_000    // unix seconds at model time 0
	mT      = 15 * time.Minute // certificate lifetime, short so walks reach not_after
	mOutage = time.Minute      // a serve_last_verified policy
	mSlack  = time.Microsecond // integer rounding of the lease clocks
)

var (
	mRate  = [mN][2]int64{{99, 100}, {1, 1}, {101, 100}} // lease clock rates: ρ = 1%
	mSkew  = [mN]time.Duration{-p2p.WallSkew, 0, p2p.WallSkew}
	mTicks = [...]time.Duration{LeaseTerm / 16, LeaseTerm / 2, LeaseTerm, 5 * time.Minute}
)

// mBound is the longest true time a term of d on any lease clock can last.
func mBound(d time.Duration) time.Duration { return d*100/99 + mSlack }

type mEntry struct {
	cert     bool
	epoch    uint64
	notAfter int64
	members  uint8 // bit i: node i holds a group key
}

func (e mEntry) has(i int) bool { return e.members&(1<<i) != 0 }

type mNode struct {
	applied, seq int
	cut          bool
	has, rogue   bool          // a grant, and whether an attacker gave it
	g            grant         // the grant the node holds
	gAt          time.Duration // true time its nonce was sent
	gCommit      int           // the commit index then
	revoked      bool          // a certificate without this node is committed
	revokedAt    time.Duration // true time it was

	pend, answered bool          // a renewal in flight, and whether the leader answered it
	pSent, pAt     time.Duration // its nonce sent on the lease clock, and in true time
	pCommit        int
	aEpoch         uint64
	aSeq, aLeader  int
}

type mState struct {
	t      time.Duration
	log    [mLog]mEntry
	commit int
	leader int
	n      [mN]mNode
}

func mStart() mState {
	s := mState{commit: 1}
	s.log[0] = mEntry{cert: true, epoch: 1, notAfter: mBase + int64(mT/time.Second), members: 1<<mN - 1}
	for i := range s.n {
		s.n[i].applied = 1
	}
	return s
}

// lastCert is the newest certificate among the first n entries.
func (s *mState) lastCert(n int) mEntry {
	for n--; !s.log[n].cert; n-- {
	}
	return s.log[n]
}

func (s *mState) view(i int) mEntry { return s.lastCert(s.n[i].applied) }

// quorum reports whether ld can lead: a reachable member with a reachable majority.
func (s *mState) quorum(ld int) bool {
	c := s.lastCert(s.commit)
	if !c.has(ld) || s.n[ld].cut {
		return false
	}
	up := 0
	for i := range s.n {
		if c.has(i) && !s.n[i].cut {
			up++
		}
	}
	return up > bits.OnesCount8(c.members)/2
}

func clock(i int, t time.Duration) time.Duration {
	return time.Duration(int64(t) * mRate[i][0] / mRate[i][1])
}

func wall(i int, t time.Duration) time.Time { return time.Unix(mBase, 0).Add(t + mSkew[i]) }

type mKind uint8

const (
	kTick mKind = iota
	kSend
	kAnswer
	kRecv
	kApply
	kCommit
	kRevoke
	kReissue
	kPart
	kHeal
	kFailover
	kRogue
)

var mNames = [...]string{"tick", "send", "answer", "recv", "apply", "commit", "revoke", "reissue",
	"part", "heal", "failover", "rogue"}

type mAct struct {
	k mKind
	i int
}

func (a mAct) String() string { return fmt.Sprintf("%s(%d)", mNames[a.k], a.i) }

var mActs = func() []mAct {
	var as []mAct
	for k := range mKind(len(mNames)) {
		n := mN
		switch k {
		case kTick:
			n = len(mTicks)
		case kCommit, kReissue, kHeal:
			n = 1
		}
		for i := range n {
			as = append(as, mAct{k, i})
		}
	}
	return as
}()

type mWorld struct {
	ids    [mN]peer.ID
	keys   [1 << mN][]byte // the group keys of each member set
	rule   func(*grant, p2p.Cert, []peer.ID, peer.ID, time.Duration, time.Time, time.Duration) bool
	noWait bool // a broken node that takes an answer without applying up to its seq
}

func newWorld() *mWorld {
	w := &mWorld{rule: leaseHolds}
	var raw [mN][]byte
	for i := range mN {
		seed := make([]byte, ed25519.SeedSize)
		seed[0] = byte(i + 1)
		pub, _ := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
		raw[i], w.ids[i] = pub, p2p.KeyID(pub)
	}
	for m := range len(w.keys) {
		for i := range mN {
			if m&(1<<i) != 0 {
				w.keys[m] = append(w.keys[m], raw[i]...)
			}
		}
	}
	return w
}

func (w *mWorld) cert(e mEntry) p2p.Cert {
	return p2p.Cert{Epoch: e.epoch, NotAfter: e.notAfter, Keys: w.keys[e.members]}
}

// step applies a to s as the code does, false when a cannot happen in s.
func (w *mWorld) step(s *mState, a mAct) bool {
	if a.k == kTick {
		s.t += mTicks[a.i]
		return true
	}
	n := &s.n[a.i]
	switch a.k {
	case kSend: // renew: a new nonce, which replaces one lost in flight
		n.pend, n.answered = true, false
		n.pSent, n.pAt, n.pCommit = clock(a.i, s.t), s.t, s.commit
	case kAnswer: // handle: reset a non-voter under the view before the Barrier, then answer after it
		if !n.pend || n.answered || n.cut || !s.quorum(s.leader) || !s.view(s.leader).has(a.i) {
			return false
		}
		s.n[s.leader].applied = s.commit
		n.answered, n.aEpoch, n.aSeq, n.aLeader = true, s.view(s.leader).epoch, s.commit, s.leader
	case kRecv: // take: the epoch, the leader and the seq under the view before applying
		if !n.pend || !n.answered || n.cut {
			return false
		}
		n.pend = false
		c := s.view(a.i)
		if n.aEpoch != c.epoch || !c.has(n.aLeader) || n.aSeq < n.seq {
			return true // refused
		}
		if !w.noWait {
			n.applied = max(n.applied, n.aSeq)
		}
		n.has, n.rogue = true, false
		n.g = grant{until: n.pSent + LeaseTerm, epoch: c.epoch, leader: w.ids[n.aLeader]}
		n.gAt, n.gCommit, n.seq = n.pAt, n.pCommit, n.aSeq
	case kApply:
		if n.cut || n.applied >= s.commit {
			return false
		}
		n.applied++
	case kCommit, kRevoke, kReissue:
		if s.commit == mLog || !s.quorum(s.leader) {
			return false
		}
		var e mEntry
		if a.k != kCommit {
			l := s.lastCert(s.commit)
			e = mEntry{cert: true, epoch: l.epoch + 1, notAfter: wall(s.leader, s.t).Add(mT).Unix(), members: l.members}
		}
		if a.k == kRevoke { // one node at a time, never the leader
			if a.i == s.leader || !e.has(a.i) || bits.OnesCount8(e.members) < mN {
				return false
			}
			e.members &^= 1 << a.i
			n.revoked, n.revokedAt = true, s.t
		}
		s.log[s.commit] = e
		s.commit++
	case kPart: // one node cut off at a time, so a quorum stays
		for i := range s.n {
			if s.n[i].cut {
				return false
			}
		}
		n.cut = true
	case kHeal:
		cut := false
		for i := range s.n {
			cut = cut || s.n[i].cut
			s.n[i].cut = false
		}
		return cut
	case kFailover:
		if a.i == s.leader || !s.quorum(a.i) {
			return false
		}
		s.leader = a.i
	case kRogue: // a key of the node's old group answers at once, off the network
		c := s.view(a.i)
		ld := -1
		for j := range mN {
			if j != a.i && c.has(j) {
				ld = j
				break
			}
		}
		if !n.cut || ld < 0 {
			return false
		}
		n.has, n.rogue, n.gAt = true, true, s.t
		n.g = grant{until: clock(a.i, s.t) + LeaseTerm, epoch: c.epoch, leader: w.ids[ld]}
	}
	return true
}

// mCount shows the bounds were tested and not met vacuously.
type mCount struct {
	states   int
	pending  int // leased while a certificate that revokes the node is committed, not applied
	rogue    int // an attacker's grant held
	term     int // a lease ended by its term alone
	notAfter int // a lease ended by not_after alone
}

// check is the revocation bounds of RFC 0014 for every node of s, leased and serving.
func (w *mWorld) check(s *mState, cnt *mCount) error {
	cnt.states++
	for i := range s.n {
		n := &s.n[i]
		if !n.has {
			continue
		}
		c, now, wl := s.view(i), clock(i, s.t), wall(i, s.t)
		pc := w.cert(c)
		for _, extra := range [...]time.Duration{0, mOutage} {
			if !w.rule(&n.g, pc, nil, w.ids[i], now, wl, extra) {
				if extra == 0 {
					long := n.g
					long.until = math.MaxInt64 - mOutage
					if w.rule(&long, pc, nil, w.ids[i], now, wl, 0) {
						cnt.term++
					}
					open := pc
					open.NotAfter = math.MaxInt64
					if w.rule(&n.g, open, nil, w.ids[i], now, wl, 0) {
						cnt.notAfter++
					}
				}
				continue
			}
			switch {
			case !c.has(i):
				return fmt.Errorf("node %d at %v (+%v): leased under a certificate without it", i, s.t, extra)
			case mBase+int64(s.t/time.Second) >= c.notAfter:
				return fmt.Errorf("node %d at %v (+%v): leased at or past not_after", i, s.t, extra)
			case n.rogue:
				cnt.rogue++
				continue
			case s.t >= n.gAt+mBound(LeaseTerm+extra):
				return fmt.Errorf("node %d at %v (+%v): leased past its term, nonce sent at %v", i, s.t, extra, n.gAt)
			case n.revoked && s.t >= n.revokedAt+mBound(LeaseTerm+extra):
				return fmt.Errorf("node %d at %v (+%v): leased past r + L/(1−ρ), revoked at %v", i, s.t, extra, n.revokedAt)
			case n.applied < n.gCommit:
				return fmt.Errorf("node %d at %v (+%v): leased behind the log at its nonce (%d < %d)", i, s.t, extra, n.applied, n.gCommit)
			}
			if n.revoked {
				cnt.pending++
			}
		}
	}
	return nil
}

// dfs checks every state depth steps or fewer from s.
func (w *mWorld) dfs(s mState, depth int, path []mAct, cnt *mCount) error {
	if err := w.check(&s, cnt); err != nil {
		return fmt.Errorf("%w after %v", err, path)
	}
	if depth == 0 {
		return nil
	}
	for _, a := range mActs {
		next := s
		if w.step(&next, a) {
			if err := w.dfs(next, depth-1, append(path, a), cnt); err != nil {
				return err
			}
		}
	}
	return nil
}

// walk checks a random run of up to steps actions from the start.
func (w *mWorld) walk(seed uint64, steps int, cnt *mCount) error {
	r := rand.New(rand.NewPCG(seed, 1))
	s := mStart()
	var path []mAct
	for range steps {
		a := mActs[r.IntN(len(mActs))]
		if !w.step(&s, a) {
			continue
		}
		path = append(path, a)
		if err := w.check(&s, cnt); err != nil {
			return fmt.Errorf("seed %d: %w after …%v", seed, err, path[max(0, len(path)-24):])
		}
	}
	return nil
}

// TestModelLeases explores the lease protocol, the sequencer and rekeys: every interleaving
// to a depth, then seeded random walks long enough to cross not_after and rekey, checking
// after every step that a node is never leased under a certificate without it, past not_after,
// past its term or r + L/(1−ρ) after a revoke, or behind the log it renewed against.
func TestModelLeases(t *testing.T) {
	w := newWorld()
	depth, walks := 5, 600
	if testing.Short() {
		depth, walks = 4, 100
	}
	var cnt mCount
	if err := w.dfs(mStart(), depth, nil, &cnt); err != nil {
		t.Fatal(err)
	}
	for seed := range uint64(walks) {
		if err := w.walk(seed, 400, &cnt); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%+v", cnt)
	if cnt.pending == 0 || cnt.rogue == 0 || cnt.term == 0 || cnt.notAfter == 0 {
		t.Fatalf("a bound was never tested: %+v", cnt)
	}
}

// TestModelCatchesBrokenRules: each rule weakened by one check, and a node that does not
// wait for its seq, is caught by the model, so the bounds above are not met vacuously.
func TestModelCatchesBrokenRules(t *testing.T) {
	type rule = func(*grant, p2p.Cert, []peer.ID, peer.ID, time.Duration, time.Time, time.Duration) bool
	broken := map[string]rule{
		"no not_after": func(g *grant, c p2p.Cert, b []peer.ID, self peer.ID, now time.Duration, wl time.Time, x time.Duration) bool {
			c.NotAfter = math.MaxInt64
			return leaseHolds(g, c, b, self, now, wl, x)
		},
		"term from the answer": func(g *grant, c p2p.Cert, b []peer.ID, self peer.ID, now time.Duration, wl time.Time, x time.Duration) bool {
			return leaseHolds(g, c, b, self, now-LeaseTerm, wl, x)
		},
		"no skew": func(g *grant, c p2p.Cert, b []peer.ID, self peer.ID, now time.Duration, wl time.Time, x time.Duration) bool {
			return leaseHolds(g, c, b, self, now, wl.Add(-p2p.WallSkew), x)
		},
		"no self check": func(g *grant, c p2p.Cert, b []peer.ID, _ peer.ID, now time.Duration, wl time.Time, x time.Duration) bool {
			return leaseHolds(g, c, b, g.leader, now, wl, x)
		},
	}
	want := map[string]string{ // the bound each break must cross
		"no not_after":         "past not_after",
		"term from the answer": "past its term",
		"no skew":              "past not_after",
		"no self check":        "without it",
		"no wait for seq":      "behind the log",
	}
	worlds := map[string]*mWorld{}
	for name, r := range broken {
		w := newWorld()
		w.rule = r
		worlds[name] = w
	}
	worlds["no wait for seq"] = newWorld()
	worlds["no wait for seq"].noWait = true
	for name, w := range worlds {
		var cnt mCount
		var err error
		for seed := uint64(0); seed < 2000 && err == nil; seed++ {
			err = w.walk(seed, 400, &cnt)
		}
		if err == nil || !strings.Contains(err.Error(), want[name]) {
			t.Errorf("%s: got %v, want a node leased %s", name, err, want[name])
		}
	}
}
