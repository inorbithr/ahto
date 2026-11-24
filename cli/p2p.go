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

	"github.com/0x19/ahto/src/config"
	"github.com/0x19/ahto/src/p2p"
)

// serveP2P starts the P2P node when p2p.enabled is set and reloads its peer list on
// SIGHUP. Bootstrap dials run in the background, so a bootstrap peer that is down does
// not hold the gateway back. stop closes the node.
func serveP2P(ctx context.Context) (stop func(), err error) {
	cfg, _ := config.FromContext[Settings](ctx)
	if !cfg.P2P.Enabled {
		return func() {}, nil
	}
	n, err := cfg.P2P.Network("")
	if err != nil {
		return nil, err
	}
	nd, err := p2p.New(cfg.P2P, n)
	if err != nil {
		return nil, err
	}
	st := nd.Self()
	log.Info().Str("network", n.ID).Str("peer", st.ID.String()).Str("mode", st.Mode).
		Interface("listen", st.Listen).Int("peer_list", len(n.Peers)).Msg("p2p: node up")

	ctx, cancel := context.WithCancel(ctx)
	go func() {
		if err := nd.Start(ctx); err != nil && ctx.Err() == nil {
			log.Warn().Err(err).Str("network", n.ID).Msg("p2p: started without a bootstrap peer")
		}
	}()

	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				reloadPeers(ctx, nd, n.ID)
			}
		}
	}()
	return func() {
		signal.Stop(hup)
		cancel()
		<-done
		_ = nd.Close()
	}, nil
}

// reloadPeers reads the config again and gives the node its new peer list. A config
// that does not load leaves the old list in place.
func reloadPeers(ctx context.Context, nd *p2p.Node, id string) {
	reload, ok := config.FromContext[Reload[Settings]](ctx)
	if !ok || reload == nil {
		log.Warn().Msg("p2p: SIGHUP, but this command cannot reload its config")
		return
	}
	cfg, err := reload(ctx)
	if err != nil {
		log.Error().Err(err).Msg("p2p: SIGHUP: the config does not load; the peer list is unchanged")
		return
	}
	n, err := cfg.P2P.Network(id)
	if err != nil {
		log.Error().Err(err).Msg("p2p: SIGHUP: the peer list is unchanged")
		return
	}
	cut := nd.SetPeers(n)
	log.Info().Str("network", id).Int("peer_list", len(n.Peers)).Int("disconnected", len(cut)).Msg("p2p: peer list reloaded")
}

// P2PCommand returns the "p2p" command: the node key and peer ID of a network.
func P2PCommand() *ucli.Command {
	network := &ucli.StringFlag{Name: "network", Usage: "the network id (default: the only one in p2p.networks)"}
	return &ucli.Command{
		Name:  "p2p",
		Usage: "the peer-to-peer node: its key and peer ID (atlas/rfc/0008)",
		Commands: []*ucli.Command{
			{
				Name:  "init",
				Usage: "make this node's key for a network, once, and print its peer ID for other nodes' peer lists",
				Flags: []ucli.Flag{network},
				Action: func(ctx context.Context, cmd *ucli.Command) error {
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
		},
	}
}

// p2pKey loads, or with create makes, the key of the network named by --network. A
// network not in the config yet may be named, so a node can share its peer ID before
// its config is written.
func p2pKey(ctx context.Context, cmd *ucli.Command, create bool) error {
	cfg, _ := config.FromContext[Settings](ctx)
	s := cfg.P2P
	id := cmd.String("network")
	n, err := s.Network(id)
	if err != nil {
		if id == "" {
			return err
		}
		s.Networks = []p2p.Network{{ID: id}}
		s.SetDefaults()
		if err := s.Validate(); err != nil {
			return errors.Join(fmt.Errorf("p2p: network %q", id), err)
		}
		n = s.Networks[0]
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
		_, err = fmt.Fprintf(w, "\nOthers bootstrap from this node at its public address, for example:\n  /ip4/<public ip>/udp/%d/quic-v1/p2p/%s\n", p2p.DefaultPort, pid)
	}
	return err
}
