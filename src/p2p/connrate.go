package p2p

import (
	"hash/maphash"
	"sync/atomic"
	"time"

	ma "github.com/multiformats/go-multiaddr"
)

const connRateSlots = 4096 // a power of two

// connRate is a per-IP rate limit for new inbound connections that allocates nothing and
// takes no lock. It is the generic cell rate algorithm: a slot holds the time at which its
// IP's budget is spent, and a connection is allowed while that time is at most burst
// intervals ahead of now. An IPv4 address (or an IPv4-mapped IPv6 one) has its own budget;
// an IPv6 address is counted by its /64, because one host usually holds a whole /64 and
// would otherwise have 2^64 budgets. IPs share slots by a seeded hash (a fixed 32 KiB, however many
// addresses a scanner uses); two IPs in one slot share a budget, and the seed keeps an
// attacker from choosing which slot a victim's address falls in.
type connRate struct {
	seed     maphash.Seed
	start    time.Time // monotonic base, so a slot holds nanoseconds since start
	interval int64     // ns between connections at the sustained rate
	burst    int64     // ns of budget: 2 seconds' worth
	tat      [connRateSlots]atomic.Int64
}

func newConnRate(perSecond int) *connRate {
	if perSecond < 1 {
		return nil
	}
	return &connRate{
		seed:     maphash.MakeSeed(),
		start:    time.Now(),
		interval: int64(time.Second) / int64(perSecond),
		burst:    2 * int64(time.Second),
	}
}

// allow reports whether the source of remote may open one more connection now. An address
// that is not IP-based (a relayed circuit has no source of its own here) is let through.
func (r *connRate) allow(remote ma.Multiaddr) bool {
	if len(remote) == 0 {
		return true
	}
	switch remote[0].Code() {
	case ma.P_IP4, ma.P_IP6:
	default:
		return true
	}
	key := remote[0].RawValue()
	if len(key) == 16 && !isV4Mapped(key) {
		key = key[:8] // the /64 prefix: no copy, hashed in place
	}
	slot := &r.tat[maphash.Bytes(r.seed, key)&(connRateSlots-1)]
	now := int64(time.Since(r.start)) // one clock read per accepted connection
	for {
		old := slot.Load()
		next := max(old, now) + r.interval
		if next-now > r.burst {
			return false
		}
		if slot.CompareAndSwap(old, next) {
			return true
		}
	}
}

// isV4Mapped reports whether a 16-byte address is ::ffff:a.b.c.d, which stays per address.
func isV4Mapped(b []byte) bool {
	return b[10] == 0xff && b[11] == 0xff &&
		b[0]|b[1]|b[2]|b[3]|b[4]|b[5]|b[6]|b[7]|b[8]|b[9] == 0
}
