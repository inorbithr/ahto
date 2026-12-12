package p2p

import (
	"hash/maphash"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

// The abuse limits of the join protocol (RFC 0051 section 7, "Abuse limits").
const (
	// MaxJoinPerInvite is the most pending requests one invite has: an invite admits one node.
	MaxJoinPerInvite = 3
	// JoinPeerInterval is the least time between two announces of one peer id.
	JoinPeerInterval = 10 * time.Second
	// JoinFailedPerSecond and JoinFailedPerIPPerSecond bound failed invite checks (bad
	// signature, expired, revoked, unknown): per node and per remote IP.
	JoinFailedPerSecond      = 5
	JoinFailedPerIPPerSecond = 2

	cellSlots = 1024 // a power of two
)

// ReasonJoinRateLimited is the reason of an announce refused by one of the rate limits.
const ReasonJoinRateLimited = "join_rate_limited"

// cellLimit is a lock-free, allocation-free rate limit over a fixed table of slots: the generic
// cell algorithm, as connRate of the keyed-network limits (feat/p2p-keyed-network-limits,
// #1543) does for connections. A slot holds the time at which its key's budget is spent; a
// charge is allowed while that time is at most burst ahead of now. Keys share slots by a seeded
// hash, so the table has a fixed size however many keys an attacker uses, and the attacker
// cannot pick the slot of a victim's key. DUPLICATE TO RESOLVE when #1543 merges: connRate and
// cellLimit are the same algorithm; fold them into one type.
type cellLimit struct {
	seed     maphash.Seed
	interval int64 // ns one charge costs: the sustained rate
	burst    int64 // ns of budget
	tat      [cellSlots]atomic.Int64
}

// newCellLimit allows burst charges at once and one per interval after that.
func newCellLimit(interval time.Duration, burst int) *cellLimit {
	return &cellLimit{seed: maphash.MakeSeed(), interval: int64(interval), burst: int64(burst) * int64(interval)}
}

func (c *cellLimit) bytes(key []byte) *atomic.Int64 {
	return &c.tat[maphash.Bytes(c.seed, key)&(cellSlots-1)]
}

func (c *cellLimit) str(key string) *atomic.Int64 {
	return &c.tat[maphash.String(c.seed, key)&(cellSlots-1)]
}

// allow charges slot s and reports whether it was within budget; now is nanoseconds from a
// fixed origin. A refused charge is not recorded, so a flood does not push the clock out.
func (c *cellLimit) allow(s *atomic.Int64, now int64) bool {
	for {
		old := s.Load()
		next := max(old, now) + c.interval
		if next-now > c.burst {
			return false
		}
		if s.CompareAndSwap(old, next) {
			return true
		}
	}
}

// spent reports whether the next charge of slot s would be refused, without charging it.
func (c *cellLimit) spent(s *atomic.Int64, now int64) bool {
	return max(s.Load(), now)+c.interval-now > c.burst
}

// joinLimits are the limits on who may try an announce. Only a failed invite check draws on the
// failed buckets, so valid announces do not use them up.
type joinLimits struct {
	start  time.Time
	now    func() time.Time // time.Now; a test moves it
	peer   *cellLimit       // one announce per peer id per JoinPeerInterval
	failed *cellLimit       // JoinFailedPerSecond per node (one slot)
	node   atomic.Int64
	perIP  *cellLimit // JoinFailedPerIPPerSecond per remote IP (the /64 for IPv6)
}

func newJoinLimits() *joinLimits {
	return &joinLimits{
		start: time.Now(), now: time.Now,
		peer:   newCellLimit(JoinPeerInterval, 1),
		failed: newCellLimit(time.Second/JoinFailedPerSecond, JoinFailedPerSecond),
		perIP:  newCellLimit(time.Second/JoinFailedPerIPPerSecond, JoinFailedPerIPPerSecond),
	}
}

// ipKey is the bytes the per-IP bucket counts by, a slice of the address itself (no copy), nil
// for an address that is not IP based (a relayed circuit has no source of its own here).
func ipKey(remote ma.Multiaddr) []byte {
	if len(remote) == 0 {
		return nil
	}
	switch remote[0].Code() {
	case ma.P_IP4, ma.P_IP6:
	default:
		return nil
	}
	key := remote[0].RawValue()
	if len(key) == 16 && !isV4Mapped(key) {
		key = key[:8] // the /64: one host usually holds a whole /64
	}
	return key
}

func isV4Mapped(b []byte) bool {
	return b[10] == 0xff && b[11] == 0xff &&
		b[0]|b[1]|b[2]|b[3]|b[4]|b[5]|b[6]|b[7]|b[8]|b[9] == 0
}

func (j *joinLimits) since(now time.Time) int64 { return int64(now.Sub(j.start)) }

// announceAllowed charges the announce of id: false when id announced within JoinPeerInterval.
func (j *joinLimits) announceAllowed(id peer.ID, now time.Time) bool {
	return j.peer.allow(j.peer.str(string(id)), j.since(now))
}

// checksOpen reports whether an invite check may run: neither the node's failed-check bucket
// nor the remote IP's is spent. It charges nothing.
func (j *joinLimits) checksOpen(ip []byte, now time.Time) bool {
	n := j.since(now)
	return !j.failed.spent(&j.node, n) && (ip == nil || !j.perIP.spent(j.perIP.bytes(ip), n))
}

// checkFailed charges a failed invite check to the node and to the remote IP.
func (j *joinLimits) checkFailed(ip []byte, now time.Time) {
	n := j.since(now)
	j.failed.allow(&j.node, n)
	if ip != nil {
		j.perIP.allow(j.perIP.bytes(ip), n)
	}
}

// SetJoinClock replaces the clock of the join rate limits, for tests of packages that drive a
// node through its join protocol (the limits would otherwise make them wait 10 seconds a try).
// Call it before the node serves a join.
func (nd *Node) SetJoinClock(now func() time.Time) { nd.pair.lim.now = now }
