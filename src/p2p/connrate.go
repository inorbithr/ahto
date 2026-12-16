package p2p

import (
	"hash/maphash"
	"sync/atomic"
	"time"

	ma "github.com/multiformats/go-multiaddr"
)

const connRateSlots = 4096 // a power of two

// cellLimit is the one rate limiter of the node's abuse limits: the per-IP rate of new inbound
// connections (the gater) and the join limits (per peer, failed checks per node and per IP). It
// allocates nothing and takes no lock. It is the generic cell rate algorithm over a fixed table
// of slots: a slot holds the time at which its key's budget is spent, and a charge is allowed
// while that time is at most burst ahead of now. Keys share slots by a seeded hash, so the table
// has a fixed size however many keys an attacker uses, two keys in one slot share a budget, and
// the seed keeps an attacker from choosing which slot a victim's key falls in.
type cellLimit struct {
	seed     maphash.Seed
	start    time.Time // monotonic base of allowAddr, so a slot holds nanoseconds since start
	interval int64     // ns one charge costs: the sustained rate
	burst    int64     // ns of budget
	mask     uint64
	tat      []atomic.Int64
}

// newCellLimit allows burst worth of charges at once and one per interval after that, over
// slots slots (a power of two).
func newCellLimit(interval, burst time.Duration, slots int) *cellLimit {
	return &cellLimit{
		seed: maphash.MakeSeed(), start: time.Now(),
		interval: int64(interval), burst: int64(burst),
		mask: uint64(slots - 1), tat: make([]atomic.Int64, slots),
	}
}

// newConnRate limits new inbound connections to perSecond per source IP, with 2 seconds of
// burst. A rate below 1 is no limit (nil).
func newConnRate(perSecond int) *cellLimit {
	if perSecond < 1 {
		return nil
	}
	return newCellLimit(time.Second/time.Duration(perSecond), 2*time.Second, connRateSlots)
}

func (c *cellLimit) bytes(key []byte) *atomic.Int64 {
	return &c.tat[maphash.Bytes(c.seed, key)&c.mask]
}

func (c *cellLimit) str(key string) *atomic.Int64 {
	return &c.tat[maphash.String(c.seed, key)&c.mask]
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

// allowOne is allow on the only slot of a one-slot limiter: a per-stream limiter that has no
// key to hash.
func (c *cellLimit) allowOne(now int64) bool { return c.allow(&c.tat[0], now) }

// spent reports whether the next charge of slot s would be refused, without charging it.
func (c *cellLimit) spent(s *atomic.Int64, now int64) bool {
	return max(s.Load(), now)+c.interval-now > c.burst
}

// allowAddr reports whether the source of remote may open one more connection now. An address
// that is not IP-based (a relayed circuit has no source of its own here) is let through.
func (c *cellLimit) allowAddr(remote ma.Multiaddr) bool {
	var buf [16]byte
	key := ipKey(remote, &buf)
	if key == nil {
		return true
	}
	return c.allow(c.bytes(key), int64(time.Since(c.start))) // one clock read per connection
}

// ipKey is the bytes a per-IP bucket counts by, written into buf (the caller's stack array,
// so the address component's bytes are copied once and nothing reaches the heap), nil for an
// address that is not IP based. An IPv4 address (or an IPv4-mapped IPv6 one) has its own
// budget; an IPv6 address is counted by its /64, because one host usually holds a whole /64 and
// would otherwise have 2^64 budgets.
func ipKey(remote ma.Multiaddr, buf *[16]byte) []byte {
	if len(remote) == 0 {
		return nil
	}
	switch remote[0].Code() {
	case ma.P_IP4, ma.P_IP6:
	default:
		return nil
	}
	n := copy(buf[:], remote[0].RawValue())
	if n == 16 && !isV4Mapped(buf[:]) {
		n = 8
	}
	return buf[:n]
}

// isV4Mapped reports whether a 16-byte address is ::ffff:a.b.c.d, which stays per address.
func isV4Mapped(b []byte) bool {
	return b[10] == 0xff && b[11] == 0xff &&
		b[0]|b[1]|b[2]|b[3]|b[4]|b[5]|b[6]|b[7]|b[8]|b[9] == 0
}
