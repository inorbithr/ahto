package p2p

import (
	"sync/atomic"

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
}

// NewPolicy builds the policy of network n for the node self. Settings are validated
// before, so ids that do not parse are skipped here.
func NewPolicy(self peer.ID, n Network) *Policy {
	p := &Policy{
		self:      self,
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

// Allowed reports whether peer id may connect: never when the peer list disables it,
// otherwise when the list enables it or it is a pinned bootstrap peer. Members of the
// organization's log join this rule with chunk 2 of RFC 0008.
func (p *Policy) Allowed(id peer.ID) bool {
	if id == p.self {
		return true
	}
	if _, off := p.disabled[id]; off {
		return false
	}
	_, on := p.enabled[id]
	return on || p.bootstrap[id]
}

// Name is the peer list label of id, if it has one.
func (p *Policy) Name(id peer.ID) string {
	if n, ok := p.enabled[id]; ok {
		return n
	}
	return p.disabled[id]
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
