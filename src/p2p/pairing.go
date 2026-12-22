package p2p

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"
)

// The pairing gate and the join requests (RFC 0051 section 7, "(1) Join requests"). While a
// live invite exists on a node that holds the CA key, the gater lets a non-member secured
// inbound connection in as a pairing connection. The one choke point is the resource manager
// (pairingRM): a pairing peer's stream scope refuses every protocol but join and identify.
const (
	// MaxPairingConns is the most live pairing connections a node holds at once, a peer's second
	// connection counted: so also the most slots.
	MaxPairingConns = 8
	// PairingFirstMessage is how long a pairing connection has to send its first message.
	PairingFirstMessage = 5 * time.Second
	// PairingMinHold is how long a pairing connection that has opened no join stream keeps its
	// slot against a newcomer: past it, a full table gives the oldest such slot to the newcomer.
	PairingMinHold = time.Second
	// PairingLife is the longest a pairing connection lives.
	PairingLife = 30 * time.Second
	// JoinReadLimit is the most the join handler reads from a stream.
	JoinReadLimit = 64 << 10
	// MaxJoinRequests is the most requests a network lists; JoinRequestLife the longest one lives.
	MaxJoinRequests = 16
	JoinRequestLife = 10 * time.Minute
	// maxLiveInvites bounds the live invites a node counts; the one expiring soonest is dropped
	// from the count for a new one past it.
	maxLiveInvites = 1024
	// pairingScopeBytes is the memory a pairing stream may reserve in the resource manager.
	pairingScopeBytes = 256 << 10
)

// The ErrorInfo reasons of the join protocol (RFC 0051 section 7), domain protocol.ErrorDomain.
const (
	ReasonInviteExpired    = "invite_expired"
	ReasonJoinRequestsFull = "join_requests_full"
	ReasonCommitMismatch   = "commit_mismatch"
	ReasonPairingClosed    = "pairing_closed"
	ReasonJoinNameRefused  = "join_name_refused"
	ReasonJoinFrameRefused = "join_message_refused"
	// ReasonAlreadyMember, ReasonNetworkNotRunning and ReasonAdminUnreachable are the joiner's own
	// refusals of AnnounceJoin: its log names it, its node is not started, no admin answered.
	ReasonAlreadyMember = "already_member"
	// ReasonJoinRequestUnknown: DeclineJoinRequest of a peer with no waiting request (NOT_FOUND), or
	// AdmitMember with an invite id when the peer's request waits under another one (FAILED_PRECONDITION).
	ReasonJoinRequestUnknown = "join_request_unknown"
	// ReasonNotAdmin: DeclineJoinRequest or RevokeMember on a node without the network's CA key
	// (FAILED_PRECONDITION).
	ReasonNotAdmin = "not_admin"
	// The refusals of RevokeMember. ReasonMemberUnknown: the membership log names no such live
	// member (NOT_FOUND). ReasonOwnNode: the peer is this node. ReasonIdentityMember: the identity
	// log admits the peer, and it decides before the membership log (both FAILED_PRECONDITION).
	ReasonMemberUnknown     = "member_unknown"
	ReasonOwnNode           = "own_node"
	ReasonIdentityMember    = "identity_member"
	ReasonNetworkNotRunning = "network_not_running"
	ReasonAdminUnreachable  = "admin_unreachable"
	errPairingRefusedString = "p2p: pairing peers may open join and identify only"
)

var (
	errPairingProtocol = errors.New(errPairingRefusedString)
	errPairingBusy     = errors.New("p2p: a pairing connection opens one join stream")
	errPairingMemory   = errors.New("p2p: pairing stream scope is full")
)

// DeviceKinds is the device kind names in the order of the proto enum, 0 unspecified.
var DeviceKinds = [...]string{"DEVICE_KIND_UNSPECIFIED", "DEVICE_KIND_PHONE", "DEVICE_KIND_TABLET", "DEVICE_KIND_LAPTOP", "DEVICE_KIND_SERVER", "DEVICE_KIND_COMPUTER"}

// JoinRequest is a device that announced itself and waits for the admin. It lives in memory
// only.
type JoinRequest struct {
	Peer     peer.ID
	Name     string // untrusted: never logged, never a metric label or an event field
	Kind     uint8  // index into DeviceKinds
	InviteID string
	Code     string
	// SigningKey is the device's answer key (65 bytes) when it sent one, proven held; the code covers it.
	SigningKey []byte
	Received   time.Time
	Expires    time.Time
	// src is the remote IP bucket key of the connection that sent the request (srcLen 0: it has
	// none, a relayed connection). One invite lists one request per source: a newcomer from a source that holds one is refused.
	src    [16]byte
	srcLen uint8
}

// setSource records the connection's remote IP key (nil for none) on r.
func (r *JoinRequest) setSource(ip []byte) { r.srcLen = uint8(copy(r.src[:], ip)) } //nolint:gosec // at most 16

// sameSource reports whether o is another peer's request under r's invite from r's source.
func (r *JoinRequest) sameSource(o *JoinRequest) bool {
	return o.InviteID == r.InviteID && o.Peer != r.Peer && r.srcLen > 0 && o.srcLen == r.srcLen && o.src == r.src
}

// pairing is a node's pairing state: the live invites, the pairing connections and the join
// requests. Its fast paths are atomic loads: with no live invite the gater pays one load, and
// with no pairing connection a stream open pays one.
type pairing struct {
	join protocol.ID // Proto(network, "join")
	now  func() time.Time
	// reqLife is JoinRequestLife; a test shortens it.
	reqLife time.Duration
	// redial is how long the joiner waits before it dials once more when a stream open found no
	// connection (zero: it does not); newPairing sets PairingMinHold plus 100 ms.
	redial time.Duration

	lim *joinLimits // the rate limits of the join protocol

	live  atomic.Int32 // live invites
	conns atomic.Int32 // pairing connections

	mu        sync.RWMutex
	liveConns int // live pairing connections over every slot, at most MaxPairingConns
	invites   map[string]*liveInvite
	peers     map[peer.ID]*pairConn
	reqs      []JoinRequest
	changed   chan struct{} // closed and replaced on every change of reqs
	closed    bool
}

type liveInvite struct {
	exp   time.Time
	timer *time.Timer
}

// pairConn is a peer's one pairing slot. It holds up to maxSlotConns live connections: the
// joiner's dial can end with two (QUIC and TCP), and which one it opens the join stream on is not
// the admin's to guess, so both are held until a join stream opens on one (handleJoin then closes
// the rest). conns and n are guarded by pairing.mu.
type pairConn struct {
	id      peer.ID
	conns   [maxSlotConns]network.Conn
	n       int
	since   time.Time
	joining atomic.Bool // a join stream was opened: a second is refused
	first   *time.Timer
	life    *time.Timer
	end     sync.Once // the slot's connections close once, whichever of finish, timer or close ends it
}

// maxSlotConns is the most live connections one pairing slot holds.
const maxSlotConns = 2

func newPairing(networkID string) *pairing {
	return &pairing{
		join: Proto(networkID, "join"), now: time.Now, lim: newJoinLimits(), reqLife: JoinRequestLife, redial: PairingMinHold + 100*time.Millisecond,
		invites: map[string]*liveInvite{}, peers: map[peer.ID]*pairConn{}, changed: make(chan struct{}),
	}
}

// open reports whether a live invite exists: the gater's one load.
func (p *pairing) open() bool { return p.live.Load() > 0 }

// addInvite counts a live invite until exp. It is cleared at expiry or by revoke.
func (p *pairing) addInvite(id string, exp time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if old := p.invites[id]; old != nil {
		old.timer.Stop()
		delete(p.invites, id)
	} else if len(p.invites) >= maxLiveInvites {
		var soon string
		for k, v := range p.invites {
			if soon == "" || v.exp.Before(p.invites[soon].exp) {
				soon = k
			}
		}
		p.invites[soon].timer.Stop()
		delete(p.invites, soon)
	}
	d := exp.Sub(p.now())
	if d <= 0 {
		p.live.Store(int32(len(p.invites))) //nolint:gosec // bounded by maxLiveInvites
		return
	}
	p.invites[id] = &liveInvite{exp: exp, timer: time.AfterFunc(d, func() { p.expireInvite(id) })}
	p.live.Store(int32(len(p.invites))) //nolint:gosec // bounded by maxLiveInvites
}

func (p *pairing) expireInvite(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.invites[id]; ok {
		delete(p.invites, id)
		p.live.Store(int32(len(p.invites))) //nolint:gosec // bounded by maxLiveInvites
	}
}

// revokeInvite drops id from the live count and its waiting requests, and returns how many
// requests it dropped.
func (p *pairing) revokeInvite(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v := p.invites[id]; v != nil {
		v.timer.Stop()
		delete(p.invites, id)
		p.live.Store(int32(len(p.invites))) //nolint:gosec // bounded by maxLiveInvites
	}
	n := len(p.reqs)
	p.reqs = slices.DeleteFunc(p.reqs, func(r JoinRequest) bool { return r.InviteID == id })
	if d := n - len(p.reqs); d > 0 {
		p.signal()
		return d
	}
	return 0
}

// register makes c a pairing connection. A peer holds one slot: a second live connection of the
// same peer joins its slot (up to maxSlotConns) and is neither refused nor does it replace the
// first, so the connection the joiner uses is never the one that is gated. The node holds at most
// MaxPairingConns live connections in all, counting a slot's second one (live): at the cap, a
// newcomer, new peer or second connection, takes the oldest other slot that has opened no join
// stream and held for PairingMinHold, and is refused when there is none: a stranger that holds a
// slot proves no invite, so a device that is about to join outlasts it. A slot that cannot take
// c (it holds two, or a join is in flight) is replaced by a new slot for c when it is dead: every
// connection closed, or no join in flight and held past PairingMinHold (a half-open entry of a
// joiner that restarted); a live slot with a join in flight, or younger than PairingMinHold, refuses
// c. The slot's timers close it at 5 seconds with no join stream and at 30 seconds in any case. A
// closed connection leaves its slot at once (gone). The clock is read only when a slot is refused
// or the cap is reached.
func (p *pairing) register(c network.Conn) bool {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return false
	}
	id := c.RemotePeer()
	var gone [2]*pairConn // the slots this connection displaces
	ng := 0
	old := p.peers[id]
	if old != nil && (old.n >= maxSlotConns || old.joining.Load()) {
		if !p.deadLocked(old) {
			p.mu.Unlock()
			return false
		}
		p.removeLocked(old)
		gone[ng] = old
		ng++
		old = nil
	}
	if p.liveConns >= MaxPairingConns {
		ev := p.idleLocked(id)
		if ev == nil {
			p.mu.Unlock()
			return false
		}
		p.removeLocked(ev)
		gone[ng] = ev
		ng++
	}
	p.liveConns++
	if old != nil {
		old.conns[old.n] = c
		old.n++
	} else {
		pc := &pairConn{id: id, since: p.now(), n: 1}
		pc.conns[0] = c
		pc.first = time.AfterFunc(PairingFirstMessage, func() {
			if !pc.joining.Load() {
				p.finish(pc)
			}
		})
		pc.life = time.AfterFunc(PairingLife, func() { p.finish(pc) })
		p.peers[id] = pc
		p.conns.Store(int32(len(p.peers))) //nolint:gosec // at most MaxPairingConns
	}
	p.mu.Unlock()
	for _, v := range gone[:ng] {
		p.finish(v)
	}
	return true
}

// removeLocked takes pc out of the table and its connections out of the live count; the caller
// holds mu and ends pc with finish after it unlocks.
func (p *pairing) removeLocked(pc *pairConn) {
	if p.peers[pc.id] == pc {
		delete(p.peers, pc.id)
		p.liveConns -= pc.n
		p.conns.Store(int32(len(p.peers))) //nolint:gosec // at most MaxPairingConns
	}
}

// deadLocked reports whether pc may be replaced: every connection closed, or no join in flight and
// held for PairingMinHold; the caller holds mu.
func (p *pairing) deadLocked(pc *pairConn) bool {
	if !slices.ContainsFunc(pc.conns[:pc.n], func(c network.Conn) bool { return !c.IsClosed() }) {
		return true
	}
	return !pc.joining.Load() && p.now().Sub(pc.since) >= PairingMinHold
}

// idleLocked is the oldest slot but id's that opened no join stream and held for PairingMinHold,
// nil for none; the caller holds mu.
func (p *pairing) idleLocked(id peer.ID) (evict *pairConn) {
	now := p.now()
	for _, v := range p.peers {
		if v.id != id && !v.joining.Load() && now.Sub(v.since) >= PairingMinHold && (evict == nil || v.since.Before(evict.since)) {
			evict = v
		}
	}
	return evict
}

// has reports whether c is one of the slot's connections; the caller holds mu.
func (pc *pairConn) has(c network.Conn) bool {
	return slices.Contains(pc.conns[:pc.n], c)
}

// gone takes a closed connection out of its slot at once, and ends the slot when it was the
// last one: no dead entry holds the peer's slot until a timer. The network's Disconnected
// notification calls it for every connection: with no slot it costs one atomic load, and a
// connection that is in no slot (every ordinary disconnect while an invite is live) is found
// under the read lock, so only a hit takes the write lock.
func (p *pairing) gone(c network.Conn) {
	if p.conns.Load() == 0 {
		return
	}
	id := c.RemotePeer()
	p.mu.RLock()
	pc := p.peers[id]
	hit := pc != nil && pc.has(c)
	p.mu.RUnlock()
	if !hit {
		return
	}
	p.mu.Lock()
	pc = p.peers[id] // looked up again: it may have changed between the locks
	i := -1
	if pc != nil {
		i = slices.Index(pc.conns[:pc.n], c)
	}
	if i < 0 {
		p.mu.Unlock()
		return
	}
	pc.n--
	pc.conns[i], pc.conns[pc.n] = pc.conns[pc.n], nil
	p.liveConns--
	empty := pc.n == 0
	if empty {
		delete(p.peers, pc.id)
		p.conns.Store(int32(len(p.peers))) //nolint:gosec // at most MaxPairingConns
	}
	p.mu.Unlock()
	if empty {
		pc.end.Do(func() {
			pc.first.Stop()
			pc.life.Stop()
		})
	}
}

// keep closes every connection of the slot but c, once a join stream opened on c. A c that is not
// in the slot (it left already) closes nothing.
func (p *pairing) keep(pc *pairConn, c network.Conn) {
	p.mu.Lock()
	var rest [maxSlotConns]network.Conn
	k := 0
	if pc.has(c) {
		for i := range pc.n {
			if pc.conns[i] != c {
				rest[k] = pc.conns[i]
				k++
			}
		}
	}
	p.mu.Unlock()
	for _, o := range rest[:k] {
		_ = o.Close() // gone removes it from the slot
	}
}

// lookup is the pairing connection of id, nil for a peer that has none.
func (p *pairing) lookup(id peer.ID) *pairConn {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.peers[id]
}

// outsideSlot returns the connections of conns that id's pairing slot does not hold; all of them
// when id has no slot. It filters conns in place.
func (p *pairing) outsideSlot(id peer.ID, conns []network.Conn) []network.Conn {
	p.mu.RLock()
	defer p.mu.RUnlock()
	pc := p.peers[id]
	return slices.DeleteFunc(conns, func(c network.Conn) bool { return pc != nil && pc.has(c) })
}

// finish ends a pairing slot: it leaves the set, its timers stop, its connections close.
func (p *pairing) finish(pc *pairConn) {
	p.mu.Lock()
	p.removeLocked(pc)
	conns := pc.conns // the array, copied under mu
	k := pc.n
	p.mu.Unlock()
	pc.end.Do(func() {
		pc.first.Stop()
		pc.life.Stop()
		for _, c := range conns[:k] {
			_ = c.Close()
		}
	})
}

// close ends every pairing connection and timer, for a node that closes.
func (p *pairing) close() {
	p.mu.Lock()
	p.closed = true
	for _, v := range p.invites {
		v.timer.Stop()
	}
	clear(p.invites)
	p.live.Store(0)
	conns := slices.Collect(func(yield func(*pairConn) bool) {
		for _, pc := range p.peers {
			if !yield(pc) {
				return
			}
		}
	})
	p.mu.Unlock()
	for _, pc := range conns {
		p.finish(pc)
	}
}

// signal wakes the watchers; the caller holds mu.
func (p *pairing) signal() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// add lists r, or refuses it (false) when its invite has MaxJoinPerInvite pending requests of
// other peers, or another peer's request under the invite came from r's source (the remote IP,
// none for a relayed connection). A request never deletes another peer's request: one source
// holds one slot, and a newcomer from a source that holds one is refused, so a second device
// behind the same address (a shared Wi-Fi, a carrier NAT) cannot knock out the first. The same
// peer sending again replaces its own earlier request. At MaxJoinRequests the oldest request is
// evicted for a request of a new invite; a request under an invite that is listed already is
// refused (false).
func (p *pairing) add(r JoinRequest) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked()
	r.Received = p.now()
	if life := r.Received.Add(p.reqLife); r.Expires.IsZero() || life.Before(r.Expires) {
		r.Expires = life // r.Expires is the invite's; the request goes with it or at its own limit
	}
	// Nothing changes until every refusal is past: a refused add leaves the table as it was.
	own := 0
	for i := range p.reqs {
		if r.sameSource(&p.reqs[i]) {
			return false
		}
		if o := &p.reqs[i]; o.InviteID == r.InviteID && o.Peer == r.Peer {
			own++
		}
	}
	if p.pendingLocked(r.InviteID)-own >= MaxJoinPerInvite {
		return false
	}
	if own > 0 {
		p.reqs = slices.DeleteFunc(p.reqs, func(o JoinRequest) bool { return o.InviteID == r.InviteID && o.Peer == r.Peer })
	} else if len(p.reqs) >= MaxJoinRequests {
		if slices.ContainsFunc(p.reqs, func(o JoinRequest) bool { return o.InviteID == r.InviteID }) {
			return false
		}
		p.reqs = slices.Delete(p.reqs, 0, 1)
	}
	p.reqs = append(p.reqs, r)
	p.signal()
	return true
}

// pending is the newest unexpired request of the peer (under the invite, when invite is not
// empty), after the expired are dropped, for AdmitMember to check what it admits against.
func (p *pairing) pending(id peer.ID, invite string) (JoinRequest, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pruneLocked() {
		p.signal()
	}
	for i := len(p.reqs) - 1; i >= 0; i-- {
		if r := p.reqs[i]; r.Peer == id && (invite == "" || r.InviteID == invite) {
			return r, true
		}
	}
	return JoinRequest{}, false
}

// waiting reports whether peer has an unexpired request under this name (and under invite,
// when invite is not empty).
func (p *pairing) waiting(id peer.ID, invite, name string) bool {
	r, ok := p.pending(id, invite)
	return ok && r.Name == name
}

// drop removes the peer's request under the invite and wakes the watchers: it is admitted, and
// a second admit must not find it.
func (p *pairing) drop(id peer.ID, invite string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(p.reqs)
	p.reqs = slices.DeleteFunc(p.reqs, func(r JoinRequest) bool { return r.Peer == id && r.InviteID == invite })
	if len(p.reqs) != n {
		p.signal()
	}
}

// pendingLocked is the number of listed requests under invite id; the caller holds mu.
func (p *pairing) pendingLocked(id string) (n int) {
	for i := range p.reqs {
		if p.reqs[i].InviteID == id {
			n++
		}
	}
	return n
}

// pruneLocked drops expired requests; the caller holds mu. It reports whether it dropped any.
func (p *pairing) pruneLocked() bool {
	now := p.now()
	n := len(p.reqs)
	p.reqs = slices.DeleteFunc(p.reqs, func(r JoinRequest) bool { return !now.Before(r.Expires) })
	return len(p.reqs) != n
}

// settleLocked drops the requests of peers that settled (admitted or revoked: a member of
// the log now) and the expired; the caller holds mu. It signals the watchers when it dropped any.
func (p *pairing) settleLocked(settled func(peer.ID) bool) {
	dropped := p.pruneLocked()
	if settled != nil {
		n := len(p.reqs)
		p.reqs = slices.DeleteFunc(p.reqs, func(r JoinRequest) bool { return settled(r.Peer) })
		dropped = dropped || n != len(p.reqs)
	}
	if dropped {
		p.signal()
	}
}

// settle is settleLocked with its own lock.
func (p *pairing) settle(settled func(peer.ID) bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.reqs) > 0 {
		p.settleLocked(settled)
	}
}

// list is the waiting requests, oldest first, a copy, after settle. It also returns the
// channel that closes at the next change and when the next request expires (zero for none).
func (p *pairing) list(settled func(peer.ID) bool) (out []JoinRequest, changed <-chan struct{}, next time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.settleLocked(settled)
	for _, r := range p.reqs {
		if next.IsZero() || r.Expires.Before(next) {
			next = r.Expires
		}
	}
	return slices.Clone(p.reqs), p.changed, next
}

// pairingRM wraps the node's resource manager. Its OpenStream gives a pairing peer's inbound
// stream a scope that refuses every protocol but join and identify, and a small memory
// budget. For any other peer it returns the manager's scope unwrapped, after one atomic load.
type pairingRM struct {
	network.ResourceManager
	p *pairing
}

func (r pairingRM) OpenStream(id peer.ID, dir network.Direction) (network.StreamManagementScope, error) {
	s, err := r.ResourceManager.OpenStream(id, dir)
	if err != nil || dir != network.DirInbound || r.p.conns.Load() == 0 {
		return s, err
	}
	if pc := r.p.lookup(id); pc != nil {
		return &pairingScope{StreamManagementScope: s, pc: pc, join: r.p.join}, nil
	}
	return s, nil
}

// pairingScope is a pairing peer's stream scope.
type pairingScope struct {
	network.StreamManagementScope
	pc   *pairConn
	join protocol.ID
	used atomic.Int64
}

// SetProtocol is called by the host for every inbound stream once its protocol is negotiated,
// the built-in protocols too; an error makes the host reset the stream.
func (s *pairingScope) SetProtocol(id protocol.ID) error {
	switch id {
	case s.join:
		if !s.pc.joining.CompareAndSwap(false, true) {
			return errPairingBusy
		}
	case identify.ID:
	default:
		return errPairingProtocol
	}
	return s.StreamManagementScope.SetProtocol(id)
}

func (s *pairingScope) ReserveMemory(size int, prio uint8) error {
	if s.used.Add(int64(size)) > pairingScopeBytes {
		s.used.Add(-int64(size))
		return errPairingMemory
	}
	if err := s.StreamManagementScope.ReserveMemory(size, prio); err != nil {
		s.used.Add(-int64(size))
		return err
	}
	return nil
}

func (s *pairingScope) ReleaseMemory(size int) {
	s.used.Add(-int64(size))
	s.StreamManagementScope.ReleaseMemory(size)
}
