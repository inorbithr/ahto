package p2p

import (
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/control"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

// Policy says which peers may connect to a node. It is built from one network's
// settings and swapped whole when the config is reloaded.
type Policy struct {
	self      peer.ID
	enabled   map[peer.ID]string // peer list entries that are on, with their names
	disabled  map[peer.ID]string // peer list entries that are off
	bootstrap map[peer.ID]bool
	log       *Log // the membership log of a members network, else nil
}

// NewPolicy builds the policy of network n for the node self, with the network's
// membership log when it admits members (nil otherwise). Settings are validated before,
// so ids that do not parse are skipped here.
func NewPolicy(self peer.ID, n Network, l *Log) *Policy {
	p := &Policy{
		self:      self,
		log:       l,
		enabled:   map[peer.ID]string{},
		disabled:  map[peer.ID]string{},
		bootstrap: map[peer.ID]bool{},
	}
	for _, e := range n.Peers {
		id, err := peer.Decode(e.ID)
		if err != nil {
			continue
		}
		if e.On() {
			p.enabled[id] = e.Name
		} else {
			p.disabled[id] = e.Name
		}
	}
	for _, b := range n.Bootstrap {
		if ai, err := peer.AddrInfoFromString(b); err == nil {
			p.bootstrap[ai.ID] = true
		}
	}
	return p
}

// Allowed reports whether peer id may connect, in this order: the peer list disables it,
// no; the list enables it, yes; the membership log names it, yes while it is live (a
// revoked or expired member is out even when it is a pinned bootstrap peer); a pinned
// bootstrap peer, yes. Anyone else, no.
func (p *Policy) Allowed(id peer.ID) bool {
	if id == p.self {
		return true
	}
	if _, off := p.disabled[id]; off {
		return false
	}
	if _, on := p.enabled[id]; on {
		return true
	}
	if p.log != nil {
		if m, ok := p.log.Member(id); ok {
			return m.Live(time.Now())
		}
	}
	return p.bootstrap[id]
}

// Name is the peer list label of id, else its name in the membership log.
func (p *Policy) Name(id peer.ID) string {
	if n, ok := p.enabled[id]; ok {
		return n
	}
	if n, ok := p.disabled[id]; ok {
		return n
	}
	if p.log != nil {
		if m, ok := p.log.Member(id); ok {
			return m.Name
		}
	}
	return ""
}

// gater refuses every peer the current policy does not allow. Addresses are not
// checked: who a peer is decides, and it is known once the handshake proves the key.
type gater struct{ policy atomic.Pointer[Policy] }

func (g *gater) allowed(id peer.ID) bool { return g.policy.Load().Allowed(id) }

func (g *gater) InterceptPeerDial(id peer.ID) bool                 { return g.allowed(id) }
func (g *gater) InterceptAddrDial(id peer.ID, _ ma.Multiaddr) bool { return g.allowed(id) }
func (g *gater) InterceptAccept(network.ConnMultiaddrs) bool       { return true }
func (g *gater) InterceptSecured(_ network.Direction, id peer.ID, _ network.ConnMultiaddrs) bool {
	return g.allowed(id)
}
func (g *gater) InterceptUpgraded(network.Conn) (bool, control.DisconnectReason) { return true, 0 }
