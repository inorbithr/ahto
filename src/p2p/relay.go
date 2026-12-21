package p2p

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/host/autorelay"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	circuitv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	relayv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
)

// Member-session relay values (RFC 0051 section 3): a phone session reads code answers, which
// go-libp2p's 2 minutes and 128 KiB per direction would cut, and a network is tens of members,
// not the 128 reservations of the default. A setting overrides each.
const (
	relayReservations    = 32
	relayReservationTTL  = time.Hour
	relayCircuitsPerPeer = 4
	relayCircuitTime     = 10 * time.Minute
	relayCircuitBytes    = 64 << 20
	relayBuffer          = 2048 // go-libp2p's own; a larger one is a measured choice
	// relayWanted is how many relays a node keeps a reservation on, so one lost relay does
	// not drop it.
	relayWanted = 2
)

// RelayStats is what the relay hop holds now: reservations and circuits open, and the bytes
// it has forwarded (both directions, all circuits).
type RelayStats struct{ Reservations, Circuits, Bytes int64 }

// relayStats counts for go-libp2p's MetricsTracer; one atomic add per call, no allocation. The
// per-chunk call is BytesTransferred.
type relayStats struct {
	reservations, circuits, bytes atomic.Int64
	capLast                       atomic.Int64   // unix nanos of the last cap line; 0 = none yet
	capEvery                      time.Duration  // minimum gap between cap lines; 0 = capAlertEvery
	lg                            zerolog.Logger // zero value logs nothing
}

// capAlertEvery is the most one cap line is written per this long, so a member past the cap
// that retries cannot fill the log.
const capAlertEvery = time.Minute

func (*relayStats) RelayStatus(bool)                     {}
func (c *relayStats) ConnectionOpened()                  { c.circuits.Add(1) }
func (c *relayStats) ConnectionClosed(time.Duration)     { c.circuits.Add(-1) }
func (*relayStats) ConnectionRequestHandled(pbv2.Status) {}
func (c *relayStats) ReservationRequestHandled(st pbv2.Status) {
	// An ACL refusal is PERMISSION_DENIED, logged by the ACL; RESERVATION_REFUSED is the
	// library's cap (total, per address or per network): the alert line of RFC 0051 section
	// 3. It names the count and no peer or address, costs nothing on a granted request, and is
	// written at most once per capAlertEvery: one atomic compare-and-swap, no allocation.
	if st == pbv2.Status_RESERVATION_REFUSED {
		every := c.capEvery
		if every == 0 {
			every = capAlertEvery
		}
		now := time.Now().UnixNano()
		last := c.capLast.Load()
		if last != 0 && now-last < int64(every) || !c.capLast.CompareAndSwap(last, now) {
			return
		}
		c.lg.Warn().Int64("reservations", c.reservations.Load()).Msg("p2p: relay reservations at the cap")
	}
}
func (c *relayStats) BytesTransferred(n int)  { c.bytes.Add(int64(n)) }
func (c *relayStats) ReservationClosed(n int) { c.reservations.Add(-int64(n)) }
func (c *relayStats) ReservationAllowed(renewal bool) {
	if !renewal {
		c.reservations.Add(1)
	}
}

// RelayStats reports the hop's counters; zero when this node runs no hop.
func (nd *Node) RelayStats() RelayStats {
	return RelayStats{nd.rstats.reservations.Load(), nd.rstats.circuits.Load(), nd.rstats.bytes.Load()}
}

// relayOptions are the hop's options. With member_session off there is only the counter:
// go-libp2p's defaults and no access check, as before.
func relayOptions(l RelayLimits, acl *relayACL, st *relayStats) []relayv2.Option {
	opts := []relayv2.Option{relayv2.WithMetricsTracer(st)}
	if !l.MemberSession {
		return opts
	}
	rc := relayv2.DefaultResources()
	rc.MaxReservations = or(l.Reservations, relayReservations)
	rc.ReservationTTL = or(l.ReservationTTL, relayReservationTTL)
	rc.MaxCircuits = or(l.CircuitsPerPeer, relayCircuitsPerPeer)
	rc.BufferSize = or(l.BufferSize, relayBuffer)
	rc.Limit = &relayv2.RelayLimit{Duration: or(l.Duration, relayCircuitTime), Data: or(l.Bytes, relayCircuitBytes)}
	// go-libp2p allows one reservation per peer, which bounds a member (one node each). Members
	// can share a NAT address, so the address rules must not cut below the reservation cap.
	rc.MaxReservationsPerIP, rc.MaxReservationsPerASN = rc.MaxReservations, rc.MaxReservations
	return append(opts, relayv2.WithResources(rc), relayv2.WithACL(acl))
}

func or[T comparable](v, def T) T {
	var zero T
	if v == zero {
		return def
	}
	return v
}

// relayACL lets only live members use the hop: a reservation for a member that is not a
// client, a circuit from a member to a member. The policy is read on every call, so a revoke
// applies to the next request; go-libp2p calls it once per reservation and once per circuit.
// It also keeps the peers it let reserve, so enforce can cut one whose role has since changed:
// go-libp2p checks the ACL only at the reservation and at the circuit.
type relayACL struct {
	g    *gater
	lg   zerolog.Logger
	mu   sync.Mutex
	held map[peer.ID]struct{}
}

func (a *relayACL) AllowReserve(p peer.ID, _ ma.Multiaddr) bool {
	ok := a.g.policy.Load().allowReserve(p, time.Now())
	if !ok {
		a.lg.Info().Str("peer", p.String()).Msg("p2p: relay reservation refused")
		return false
	}
	a.mu.Lock()
	if a.held == nil {
		a.held = map[peer.ID]struct{}{}
	}
	a.held[p] = struct{}{}
	a.mu.Unlock()
	return true
}

func (a *relayACL) AllowConnect(src peer.ID, _ ma.Multiaddr, dest peer.ID) bool {
	ok := a.g.policy.Load().allowCircuit(src, dest, time.Now())
	if !ok {
		a.lg.Info().Str("peer", src.String()).Str("dest", dest.String()).Msg("p2p: relay circuit refused")
	}
	return ok
}

// revoked returns the peers that hold a reservation and no longer pass allowReserve, and
// forgets them and every peer for which gone is true (no longer connected). Closing a holder's
// connection ends its reservation and the circuits to it; a circuit source that lost
// membership is cut by Allowed, which is the same live-member test.
func (a *relayACL) revoked(p *Policy, now time.Time, gone func(peer.ID) bool) (out []peer.ID) {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for id := range a.held {
		switch {
		case gone(id):
			delete(a.held, id)
		case !p.allowReserve(id, now):
			delete(a.held, id)
			out = append(out, id)
		}
	}
	return out
}

// roles is what the membership logs say about id: its roles as bits of Roles, whether the
// admission is live, and whether a log names it at all. The v2 log decides first, as in
// Allowed. It allocates nothing.
func (p *Policy) roles(id peer.ID, now time.Time) (bits uint8, live, named bool) {
	if p.v2 != nil {
		if bits, live, named = p.v2.roles(id, now); named {
			return bits, live, named
		}
	}
	if p.log != nil {
		return p.log.roles(id, now)
	}
	return 0, false, false
}

// allowReserve is true for a live member the log names that is not a client. A pinned
// bootstrap peer with no entry gets none: the log is the only authority on a role.
func (p *Policy) allowReserve(id peer.ID, now time.Time) bool {
	if id == p.self {
		return false
	}
	if _, off := p.disabled[id]; off {
		return false
	}
	bits, live, named := p.roles(id, now)
	return named && live && bits&roleBit(RoleClient) == 0
}

// allowCircuit is true when src and dest are both live members the log names: a phone (a
// client) may dial, and the node it dials holds a reservation, so it is a member too.
func (p *Policy) allowCircuit(src, dest peer.ID, now time.Time) bool {
	return p.liveMember(src, now) && p.liveMember(dest, now)
}

func (p *Policy) liveMember(id peer.ID, now time.Time) bool {
	if _, off := p.disabled[id]; off {
		return false
	}
	_, live, named := p.roles(id, now)
	return named && live
}

// memberNode is true for a live node the log names with the member role and not the client
// role. A node admitted only as relay or bootstrap is a live member of the network and is not
// one of these: only member says it may hold the network's repositories. A client (a phone) is
// refused whatever else it holds: it reads through the phone link under its own credential
// (RFC 0008, 2026-12-17). It allocates nothing.
func (p *Policy) memberNode(id peer.ID, now time.Time) bool {
	if _, off := p.disabled[id]; off {
		return false
	}
	bits, live, named := p.roles(id, now)
	return named && live && bits&roleBit(RoleMember) != 0 && bits&roleBit(RoleClient) == 0
}

// relays are the peers a relay client may reserve on: the live members the log gives the
// relay role, else (a network with no log) the pinned bootstrap peers. Never this node. The v2
// log decides first, as in roles: a peer it names but not as live (revoked, expired) is
// dropped even when the v1 log still lists it, and so is a disabled peer.
func (p *Policy) relays() []peer.ID {
	var out []peer.ID
	switch {
	case p.v2 != nil || p.log != nil:
		now := time.Now()
		if p.v2 != nil {
			out = p.v2.Snapshot().relays()
		}
		if p.log != nil {
			for _, m := range p.log.Members() {
				if m.Has(RoleRelay) && m.Live(now) && !slices.Contains(out, m.ID) && !p.v2Names(m.ID, now) {
					out = append(out, m.ID)
				}
			}
		}
	default:
		for id := range p.bootstrap {
			out = append(out, id)
		}
	}
	out = slices.DeleteFunc(out, func(id peer.ID) bool { _, off := p.disabled[id]; return off })
	return slicesDeleteSelf(out, p.self)
}

// v2Names is true when the v2 log names id, live or not: its answer then stands over v1's.
func (p *Policy) v2Names(id peer.ID, now time.Time) bool {
	if p.v2 == nil {
		return false
	}
	_, _, named := p.v2.roles(id, now)
	return named
}

func slicesDeleteSelf(ids []peer.ID, self peer.ID) []peer.ID {
	out := ids[:0]
	for _, id := range ids {
		if id != self {
			out = append(out, id)
		}
	}
	return out
}

// relayEntry is one of the network's relays with the addresses this node holds for it: learned
// (the peerstore) and configured (the operator's bootstrap list).
type relayEntry struct {
	id                  peer.ID
	learned, configured []ma.Multiaddr
}

// relayEntries are the network's own relays, read from the current log, with their addresses. The
// one place that says which relays there are and where: autorelay and the phone link both read it.
// Nil while the host is not made yet.
func (nd *Node) relayEntries() []relayEntry {
	hp := nd.hp.Load()
	if hp == nil {
		return nil
	}
	boot := nd.bootstrapInfos((*hp).ID())
	ids := nd.g.policy.Load().relays()
	out := make([]relayEntry, 0, len(ids))
	for _, id := range ids {
		e := relayEntry{id: id, learned: (*hp).Peerstore().Addrs(id)}
		for _, b := range boot {
			if b.ID == id {
				e.configured = append(e.configured, b.Addrs...)
			}
		}
		out = append(out, e)
	}
	return out
}

// relayPeers is autorelay's peer source: the network's own relays (relayEntries). Nothing
// outside the network is ever a candidate. A revoked relay is gone from the next call.
func (nd *Node) relayPeers(_ context.Context, num int) <-chan peer.AddrInfo {
	ch := make(chan peer.AddrInfo, max(num, 1))
	defer close(ch)
	for _, e := range nd.relayEntries() {
		if len(ch) == cap(ch) {
			break
		}
		ch <- peer.AddrInfo{ID: e.id, Addrs: append(e.learned[:len(e.learned):len(e.learned)], e.configured...)}
	}
	return ch
}

// relayClientOption is the AutoRelay option: reservations on the network's own relays while
// AutoNAT says this node is not public.
func (nd *Node) relayClientOption() libp2p.Option {
	return libp2p.EnableAutoRelayWithPeerSource(nd.relayPeers,
		autorelay.WithNumRelays(relayWanted),
		// Take the first relay that answers: a network has few, and the default waits for four
		// candidates or three minutes.
		autorelay.WithMinCandidates(1),
		autorelay.WithBackoff(time.Minute),
		autorelay.WithMinInterval(10*time.Second),
		autorelay.WithMetricsTracer(reservationTracer{autorelayBase(), nd}),
	)
}

// autorelayBase is autorelay's own tracer, which the one we hand it must wrap (its interface has
// unexported types). It has a registry of its own, so nothing lands in the process-wide one.
var autorelayBase = sync.OnceValue(func() autorelay.MetricsTracer {
	return autorelay.NewMetricsTracer(autorelay.WithRegisterer(prometheus.NewRegistry()))
})

// reservationTracer hears every reservation request autorelay makes, to say a refusal once.
type reservationTracer struct {
	autorelay.MetricsTracer
	nd *Node
}

func (t reservationTracer) ReservationRequestFinished(_ bool, err error) {
	if err != nil {
		t.nd.relayRefused(err)
	}
	t.nd.relaysChanged()
}

func (t reservationTracer) ReservationEnded(int) { t.nd.relaysChanged() }

// startRelayFinder lets autorelay look for relays while AutoNAT has no answer. AutoRelay starts on
// a reachability event, and AutoNAT with a few peers (a node in a container behind NAT) never sends
// one: it stays Unknown, so a node that asked for relays (nat.relay_client) would never reserve. One
// stateful Unknown event starts it (go-libp2p runs the finder for Unknown and Private alike); AutoNAT's
// own answer still replaces it, and Public stops the finder. The explicit nat.reachability settings
// are left alone: they already send their own event.
func (nd *Node) startRelayFinder() {
	// Only while AutoNAT has said nothing yet: a late Unknown would override its answer, and
	// AutoNAT does not send again until the answer changes.
	nd.mu.Lock()
	known := nd.reach != network.ReachabilityUnknown
	nd.mu.Unlock()
	if known {
		return
	}
	em, err := (*nd.hp.Load()).EventBus().Emitter(new(event.EvtLocalReachabilityChanged), eventbus.Stateful)
	if err != nil {
		nd.lg.Warn().Err(err).Str("network", nd.n.ID).Msg("p2p: relay client could not start while reachability is unknown")
		return
	}
	// The emitter stays open: closing it could drop the retained event, and the host closes the bus.
	_ = em.Emit(event.EvtLocalReachabilityChanged{Reachability: network.ReachabilityUnknown})
}

// relayProtectTag is the connection-manager tag autorelay protects a relay's connection with while
// it holds a reservation there (go-libp2p's own constant, not exported). Its tracer says a
// reservation changed but not on which relay; this tag says.
const relayProtectTag = "autorelay"

// relayWatch is the relays the node held when it last looked, and the last refusal it wrote, so
// each change is one log line.
type relayWatch struct {
	mu      sync.Mutex
	held    map[peer.ID]struct{}
	refused string
}

// heldRelays are the network's relays that hold a reservation for this node now: autorelay
// protects the connection of each, and a relay we lost the connection to holds none for us.
func (nd *Node) heldRelays() []relayEntry {
	hp := nd.hp.Load()
	if hp == nil {
		return nil
	}
	h := *hp
	return slices.DeleteFunc(nd.relayEntries(), func(e relayEntry) bool {
		return !h.ConnManager().IsProtected(e.id, relayProtectTag) || h.Network().Connectedness(e.id) != network.Connected
	})
}

// relayAddrsNow are the circuit addresses the node holds: each held relay's address with
// /p2p/<relay>/p2p-circuit, where a peer off the local network reaches this node. Sorted; none
// without a reservation. It does not hold mu (relayEntries takes it).
func (nd *Node) relayAddrsNow() []ma.Multiaddr {
	var out []ma.Multiaddr
	for _, e := range nd.heldRelays() {
		for _, a := range slices.Concat(e.configured, e.learned) {
			if isCircuit(a) {
				continue
			}
			full, err := peer.AddrInfoToP2pAddrs(&peer.AddrInfo{ID: e.id, Addrs: []ma.Multiaddr{a}})
			if err != nil {
				continue
			}
			out = append(out, full[0].Encapsulate(circuitSuffix))
		}
	}
	slices.SortFunc(out, func(a, b ma.Multiaddr) int { return strings.Compare(a.String(), b.String()) })
	return slices.CompactFunc(out, ma.Multiaddr.Equal)
}

var circuitSuffix = ma.StringCast("/p2p-circuit")

// relaysChanged compares the relays holding a reservation with those last seen and logs each
// change once: autorelay calls it when a request finishes or a reservation ends, never per refresh.
func (nd *Node) relaysChanged() {
	now := nd.heldRelays()
	nd.rw.mu.Lock()
	defer nd.rw.mu.Unlock()
	next := make(map[peer.ID]struct{}, len(now))
	for _, e := range now {
		next[e.id] = struct{}{}
		if _, ok := nd.rw.held[e.id]; !ok {
			nd.rw.refused = ""
			nd.lg.Info().Str("network", nd.n.ID).Str("relay", e.id.String()).Msg("p2p: relay reservation held")
		}
	}
	for id := range nd.rw.held {
		if _, ok := next[id]; !ok {
			nd.lg.Info().Str("network", nd.n.ID).Str("relay", id.String()).Str("reason", nd.lostReason(id)).Msg("p2p: relay reservation lost")
			// autorelay forgets a relay whose connection closed without lifting its protection; left
			// there, the next connection to that relay would look like a held reservation.
			// Only while still disconnected: if autorelay has already reconnected and protected it
			// again, the tag is its own and stays.
			if h := *nd.hp.Load(); h.Network().Connectedness(id) != network.Connected {
				h.ConnManager().Unprotect(id, relayProtectTag)
			}
		}
	}
	nd.rw.held = next
}

// lostReason is the likeliest cause of a reservation that is gone, from what the node can see.
func (nd *Node) lostReason(id peer.ID) string {
	if nd.h.Network().Connectedness(id) != network.Connected {
		return "the connection to the relay closed"
	}
	if !slices.ContainsFunc(nd.relayEntries(), func(e relayEntry) bool { return e.id == id }) {
		return "the relay is no longer in the network's relay list"
	}
	return "the relay ended it or it was not renewed"
}

// relayRefused logs a failed reservation request once per distinct answer until a reservation is
// held again (autorelay asks again every minute). A relay's own answer (an ACL refusal, a full
// relay) is named by its status; the client is not told which relay answered.
func (nd *Node) relayRefused(err error) {
	status, why := pbv2.Status_CONNECTION_FAILED.String(), err.Error()
	if re, ok := errors.AsType[circuitv2.ReservationError](err); ok {
		status, why = pbv2.Status_name[int32(re.Status)], re.Reason
	}
	key := status + " " + why
	nd.rw.mu.Lock()
	same := nd.rw.refused == key
	nd.rw.refused = key
	nd.rw.mu.Unlock()
	if !same {
		nd.lg.Info().Str("network", nd.n.ID).Str("status", status).Str("reason", why).Msg("p2p: relay reservation refused")
	}
}

// limitedProtocols is the one list of member streams allowed on a relayed (limited)
// connection, by the name Proto takes. Every other protocol (the bulk fetches, the DHT, the
// join and anything added later) stays direct only (RFC 0052).
var limitedProtocols = [...]string{"members", "phone", "revoked", "removal"}

// streamCtx lets a stream of the named protocol (a limitedProtocols entry) opened with ctx
// cross a relayed connection, which carries limits: go-libp2p refuses one otherwise
// (network.ErrLimitedConn). The reason string is the protocol's name. A name off the list, or
// a node with no relay setting, opens its streams exactly as before.
func (nd *Node) streamCtx(ctx context.Context, proto string) context.Context {
	if !nd.relayed {
		return ctx
	}
	for _, p := range limitedProtocols {
		if p == proto {
			return network.WithAllowLimitedConn(ctx, p)
		}
	}
	return ctx
}

// limitedPath reports whether s arrived over a relayed (limited) connection, for a handler
// that applies the member-session budget there.
func limitedPath(s network.Stream) bool { return s.Conn().Stat().Limited }

// newRelay starts the hop; a variable so a test can force its failure.
var newRelay = relayv2.New
