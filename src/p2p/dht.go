package p2p

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/routing"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
)

// maxMemberDials bounds how many log-listed members one dialMembers run dials. A member
// skipped without a dial (no peer to ask for its address) does not count.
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
		// A peer reached only through a relayed connection stays out of the routing table: the
		// DHT's streams would wait on it for a direct connection that may never come.
		dht.RoutingTableFilter(func(_ any, id peer.ID) bool { return g.allowed(id) && !onlyRelayed(h, id) }),
		dht.QueryFilter(func(_ any, ai peer.AddrInfo) bool { return g.allowed(ai.ID) }),
	)
}

// bootstrapInfos parses the network's bootstrap list, leaving out this node and any
// entry that does not parse (Start reports those).
func (nd *Node) bootstrapInfos(self peer.ID) []peer.AddrInfo {
	nd.mu.Lock()
	list := append([]string(nil), nd.n.Bootstrap...)
	nd.mu.Unlock()
	return nd.bootstrapInfosOf(list, self)
}

// bootstrapInfosOf parses list as bootstrapInfos does.
func (nd *Node) bootstrapInfosOf(list []string, self peer.ID) []peer.AddrInfo {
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

// goDialMembers runs dialBootstrap and dialMembers in the background: after Start, each
// time the log gains entries (a node that joins without a log learns its members only
// then), and on every expire tick, so a bootstrap peer or member not reached is tried
// again. Runs never overlap; a change during a run makes it run once more.
func (nd *Node) goDialMembers() {
	nd.redial.Store(true)
	if !nd.dialing.CompareAndSwap(false, true) {
		return
	}
	if !nd.goHeld(func() {
		for {
			nd.redial.Store(false)
			nd.dialBootstrap(nd.ctx, time.Now())
			nd.dialMembers(nd.ctx)
			nd.saveAddrs()
			nd.saveSeen()
			nd.dialing.Store(false)
			if !nd.redial.Load() || !nd.dialing.CompareAndSwap(false, true) {
				return
			}
		}
	}) {
		nd.dialing.Store(false)
	}
}

// A member not reached waits memberRetryMin before the next try, twice as long after
// each further failure, up to memberRetryMax. A server would otherwise retry a client
// member, which has no address to dial, on every expire tick.
const (
	memberRetryMin = EnforceEvery
	memberRetryMax = 10 * time.Minute
)

// dialTry is what the dial loop remembers about a member it failed to reach.
type dialTry struct {
	last  time.Time     // the last failed try
	wait  time.Duration // how long after last the member is due again
	fails int
}

// failed records one more failed try at now.
func (t dialTry) failed(now time.Time) dialTry {
	return t.failedWithin(now, memberRetryMin, memberRetryMax)
}

// failedWithin is failed with the wait kept between lo and hi.
func (t dialTry) failedWithin(now time.Time, lo, hi time.Duration) dialTry {
	t.wait = min(max(2*t.wait, lo), hi)
	t.last, t.fails = now, t.fails+1
	return t
}

// bootRetryMax caps the wait between tries at a bootstrap peer that does not answer. It is
// shorter than memberRetryMax: a node with no bootstrap peer is cut off from its network,
// so it should find one soon after the peer comes back.
const bootRetryMax = 2 * time.Minute

// bootstrapParsedLocked (nd.mu held) is bootstrapInfos kept between ticks: the list is parsed again only when
// SetPeers changed it, so a tick that dials nothing allocates nothing. The caller must not
// change the result.
func (nd *Node) bootstrapParsedLocked() []peer.AddrInfo {
	if nd.bootSrc == nil || !slices.Equal(nd.bootSrc, nd.n.Bootstrap) {
		nd.bootSrc = slices.Clone(nd.n.Bootstrap)
		nd.bootInfos = nd.bootstrapInfosOf(nd.bootSrc, nd.h.ID())
	}
	return nd.bootInfos
}

// jitter spreads d by up to 20 percent either way, kept within [lo, hi], so nodes that lost
// the same bootstrap peer together do not all dial it again at the same moment.
func jitter(d, lo, hi time.Duration) time.Duration {
	return min(max(d+time.Duration((rand.Float64()*0.4-0.2)*float64(d)), lo), hi) //nolint:gosec // retry spread, not a secret
}

// dialBootstrap dials the bootstrap peers this node is not connected to and that are due,
// each after a wait that doubles from nd.bootMin to bootRetryMax: Start dials each once,
// and without this a node that started while its bootstrap peer was down, or lost the
// connection later, stayed without it until a restart. A connected peer costs one
// Connectedness check and nothing is dialed for it.
func (nd *Node) dialBootstrap(ctx context.Context, now time.Time) {
	var due []peer.AddrInfo
	nd.mu.Lock()
	for _, ai := range nd.bootstrapParsedLocked() {
		if nd.h.Network().Connectedness(ai.ID) == network.Connected {
			delete(nd.bootTried, ai.ID)
			continue
		}
		if t, ok := nd.bootTried[ai.ID]; ok && now.Before(t.last.Add(t.wait)) {
			continue
		}
		due = append(due, ai)
	}
	nd.mu.Unlock()
	if len(due) > 0 {
		nd.dialBootstrapPeers(ctx, due)
	}
}

// dialBootstrapPeers dials each of peers at once and returns when each has answered or
// failed, with one error per peer (nil for an answer). It is the one place that dials a
// bootstrap peer, for Start and for the dial loop: it records the answer in nd.boot, the
// failure in bootTried (the backoff dialBootstrap reads), and trades entries with a peer
// that answered.
func (nd *Node) dialBootstrapPeers(ctx context.Context, peers []peer.AddrInfo) []error {
	errs := make([]error, len(peers))
	var wg sync.WaitGroup
	for i, ai := range peers {
		wg.Go(func() {
			// bootTried paces these tries; the swarm's own dial backoff (it grows to five
			// minutes) would otherwise refuse a due try and hide a peer that came back.
			if sw, ok := nd.h.Network().(*swarm.Swarm); ok {
				sw.Backoff().Clear(ai.ID)
			}
			dctx, cancel := context.WithTimeout(ctx, DialTimeout)
			defer cancel()
			err := nd.connect(dctx, ai)
			errs[i] = err
			nd.mu.Lock()
			nd.boot[ai.ID] = err == nil
			var t dialTry
			if err == nil {
				delete(nd.bootTried, ai.ID)
			} else {
				if nd.bootTried == nil {
					nd.bootTried = make(map[peer.ID]dialTry)
				}
				t = nd.bootTried[ai.ID].failedWithin(time.Now(), nd.bootMin, bootRetryMax)
				t.wait = jitter(t.wait, nd.bootMin, bootRetryMax)
				nd.bootTried[ai.ID] = t
			}
			nd.mu.Unlock()
			if err != nil {
				ev := nd.lg.Debug()
				if t.fails == 1 {
					ev = nd.lg.Warn()
				}
				ev.Err(err).Str("network", nd.n.ID).Str("peer", ai.ID.String()).Int("fails", t.fails).Dur("retry", t.wait).
					Msg("p2p: bootstrap did not answer")
				return
			}
			nd.lg.Debug().Str("network", nd.n.ID).Str("peer", ai.ID.String()).Msg("p2p: bootstrap answered")
			nd.startSync(ctx, ai.ID)
		})
	}
	wg.Wait()
	return errs
}

// pickMembers orders the cands to dial now: members never tried first, then
// those whose wait has passed, least recently tried first. A run therefore never starts
// with the same failing members, and every member is tried within a bounded number of
// runs however many fail. It drops from tried every member that is no longer a candidate
// (reached, revoked or expired), so tried never outgrows the log.
func pickMembers(cands []Member, tried map[peer.ID]dialTry, now time.Time) []Member {
	in := make(map[peer.ID]struct{}, len(cands))
	var due []Member
	for _, m := range cands {
		in[m.ID] = struct{}{}
		if t, ok := tried[m.ID]; !ok || !now.Before(t.last.Add(t.wait)) {
			due = append(due, m)
		}
	}
	maps.DeleteFunc(tried, func(id peer.ID, _ dialTry) bool { _, ok := in[id]; return !ok })
	slices.SortStableFunc(due, func(a, b Member) int { return tried[a.ID].last.Compare(tried[b.ID].last) })
	return due
}

// dialMembers connects to the live members of the log this node is not yet connected to,
// finding through the DHT the addresses the peerstore does not hold. It is best effort and
// bounded: at most maxMemberDials tries a run, chosen by pickMembers.
func (nd *Node) dialMembers(ctx context.Context) {
	if nd.dht == nil || nd.log == nil {
		return
	}
	now := time.Now()
	var cands []Member
	for _, m := range nd.log.Members() {
		if m.ID != nd.h.ID() && m.Live(now) && nd.h.Network().Connectedness(m.ID) != network.Connected {
			if m.Has(RoleClient) { // a phone: it never announces an address, it dials out
				nd.skipClient(m)
				continue
			}
			cands = append(cands, m)
		}
	}
	if nd.tried == nil {
		nd.tried = make(map[peer.ID]dialTry)
	}
	routable := 0 // 0 not asked yet, 1 the table holds a peer, -1 it stayed empty
	dials := 0
	for _, m := range pickMembers(cands, nd.tried, now) {
		if dials == maxMemberDials || ctx.Err() != nil {
			return
		}
		if nd.h.Network().Connectedness(m.ID) == network.Connected {
			delete(nd.tried, m.ID) // it dialed this node, or a lookup reached it, while the run waited
			continue
		}
		known := nd.pruneAddrs(m.ID) > 0
		if !known {
			if routable == 0 {
				routable = -1
				if nd.awaitRouting(ctx) {
					routable = 1
				}
			}
			if routable < 0 {
				continue // nobody to ask yet; the next run tries again, with no backoff
			}
		}
		dials++
		dctx, cancel := context.WithTimeout(ctx, DialTimeout)
		err := nd.connect(dctx, peer.AddrInfo{ID: m.ID})
		cancel()
		if err != nil {
			t := nd.tried[m.ID].failed(time.Now())
			nd.tried[m.ID] = t
			ev := nd.lg.Debug()
			if t.fails == 1 {
				ev = nd.lg.Info()
			}
			if nd.pruneAddrs(m.ID) == 0 {
				// The raw dial list names every address tried; the reason is shorter.
				err = errNoDialable
			}
			ev.Err(err).Str("network", nd.n.ID).Str("peer", m.ID.String()).Str("name", m.Name).
				Int("routing", nd.RoutingTableSize()).Int("fails", t.fails).Dur("retry", t.wait).
				Msg("p2p: member not reached")
			continue
		}
		delete(nd.tried, m.ID)
		nd.lg.Info().Str("network", nd.n.ID).Str("peer", m.ID.String()).Str("name", m.Name).
			Int("routing", nd.RoutingTableSize()).Msg(reachedMsg(known))
	}
}

// skipClient says once, at debug level, that the dial loop leaves a client member (a phone,
// which dials out and announces no address) alone; a warning every round was only noise.
func (nd *Node) skipClient(m Member) {
	if _, seen := nd.skipped[m.ID]; seen {
		return
	}
	if nd.skipped == nil {
		nd.skipped = make(map[peer.ID]struct{})
	}
	nd.skipped[m.ID] = struct{}{}
	nd.lg.Debug().Str("network", nd.n.ID).Str("peer", m.ID.String()).Str("name", m.Name).
		Msg("p2p: member not dialed: a client member dials out")
}

// errNoDialable is the reason a member is not reached when the only addresses known for
// it are its pod or loopback ones, or none: it announces nothing another network can dial.
var errNoDialable = errors.New("no dialable address known: the member announces only private, loopback or link-local addresses (set announce on it)")

// reachedMsg is the log line for a member reached: known says the peerstore held an
// address for it, so the dial needed no DHT lookup first. When every known address fails,
// the routed host looks the member up and dials what it finds; that line says "reached".
func reachedMsg(known bool) string {
	if known {
		return "p2p: member reached"
	}
	return "p2p: member found through the DHT"
}

// awaitRouting waits, up to DialTimeout, for the DHT to hold a peer to ask. kad-dht adds a
// bootstrap peer to its table only after identify, so a lookup right after the connect
// would find nobody to ask. It reports whether the table holds a peer. A node with no
// connection does not wait: the table fills only from connections.
func (nd *Node) awaitRouting(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, DialTimeout)
	defer cancel()
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for nd.RoutingTableSize() == 0 {
		if len(nd.h.Network().Peers()) == 0 {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
	return true
}

var _ routing.PeerRouting = (*dht.IpfsDHT)(nil)

// onlyRelayed reports whether every connection to id is a relayed (limited) one.
func onlyRelayed(h host.Host, id peer.ID) bool {
	conns := h.Network().ConnsToPeer(id)
	return len(conns) > 0 && !slices.ContainsFunc(conns, func(c network.Conn) bool { return !c.Stat().Limited })
}
