package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	ucli "github.com/urfave/cli/v3"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/records"
)

// p2pStatusCommand is `ahto p2p status`: what the running gateway says about each
// network, from the P2PService calls the web app makes.
func p2pStatusCommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:        "status",
		Usage:       "show this node's networks, its peer ID in each, the peers connected and what it shares",
		Description: "Asks the running gateway (--gateway, or protocol.listen). Prints that p2p is off when the gateway runs no network.",
		Flags: []ucli.Flag{
			network,
			&ucli.StringFlag{Name: "gateway", Usage: "host:port of the gateway to call instead of the one at protocol.listen"},
			outputFlag(),
		},
		Action: p2pStatus,
	}
}

// p2pNetworkStatus is one network of the status: the node's own state and the peers
// connected, as the P2PService reports them.
type p2pNetworkStatus struct {
	Network *p2pv1.Network
	Self    *p2pv1.GetSelfResponse
	Peers   []*p2pv1.Peer
}

func (s p2pNetworkStatus) MarshalJSON() ([]byte, error) {
	o := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}
	raw := func(m proto.Message) (json.RawMessage, error) { return o.Marshal(m) }
	out := struct {
		Network json.RawMessage   `json:"network"`
		Self    json.RawMessage   `json:"self"`
		Peers   []json.RawMessage `json:"peers"`
	}{Peers: []json.RawMessage{}}
	var err error
	if out.Network, err = raw(s.Network); err != nil {
		return nil, err
	}
	if out.Self, err = raw(s.Self); err != nil {
		return nil, err
	}
	for _, p := range s.Peers {
		r, err := raw(p)
		if err != nil {
			return nil, err
		}
		out.Peers = append(out.Peers, r)
	}
	return json.Marshal(out)
}

func p2pStatus(ctx context.Context, cmd *ucli.Command) error {
	return withGateway(ctx, cmd, p2pv1.NewP2PServiceClient, func(ctx context.Context, c p2pv1.P2PServiceClient) error {
		list, err := c.ListNetworks(ctx, &p2pv1.ListNetworksRequest{})
		if err != nil {
			return err
		}
		nets := list.GetNetworks()
		if id := cmd.String("network"); id != "" {
			nets = slices.DeleteFunc(slices.Clone(nets), func(n *p2pv1.Network) bool { return n.GetId() != id })
			if len(nets) == 0 {
				return fmt.Errorf("p2p: this node does not run a network %q", id)
			}
		}
		w := cmd.Root().Writer
		if len(nets) == 0 {
			if textOutput(cmd) {
				_, err := fmt.Fprintln(w, "p2p is off: this gateway runs no network. Set p2p.enabled and p2p.networks to turn it on (docs/p2p.md).")
				return err
			}
			return printRecords(cmd, []p2pNetworkStatus{}, nil, newTable(0, "NETWORK"))
		}
		all := make([]p2pNetworkStatus, 0, len(nets))
		for _, n := range nets {
			self, err := c.GetSelf(ctx, &p2pv1.GetSelfRequest{Network: n.GetId()})
			if err != nil {
				return err
			}
			peers, err := c.ListPeers(ctx, &p2pv1.ListPeersRequest{Network: n.GetId()})
			if err != nil {
				return err
			}
			all = append(all, p2pNetworkStatus{Network: n, Self: self, Peers: peers.GetPeers()})
		}
		nt, pt := p2pStatusTables(all)
		if !textOutput(cmd) || cmd.String("output") == "csv" {
			return printRecords(cmd, all, nil, nt)
		}
		if err := writeTable(w, nt); err != nil {
			return err
		}
		if len(pt.Rows) == 0 {
			return nil
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		return writeTable(w, pt)
	})
}

// p2pStatusTables is the networks table, and the table of the peers connected in them.
func p2pStatusTables(all []p2pNetworkStatus) (nets, peers table) {
	nets = newTable(len(all), "NETWORK", "PEER ID", "MODE", "REACHABILITY", "ADMISSION", "MEMBERS", "PEERS", "SHARES")
	peers = newTable(0, "NETWORK", "PEER", "NAME", "DIRECTION", "LATENCY", "ADDRESS")
	for _, s := range all {
		n := s.Network
		shares := make([]string, 0, len(n.GetShares()))
		for _, sh := range n.GetShares() {
			shares = append(shares, sh.GetRepo()+" ("+sh.GetAccess()+")")
		}
		nets.Add(n.GetId(), n.GetPeerId(), n.GetMode(), n.GetReachability(), n.GetAdmission(),
			fmt.Sprint(n.GetMembers()), fmt.Sprint(len(s.Peers)), records.Dash(strings.Join(shares, ", ")))
		for _, p := range s.Peers {
			lat := "-"
			if p.GetLatencyMs() > 0 {
				lat = fmt.Sprintf("%d ms", p.GetLatencyMs())
			}
			peers.Add(n.GetId(), p.GetPeerId(), records.Dash(p.GetName()), p.GetDirection(), lat, records.Dash(strings.Join(p.GetAddrs(), ", ")))
		}
	}
	return nets, peers
}
