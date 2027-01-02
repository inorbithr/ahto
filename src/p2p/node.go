package p2p

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/pnet"
	"github.com/libp2p/go-libp2p/core/routing"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/connmgr"
	relayv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	tls "github.com/libp2p/go-libp2p/p2p/security/tls"
	quic "github.com/libp2p/go-libp2p/p2p/transport/quic"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/internal/peerconn"
	"github.com/inorbithr/ahto/src/safego"
)

// DialTimeout bounds each bootstrap dial.
const DialTimeout = 15 * time.Second

// EnforceEvery is how often a members node closes peers whose membership expired.
const EnforceEvery = 30 * time.Second

// Node is a running libp2p host in one network.
type Node struct {
	s Settings
	// lg is the process logger when the node was made. Its goroutines log through it, never
	// through the global, which a later logger.Setup replaces.
	lg zerolog.Logger
	// phoneRefused rate-limits the phone stream's refusal lines (phonerefuse.go).
	phoneRefused phoneRefusals
	n            Network
	h            host.Host
	dht          *dht.IpfsDHT // the private DHT, nil when settings turn it off
	g            *gater
	sub          event.Subscription
	done         chan struct{}
	// inflight counts the calls and streams that hold the node (Server.node), in stripes
	// so that parallel requests do not share a cache line; Server.Drain waits for the sum
	// to reach zero before the node is closed.
	inflight inflight
	mu       sync.Mutex
	walking  sync.Map // peer.ID of each walkBack in flight: one per peer
	telling  sync.Map // peer.ID of each revoked notice in flight: one per peer
	reach    network.Reachability
	boot     map[peer.ID]bool // bootstrap peers and whether the last dial answered

	log    *Log          // the membership log, nil unless the network admits members
	v2     *LogV2        // the v2 membership log the gater follows, nil before Follow; under mu
	unhook func()        // takes this node's hook off v2's OnChange; under mu
	kick   chan struct{} // a new v2 snapshot: enforce now, not at the next tick
	saveMu sync.Mutex    // one writer of the log file at a time
	saved  uint64        // entries in the log file as this node last wrote or read it; under saveMu
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup // syncs, the sync handler, member dials and the expiry ticker
	lifeMu sync.Mutex     // closed and wg.Add, so no task starts after Close waits
	closed bool
	ticks  bool // expire runs; under lifeMu

	dialing atomic.Bool         // a dialMembers run is going
	redial  atomic.Bool         // the log changed during that run, so it runs once more
	tried   map[peer.ID]dialTry // members not reached; owned by the dial loop, whose runs never overlap

	bootTried map[peer.ID]dialTry       // bootstrap peers not reached, with their backoff; under mu
	dials     map[peer.ID]chan struct{} // the connect in flight to each peer, closed when it ends; under mu
	bootSrc   []string                  // the Bootstrap list bootInfos was parsed from; under mu
	bootInfos []peer.AddrInfo           // bootstrapParsedLocked's cache; under mu
	bootMin   time.Duration             // the first wait after a failed bootstrap dial; EnforceEvery

	skipped map[peer.ID]struct{} // client members the dial loop logged as skipped; same owner as tried

	rstats    *relayStats
	acl       *relayACL                 // who the hop let reserve
	relay     *relayv2.Relay            // the hop of relay_service: always, else nil
	phoneHub  atomic.Pointer[PhoneHub]  // the phone link's hub, told the relay addresses on every enforce (phonerelays.go)
	relayed   bool                      // a relay setting is on: streams may cross a relayed connection
	autoRelay bool                      // this node asks relays for a reservation (relay client, server mode)
	rw        relayWatch                // the reservations it holds, for the log
	hp        atomic.Pointer[host.Host] // h, for the relay peer source that runs while New is still returning

	addrsMu sync.Mutex
	known   map[peer.ID][]string // members' last-known addresses, as in the addrs file; under addrsMu
	wrote   []byte               // the addrs file as last read or written; under addrsMu

	seenMu    sync.Mutex
	seen      map[peer.ID]time.Time // when each member's last connection ended; under seenMu
	seenWrote []byte                // the seen file as last read or written; under seenMu

	admin   bool // this node keeps the CA key file: it serves the join protocol (RFC 0051 section 7)
	pair    *pairing
	open    InviteOpener // set by Server.Attach, with revoked
	revoked *Revoked
	// join is this node's last join request as a joiner (Announce), for JoinStatus.
	join joinStatus
}

// Status is what a node knows about itself.
type Status struct {
	ID           peer.ID
	Network      string
	Mode         string
	Listen       []ma.Multiaddr // what the host listens on
	Addrs        []ma.Multiaddr // what it tells others
	RelayClient  bool           // this node asks relays for a reservation
	RelayAddrs   []ma.Multiaddr // its circuit addresses: one per reservation held, none without
	Reachability string         // unknown, public or private, from AutoNAT
	PrivateOnly  bool           // Addrs holds no public address: a peer outside this network cannot dial it
	Bootstrap    map[peer.ID]bool
	Peers        int
	Routing      int    // peers in the DHT routing table, 0 with the DHT off
	Fingerprint  string // the membership log's genesis hash, "" without a log
	LogLen       uint64 // entries in the membership log
	Admission    string // list or members: the network's effective admission
	CA           string // the CA public key, "" for a network without one
	Members      int    // live members in the log: admitted, not revoked, not expired
	Member       bool   // this node is a live member in the log (a founder no entry names is not)
	HoldsCA      bool   // this node keeps the CA key file
}

// PeerInfo is one connected peer.
type PeerInfo struct {
	ID        peer.ID
	Name      string // from the peer list, else the membership log
	Addrs     []ma.Multiaddr
	Direction string        // inbound or outbound, of the first connection
	Latency   time.Duration // smoothed round trip; 0 before the first measurement
}

// New makes the host for network n with the node key from Dir; it listens at once and
// dials nothing until Start. A members network loads its membership log from Dir, an
// empty one when the file is missing: it fills from the bootstrap peers.
//
// extra are libp2p options applied last: a test forces the reachability with them, and a
// program that embeds the node adds what Settings has no key for.
func New(s Settings, n Network, extra ...libp2p.Option) (*Node, error) {
	key, _, err := LoadKey(s.KeyPath(n), false)
	if err != nil {
		return nil, err
	}
	return NewWithKey(s, n, key, extra...)
}

// NewWithKey is New with the node key given from memory: the key file is not read, made or
// checked, and nothing is written for it. key must be Ed25519, the one type a node has, else
// the error says so. The caller owns the key and keeps it as safe as it keeps the file; the
// node holds it only inside the libp2p host and never logs it. It is how a phone keeps the
// key wrapped by the platform's secure hardware and in memory only (RFC 0051).
func NewWithKey(s Settings, n Network, key crypto.PrivKey, extra ...libp2p.Option) (*Node, error) {
	if _, err := Ed25519(key); err != nil { // the one key-type check (key.go)
		return nil, err
	}
	id, err := peer.IDFromPrivateKey(key)
	if err != nil {
		return nil, err
	}
	var l *Log
	if n.Admit() == AdmitMembers {
		ca, err := ParseCA(n.CA)
		if err != nil {
			return nil, fmt.Errorf("p2p: network %s ca: %w", n.ID, err)
		}
		if l, err = LoadLog(s.LogPath(n), n.ID, ca, n.Fingerprint); err != nil {
			return nil, err
		}
	}
	var psk pnet.PSK
	if path := s.PSKPath(n); path != "" {
		if psk, err = LoadPSK(path); err != nil {
			return nil, err
		}
	}
	if s.NAT.RelayLimits.MemberSession && n.Admit() != AdmitMembers {
		return nil, fmt.Errorf("p2p: network %s: relay_limits.member_session needs a members network: the log says who is a member", n.ID)
	}
	pair := newPairing(n.ID)
	g := &gater{pair: pair, rate: newConnRate(s.Limits.MaxConnRate)}
	g.policy.Store(NewPolicy(id, n, l))

	lc := rcmgr.DefaultLimits.AutoScale()
	if s.Limits.MemberLaneSources > 0 {
		lc = laneLimits(s.Limits.MaxPeers).Build(lc)
	}
	limits := rcmgr.NewFixedLimiter(lc)
	rm, err := rcmgr.NewResourceManager(limits, rcmgr.WithLimitPerSubnet(
		[]rcmgr.ConnLimitPerSubnet{{PrefixLength: 32, ConnCount: s.Limits.MaxConnsPerIP}},
		[]rcmgr.ConnLimitPerSubnet{{PrefixLength: 56, ConnCount: s.Limits.MaxConnsPerIP}},
	), rcmgr.WithConnRateLimiters(connRateLimiter(n.Bootstrap)))
	if err != nil {
		return nil, fmt.Errorf("p2p: resource manager: %w", err)
	}
	g.lane = newMemberLane(rcmgr.GetAllowlist(rm), s.Limits.MemberLaneSources)
	if g.lane != nil {
		g.lane.allowed = g.allowed
	}
	low := max(1, s.Limits.MaxPeers*3/4)
	cm, err := connmgr.NewConnManager(low, s.Limits.MaxPeers, connmgr.WithGracePeriod(time.Minute))
	if err != nil {
		return nil, fmt.Errorf("p2p: connection manager: %w", err)
	}
	opts := []libp2p.Option{
		libp2p.Identity(key),
		libp2p.Transport(tcp.NewTCPTransport),
		// TLS 1.3 first: Go offers the post-quantum hybrid X25519MLKEM768 by default,
		// which Noise cannot. Noise stays for peers that only speak it.
		libp2p.Security(tls.ID, tls.New),
		libp2p.Security(noise.ID, noise.New),
		libp2p.Muxer(yamux.ID, yamux.DefaultTransport),
		libp2p.ConnectionGater(g),
		libp2p.ResourceManager(pairingRM{ResourceManager: rm, p: pair}),
		libp2p.ConnectionManager(cm),
		libp2p.ProtocolVersion("/ahto/" + n.ID + "/1.0.0"),
		libp2p.UserAgent("ahto"),
	}
	if psk != nil {
		// libp2p's private networks work over TCP only; QUIC refuses them.
		opts = append(opts, libp2p.PrivateNetwork(psk))
	} else {
		opts = append(opts, libp2p.Transport(quic.NewTransport))
	}
	if s.Mode == ModeClient {
		opts = append(opts, libp2p.NoListenAddrs)
	} else {
		opts = append(opts, libp2p.ListenAddrStrings(s.ListenFor(n)...))
	}
	if announce := s.AnnounceFor(n); len(announce) > 0 {
		var ann []ma.Multiaddr
		for _, a := range announce {
			m, err := ma.NewMultiaddr(a)
			if err != nil {
				return nil, fmt.Errorf("p2p.networks %s announce: %w", n.ID, err)
			}
			ann = append(ann, m)
		}
		// Only the announced addresses leave this node: the pod's private address and
		// loopback stay out of what members outside the cluster learn.
		opts = append(opts, libp2p.AddrsFactory(func([]ma.Multiaddr) []ma.Multiaddr { return ann }))
	} else {
		opts = append(opts, libp2p.AddrsFactory(withoutLocal))
	}
	if *s.NAT.PortMap {
		opts = append(opts, libp2p.NATPortMap())
	}
	if *s.NAT.AutoNAT {
		opts = append(opts, libp2p.EnableAutoNATv2())
	}
	if *s.NAT.HolePunching {
		opts = append(opts, libp2p.EnableHolePunching())
	}
	opts = append(opts, s.NAT.Reachability.option()...)
	rstats := &relayStats{lg: log.Logger}
	acl := &relayACL{g: g, lg: log.Logger}
	ropts := relayOptions(s.NAT.RelayLimits, acl, rstats)
	if s.NAT.RelayService == RelayOn {
		opts = append(opts, libp2p.EnableRelayService(ropts...))
	}
	// The DHT needs the host and the host takes its routing as an option, so the node is
	// made first and the DHT is built when libp2p asks for it.
	nd := &Node{
		s: s, n: n, g: g, done: make(chan struct{}), boot: map[peer.ID]bool{}, bootMin: EnforceEvery,
		log: l, kick: make(chan struct{}, 1), lg: log.Logger,
		admin: holdsCA(s, n), pair: pair,
	}
	nd.rstats, nd.acl = rstats, acl
	nd.relayed = s.NAT.RelayClient || s.NAT.RelayService != RelayOff
	if s.NAT.RelayClient && s.Mode == ModeClient {
		// NoListenAddrs turns the circuit transport off; a client that dials through a relay needs it.
		opts = append(opts, libp2p.EnableRelay())
	}
	if s.NAT.RelayClient && s.Mode == ModeServer { // a client does not listen: nothing to reserve for
		nd.autoRelay = true
		opts = append(opts, nd.relayClientOption())
	}
	ctx, cancel := context.WithCancel(context.Background())
	if *s.DHT {
		opts = append(opts, libp2p.Routing(func(h host.Host) (routing.PeerRouting, error) {
			d, err := newDHT(h, s, n, g, func() []peer.AddrInfo { return nd.bootstrapInfos(h.ID()) })
			nd.dht = d
			return d, err
		}))
	}
	h, err := libp2p.New(append(opts, extra...)...)
	if err == nil {
		nd.hp.Store(&h)
		h.Network().Notify(&network.NotifyBundle{DisconnectedF: func(_ network.Network, c network.Conn) { pair.gone(c) }})
		if s.NAT.RelayService == RelayAlways {
			// The hop at once: libp2p's own waits for AutoNAT to say public, which a
			// firewalled VM that AutoNAT cannot confirm never gets.
			if nd.relay, err = newRelay(h, ropts...); err != nil {
				_ = h.Close()
			}
		}
	}
	if err == nil {
		nd.setDialOK(dialableFor(func() []ma.Multiaddr {
			return append(h.Network().ListenAddresses(), h.Addrs()...)
		}, func() []ma.Multiaddr {
			var out []ma.Multiaddr
			for _, ai := range nd.bootstrapInfos(h.ID()) {
				out = append(out, ai.Addrs...)
			}
			return out
		}))
	}
	if err != nil {
		cancel()
		if nd.dht != nil {
			_ = nd.dht.Close()
		}
		_ = rm.Close()
		return nil, fmt.Errorf("p2p: %w", err)
	}
	sub, err := h.EventBus().Subscribe([]any{
		new(event.EvtLocalReachabilityChanged),
		new(event.EvtPeerConnectednessChanged),
	})
	if err != nil {
		cancel()
		if nd.dht != nil {
			_ = nd.dht.Close()
		}
		if nd.relay != nil {
			_ = nd.relay.Close() // its background goroutine runs until closed
		}
		_ = h.Close()
		_ = rm.Close()
		return nil, err
	}
	nd.h, nd.sub, nd.ctx, nd.cancel = h, sub, ctx, cancel
	if l != nil {
		nd.saved = l.Len()
		nd.loadSeen()
		ServeStream(h, n.ID, "members", nd.handleSync)
		nd.goExpire()
	}
	if nd.autoRelay && s.NAT.Reachability == ReachAuto {
		nd.startRelayFinder()
	}
	safego.Go("p2p watch", nd.watch)
	nd.warnHostOnly(insideContainer(s.AnnounceFor(n)))
	return nd, nil
}

// LoadPSK reads a libp2p pre-shared key file (`ahto p2p psk` writes one).
func LoadPSK(path string) (pnet.PSK, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("p2p: psk: %w", err)
	}
	defer func() { _ = f.Close() }()
	psk, err := pnet.DecodeV1PSK(f)
	if err != nil {
		return nil, fmt.Errorf("p2p: psk %s: %w", path, err)
	}
	return psk, nil
}

func (nd *Node) watch() {
	defer close(nd.done)
	for e := range nd.sub.Out() {
		switch e := e.(type) {
		case event.EvtLocalReachabilityChanged:
			nd.mu.Lock()
			nd.reach = e.Reachability
			nd.mu.Unlock()
			nd.lg.Info().Str("network", nd.n.ID).Str("reachability", e.Reachability.String()).Msg("p2p: reachability")
		case event.EvtPeerConnectednessChanged:
			if e.Connectedness == network.NotConnected {
				nd.sawLeave(e.Peer, time.Now())
			}
			// A connection the gater let in before a revoke can register after enforce
			// took its snapshot; close it here, with the check enforce uses.
			if e.Connectedness == network.Connected && nd.cutIfDenied(nd.g.policy.Load(), e.Peer) {
				continue
			}
			// The side that dialed asks for the log, so each new connection syncs once.
			if nd.log != nil && e.Connectedness == network.Connected && nd.dialed(e.Peer) {
				nd.goSync(e.Peer)
			}
		}
	}
}

// dialed reports whether this node opened a connection to id.
func (nd *Node) dialed(id peer.ID) bool {
	return slices.ContainsFunc(nd.h.Network().ConnsToPeer(id), func(c network.Conn) bool {
		return c.Stat().Direction == network.DirOutbound
	})
}

// hold counts one task in wg, so Close waits for it, and reports false once the node is
// closed. The caller runs the task and then calls wg.Done.
func (nd *Node) hold() bool {
	nd.lifeMu.Lock()
	defer nd.lifeMu.Unlock()
	if nd.closed {
		return false
	}
	nd.wg.Add(1)
	return true
}

// goHeld runs f in the background unless the node is closed; Close waits for it.
func (nd *Node) goHeld(f func()) bool {
	if !nd.hold() {
		return false
	}
	go func() {
		defer nd.wg.Done()
		f()
	}()
	return true
}

// goSync syncs the membership log with id in the background.
func (nd *Node) goSync(id peer.ID) {
	nd.goHeld(func() {
		// A revoked peer in its notice window is sent nothing else (RFC 0051). The check is
		// here, under nd.mu that tellRevoked marks the window under, not before the goroutine
		// is started: a window that opens between the two would be missed.
		if nd.tellingNow(id) {
			return
		}
		ctx, cancel := context.WithTimeout(nd.ctx, SyncTimeout)
		defer cancel()
		if _, _, err := nd.Sync(ctx, id); err != nil && nd.ctx.Err() == nil {
			nd.syncFailed(id, err)
		}
	})
}

// Allowed reports whether the node's policy lets id connect now: a live member of the log, or
// a peer the list allows. Layers above the node (the authority group) gate their handlers on
// it as well as on their own roles, so a peer the log revoked gets nothing while its
// connection is still open (RFC 0051).
func (nd *Node) Allowed(id peer.ID) bool { return nd.g.policy.Load().Allowed(id) }

// tellingNow says whether a revoked notice to id is in flight.
func (nd *Node) tellingNow(id peer.ID) bool {
	nd.mu.Lock()
	defer nd.mu.Unlock()
	_, told := nd.telling.Load(id)
	return told
}

func (nd *Node) syncFailed(id peer.ID, err error) {
	ev := nd.lg.Debug()
	if errors.Is(err, ErrFork) {
		// Two validly signed histories: the CA key signed both. Keep ours and say so.
		ev = nd.lg.Error().Bool("incident", true)
	} else if errors.Is(err, ErrBadEntry) || errors.Is(err, ErrGap) {
		ev = nd.lg.Warn()
	}
	ev.Err(err).Str("network", nd.n.ID).Str("peer", id.String()).Msg("p2p: membership sync")
}

// Sync trades membership entries with the connected peer id and returns how many this
// node sent and added. New entries are saved, applied and passed on to the other peers.
func (nd *Node) Sync(ctx context.Context, id peer.ID) (sent, added int, err error) {
	if nd.log == nil {
		return 0, 0, errors.New("p2p: this network has no membership log")
	}
	st, err := nd.h.NewStream(nd.streamCtx(ctx, "members"), id, Proto(nd.n.ID, "members"))
	if err != nil {
		return 0, 0, err
	}
	sent, added, err = exchange(st, nd.log, nd.saveLog)
	if added > 0 {
		nd.changed(id)
	}
	if errors.Is(err, ErrDiverged) {
		a2, err2 := nd.walkBack(ctx, id)
		return sent, added + a2, err2
	}
	return sent, added, err
}

// walkBack settles an ErrDiverged: the peer's entry we met chains on entries we do not
// hold, so it says nothing yet. It syncs again announcing a shorter log, half as far again
// each time, until the peer sends from the entry where the branches part. That entry chains
// on ours, so our own timeline calls it a fork or a bad entry. The steps are about
// log2(entries) and end at the genesis, which always chains.
func (nd *Node) walkBack(ctx context.Context, id peer.ID) (added int, err error) {
	// One walk per peer at a time: a peer that keeps sending diverged syncs would otherwise
	// open about log2(entries) streams from us each time. A trigger that finds one running
	// is dropped; the running walk reaches the same entry.
	if _, busy := nd.walking.LoadOrStore(id, struct{}{}); busy {
		return 0, nil
	}
	defer nd.walking.Delete(id)
	for back := uint64(1); ; back *= 2 {
		n, _ := nd.log.Head()
		st, serr := nd.h.NewStream(nd.streamCtx(ctx, "members"), id, Proto(nd.n.ID, "members"))
		if serr != nil {
			return added, serr
		}
		_, a, err := exchangeBack(st, nd.log, nd.saveLog, back)
		if a > 0 {
			nd.changed(id)
		}
		added += a
		if !errors.Is(err, ErrDiverged) || back >= n {
			return added, err
		}
	}
}

// handleSync answers a peer's sync. Close waits for it, so no save follows Close; a
// closed node resets the stream.
func (nd *Node) handleSync(st network.Stream) {
	if !nd.hold() {
		_ = st.Reset()
		return
	}
	defer nd.wg.Done()
	from := st.Conn().RemotePeer()
	if nd.cutIfDenied(nd.g.policy.Load(), from) {
		_ = st.Reset()
		return
	}
	// The policy is asked again on every write and read, so a revoke that lands mid-exchange
	// ends it. The first denial closes the peer once; the stream is already reset.
	var cut sync.Once
	checked := peerconn.Wrap(st, func(id peer.ID) bool {
		p := nd.g.policy.Load()
		if p.Allowed(id) {
			return true
		}
		cut.Do(func() { nd.cutIfDenied(p, id) })
		return false
	})
	_, added, err := exchange(checked, nd.log, nd.saveLog)
	if added > 0 {
		nd.changed(from)
	}
	if errors.Is(err, ErrDiverged) {
		// We cannot open the walk on this stream, so open it from here.
		nd.goHeld(func() {
			ctx, cancel := context.WithTimeout(nd.ctx, SyncTimeout)
			defer cancel()
			if _, err := nd.walkBack(ctx, from); err != nil && nd.ctx.Err() == nil {
				nd.syncFailed(from, err)
			}
		})
		return
	}
	if err != nil {
		nd.syncFailed(from, err)
	}
}

// changed runs after entries were added from peer from and saved: it closes peers the
// log no longer allows and passes the entries on to every other connected peer.
func (nd *Node) changed(from peer.ID) {
	n, head := nd.log.Head()
	nd.lg.Info().Str("network", nd.n.ID).Uint64("entries", n).Str("head", short(head)).Msg("p2p: membership log updated")
	nd.enforce()
	nd.goDialMembers()
	for _, id := range nd.h.Network().Peers() {
		if id != from {
			nd.goSync(id)
		}
	}
}

// saveLog writes the log file, first taking in what an admin tool appended to it. It
// waits for a save in progress and skips the write when the file holds every entry, so
// a caller that returns after it knows the log is on disk.
func (nd *Node) saveLog() error {
	added, err := nd.saveLocked()
	if added > 0 {
		// Entries the admin tool appended came in with this save, not through a sync or
		// ReloadLog, so nothing else applies them: a revoke must cut its peer now.
		nd.changed("")
	}
	return err
}

// saveLocked is saveLog under saveMu; it returns how many entries it took from the file.
func (nd *Node) saveLocked() (int, error) {
	path := nd.s.LogPath(nd.network())
	nd.saveMu.Lock()
	defer nd.saveMu.Unlock()
	if nd.log.Len() == nd.saved {
		return 0, nil
	}
	added, n, err := nd.log.SaveMerged(path)
	if err != nil {
		return added, err
	}
	nd.saved = n
	return added, nil
}

// ReloadLog takes in what an admin tool appended to the log file, as on SIGHUP, and
// returns how many entries were new.
func (nd *Node) ReloadLog() (int, error) {
	if nd.log == nil {
		return 0, nil
	}
	entries, err := ReadEntries(nd.s.LogPath(nd.network()))
	if err != nil {
		return 0, err
	}
	added, err := nd.log.Merge(entries)
	if added > 0 {
		nd.changed("")
	}
	return added, err
}

// Log is the membership log, nil unless the network admits members.
func (nd *Node) Log() *Log { return nd.log }

// LogV2 is the v2 membership log this node follows, nil before Follow.
func (nd *Node) LogV2() *LogV2 {
	nd.mu.Lock()
	defer nd.mu.Unlock()
	return nd.v2
}

// Follow makes the gater follow l, the network's v2 membership log: a peer l names is
// let in while its admission is live, and every new snapshot of l closes, at once, the
// connections of peers it no longer allows. A node follows one log; l tells only this node.
func (nd *Node) Follow(l *LogV2) {
	nd.mu.Lock()
	nd.v2 = l
	nd.g.policy.Store(nd.policy(nd.n))
	prev := nd.unhook
	nd.mu.Unlock()
	if prev != nil {
		prev() // a node follows one log: the hook of the one before goes
	}
	unhook := l.OnChange(func() {
		select {
		case nd.kick <- struct{}{}:
		default: // one enforce is already due, and it reads the newest snapshot
		}
	})
	nd.mu.Lock()
	nd.unhook = unhook
	nd.mu.Unlock()
	nd.goExpire()
	nd.enforce()
}

// Unfollow ends Follow, for a sign-in that did not start: the node lets in whom its own log and its
// peer list name, as before.
func (nd *Node) Unfollow() {
	nd.mu.Lock()
	nd.v2 = nil
	nd.g.policy.Store(nd.policy(nd.n))
	unhook := nd.unhook
	nd.unhook = nil
	nd.mu.Unlock()
	if unhook != nil {
		unhook()
	}
	nd.enforce()
}

// policy is the policy of network n with the logs the node holds. The caller holds mu.
func (nd *Node) policy(n Network) *Policy {
	p := NewPolicy(nd.h.ID(), n, nd.log)
	p.v2 = nd.v2
	return p
}

// goExpire starts expire once, unless the node is closed.
func (nd *Node) goExpire() {
	nd.lifeMu.Lock()
	defer nd.lifeMu.Unlock()
	if nd.closed || nd.ticks {
		return
	}
	nd.ticks = true
	nd.wg.Go(func() { defer safego.Recover("p2p expire"); nd.expire() })
}

// expire closes peers whose membership ran out while they were connected, every
// EnforceEvery, and at once when the v2 log publishes a new snapshot. Every tick it also
// dials again the members it has not reached, so a lookup that failed is retried.
func (nd *Node) expire() {
	t := time.NewTicker(EnforceEvery)
	defer t.Stop()
	for {
		select {
		case <-nd.ctx.Done():
			return
		case <-t.C:
			nd.enforce()
			nd.goDialMembers()
		case <-nd.kick:
			nd.enforce()
		}
	}
}

// Enforce is enforce for a caller outside the node: it closes the connections of every peer
// the current policy does not allow, now, and says how many it closed. The identity service
// calls it when a removal commits, so its receipt knows when the devices were cut.
func (nd *Node) Enforce() int { return len(nd.enforce()) }

// enforce closes the connections of every peer the current policy does not allow and
// returns them.
func (nd *Node) enforce() []peer.ID {
	p := nd.g.policy.Load()
	var cut []peer.ID
	if h := nd.phoneHub.Load(); h != nil {
		a, r, k := nd.relayAddrsWhy()
		h.setRelayAddrsCounted(a, r, k) // a no-op unless the relays or their addresses changed
	}
	nd.pruneRouting()
	if nd.g.lane != nil {
		nd.g.lane.prune(p.Allowed)
	}
	nd.settleJoinRequests(p)
	for _, id := range nd.h.Network().Peers() {
		if nd.cutIfDenied(p, id) {
			cut = append(cut, id)
		}
	}
	// A reservation is checked once, at the grant: a member whose role became client since
	// keeps it, and its circuits, until its connection closes.
	for _, id := range nd.acl.revoked(p, time.Now(), func(id peer.ID) bool { return nd.h.Network().Connectedness(id) != network.Connected }) {
		nd.cut(id)
		nd.lg.Info().Str("network", nd.n.ID).Str("peer", id.String()).Msg("p2p: relay reservation ended, no longer allowed")
		cut = append(cut, id)
	}
	return cut
}

// cutIfDenied closes the connections of id when p does not allow it, and reports whether
// it did. enforce and the connect event share it, so there is one allow check. A pairing slot
// has its own 30 seconds: its connections stay, and any other connection of the peer closes.
func (nd *Node) cutIfDenied(p *Policy, id peer.ID) bool {
	if p.Allowed(id) {
		return false
	}
	if nd.pair.lookup(id) != nil {
		conns := nd.pair.outsideSlot(id, nd.h.Network().ConnsToPeer(id))
		if len(conns) == 0 {
			return false
		}
		nd.cutConns(conns)
		nd.lg.Info().Str("network", nd.n.ID).Str("peer", id.String()).Int("connections", len(conns)).Msg("p2p: disconnected outside its pairing slot, no longer allowed")
		return true
	}
	// A peer the log revoked is told first, with the signed entry (RFC 0051), then closed.
	if !nd.tellRevoked(id) {
		nd.cut(id)
	}
	nd.lg.Info().Str("network", nd.n.ID).Str("peer", id.String()).Msg("p2p: disconnected, no longer allowed")
	return true
}

// cutWait bounds how long cut waits for a peer to be sent the close.
const cutWait = 250 * time.Millisecond

// cut closes every connection of id and tells the peer: libp2p writes a close with an error code
// before it drops a connection, and nothing with a plain close, which left a peer that was waiting
// on a stream to find out from its own keep-alive (issue 1812, study 0094).
//
// That write waits for the peer to read, about 15 s at most (yamux's write timeout). A peer that
// stopped reading does not get that time: its streams end here first, and cut returns after
// cutWait. Only a Close of the node within that time still waits for it.
func (nd *Node) cut(id peer.ID) { nd.cutConns(nd.h.Network().ConnsToPeer(id)) }

// cutConns is cut for the connections given.
func (nd *Node) cutConns(conns []network.Conn) {
	closed := make(chan struct{}, len(conns))
	left := 0
	for _, c := range conns {
		streams := c.GetStreams() // before the close, which forgets them
		if !nd.goHeld(func() { _ = c.CloseWithError(network.ConnGated); closed <- struct{}{} }) {
			_ = c.Close() // the node is closing
			continue
		}
		left++
		for _, s := range streams {
			_ = s.Reset() // cannot block: the close above ends every write of the connection
		}
	}
	timeout := time.NewTimer(cutWait)
	defer timeout.Stop()
	for ; left > 0; left-- {
		select {
		case <-closed:
		case <-timeout.C:
			return
		}
	}
}

// Publish dials each target and trades membership entries with it; the admin tools use
// it to hand new entries to the bootstrap peers. It returns one error per target, nil
// for the ones that took the log.
func (nd *Node) Publish(ctx context.Context, targets []peer.AddrInfo) []error {
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, ai := range targets {
		wg.Go(func() {
			dctx, cancel := context.WithTimeout(ctx, DialTimeout+SyncTimeout)
			defer cancel()
			if err := nd.connect(dctx, ai); err != nil {
				errs[i] = err
				return
			}
			_, _, errs[i] = nd.Sync(dctx, ai.ID)
		})
	}
	wg.Wait()
	return errs
}

// setDialOK installs the filter for the addresses this node may dial (dialableFor). The
// gater and the address code read it through one atomic pointer, so it may be replaced
// while the host runs.
func (nd *Node) setDialOK(f func(ma.Multiaddr) bool) { nd.g.addrOK.Store(&f) }

// dialOK says whether this node may dial a; with no filter installed, any address.
func (nd *Node) dialOK(a ma.Multiaddr) bool {
	if ok := nd.g.addrOK.Load(); ok != nil {
		return (*ok)(a)
	}
	return true
}

// Start dials every bootstrap peer at once and returns when each has answered or
// failed, and with a membership log, when each one reached has traded entries with it,
// so a node that joins without a log holds it on return. It fails only when there are
// bootstrap peers and none answered.
func (nd *Node) Start(ctx context.Context) error {
	nd.loadAddrs()
	nd.mu.Lock()
	bootstrap := slices.Clone(nd.n.Bootstrap) // SetPeers swaps the list under nd.mu
	nd.mu.Unlock()
	errs := make([]error, 0, len(bootstrap))
	var peers []peer.AddrInfo
	for _, b := range bootstrap {
		ai, err := peer.AddrInfoFromString(b)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if ai.ID != nd.h.ID() { // a bootstrap node may list itself
			peers = append(peers, *ai)
		}
	}
	for i, err := range nd.dialBootstrapPeers(ctx, peers) {
		if err != nil {
			errs = append(errs, fmt.Errorf("bootstrap %s: %w", peers[i].ID, err))
		}
	}
	nd.mu.Lock()
	answered := slices.Contains(slices.Collect(maps.Values(nd.boot)), true)
	tried := len(nd.boot)
	nd.mu.Unlock()
	nd.goDialMembers() // also with no bootstrap peer: the saved addresses may reach a member
	if tried > 0 && !answered {
		return fmt.Errorf("p2p: no bootstrap peer answered: %w", errors.Join(errs...))
	}
	return nil
}

// startSync trades membership entries with a bootstrap peer Start reached, before Start
// returns. The connectedness event starts a sync too, but only for a connection this
// node dialed and with no retry, so a joining node could miss the log. A failure is
// logged, not returned: the peer answered.
func (nd *Node) startSync(ctx context.Context, id peer.ID) {
	if nd.log == nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, SyncTimeout)
	defer cancel()
	if _, _, err := nd.Sync(sctx, id); err != nil && ctx.Err() == nil {
		nd.syncFailed(id, err)
	}
}

// errRefused is connect's answer when the peer closed every new connection before identify.
var errRefused = errors.New("the peer closed the connection; this node is not on its list")

// connect dials ai and waits for identify on each connection to it. A peer that refuses
// this node closes the connection right after its handshake, which the dialer only sees
// here: libp2p's Connect has already returned nil by then. Connectedness is no answer, as
// the swarm drops the closed connection some time after identify failed on it, so a new
// connection counts only once identify completed on it. One that was open before this
// call, such as the routing table's first dial, had its identify before the subscription,
// so it counts only once the peer answers a ping on it: a QUIC connection the peer closed
// can still report itself open after identify failed on it.
//
// One connect to a peer runs at a time: Start, Publish and the background dials can name the same
// member at once, and what one of them closes below would be the connection another just made.
func (nd *Node) connect(ctx context.Context, ai peer.AddrInfo) error {
	release, err := nd.holdDial(ctx, ai.ID)
	if err != nil {
		return err
	}
	defer release()
	ai = nd.findAddrs(ctx, ai)
	err = nd.connectOnce(ctx, ai)
	if !errors.Is(err, errRefused) {
		return err
	}
	// A peer that restarted leaves this node a connection to its old process, which the
	// swarm keeps until the transport times it out. Connect reuses it and nobody answers
	// on it, which looks like a refusal. Close what is left and dial once more: a peer
	// that really refuses this node refuses the new connection too.
	for _, c := range nd.h.Network().ConnsToPeer(ai.ID) {
		_ = c.Close()
	}
	return nd.connectOnce(ctx, ai)
}

// holdDial waits until no other connect to id runs, and answers what ends this one.
func (nd *Node) holdDial(ctx context.Context, id peer.ID) (release func(), err error) {
	mine := make(chan struct{})
	for {
		nd.mu.Lock()
		other, busy := nd.dials[id]
		if !busy {
			if nd.dials == nil {
				nd.dials = make(map[peer.ID]chan struct{})
			}
			nd.dials[id] = mine
		}
		nd.mu.Unlock()
		if !busy {
			return func() {
				nd.mu.Lock()
				delete(nd.dials, id)
				nd.mu.Unlock()
				close(mine)
			}, nil
		}
		select {
		case <-other:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// connectOnce is one dial and the wait for identify on every connection to ai.
func (nd *Node) connectOnce(ctx context.Context, ai peer.AddrInfo) error {
	ids, ok := nd.h.(interface{ IDService() identify.IDService })
	if !ok {
		return nd.dial(ctx, ai)
	}
	sub, err := nd.h.EventBus().Subscribe(new(event.EvtPeerIdentificationCompleted))
	if err != nil {
		return err
	}
	defer func() { _ = sub.Close() }()
	old := map[network.Conn]bool{}
	for _, c := range nd.h.Network().ConnsToPeer(ai.ID) {
		old[c] = true
	}
	if err := nd.dial(ctx, ai); err != nil {
		return err
	}
	done := map[network.Conn]bool{}
	note := func(e any) {
		if ev, _ := e.(event.EvtPeerIdentificationCompleted); ev.Peer == ai.ID {
			done[ev.Conn] = true
		}
	}
	for _, c := range nd.h.Network().ConnsToPeer(ai.ID) {
		wait := ids.IDService().IdentifyWait(c)
		for wait != nil {
			select {
			case <-wait:
				wait = nil
			case e := <-sub.Out():
				note(e)
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		for drained := false; !drained; { // identify emits before it closes the wait channel
			select {
			case e := <-sub.Out():
				note(e)
			default:
				drained = true
			}
		}
		if c.IsClosed() {
			continue
		}
		if done[c] || old[c] && nd.answers(ctx, ai.ID) {
			return nil
		}
	}
	return errRefused
}

// answers reports whether peer id completes a ping on a connection this node already has.
// A peer that refused this node closed its side, so the round trip fails.
func (nd *Node) answers(ctx context.Context, id peer.ID) bool {
	ctx, cancel := context.WithCancel(network.WithNoDial(ctx, "p2p: ping an open connection"))
	defer cancel()
	r, ok := <-ping.Ping(ctx, nd.h, id)
	return ok && r.Error == nil
}

// dial is the routed host's Connect, tried once more on what its lookup learned. A member
// that moved stays in the routing table at its old address, so the lookup dials it there,
// marks it unreachable and reports it not found: kad-dht leaves unreachable peers out of a
// lookup's result. Another member's answer has by then put the new address in the
// peerstore, but the routed host returns its first error. A second Connect is made only
// when the peerstore holds an address the first one did not have.
func (nd *Node) dial(ctx context.Context, ai peer.AddrInfo) error {
	tried := append(nd.h.Peerstore().Addrs(ai.ID), ai.Addrs...)
	err := nd.h.Connect(ctx, ai)
	if err != nil && nd.h.Network().Connectedness(ai.ID) == network.Connected {
		return nil // the peer dialed this node meanwhile: connectOnce looks at that connection
	}
	if err == nil || nd.dht == nil {
		return err
	}
	var fresh []ma.Multiaddr
	for _, a := range nd.h.Peerstore().Addrs(ai.ID) {
		if !slices.ContainsFunc(tried, a.Equal) {
			fresh = append(fresh, a)
		}
	}
	if len(fresh) == 0 {
		return err
	}
	return nd.h.Connect(ctx, peer.AddrInfo{ID: ai.ID, Addrs: fresh})
}

// ID is the node's peer ID.
func (nd *Node) ID() peer.ID { return nd.h.ID() }

// Host is the libp2p host, for the services built on it.
func (nd *Node) Host() host.Host { return nd.h }

// Self is what the node knows about itself.
func (nd *Node) Self() Status {
	relay := nd.relayAddrsNow() // before mu: it reads the bootstrap list under it
	nd.mu.Lock()
	defer nd.mu.Unlock()
	return Status{
		ID:           nd.h.ID(),
		Network:      nd.n.ID,
		Mode:         nd.s.Mode,
		Listen:       nd.h.Network().ListenAddresses(),
		Addrs:        nd.h.Addrs(),
		RelayClient:  nd.autoRelay,
		RelayAddrs:   relay,
		PrivateOnly:  privateOnly(nd.h.Addrs()),
		Reachability: reachName(nd.reach),
		Bootstrap:    maps.Clone(nd.boot),
		Peers:        len(nd.h.Network().Peers()),
		Routing:      nd.RoutingTableSize(),
		Fingerprint:  nd.fingerprint(),
		LogLen:       nd.log.length(),
		Admission:    nd.n.Admit(),
		CA:           nd.ca(),
		Members:      nd.log.live(time.Now()),
		Member:       nd.log.liveMember(nd.h.ID(), time.Now()),
		HoldsCA:      nd.admin,
	}
}

// networkFingerprint is fingerprint for a caller that does not hold mu.
func (nd *Node) networkFingerprint() string {
	nd.mu.Lock()
	defer nd.mu.Unlock()
	return nd.fingerprint()
}

// fingerprint is the network's: the genesis hash of the v1 log, else of the v2 log the node
// follows, "" with neither. The caller holds mu.
func (nd *Node) fingerprint() string {
	if fp := nd.log.fingerprint(); fp != "" || nd.v2 == nil {
		return fp
	}
	return nd.v2.Fingerprint()
}

// ca is the CA the log was opened with, else the configured one.
func (nd *Node) ca() string {
	if nd.log != nil {
		return nd.log.CA()
	}
	return nd.n.CA
}

func dirName(d network.Direction) string {
	switch d {
	case network.DirInbound:
		return "inbound"
	case network.DirOutbound:
		return "outbound"
	}
	return ""
}

func reachName(r network.Reachability) string {
	switch r {
	case network.ReachabilityPublic:
		return "public"
	case network.ReachabilityPrivate:
		return "private"
	}
	return "unknown"
}

// Peers are the connected peers.
func (nd *Node) Peers() []PeerInfo {
	p := nd.g.policy.Load()
	var out []PeerInfo
	for _, id := range nd.h.Network().Peers() {
		var addrs []ma.Multiaddr
		dir := ""
		for _, c := range nd.h.Network().ConnsToPeer(id) {
			addrs = append(addrs, c.RemoteMultiaddr())
			if dir == "" {
				dir = dirName(c.Stat().Direction)
			}
		}
		out = append(out, PeerInfo{ID: id, Name: p.Name(id), Addrs: addrs, Direction: dir, Latency: nd.h.Peerstore().LatencyEWMA(id)})
	}
	slices.SortFunc(out, func(a, b PeerInfo) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	return out
}

// network is the node's network as it is now. SetPeers swaps its lists under nd.mu, so a reader
// of the whole of it goes through here, before it takes a lock of its own; nd.n.ID never changes
// and is read as it is.
func (nd *Node) network() Network {
	nd.mu.Lock()
	defer nd.mu.Unlock()
	return nd.n
}

// SetPeers takes a new peer list and bootstrap set for the node's network, as after a
// config reload, and closes the connections of every peer it no longer allows. It
// returns the peers it disconnected.
func (nd *Node) SetPeers(n Network) []peer.ID {
	if n.ID != nd.n.ID {
		nd.lg.Warn().Str("network", nd.n.ID).Str("new", n.ID).Msg("p2p: the network id changed; restart to apply it")
		return nil
	}
	nd.mu.Lock()
	nd.g.policy.Store(nd.policy(n))
	nd.n.Peers, nd.n.Bootstrap = n.Peers, n.Bootstrap
	nd.mu.Unlock()
	return nd.enforce()
}

// Close stops the node.
func (nd *Node) Close() error {
	nd.lifeMu.Lock()
	nd.closed = true
	nd.lifeMu.Unlock()
	nd.cancel()
	nd.pair.close()
	nd.saveAddrs() // before the host closes its peerstore
	nd.closeSeen()
	err := nd.sub.Close()
	if nd.dht != nil {
		err = errors.Join(err, nd.dht.Close())
	}
	if nd.relay != nil {
		err = errors.Join(err, nd.relay.Close())
	}
	err = errors.Join(err, nd.h.Close())
	<-nd.done
	nd.wg.Wait()
	return err
}
