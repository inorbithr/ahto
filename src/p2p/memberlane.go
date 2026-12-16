package p2p

import (
	"net/netip"
	"slices"
	"strconv"
	"sync"

	"github.com/libp2p/go-libp2p/core/peer"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	ma "github.com/multiformats/go-multiaddr"
)

// defaultLaneSources is how many source addresses a node remembers as members' unless
// limits.member_lane_sources says otherwise.
const defaultLaneSources = 1024

// laneAddrsPerMember is how many source addresses one member may hold in the lane. A member
// that learns more (a phone rotating IPv6 /64s) loses its own least recently seen address first,
// so it cannot push other members out of a full table.
const laneAddrsPerMember = 6

// laneLimits sizes the allowlist pool the lane uses, in place of go-libp2p's defaults (which
// scale with the machine's memory and FDs and so differ between hosts). Inbound system slots
// equal maxPeers: every member the node keeps may be in the lane at once, and the node trims at
// maxPeers anyway. Transient (handshake) slots are 128 inbound, 64 outbound: a handshake ends in
// about 4 s, so 128 is 32 lane handshakes a second sustained, above the burst of a whole
// network reconnecting at once. A flood from 1024 lane sources at 8 connections each could ask
// for 8192; it is cut at these numbers, the lane's own budget, and the general pool is not
// touched. Memory and FD keep go-libp2p's values.
func laneLimits(maxPeers int) rcmgr.PartialLimitConfig {
	return rcmgr.PartialLimitConfig{
		AllowlistedSystem: rcmgr.ResourceLimits{
			ConnsInbound:  rcmgr.LimitVal(maxPeers),
			ConnsOutbound: rcmgr.LimitVal(maxPeers),
			Conns:         rcmgr.LimitVal(2 * maxPeers),
		},
		AllowlistedTransient: rcmgr.ResourceLimits{
			ConnsInbound:  128,
			ConnsOutbound: 64,
			Conns:         192,
		},
	}
}

// memberLane gives members their own share of the node's inbound connection slots, chosen by
// source address, the one thing known before a handshake (the peer ID is learned in it).
//
// A stranger that starts a handshake and stops holds a slot of the node's inbound pool until the
// handshake times out (about 4 s over QUIC); enough source addresses, each under the per-address
// cap, fill the pool, and a member's new connection is refused with them. go-libp2p keeps a second
// pool for allowlisted addresses and tries it when the first is full. The lane adds the source
// address of every current member's inbound connection to that allowlist, so a member who
// connected from an address before is let in from it while the general pool is full. A member
// from an address the node has not seen (a phone that changed network) has no lane; it waits for
// the pool. An address stays after its member disconnects (that is when it is needed) and goes
// when every member recorded for it is no longer allowed (prune), or when the table is full and
// it was seen least recently.
//
// The address is learned only from a connection whose handshake proved the peer, so a stranger
// cannot add one. A stranger who later holds the same address (a shared NAT) shares the lane,
// which has its own limits (laneLimits) and the same per-address cap.
type memberLane struct {
	al  *rcmgr.Allowlist
	max int
	// allowed, when set, is asked under mu before an address or a member is added, so a prune
	// that ran between the caller's check and the lock is not undone. Nil allows everyone.
	allowed func(peer.ID) bool
	mu      sync.Mutex
	at      map[netip.Prefix]*laneEntry
	now     uint64 // a counter, not a clock: it orders sightings
}

// laneEntry is one source address: when a member was last seen on it and which members.
type laneEntry struct {
	seen  uint64
	peers []peer.ID
}

// newMemberLane is nil when max is below 1. Settings maps 0 to defaultLaneSources and only -1
// turns the lane off, so the lane exists for every size that reaches here but -1.
func newMemberLane(al *rcmgr.Allowlist, max int) *memberLane {
	if max < 1 {
		return nil
	}
	return &memberLane{al: al, max: max, at: map[netip.Prefix]*laneEntry{}}
}

// learn records the source of a current member's connection. An address already known costs one
// lock, a map read and a scan of the few members on it; it also marks the address as seen now.
func (l *memberLane) learn(remote ma.Multiaddr, id peer.ID) {
	var buf [16]byte
	key := ipKey(remote, &buf)
	if key == nil || isCircuit(remote) { // a relayed connection's address is the relay's, not the member's
		return
	}
	var p netip.Prefix
	switch len(key) {
	case 4:
		p = netip.PrefixFrom(netip.AddrFrom4([4]byte(key)), 32)
	case 8: // an IPv6 /64, as ipKey counts it
		p = netip.PrefixFrom(netip.AddrFrom16([16]byte(append(buf[:8:8], make([]byte, 8)...))), 64)
	default:
		p = netip.PrefixFrom(netip.AddrFrom16([16]byte(key)).Unmap(), 32)
	}
	if p.Addr().IsLoopback() { // go-libp2p limits no loopback source: nothing to give a lane
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now++
	e, ok := l.at[p]
	if ok {
		e.seen = l.now
		if slices.Contains(e.peers, id) {
			return
		}
	}
	// A new member or a new address: a prune may have run since the caller checked the policy.
	if l.allowed != nil && !l.allowed(id) {
		return
	}
	if ok {
		e.peers = append(e.peers, id)
		l.capMember(id, p)
		return
	}
	// Add first: a failed add leaves the table as it was; only then make room.
	m, err := ma.NewMultiaddr(laneAddr(p))
	if err != nil || l.al.Add(m) != nil {
		return
	}
	l.at[p] = &laneEntry{seen: l.now, peers: []peer.ID{id}}
	l.capMember(id, p)
	if len(l.at) > l.max {
		var old netip.Prefix
		var oldSeen uint64
		for q, e := range l.at {
			if q != p && (oldSeen == 0 || e.seen < oldSeen) {
				old, oldSeen = q, e.seen
			}
		}
		l.forget(old)
	}
}

// capMember keeps id on at most laneAddrsPerMember addresses: past that it leaves the address it
// was seen on least recently (never keep, the one just learned), and an address left with no
// member goes. Runs only when an address or member is new, with mu held.
func (l *memberLane) capMember(id peer.ID, keep netip.Prefix) {
	var n int
	var old netip.Prefix
	var oldSeen uint64
	for q, e := range l.at {
		if !slices.Contains(e.peers, id) {
			continue
		}
		n++
		if q != keep && (oldSeen == 0 || e.seen < oldSeen) {
			old, oldSeen = q, e.seen
		}
	}
	if n <= laneAddrsPerMember || oldSeen == 0 {
		return
	}
	e := l.at[old]
	e.peers = slices.DeleteFunc(e.peers, func(x peer.ID) bool { return x == id })
	if len(e.peers) == 0 {
		l.forget(old)
	}
}

// prune drops every address none of whose recorded members allowed still allows: a revoked
// member's address leaves the lane (a shared one stays while another member is on it).
func (l *memberLane) prune(allowed func(peer.ID) bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for p, e := range l.at {
		e.peers = slices.DeleteFunc(e.peers, func(id peer.ID) bool { return !allowed(id) })
		if len(e.peers) == 0 {
			l.forget(p)
		}
	}
}

func (l *memberLane) forget(p netip.Prefix) {
	if m, err := ma.NewMultiaddr(laneAddr(p)); err == nil {
		_ = l.al.Remove(m)
	}
	delete(l.at, p)
}

// laneAddr is the multiaddr go-libp2p's allowlist reads for the address range p.
func laneAddr(p netip.Prefix) string {
	proto := "/ip6/"
	if p.Addr().Is4() {
		proto = "/ip4/"
	}
	return proto + p.Addr().String() + "/ipcidr/" + strconv.Itoa(p.Bits())
}

// size is how many addresses the lane holds.
func (l *memberLane) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.at)
}

// isCircuit reports whether a is a relayed (p2p-circuit) address.
func isCircuit(a ma.Multiaddr) bool {
	_, err := a.ValueForProtocol(ma.P_CIRCUIT)
	return err == nil
}
