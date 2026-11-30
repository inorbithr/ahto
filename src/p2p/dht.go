package p2p

import (
	"context"
	"errors"
	"fmt"
	"time"

	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/routing"
)

// maxMemberDials bounds how many log-listed members one dialMembers run looks up.
const maxMemberDials = 16

// DHTPrefix is the protocol prefix of the network's private DHT. Peers of another network
// speak another prefix, so the two never answer each other, and the prefix is never
// /ipfs, so the public Amino network is never reached.
func DHTPrefix(id string) protocol.ID { return protocol.ID("/ahto/" + id) }

// newDHT makes the network's private Kademlia DHT on h. It starts with no peers: the
// bootstrap list is the only entry point, and the gater's policy decides who may enter
// the routing table and who may be asked. It routes peers only: it keeps no provider or
// value records, so no member can fill another's store.
func newDHT(h host.Host, s Settings, n Network, g *gater, bootstrap func() []peer.AddrInfo) (*dht.IpfsDHT, error) {
	mode := dht.ModeAuto
	switch s.Mode {
	case ModeServer:
		mode = dht.ModeServer
	case ModeClient:
		mode = dht.ModeClient
	}
	return dht.New(h,
		dht.ProtocolPrefix(DHTPrefix(n.ID)),
		dht.Mode(mode),
		dht.DisableProviders(),
		dht.DisableValues(),
		dht.BootstrapPeersFunc(bootstrap),
		dht.RoutingTableFilter(func(_ any, id peer.ID) bool { return g.allowed(id) }),
		dht.QueryFilter(func(_ any, ai peer.AddrInfo) bool { return g.allowed(ai.ID) }),
	)
}

// bootstrapInfos parses the network's bootstrap list, leaving out this node and any
// entry that does not parse (Start reports those).
func (nd *Node) bootstrapInfos(self peer.ID) []peer.AddrInfo {
	nd.mu.Lock()
	list := append([]string(nil), nd.n.Bootstrap...)
	nd.mu.Unlock()
	var out []peer.AddrInfo
	for _, b := range list {
		if ai, err := peer.AddrInfoFromString(b); err == nil && ai.ID != self {
			out = append(out, *ai)
		}
	}
	return out
}

// FindPeer finds the addresses of id through the network's DHT. It fails when the DHT is
// off, and for a peer the policy does not allow.
func (nd *Node) FindPeer(ctx context.Context, id peer.ID) (peer.AddrInfo, error) {
	if nd.dht == nil {
		return peer.AddrInfo{}, errors.New("p2p: the dht is off")
	}
	if !nd.g.allowed(id) {
		return peer.AddrInfo{}, fmt.Errorf("p2p: %s is not on this network's list", id)
	}
	return nd.dht.FindPeer(ctx, id)
}

// RoutingTableSize is how many peers the DHT routing table holds, 0 with the DHT off.
func (nd *Node) RoutingTableSize() int {
	if nd.dht == nil {
		return 0
	}
	return nd.dht.RoutingTable().Size()
}

// pruneRouting drops from the routing table every peer the current policy does not
// allow. The table filter only checks a peer when it joins, so a revoke needs this.
func (nd *Node) pruneRouting() {
	if nd.dht == nil {
		return
	}
	rt := nd.dht.RoutingTable()
	for _, id := range rt.ListPeers() {
		if !nd.g.allowed(id) {
			rt.RemovePeer(id)
		}
	}
}

// findAddrs fills ai from the DHT when it has no address and the peerstore knows none.
func (nd *Node) findAddrs(ctx context.Context, ai peer.AddrInfo) peer.AddrInfo {
	if nd.dht == nil || len(ai.Addrs) > 0 || len(nd.h.Peerstore().Addrs(ai.ID)) > 0 {
		return ai
	}
	if found, err := nd.FindPeer(ctx, ai.ID); err == nil {
		return found
	}
	return ai
}

// goDialMembers runs dialMembers in the background: after Start, each time the log gains
// entries (a node that joins without a log learns its members only then), and on every
// expire tick, so a member not reached is tried again.
// Runs never overlap; a change during a run makes it run once more.
func (nd *Node) goDialMembers() {
	if nd.dht == nil || nd.log == nil {
		return
	}
	nd.redial.Store(true)
	if !nd.dialing.CompareAndSwap(false, true) {
		return
	}
	nd.lifeMu.Lock()
	defer nd.lifeMu.Unlock()
	if nd.closed {
		nd.dialing.Store(false)
		return
	}
	nd.wg.Go(func() {
		for {
			nd.redial.Store(false)
			nd.dialMembers(nd.ctx)
			nd.dialing.Store(false)
			if !nd.redial.Load() || !nd.dialing.CompareAndSwap(false, true) {
				return
			}
		}
	})
}

// dialMembers connects to the live members of the log this node is not yet connected to,
// finding their addresses through the DHT. It is best effort and bounded.
func (nd *Node) dialMembers(ctx context.Context) {
	if nd.dht == nil || nd.log == nil {
		return
	}
	now := time.Now()
	dialed := 0
	for _, m := range nd.log.Members() {
		if dialed >= maxMemberDials || ctx.Err() != nil {
			return
		}
		if m.ID == nd.h.ID() || !m.Live(now) || nd.h.Network().Connectedness(m.ID) == network.Connected {
			continue
		}
		if dialed == 0 && !nd.awaitRouting(ctx) {
			return
		}
		dialed++
		dctx, cancel := context.WithTimeout(ctx, DialTimeout)
		err := nd.connect(dctx, peer.AddrInfo{ID: m.ID})
		cancel()
		if err != nil {
			nd.lg.Debug().Err(err).Str("network", nd.n.ID).Str("peer", m.ID.String()).Str("name", m.Name).
				Int("routing", nd.RoutingTableSize()).Msg("p2p: member not reached")
			continue
		}
		nd.lg.Info().Str("network", nd.n.ID).Str("peer", m.ID.String()).Str("name", m.Name).
			Int("routing", nd.RoutingTableSize()).Msg("p2p: member found through the DHT")
	}
}

// awaitRouting waits, up to DialTimeout, for the DHT to hold a peer to ask. kad-dht adds a
// bootstrap peer to its table only after identify, so a lookup right after the connect
// would find nobody to ask. It reports whether the table holds a peer.
func (nd *Node) awaitRouting(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, DialTimeout)
	defer cancel()
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for nd.RoutingTableSize() == 0 {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
	return true
}

var _ routing.PeerRouting = (*dht.IpfsDHT)(nil)
