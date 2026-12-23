package p2p

import (
	"slices"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/control"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/rs/zerolog/log"
)

// Policy says which peers may connect to a node. It is built from one network's
// settings and swapped whole when the config is reloaded.
type Policy struct {
	network   string // the id of the network the policy is for
	self      peer.ID
	enabled   map[peer.ID]string // peer list entries that are on, with their names
	disabled  map[peer.ID]string // peer list entries that are off
	bootstrap map[peer.ID]bool
	log       *Log   // the membership log of a members network, else nil
	v2        *LogV2 // the v2 membership log the node follows, else nil
}

// NewPolicy builds the policy of network n for the node self, with the network's
// membership log when it admits members (nil otherwise). Settings are validated before,
// so ids that do not parse are skipped here.
func NewPolicy(self peer.ID, n Network, l *Log) *Policy {
	p := &Policy{
		network:   n.ID,
		self:      self,
		log:       l,
		enabled:   map[peer.ID]string{},
		disabled:  map[peer.ID]string{},
		bootstrap: map[peer.ID]bool{},
	}
	var stale []string
	for _, e := range n.Peers {
		id, err := peer.Decode(e.ID)
		if err != nil {
			continue
		}
		if e.On() {
			p.enabled[id] = e.Name
			if l != nil && !p.member(id) {
				stale = append(stale, e.ID)
			}
		} else {
			p.disabled[id] = e.Name
		}
	}
	for _, b := range n.Bootstrap {
		if ai, err := peer.AddrInfoFromString(b); err == nil {
			p.bootstrap[ai.ID] = true
		}
	}
	if len(stale) > 0 {
		log.Warn().Str("network", n.ID).Strs("peers", stale).Msg("p2p: listed peers are not live members of the log and are refused; the log decides")
	}
	return p
}

// memberView is what the gater asks of a membership log: whether it names id, and if so
// whether the admission is live at now. Both logs satisfy it.
type memberView interface {
	admits(id peer.ID, now time.Time) (name string, live, named bool)
	// roles is the same answer with the node's roles, as bits of Roles. It allocates nothing.
	roles(id peer.ID, now time.Time) (roles uint8, live, named bool)
}

// admits is the v1 log's answer. The name is the log's, live or not.
func (l *Log) admits(id peer.ID, now time.Time) (string, bool, bool) {
	m, ok := l.Member(id)
	return m.Name, ok && m.Live(now), ok
}

// admits is the v2 log's answer. The snapshot reads its own clock, so now is not used; it
// names nobody, so the name is empty. A log with no snapshot names no one. One that
// needs a newer reader names only the peers whose grant was removed or has run out in the
// part read here, and refuses them.
func (l *LogV2) admits(id peer.ID, _ time.Time) (string, bool, bool) {
	live, named := l.Snapshot().Admits(id)
	return "", live, named
}

// roles is the v1 log's answer; it reads the member in place, with no copy of its roles.
func (l *Log) roles(id peer.ID, now time.Time) (uint8, bool, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	m, ok := l.members[id]
	if !ok {
		return 0, false, false
	}
	var bits uint8
	for _, r := range m.Roles {
		bits |= roleBit(r)
	}
	return bits, m.Live(now), true
}

// roles is the v2 log's answer: the transport roles of the node's binding.
func (l *LogV2) roles(id peer.ID, _ time.Time) (uint8, bool, bool) {
	return l.Snapshot().transportRoles(id)
}

// roleBit is role as a bit of Roles, the encoding both logs keep a node's roles in.
func roleBit(role string) uint8 {
	if i := slices.Index(Roles, role); i >= 0 {
		return 1 << i
	}
	return 0
}

// views are the membership logs the policy holds, in the order they decide: v2 first,
// then v1.
func (p *Policy) views() []memberView {
	var vs []memberView
	if p.v2 != nil {
		vs = append(vs, p.v2)
	}
	if p.log != nil {
		vs = append(vs, p.log)
	}
	return vs
}

// member reports whether the membership log names id as a live member.
func (p *Policy) member(id peer.ID) bool {
	_, live, named := p.log.admits(id, time.Now())
	return named && live
}

// Allowed reports whether peer id may connect. The peer list disables it: no. A v2
// membership log that names id decides next: a live admission, yes; a revoked or expired
// one, no, even for a pinned bootstrap peer. On a network with a v1 membership log, that
// log decides (a peers entry only says where to dial): a live member, yes; a revoked or
// expired one, no; a name the log does not hold, yes only for a pinned bootstrap peer.
// Without a log the peer list is the allow list: enabled, yes; a pinned bootstrap peer,
// yes; anyone else, no. A v2 log that needs a newer reader only refuses here: a peer whose
// grant was removed or has run out in the part read. It leaves every other peer to these
// rules, so the node stays reachable for its upgrade; its Authorize still refuses every call.
func (p *Policy) Allowed(id peer.ID) bool {
	if id == p.self {
		return true
	}
	if _, off := p.disabled[id]; off {
		return false
	}
	now := time.Now()
	for _, v := range p.views() {
		if _, live, named := v.admits(id, now); named {
			return live
		}
	}
	if p.log == nil {
		if _, on := p.enabled[id]; on {
			return true
		}
	}
	return p.bootstrap[id]
}

// standing is what the membership logs say of id: named, and live when it still may connect.
func (p *Policy) standing(id peer.ID) (live, named bool) {
	now := time.Now()
	for _, v := range p.views() {
		if _, live, named := v.admits(id, now); named {
			return live, true
		}
	}
	return false, false
}

// decided reports whether a membership log names id, live or revoked: its join request, if
// any, is settled.
func (p *Policy) decided(id peer.ID) bool { _, named := p.standing(id); return named }

// Name is the peer list label of id, else its name in the membership log.
func (p *Policy) Name(id peer.ID) string {
	if n, ok := p.enabled[id]; ok {
		return n
	}
	if n, ok := p.disabled[id]; ok {
		return n
	}
	for _, v := range p.views() {
		if name, _, named := v.admits(id, time.Now()); named && name != "" {
			return name
		}
	}
	return ""
}

// gater refuses every peer the current policy does not allow. Addresses are not
// checked: who a peer is decides, and it is known once the handshake proves the key.
type gater struct {
	policy atomic.Pointer[Policy]
	// secured, when set, runs after the gater let a secured peer in. Tests use it to hold
	// a connection between the gater and its registration.
	secured func(peer.ID)
	// addrOK, when set, says whether an address may be dialed (see dialableFor).
	addrOK atomic.Pointer[func(ma.Multiaddr) bool]
	// pair is the node's pairing state: while a live invite exists, a stranger's inbound
	// connection is let in as a pairing connection (RFC 0051 section 7). Nil in a bare gater.
	pair *pairing
	// rate, when set, caps new inbound connections per source IP (see newConnRate).
	rate *cellLimit
	// lane, when set, learns the source address of every allowed peer's inbound connection (see memberLane).
	lane *memberLane
}

func (g *gater) allowed(id peer.ID) bool { return g.policy.Load().Allowed(id) }

func (g *gater) InterceptPeerDial(id peer.ID) bool { return g.allowed(id) }
func (g *gater) InterceptAddrDial(id peer.ID, a ma.Multiaddr) bool {
	if !g.allowed(id) {
		return false
	}
	if ok := g.addrOK.Load(); ok != nil {
		return (*ok)(a)
	}
	return true
}

// InterceptAccept runs before the security handshake on TCP, so a stranger who opens
// connections faster than the rate pays nothing but the accept. It cannot see a peer ID.
func (g *gater) InterceptAccept(c network.ConnMultiaddrs) bool {
	return g.rate == nil || g.rate.allowAddr(c.RemoteMultiaddr())
}
func (g *gater) InterceptSecured(dir network.Direction, id peer.ID, _ network.ConnMultiaddrs) bool {
	ok := g.allowed(id) || (dir == network.DirInbound && g.pair != nil && g.pair.open())
	if ok && g.secured != nil {
		g.secured(id)
	}
	return ok
}

// InterceptUpgraded is where a stranger let in by InterceptSecured becomes a pairing
// connection, or is refused when no invite is live any more or MaxPairingConns are held. A
// peer the log allows costs one atomic load more.
func (g *gater) InterceptUpgraded(c network.Conn) (bool, control.DisconnectReason) {
	if c.Stat().Direction == network.DirInbound && g.lane != nil && g.allowed(c.RemotePeer()) {
		g.lane.learn(c.RemoteMultiaddr(), c.RemotePeer())
		return true, 0
	}
	if g.pair == nil || c.Stat().Direction != network.DirInbound || g.allowed(c.RemotePeer()) {
		return true, 0
	}
	if !g.pair.open() { // the invite ended between InterceptSecured and here: a stranger has no way in
		return false, 0
	}
	return g.pair.register(c), 0
}
