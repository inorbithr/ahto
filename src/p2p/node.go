package p2p

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/connmgr"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	tls "github.com/libp2p/go-libp2p/p2p/security/tls"
	quic "github.com/libp2p/go-libp2p/p2p/transport/quic"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/rs/zerolog/log"
)

// DialTimeout bounds each bootstrap dial.
const DialTimeout = 15 * time.Second

// Node is a running libp2p host in one network.
type Node struct {
	s     Settings
	n     Network
	h     host.Host
	g     *gater
	sub   event.Subscription
	done  chan struct{}
	mu    sync.Mutex
	reach network.Reachability
	boot  map[peer.ID]bool // bootstrap peers and whether the last dial answered
}

// Status is what a node knows about itself.
type Status struct {
	ID           peer.ID
	Network      string
	Mode         string
	Listen       []ma.Multiaddr // what the host listens on
	Addrs        []ma.Multiaddr // what it tells others
	Reachability string         // unknown, public or private, from AutoNAT
	Bootstrap    map[peer.ID]bool
	Peers        int
}

// PeerInfo is one connected peer.
type PeerInfo struct {
	ID    peer.ID
	Name  string // from the peer list
	Addrs []ma.Multiaddr
}

// New makes the host for network n with the node key from Dir; it listens at once and
// dials nothing until Start.
func New(s Settings, n Network) (*Node, error) {
	key, id, err := LoadKey(s.KeyPath(n), false)
	if err != nil {
		return nil, err
	}
	g := &gater{}
	g.policy.Store(NewPolicy(id, n))

	limits := rcmgr.NewFixedLimiter(rcmgr.DefaultLimits.AutoScale())
	rm, err := rcmgr.NewResourceManager(limits, rcmgr.WithLimitPerSubnet(
		[]rcmgr.ConnLimitPerSubnet{{PrefixLength: 32, ConnCount: s.Limits.MaxConnsPerIP}},
		[]rcmgr.ConnLimitPerSubnet{{PrefixLength: 56, ConnCount: s.Limits.MaxConnsPerIP}},
	))
	if err != nil {
		return nil, fmt.Errorf("p2p: resource manager: %w", err)
	}
	low := max(1, s.Limits.MaxPeers*3/4)
	cm, err := connmgr.NewConnManager(low, s.Limits.MaxPeers, connmgr.WithGracePeriod(time.Minute))
	if err != nil {
		return nil, fmt.Errorf("p2p: connection manager: %w", err)
	}
	opts := []libp2p.Option{
		libp2p.Identity(key),
		libp2p.Transport(quic.NewTransport),
		libp2p.Transport(tcp.NewTCPTransport),
		libp2p.Security(noise.ID, noise.New),
		libp2p.Security(tls.ID, tls.New),
		libp2p.Muxer(yamux.ID, yamux.DefaultTransport),
		libp2p.ConnectionGater(g),
		libp2p.ResourceManager(rm),
		libp2p.ConnectionManager(cm),
		libp2p.ProtocolVersion("/ahto/" + n.ID + "/1.0.0"),
		libp2p.UserAgent("ahto"),
	}
	if s.Mode == ModeClient {
		opts = append(opts, libp2p.NoListenAddrs)
	} else {
		opts = append(opts, libp2p.ListenAddrStrings(s.Listen...))
	}
	if len(s.Announce) > 0 {
		var ann []ma.Multiaddr
		for _, a := range s.Announce {
			m, err := ma.NewMultiaddr(a)
			if err != nil {
				return nil, fmt.Errorf("p2p.announce: %w", err)
			}
			ann = append(ann, m)
		}
		opts = append(opts, libp2p.AddrsFactory(func([]ma.Multiaddr) []ma.Multiaddr { return ann }))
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
	if s.NAT.RelayService {
		opts = append(opts, libp2p.EnableRelayService())
	}
	h, err := libp2p.New(opts...)
	if err != nil {
		_ = rm.Close()
		return nil, fmt.Errorf("p2p: %w", err)
	}
	sub, err := h.EventBus().Subscribe(new(event.EvtLocalReachabilityChanged))
	if err != nil {
		_ = h.Close()
		return nil, err
	}
	nd := &Node{s: s, n: n, h: h, g: g, sub: sub, done: make(chan struct{}), boot: map[peer.ID]bool{}}
	go nd.watch()
	return nd, nil
}

func (nd *Node) watch() {
	defer close(nd.done)
	for e := range nd.sub.Out() {
		if r, ok := e.(event.EvtLocalReachabilityChanged); ok {
			nd.mu.Lock()
			nd.reach = r.Reachability
			nd.mu.Unlock()
			log.Info().Str("network", nd.n.ID).Str("reachability", r.Reachability.String()).Msg("p2p: reachability")
		}
	}
}

// Start dials every bootstrap peer at once and returns when each has answered or
// failed. It fails only when there are bootstrap peers and none answered.
func (nd *Node) Start(ctx context.Context) error {
	var wg sync.WaitGroup
	errs := make([]error, len(nd.n.Bootstrap))
	for i, b := range nd.n.Bootstrap {
		ai, err := peer.AddrInfoFromString(b)
		if err != nil {
			errs[i] = err
			continue
		}
		if ai.ID == nd.h.ID() {
			continue // a bootstrap node may list itself
		}
		wg.Go(func() {
			dctx, cancel := context.WithTimeout(ctx, DialTimeout)
			defer cancel()
			err := nd.connect(dctx, *ai)
			nd.mu.Lock()
			nd.boot[ai.ID] = err == nil
			nd.mu.Unlock()
			if err != nil {
				errs[i] = fmt.Errorf("bootstrap %s: %w", ai.ID, err)
				log.Warn().Err(err).Str("network", nd.n.ID).Str("peer", ai.ID.String()).Msg("p2p: bootstrap did not answer")
			}
		})
	}
	wg.Wait()
	nd.mu.Lock()
	answered := slices.Contains(slices.Collect(maps.Values(nd.boot)), true)
	tried := len(nd.boot)
	nd.mu.Unlock()
	if tried > 0 && !answered {
		return fmt.Errorf("p2p: no bootstrap peer answered: %w", errors.Join(errs...))
	}
	return nil
}

// connect dials ai and waits for identify. A peer that refuses this node closes the
// connection right after its handshake, which the dialer only sees here: libp2p's
// Connect has already returned nil by then.
func (nd *Node) connect(ctx context.Context, ai peer.AddrInfo) error {
	if err := nd.h.Connect(ctx, ai); err != nil {
		return err
	}
	if ids, ok := nd.h.(interface{ IDService() identify.IDService }); ok {
		for _, c := range nd.h.Network().ConnsToPeer(ai.ID) {
			select {
			case <-ids.IDService().IdentifyWait(c):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	if nd.h.Network().Connectedness(ai.ID) != network.Connected {
		return errors.New("the peer closed the connection; this node is not on its list")
	}
	return nil
}

// ID is the node's peer ID.
func (nd *Node) ID() peer.ID { return nd.h.ID() }

// Host is the libp2p host, for the services built on it.
func (nd *Node) Host() host.Host { return nd.h }

// Self is what the node knows about itself.
func (nd *Node) Self() Status {
	nd.mu.Lock()
	defer nd.mu.Unlock()
	return Status{
		ID:           nd.h.ID(),
		Network:      nd.n.ID,
		Mode:         nd.s.Mode,
		Listen:       nd.h.Network().ListenAddresses(),
		Addrs:        nd.h.Addrs(),
		Reachability: reachName(nd.reach),
		Bootstrap:    maps.Clone(nd.boot),
		Peers:        len(nd.h.Network().Peers()),
	}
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
		for _, c := range nd.h.Network().ConnsToPeer(id) {
			addrs = append(addrs, c.RemoteMultiaddr())
		}
		out = append(out, PeerInfo{ID: id, Name: p.Name(id), Addrs: addrs})
	}
	slices.SortFunc(out, func(a, b PeerInfo) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	return out
}

// SetPeers takes a new peer list and bootstrap set for the node's network, as after a
// config reload, and closes the connections of every peer it no longer allows. It
// returns the peers it disconnected.
func (nd *Node) SetPeers(n Network) []peer.ID {
	if n.ID != nd.n.ID {
		log.Warn().Str("network", nd.n.ID).Str("new", n.ID).Msg("p2p: the network id changed; restart to apply it")
		return nil
	}
	p := NewPolicy(nd.h.ID(), n)
	nd.g.policy.Store(p)
	nd.mu.Lock()
	nd.n.Peers, nd.n.Bootstrap = n.Peers, n.Bootstrap
	nd.mu.Unlock()
	var cut []peer.ID
	for _, id := range nd.h.Network().Peers() {
		if !p.Allowed(id) {
			_ = nd.h.Network().ClosePeer(id)
			cut = append(cut, id)
			log.Info().Str("network", nd.n.ID).Str("peer", id.String()).Msg("p2p: disconnected, no longer allowed")
		}
	}
	return cut
}

// Close stops the node.
func (nd *Node) Close() error {
	err := nd.sub.Close()
	err = errors.Join(err, nd.h.Close())
	<-nd.done
	return err
}
