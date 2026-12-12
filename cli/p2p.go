package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/safego"
)

// serveP2P starts the P2P node when p2p.enabled is set and reloads its peer list on
// SIGHUP. Bootstrap dials run in the background, so a bootstrap peer that is down does
// not hold the gateway back. m is the node's identity (authorityMember), nil when it is
// off. net is the P2PService over the nodes and their share lists (RFC 0034), nil when
// p2p is off. stop closes them all.
func serveP2P(ctx context.Context) (m *member, net *p2p.Server, stop func(), err error) {
	cfg, _ := config.FromContext[Settings](ctx)
	if !cfg.P2P.Enabled {
		return nil, nil, func() {}, nil
	}
	if len(cfg.P2P.Networks) == 0 {
		_, err := cfg.P2P.Network("")
		return nil, nil, nil, err
	}
	// One node per network (RFC 0034): its own host, key and listen addresses, so the
	// organizations cannot link this node. At most one network runs the authority member.
	nodes := make([]*p2p.Node, 0, len(cfg.P2P.Networks))
	closeAll := func() {
		if m != nil {
			m.close()
		}
		for _, nd := range nodes {
			_ = nd.Close()
		}
	}
	for _, n := range cfg.P2P.Networks {
		nd, err := p2p.New(cfg.P2P, n)
		if err != nil {
			closeAll()
			return nil, nil, nil, err
		}
		nodes = append(nodes, nd)
		nm, err := authorityMember(cfg.P2P, n, nd)
		if err != nil {
			closeAll()
			return nil, nil, nil, err
		}
		if nm != nil {
			m = nm
		}
		st := nd.Self()
		log.Info().Str("network", n.ID).Str("peer", st.ID.String()).Str("mode", st.Mode).
			Interface("listen", st.Listen).Bool("dht", *cfg.P2P.DHT).Int("peer_list", len(n.Peers)).Msg("p2p: node up")
	}

	shares := p2p.NewShares(cfg.P2P.Networks)
	ctx, cancel := context.WithCancel(ctx)
	for i, nd := range nodes {
		id := cfg.P2P.Networks[i].ID
		safego.Go("p2p start "+id, func() {
			if err := nd.Start(ctx); err != nil && ctx.Err() == nil {
				log.Warn().Err(err).Str("network", id).Msg("p2p: started without a bootstrap peer")
			}
		})
	}

	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	safego.Go("p2p reload on SIGHUP", func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				reloadPeers(ctx, nodes, shares, cfg.P2P.Networks)
			}
		}
	})
	return m, p2p.NewServer(nodes, shares), func() {
		signal.Stop(hup)
		cancel()
		<-done
		closeAll()
	}, nil
}

// reloadSettings reads the settings again; ok is false when ctx holds no way to.
func reloadSettings(ctx context.Context) (cfg Settings, ok bool, err error) {
	reload, ok := config.FromContext[Reload[Settings]](ctx)
	if !ok || reload == nil {
		return cfg, false, nil
	}
	cfg, err = reload(ctx)
	return cfg, true, err
}

// reloadPeers reads the config again and gives each node its network's new peer list, and
// every network its new share list. A config that does not load leaves the old lists in
// place; a network no longer in it keeps its old peer list until the next restart and
// shares nothing from now on.
func reloadPeers(ctx context.Context, nodes []*p2p.Node, shares *p2p.Shares, running []p2p.Network) {
	cfg, ok, err := reloadSettings(ctx)
	if !ok {
		log.Warn().Msg("p2p: SIGHUP, but this command cannot reload its config")
		return
	}
	if err != nil {
		log.Error().Err(err).Msg("p2p: SIGHUP: the config does not load; the peer lists are unchanged")
		return
	}
	shares.Set(cfg.P2P.Networks)
	for i, nd := range nodes {
		id := running[i].ID
		n, err := cfg.P2P.Network(id)
		if err != nil {
			log.Error().Err(err).Str("network", id).Msg("p2p: SIGHUP: the peer list is unchanged")
			continue
		}
		cut := nd.SetPeers(n)
		log.Info().Str("network", id).Int("peer_list", len(n.Peers)).Int("disconnected", len(cut)).Msg("p2p: peer list reloaded")
		if added, err := nd.ReloadLog(); err != nil {
			log.Error().Err(err).Str("network", id).Int("added", added).Msg("p2p: SIGHUP: the membership log file does not load")
		} else if added > 0 {
			log.Info().Str("network", id).Int("added", added).Msg("p2p: membership log reloaded")
		}
	}
}

// P2PCommand returns the "p2p" command: the node key and peer ID of a network.
func P2PCommand() *ucli.Command {
	network := &ucli.StringFlag{Name: "network", Usage: "the network id (default: the only one in p2p.networks)"}
	return &ucli.Command{
		Name:        "p2p",
		Usage:       "set up a peer-to-peer node and its network's members",
		Description: "The node's key and peer ID, the network's CA and the membership log it signs.",
		Category:    "Agents and peers",
		Commands: []*ucli.Command{
			{
				Name:        "init",
				Usage:       "make this node's key for a network and print its peer ID",
				Description: "Once per network. The other nodes put the peer ID in their peer lists. With --save the network is a new Personal network (admits from a peer list) and is added to the saved settings file too; restart `ahto serve` to start it.",
				Flags: []ucli.Flag{network,
					&ucli.BoolFlag{Name: "save", Usage: "also add the network to the saved settings file"},
					&ucli.StringSliceFlag{Name: "p2p-listen", Usage: "with --save: this network's own listen multiaddr; repeat for several"},
				},
				Action: func(ctx context.Context, cmd *ucli.Command) error {
					if cmd.Bool("save") {
						return p2pCreate(ctx, cmd)
					}
					return p2pKey(ctx, cmd, true)
				},
			},
			{
				Name:  "id",
				Usage: "print this node's peer ID in a network",
				Flags: []ucli.Flag{network},
				Action: func(ctx context.Context, cmd *ucli.Command) error {
					return p2pKey(ctx, cmd, false)
				},
			},
			p2pCACommand(network),
			p2pInviteCommand(network),
			p2pJoinCommand(),
			p2pAdmitCommand(network),
			p2pRevokeCommand(network),
			p2pGuardianCommand(network),
			p2pNetworkCommand(network),
			p2pPublishCommand(network),
			p2pPSKCommand(network),
			p2pStatusCommand(),
		},
	}
}

// p2pNetwork is the network named by --network: one in the config, or with a name not
// in it yet, a network with defaults only, so a node can make keys and an admin can
// start a log before the config is written.
func p2pNetwork(ctx context.Context, cmd *ucli.Command) (p2p.Settings, p2p.Network, error) {
	return networkByID(ctx, cmd.String("network"))
}

// networkByID is p2pNetwork for an id the caller already has (the flag, or a request).
func networkByID(ctx context.Context, id string) (p2p.Settings, p2p.Network, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	s := cfg.P2P
	n, err := s.Network(id)
	if err == nil {
		return s, n, nil
	}
	if id == "" {
		return s, n, err
	}
	s.Networks = []p2p.Network{{ID: id}}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		return s, n, errors.Join(fmt.Errorf("p2p: network %q", id), err)
	}
	return s, s.Networks[0], nil
}

// p2pCreate is `ahto p2p init --save`: createNetwork, then the same peer ID text as init.
func p2pCreate(ctx context.Context, cmd *ucli.Command) error {
	res, err := createNetwork(ctx, cmd.String("network"), cmd.StringSlice("p2p-listen"))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, "network: %s\npeer id: %s\nsettings: %s\n\nRestart ahto serve to start it. Add the peer ID to another node's p2p.networks[].peers to let it in.\n", res.Network, res.PeerID, res.Saved)
	return err
}

// p2pKey loads, or with create makes, the key of the network named by --network. A
// network not in the config yet may be named, so a node can share its peer ID before
// its config is written.
func p2pKey(ctx context.Context, cmd *ucli.Command, create bool) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	path := s.KeyPath(n)
	_, pid, err := p2p.LoadKey(path, create)
	if err != nil {
		return err
	}
	w := cmd.Root().Writer
	if !create {
		_, err = fmt.Fprintln(w, pid)
		return err
	}
	_, err = fmt.Fprintf(w, "network: %s\npeer id: %s\nkey: %s\n\nAdd it to another node's p2p.networks[].peers to let it in:\n  - id: %s\n    name: <a label>\n", n.ID, pid, path, pid)
	if err == nil && s.Mode == p2p.ModeServer {
		addr := fmt.Sprintf("/ip4/<public ip>/udp/%d/quic-v1/p2p/%s", p2p.DefaultPort, pid)
		if n.PSKFile != "" {
			addr = fmt.Sprintf("/ip4/<public ip>/tcp/%d/p2p/%s", p2p.DefaultPort, pid)
		}
		_, err = fmt.Fprintf(w, "\nOthers bootstrap from this node at its public address, for example:\n  %s\n", addr)
	}
	return err
}
