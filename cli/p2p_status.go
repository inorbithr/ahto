package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	ucli "github.com/urfave/cli/v3"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/records"
)

// p2pStatusCommand is `ahto p2p status`: what the running gateway says about each
// network, from the P2PService calls the web app makes.
func p2pStatusCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "status",
		Usage:       "show this node's networks, its peer ID in each, the peers connected and what it shares",
		Description: "Asks the running gateway (--listen, or protocol.listen). Prints that p2p is off when the gateway runs no network.",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "network", Usage: "show only this network (default: every network in p2p.networks)"},
			gatewayFlag(""),
			outputFlag(),
		},
		Action: p2pStatus,
	}
}

// p2pNetworkStatus is one network of the status: the node's own state and the peers
// connected, as the P2PService reports them.
type p2pNetworkStatus struct {
	Network *p2pv1.Network
	Self    *p2pv1.GetSelfResponse // json and jsonl only
	Peers   []*p2pv1.Peer
	Err     string // why this network's self or peers could not be read
}

func (s p2pNetworkStatus) MarshalJSON() ([]byte, error) {
	o := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}
	raw := func(m proto.Message) (json.RawMessage, error) { return o.Marshal(m) }
	out := struct {
		Network json.RawMessage   `json:"network"`
		Self    json.RawMessage   `json:"self"`
		Peers   []json.RawMessage `json:"peers"`
		Error   string            `json:"error,omitempty"`
	}{Peers: []json.RawMessage{}, Error: s.Err}
	var err error
	if out.Network, err = raw(s.Network); err != nil {
		return nil, err
	}
	if s.Self != nil {
		if out.Self, err = raw(s.Self); err != nil {
			return nil, err
		}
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

// errP2PNotServed is the hint added when a gateway answers `p2p status` with Unimplemented.
// The usual cause is that the gateway leaves P2PService out on purpose when it is public or
// has protocol.allow_remote and no sign-in (docs/p2p.md), as the container image does. It is
// only a likely cause: the catalog answers Unimplemented for any missing method (an older
// gateway, a protocol.rpcs.deny entry), so the original status is wrapped, not replaced.
var errP2PNotServed = errors.New("the peer probably does not serve the P2P status calls; usually the gateway has protocol.allow_remote (the container image sets it) or public set and no sign-in, so P2PService is left out, loopback callers included. Turn on sign-in (docs/identity.md), set protocol.admin_listen to a loopback address, or read membership with `ahto p2p network` (docs/p2p.md)")

// listP2PNetworks is ListNetworks with the hint added for Unimplemented. The original
// status stays wrapped, so errors.Is and status.FromError still see it; the CLI prints
// both texts.
func listP2PNetworks(ctx context.Context, c p2pv1.P2PServiceClient) ([]*p2pv1.Network, error) {
	list, err := c.ListNetworks(ctx, &p2pv1.ListNetworksRequest{})
	if status.Code(err) == codes.Unimplemented {
		return nil, fmt.Errorf("%w: %w", errP2PNotServed, err)
	}
	return list.GetNetworks(), err
}

func p2pStatus(ctx context.Context, cmd *ucli.Command) error {
	return withP2PGateway(ctx, cmd, p2pv1.NewP2PServiceClient, func(ctx context.Context, c p2pv1.P2PServiceClient) error {
		nets, err := listP2PNetworks(ctx, c)
		if err != nil {
			return err
		}
		if id := cmd.String("network"); id != "" {
			nets = slices.DeleteFunc(slices.Clone(nets), func(n *p2pv1.Network) bool { return n.GetId() != id })
			if len(nets) == 0 {
				return fmt.Errorf("p2p: this node does not run a network %q", id)
			}
		}
		w := cmd.Writer
		if len(nets) == 0 {
			if textOutput(cmd) {
				_, err := fmt.Fprintln(w, "p2p is off: this gateway runs no network. Set p2p.enabled and p2p.networks to turn it on (docs/p2p.md).")
				return err
			}
			return printRecords(cmd, []p2pNetworkStatus{}, nil, newTable(0, "NETWORK"))
		}
		// GetSelf only fills the json documents. A network whose calls fail is shown with
		// its error and the others still print; the command then fails.
		withSelf := !textOutput(cmd)
		all := make([]p2pNetworkStatus, 0, len(nets))
		var failed []string
		for _, n := range nets {
			st := p2pNetworkStatus{Network: n}
			peers, err := c.ListPeers(ctx, &p2pv1.ListPeersRequest{Network: n.GetId()})
			if err == nil && withSelf {
				st.Self, err = c.GetSelf(ctx, &p2pv1.GetSelfRequest{Network: n.GetId()})
			}
			if err != nil {
				st.Err = plain(err).Error()
				failed = append(failed, n.GetId())
				peers = nil // a failed network lists no peers, so the count and the table agree
			}
			st.Peers = peers.GetPeers()
			all = append(all, st)
		}
		nt, pt := p2pStatusTables(all)
		err = printP2PStatus(cmd, w, all, nt, pt)
		if err == nil && textOutput(cmd) && cmd.String("output") != "csv" {
			err = printAddressNotes(ctx, c, w, all)
			if err == nil {
				err = printAuthorityLine(ctx, cmd, w)
			}
		}
		if err == nil && len(failed) > 0 {
			err = fmt.Errorf("p2p: no status for network %s", strings.Join(failed, ", "))
		}
		return err
	})
}

func printP2PStatus(cmd *ucli.Command, w io.Writer, all []p2pNetworkStatus, nt, pt table) error {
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
}

// p2pStatusTables is the networks table, and the table of the peers connected in them.
func p2pStatusTables(all []p2pNetworkStatus) (nets, peers table) {
	header := []string{"NETWORK", "PEER ID", "MODE", "REACHABILITY", "ADMISSION", "MEMBERS", "PEERS", "SHARES"}
	failed := slices.ContainsFunc(all, func(s p2pNetworkStatus) bool { return s.Err != "" })
	if failed {
		header = append(header, "ERROR")
	}
	nets = newTable(len(all), header...)
	peers = newTable(0, "NETWORK", "PEER", "NAME", "DIRECTION", "LATENCY", "ADDRESS")
	for _, s := range all {
		n := s.Network
		shares := make([]string, 0, len(n.GetShares()))
		for _, sh := range n.GetShares() {
			shares = append(shares, sh.GetRepo()+" ("+sh.GetAccess()+")")
		}
		count := fmt.Sprint(len(s.Peers))
		if s.Err != "" {
			count = "-"
		}
		row := []string{n.GetId(), n.GetPeerId(), n.GetMode(), n.GetReachability(), n.GetAdmission(),
			fmt.Sprint(n.GetMembers()), count, records.Dash(strings.Join(shares, ", "))}
		if failed {
			row = append(row, records.Dash(flat(s.Err, 80)))
		}
		nets.Add(row...)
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

// printAddressNotes says what the tables leave out when a network cannot be reached from
// outside: this node advertises only private, loopback or link-local addresses, or a
// member has no address this node may dial. It asks GetSelf and ListMembers; a gateway
// that does not answer them (an older one) adds nothing.
func printAddressNotes(ctx context.Context, c p2pv1.P2PServiceClient, w io.Writer, all []p2pNetworkStatus) error {
	for _, s := range all {
		id := s.Network.GetId()
		if s.Err != "" {
			continue
		}
		if self, err := c.GetSelf(ctx, &p2pv1.GetSelfRequest{Network: id}); err == nil {
			if self.GetPrivateOnly() {
				if _, err := fmt.Fprintf(w, "\n%s: this node advertises only private addresses (%s); a peer outside its network cannot dial it. Set announce to an address they can reach (docs/p2p.md).\n",
					id, strings.Join(self.GetAddrs(), ", ")); err != nil {
					return err
				}
			}
			if line := relayLine(id, self); line != "" {
				if _, err := fmt.Fprintf(w, "\n%s\n", line); err != nil {
					return err
				}
			}
		}
		ms, err := c.ListMembers(ctx, &p2pv1.ListMembersRequest{Network: id})
		if err != nil {
			continue
		}
		for _, m := range ms.GetMembers() {
			if !m.GetNoDialableAddress() {
				continue
			}
			if _, err := fmt.Fprintf(w, "\n%s: member %s (%s) has no dialable address: it announces only private, loopback or link-local addresses. It must set announce, or dial this node.\n",
				id, records.Dash(m.GetName()), m.GetPeerId()); err != nil {
				return err
			}
		}
	}
	return nil
}

// relayLine says where a peer off the local network reaches this node through a relay, or that
// no relay holds a reservation for it. "" for a node that does not ask relays for one.
func relayLine(id string, self *p2pv1.GetSelfResponse) string {
	if !self.GetRelayClient() {
		return ""
	}
	if len(self.GetRelayAddresses()) == 0 {
		return id + ": no relay reservation: a peer off the local network cannot reach this node through a relay. See the gateway log for why a relay refused it (docs/p2p.md)."
	}
	return id + ": relay addresses: " + strings.Join(self.GetRelayAddresses(), ", ")
}

// printAuthorityLine says what a node outside authority.voters would otherwise leave
// unsaid: that it holds no lease and never will. The state comes from IdentityService; a
// gateway that does not answer it, or one with identity off, prints nothing.
func printAuthorityLine(ctx context.Context, cmd *ucli.Command, w io.Writer) error {
	notVoter := false
	// An error here (identity off, an older gateway) only means there is nothing to add.
	_ = withGateway(ctx, cmd, identityv1.NewIdentityServiceClient, func(ctx context.Context, c identityv1.IdentityServiceClient) error {
		st, err := c.GetAuthorityStatus(ctx, &identityv1.GetAuthorityStatusRequest{})
		notVoter = st.GetLeaseState() == identityv1.GetAuthorityStatusResponse_LEASE_STATE_NOT_VOTER
		return err
	})
	if !notVoter {
		return nil
	}
	_, err := fmt.Fprintln(w, "\nauthority: NOT_VOTER. This node is not in authority.voters, so it holds no lease and serves no remote calls; add its peer ID to authority.voters when the network is founded, or call a voter.")
	return err
}
