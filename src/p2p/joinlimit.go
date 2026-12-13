package p2p

import (
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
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

	joinSlots = 1024 // a power of two
)

// ReasonJoinRateLimited is the reason of an announce refused by one of the rate limits.
const ReasonJoinRateLimited = "join_rate_limited"

// joinLimits are the limits on who may try an announce. Only a failed invite check draws on the
// failed buckets, so valid announces do not use them up.
type joinLimits struct {
	start  time.Time
	now    func() time.Time // time.Now; a test moves it
	peer   *cellLimit       // one announce per peer id per JoinPeerInterval
	status *cellLimit       // one status query per peer id per JoinPeerInterval, apart from announces
	failed *cellLimit       // JoinFailedPerSecond per node (one slot)
	node   atomic.Int64
	perIP  *cellLimit // JoinFailedPerIPPerSecond per remote IP (the /64 for IPv6)
}

func newJoinLimits() *joinLimits {
	return &joinLimits{
		start: time.Now(), now: time.Now,
		peer:   newCellLimit(JoinPeerInterval, JoinPeerInterval, joinSlots),
		status: newCellLimit(JoinPeerInterval, JoinPeerInterval, joinSlots),
		failed: newCellLimit(time.Second/JoinFailedPerSecond, time.Second, joinSlots),
		perIP:  newCellLimit(time.Second/JoinFailedPerIPPerSecond, time.Second, joinSlots),
	}
}

func (j *joinLimits) since(now time.Time) int64 { return int64(now.Sub(j.start)) }

// announceAllowed charges the announce of id: false when id announced within JoinPeerInterval.
func (j *joinLimits) announceAllowed(id peer.ID, now time.Time) bool {
	return j.peer.allow(j.peer.str(string(id)), j.since(now))
}

// statusAllowed charges the status query of id to its own cell, so polling never spends the
// announce of id.
func (j *joinLimits) statusAllowed(id peer.ID, now time.Time) bool {
	return j.status.allow(j.status.str(string(id)), j.since(now))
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
