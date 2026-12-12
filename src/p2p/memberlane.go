package p2p

import (
	"net/netip"
	"strconv"
	"sync"
	"time"

	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	ma "github.com/multiformats/go-multiaddr"
)

// maxLaneSources bounds the source addresses a node remembers as members'.
const maxLaneSources = 1024

// memberLane gives members their own share of the node's inbound connection slots, chosen by
// source address, the one thing known before a handshake (the peer ID is learned in it).
//
// A stranger that starts a handshake and stops holds a slot of the node's inbound pool until the
// handshake times out (about 4 s over QUIC); enough source addresses, each under the per-address
// cap, fill the pool, and a member's new connection is refused with them. go-libp2p keeps a second
// pool for allowlisted addresses and tries it when the first is full. The lane adds the source
// address of every live member's connection to that allowlist, so a member who connected from an
// address before is let in from it while the general pool is full. A member from an address the
// node has not seen (a phone that changed network) has no lane; it waits for the pool.
//
// The address is learned only from a connection whose handshake proved the peer, so a stranger
// cannot add one. A stranger who later holds the same address (a shared NAT) shares the lane,
// which has its own limits and the same per-address cap. The table is bounded: the oldest
// address goes when it is full.
type memberLane struct {
	al *rcmgr.Allowlist
	mu sync.Mutex
	at map[netip.Prefix]time.Time
}

func newMemberLane(al *rcmgr.Allowlist) *memberLane {
	return &memberLane{al: al, at: map[netip.Prefix]time.Time{}}
}

// learn records the source of a live member's connection. An address already known costs one
// lock and a map read.
func (l *memberLane) learn(remote ma.Multiaddr) {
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
	if _, ok := l.at[p]; ok {
		return
	}
	if len(l.at) >= maxLaneSources {
		var old netip.Prefix
		var oldT time.Time
		for q, t := range l.at {
			if oldT.IsZero() || t.Before(oldT) {
				old, oldT = q, t
			}
		}
		l.forget(old)
	}
	m, err := ma.NewMultiaddr(laneAddr(p))
	if err != nil || l.al.Add(m) != nil {
		return
	}
	l.at[p] = time.Now()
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
