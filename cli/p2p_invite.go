package cli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/codes"

	"google.golang.org/protobuf/types/known/timestamppb"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/invite"
	"github.com/inorbithr/ahto/src/settings"
)

// Node invites (atlas/rfc/0034, "Join"). An admin's `ahto p2p invite` prints one line that
// carries what a new node needs to find and trust the network: its id, the genesis entry
// with the CA key, and the bootstrap addresses, signed by the CA and valid for a while.
// The fingerprint goes over another channel. `ahto p2p join` checks both, adds the
// network to the saved settings file and makes the node's key for it; the admin then
// admits the peer ID it prints. An invite grants nothing by itself: until admit, the
// network's peers refuse the node.

func p2pInviteCommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:  "invite",
		Usage: "print an invite a new node joins the network with",
		Description: "Signed by the CA key, so it runs where the key is. The invite carries the network's id, " +
			"its genesis entry and its bootstrap addresses; send the fingerprint it prints over another channel. " +
			"Joining grants nothing until you admit the peer ID the node prints. For a network with a pre-shared key " +
			"the invite carries no key: the node prints a grant key, and `admit --grant <key>` prints the psk sealed to that node.",
		Flags: []ucli.Flag{
			network, caKeyFlag,
			&ucli.DurationFlag{Name: "ttl", Value: invite.TTL, Usage: "how long the invite is valid, at most 168h"},
			&ucli.StringSliceFlag{Name: "bootstrap", Usage: "a bootstrap multiaddr ending in /p2p/<id>; repeat for several (default: the network's bootstrap)"},
		},
		Action: p2pInvite,
	}
}

func p2pInvite(ctx context.Context, cmd *ucli.Command) error {
	res, err := createInvite(ctx, inviteParams{
		Network:   cmd.String("network"),
		CAKey:     cmd.String("ca-key"),
		TTL:       cmd.Duration("ttl"),
		TTLSet:    cmd.IsSet("ttl"),
		Bootstrap: cmd.StringSlice("bootstrap"),
	})
	if err != nil {
		return err
	}
	w := cmd.Root().Writer
	if _, err = fmt.Fprintf(w, `invite: %s
fingerprint: %s (send it apart from the invite, by another channel)
expires: %s
`, res.Invite, res.Fingerprint, res.Expires.Format(time.RFC3339)); err != nil {
		return err
	}
	if res.HostOnly {
		if _, err = fmt.Fprint(w, "warning: no address in this invite can be dialed from another host; give --bootstrap with an address the new node can reach, or set announce (docs/p2p.md)\n"); err != nil {
			return err
		}
	}
	hint := "ahto p2p admit <peer id> --network " + res.Network + " --name <label>"
	also := ""
	if res.NeedsPSK {
		hint += " --grant <grant key>"
		also = " and a grant key"
	}
	_, err = fmt.Fprintf(w, `
On the new node: ahto p2p join <invite> --fingerprint <fingerprint>
It prints its peer ID%s; then here: %s, and ahto p2p publish.
`, also, hint)
	return err
}

// inviteParams is what an invite is made from: the flags of `ahto p2p invite`, or the
// fields of P2PService.CreateInvite. TTL counts only when TTLSet is true; otherwise the default applies.
type inviteParams struct {
	Network, CAKey string
	TTL            time.Duration
	TTLSet         bool
	Bootstrap      []string
}

// inviteResult is a made invite. NeedsPSK says the network has a pre-shared key, which the invite never carries.
type inviteResult struct {
	Network, Invite, Fingerprint string
	NeedsPSK                     bool
	HostOnly                     bool // no address in it can be dialed from another host
	Expires                      time.Time
}

// createInvite signs an invite for a network with the CA key on this node. It is the one
// implementation behind the command and the service.
func createInvite(ctx context.Context, p inviteParams) (inviteResult, error) {
	s, n, err := networkByID(ctx, p.Network)
	if err != nil {
		return inviteResult{}, err
	}
	ttl := p.TTL
	if !p.TTLSet && ttl == 0 {
		ttl = invite.TTL
	}
	if ttl <= 0 || ttl > invite.MaxTTL {
		return inviteResult{}, fmt.Errorf("p2p: --ttl %s: give more than 0 and at most %s", ttl, invite.MaxTTL)
	}
	boot := p.Bootstrap
	if len(boot) == 0 {
		boot = n.Bootstrap
	}
	if n.PSKFile != "" {
		for _, b := range boot {
			if err := p2p.CheckTCPBootstrap(b); err != nil {
				return inviteResult{}, fmt.Errorf("p2p: --bootstrap: %w", err)
			}
		}
	}
	if len(boot) == 0 {
		return inviteResult{}, fmt.Errorf("p2p: network %s has no bootstrap peers; give --bootstrap <multiaddr>/p2p/<id>", n.ID)
	}
	keyPath := caKeyOr(p.CAKey, s, n)
	key, _, err := p2p.LoadKey(keyPath, false)
	if err != nil {
		return inviteResult{}, err
	}
	ca, err := p2p.PublicCA(key)
	if err != nil {
		return inviteResult{}, err
	}
	l, err := openLog(s.LogPath(n), n)
	if err != nil {
		return inviteResult{}, err
	}
	if l.Len() == 0 {
		return inviteResult{}, fmt.Errorf("p2p: network %s has no membership log yet; run `ahto p2p ca init` first", n.ID)
	}
	if l.CA() != ca {
		return inviteResult{}, fmt.Errorf("p2p: the log of network %s starts with CA %s, but the key at %s is %s", n.ID, l.CA(), keyPath, ca)
	}
	inv := invite.Invite{
		V:         invite.Version,
		ID:        p2p.NewInviteID(),
		Network:   n.ID,
		Genesis:   l.Since(0)[0],
		Bootstrap: boot,
		Expires:   time.Now().UTC().Add(ttl).Truncate(time.Second),
		NeedsPSK:  n.PSKFile != "",
	}
	msg, err := inv.Signed()
	if err != nil {
		return inviteResult{}, err
	}
	if inv.Sig, err = key.Sign(msg); err != nil {
		return inviteResult{}, err
	}
	text, err := inv.Encode()
	if err != nil {
		return inviteResult{}, err
	}
	return inviteResult{Network: n.ID, Invite: text, Fingerprint: l.Fingerprint(), NeedsPSK: inv.NeedsPSK, HostOnly: p2p.HostOnly(boot, s.AnnounceFor(n)), Expires: inv.Expires}, nil
}

func p2pJoinCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "join",
		Usage: "join a network from an invite, or finish a psk join with a grant",
		Description: "Checks the invite's signature and expiry and the network's fingerprint, adds the network and the " +
			"fingerprint to the saved settings file, writes the membership log's first entry and makes this node's key for it. " +
			"Run it again with the same invite (or a new one) after a crash to finish a half join. " +
			"It prints the peer ID for the admin to admit. For a network with a pre-shared key it also prints a grant key; " +
			"the admin's `admit --grant <key>` prints a grant, and `join --grant <grant>` writes the key. " +
			"Restart `ahto serve` to start the network. The argument may be the whole invite link " +
			"(ahto://join#... or https://ahto.dev/join#...), in quotes; the fingerprint in it is then used.",
		ArgsUsage: "<invite | invite link>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "fingerprint", Usage: "the network's fingerprint, from the admin, sent apart from the invite (needed with an invite, unless an invite link carries it)"},
			&ucli.StringFlag{Name: "grant", Usage: "the grant `admit --grant` printed: opens the pre-shared key for a network this node joined, and writes it"},
			&ucli.StringSliceFlag{Name: "p2p-listen", Usage: "this network's own listen multiaddr; repeat for several (needed in server mode when the node is in another network)"},
			&ucli.BoolFlag{Name: "move-announce", Usage: "move a global p2p.announce into the one network already saved, so a second can be added"},
		},
		Action: p2pJoin,
	}
}

func p2pJoin(ctx context.Context, cmd *ucli.Command) error {
	if cmd.String("grant") != "" {
		return p2pJoinGrant(ctx, cmd)
	}
	usage := errors.New("p2p: give the invite: ahto p2p join <invite> --fingerprint <fingerprint>, or ahto p2p join '<invite link>'")
	if cmd.Args().Len() != 1 {
		return usage
	}
	given, err := readInvite(cmd.Args().First(), cmd.String("fingerprint"))
	if err != nil {
		return err
	}
	if given.Fingerprint == "" {
		return usage
	}
	res, err := joinNetwork(ctx, joinParams{
		Invite:       given.Invite,
		Fingerprint:  given.Fingerprint,
		Listen:       cmd.StringSlice("p2p-listen"),
		MoveAnnounce: cmd.Bool("move-announce"),
	})
	if err != nil {
		return err
	}
	grantKey, grantHint, grantNext := "", "", ""
	next := "Restart ahto serve to start the network. Until the admin admits this node, its peers refuse it.\n"
	if res.GrantKey != "" {
		grantKey, grantHint, grantNext = "grant key: "+res.GrantKey+"\n", " and the grant key", " --grant "+res.GrantKey
		next = "This network has a pre-shared key. The admin's admit prints a grant; give it here: ahto p2p join --grant <grant>\n" +
			"Then restart ahto serve. Until the key is written and the admin admits this node, the network refuses it.\n"
	}
	if err := printFromLink(cmd.Root().Writer, given, cmd.String("fingerprint") != ""); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, `network: %s
fingerprint: %s
peer id: %s
%ssettings: %s

Send the peer ID%s%s to the network's admin: ahto p2p admit %s --network %s%s%s --name <label>, then ahto p2p publish.
%s`, res.Network, res.Fingerprint, res.PeerID, grantKey, res.Saved, withInvite(res.InviteID, " and the invite id"), grantHint, res.PeerID, res.Network, withInvite(res.InviteID, " --invite "+res.InviteID), grantNext, next)
	return err
}

// readInvite reads what a join was given, a bare invite or the link that holds one, for the
// command and the service.
func readInvite(text, fingerprint string) (invite.Given, error) {
	g, err := invite.ReadLink(text, fingerprint)
	if err != nil {
		return g, p2p.CodedReason(codes.InvalidArgument, ReasonInviteInvalid, err)
	}
	return g, nil
}

// printFromLink says which parts of an invite link a join used; nothing for a bare invite.
func printFromLink(w io.Writer, g invite.Given, apart bool) error {
	if !g.Link {
		return nil
	}
	used := "the invite; the fingerprint is the one given with --fingerprint"
	switch {
	case g.LinkFingerprint && apart:
		used = "the invite and the fingerprint (--fingerprint is the same)"
	case g.LinkFingerprint:
		used = "the invite and the fingerprint"
	}
	_, err := fmt.Fprintf(w, "from the link: %s\n", used)
	return err
}

// joinParams is what a join is made from: the arguments of `ahto p2p join`, or the fields
// of P2PService.JoinNetwork. A network with a pre-shared key needs nothing more here: the key
// arrives later, as a grant (finishJoin).
type joinParams struct {
	Invite, Fingerprint string
	Listen              []string
	MoveAnnounce        bool // move a lone global p2p.announce into the one network already saved
}

// joinResult is a finished join.
type joinResult struct {
	Network, Fingerprint, PeerID, Saved, InviteID string
	// MovedAnnounceTo is the network the global p2p.announce moved into, when it did.
	MovedAnnounceTo string
	// GrantKey is the key an admin's `admit --grant` seals the pre-shared key to; empty for a network without one.
	GrantKey string
}

// joinNetwork adds the network an invite names to the saved settings, with this node's key
// and the log's first entry. It is the one implementation behind the command and the
// service.
func joinNetwork(ctx context.Context, p joinParams) (joinResult, error) {
	inv, l, err := invite.Open(p.Invite, p.Fingerprint, time.Now())
	if err != nil {
		return joinResult{}, p2p.CodedReason(codes.InvalidArgument, ReasonInviteInvalid, err)
	}
	cfg, _ := config.FromContext[Settings](ctx)
	// The paths serve will use for the network: the same settings plus it, defaulted.
	s := cfg.P2P
	s.Networks = slices.Clone(s.Networks)
	have := slices.IndexFunc(s.Networks, func(n p2p.Network) bool { return n.ID == inv.Network })
	resume := have >= 0
	saved := "unchanged (the network was in it already; this finished the join)"
	moved := ""
	if !resume {
		pn := p2p.Network{ID: inv.Network, CA: inv.Genesis.Key, Fingerprint: l.Fingerprint()}
		if inv.NeedsPSK {
			pn.PSKFile = inv.Network + ".psk"
		}
		s.Networks = append(s.Networks, pn)
	}
	s.SetDefaults()
	if have < 0 {
		have = len(s.Networks) - 1
		resume = false
	}
	n := s.Networks[have]
	// A network the settings name with a log and a key is joined. One with none is a join
	// that stopped after the settings write (issue #362): finish it, under the same CA.
	if resume {
		if err := checkHalfJoin(s, n, inv, l); err != nil {
			return joinResult{}, p2p.CodedReason(codes.FailedPrecondition, ReasonJoinConflict, err)
		}
		// A half join from before the pin has no fingerprint saved: the invite's was just
		// checked, so save it (issue #383).
		if n.Fingerprint == "" {
			if saved, err = pinNetworkFingerprint(ctx, inv.Network, n.CA, l.Fingerprint()); err != nil {
				return joinResult{}, err
			}
			n.Fingerprint = l.Fingerprint()
		}
	}
	if !resume {
		entry := map[string]any{"id": inv.Network, "ca": inv.Genesis.Key, "fingerprint": l.Fingerprint(), "bootstrap": inv.Bootstrap}
		if inv.NeedsPSK {
			entry["psk_file"] = inv.Network + ".psk"
		}
		ls := p.Listen
		if len(ls) == 0 {
			if inv.NeedsPSK { // a psk works over TCP only: the default QUIC listener must not apply (issue #1583)
				ls, err = pskListen(ctx, s)
			} else { // a second network needs ports of its own, the same pick as CreateNetwork (issue #1651)
				ls, err = freeListenFor(ctx, false)
			}
			if err != nil {
				return joinResult{}, p2p.CodedReason(codes.FailedPrecondition, ReasonNoFreePort, err)
			}
		}
		if len(ls) > 0 {
			entry["listen"] = ls
		}
		move := &announceMove{Allow: p.MoveAnnounce}
		if saved, err = saveNetwork(ctx, entry, !cfg.P2P.Enabled, move); err != nil {
			return joinResult{}, err
		}
		moved = move.To
	}
	if err := invite.WriteGenesis(s.LogPath(n), l); err != nil {
		return joinResult{}, p2p.CodedReason(codes.Internal, ReasonJoinWriteFailed, err)
	}
	grantPub := ""
	if inv.NeedsPSK {
		// Made before the node key, so a rerun after a crash finds the node key missing and
		// finishes the join, never a node key with no grant key.
		gk, err := loadGrantKey(grantKeyPath(s, n), true)
		if err != nil {
			return joinResult{}, p2p.CodedReason(codes.Internal, ReasonJoinWriteFailed, err)
		}
		grantPub = base64.RawURLEncoding.EncodeToString(gk.PublicKey().Bytes())
	}
	id, err := invite.NodeKey(s.KeyPath(n))
	if err != nil {
		return joinResult{}, p2p.CodedReason(codes.Internal, ReasonJoinWriteFailed, err)
	}
	return joinResult{Network: inv.Network, Fingerprint: l.Fingerprint(), PeerID: id.String(), Saved: saved, InviteID: inv.ID, GrantKey: grantPub, MovedAnnounceTo: moved}, nil
}

// pskListen is the own listen of a psk network that asked for none: TCP addresses only. It is
// the TCP part of p2p.listen when no other network shares those, else free ports.
func pskListen(ctx context.Context, s p2p.Settings) ([]string, error) {
	if s.Mode != p2p.ModeServer {
		return nil, nil
	}
	if ls, err := freeListenFor(ctx, true); err != nil || ls != nil {
		return ls, err
	}
	if ls := p2p.TCPOnly(s.Listen); len(ls) > 0 {
		return ls, nil
	}
	return s.FreeListen(true)
}

// checkHalfJoin says whether network n, which the settings already name, is a join that
// stopped before its log and key were written, and the invite finishes it: the invite's CA
// and genesis must be the ones the settings hold, and the node must lack the log or the
// key. A network with both is joined (issue #362).
func checkHalfJoin(s p2p.Settings, n p2p.Network, inv invite.Invite, l *p2p.Log) error {
	if n.CA != inv.Genesis.Key {
		return fmt.Errorf("p2p: network %s is in the settings with CA %s, but the invite names %s", inv.Network, n.CA, inv.Genesis.Key)
	}
	if n.Fingerprint != "" && n.Fingerprint != l.Fingerprint() {
		return fmt.Errorf("p2p: network %s is in the settings with fingerprint %s, but the invite's is %s", inv.Network, n.Fingerprint, l.Fingerprint())
	}
	held, err := p2p.ReadEntries(s.LogPath(n))
	if err != nil {
		return err
	}
	if _, err := os.Stat(s.KeyPath(n)); len(held) > 0 && err == nil {
		return fmt.Errorf("p2p: this node is in network %s already", inv.Network)
	}
	return nil
}

// saveNetwork appends a network to p2p.networks in the saved settings file, and with
// enable sets p2p.enabled, the way the settings service saves (src/settings). The file
// keeps its other keys; comments in it are not kept. It refuses when a config file sets
// p2p.networks, since the saved file would then hide those networks. It returns the
// file's path.
func saveNetwork(ctx context.Context, entry map[string]any, enable bool, move *announceMove) (string, error) {
	return editNetworks(ctx, "add the network", entry, enable, move, func(list []any) ([]any, error) {
		// A running gateway holds the networks it started with: one joined since is in the file only.
		for _, it := range list {
			if m, ok := it.(map[string]any); ok && m["id"] == entry["id"] {
				return nil, p2p.Coded(codes.AlreadyExists, fmt.Errorf("p2p: network %v is in the saved settings already; restart ahto serve to start it", entry["id"]))
			}
		}
		return append(list, entry), nil
	})
}

// forgetNetwork removes network id from p2p.networks in the saved settings file (an atomic
// rename, as saveNetwork), for LeaveNetwork. A network the file does not hold is an error: it
// is set in a config file, which the node must edit by hand.
func forgetNetwork(ctx context.Context, id string) error {
	_, err := editNetworks(ctx, "remove the network", map[string]any{"id": id}, false, nil, func(list []any) ([]any, error) {
		next := slices.DeleteFunc(slices.Clone(list), func(it any) bool {
			m, ok := it.(map[string]any)
			return ok && m["id"] == id
		})
		if len(next) == len(list) {
			return nil, p2p.Coded(codes.FailedPrecondition, fmt.Errorf("p2p: network %s is not in the saved settings file; remove it from the config by hand", id))
		}
		return next, nil
	})
	return err
}

// p2pBootstrapCommand is `ahto p2p bootstrap add|remove`: setBootstrap, the one body of this
// command and of the SetNetworkBootstrap call.
func p2pBootstrapCommand(network ucli.Flag) *ucli.Command {
	sub := func(name, usage string) *ucli.Command {
		return &ucli.Command{
			Name:        name,
			Usage:       usage,
			Description: "Changes only that network's bootstrap in the saved settings file; the nodes dial it at start, so restart `ahto serve` after.",
			ArgsUsage:   "<multiaddr>...",
			Flags:       []ucli.Flag{network},
			Action: func(ctx context.Context, cmd *ucli.Command) error {
				id, addrs := cmd.String("network"), cmd.Args().Slice()
				if id == "" || len(addrs) == 0 {
					return fmt.Errorf("usage: ahto p2p bootstrap %s --network <id> <multiaddr>... (each ending in /p2p/<peer id>)", name)
				}
				var add, remove []string
				if name == "add" {
					add = addrs
				} else {
					remove = addrs
				}
				res, err := setBootstrap(ctx, id, add, remove)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.Root().Writer, "network: %s\nbootstrap: %s\nsettings: %s\nrestart ahto serve for the nodes to dial the new list\n", res.GetNetwork(), strings.Join(res.GetBootstrap(), " "), res.GetSettings())
				return err
			},
		}
	}
	return &ucli.Command{
		Name:     "bootstrap",
		Usage:    "add or remove a bootstrap peer of one saved network",
		Commands: []*ucli.Command{sub("add", "add bootstrap multiaddresses to a network"), sub("remove", "remove bootstrap multiaddresses from a network")},
	}
}

// setBootstrap adds and removes bootstrap peers of network id in the saved settings file, the
// one edit (editNetworks) of createNetwork and forgetNetwork: only that network's bootstrap
// changes. The network must be in the saved file. Its own peer ID is refused when its key is
// there. It answers the list the network has after the call.
func setBootstrap(ctx context.Context, id string, add, remove []string) (*p2pv1.SetNetworkBootstrapResponse, error) {
	var self peer.ID
	s := settingsWithSaved(ctx, id)
	if n, err := s.Network(id); err == nil {
		if _, pid, err := p2p.LoadKey(s.KeyPath(n), false); err == nil {
			self = pid
		}
	}
	todo, shown := "add these to the network's bootstrap", add
	switch {
	case len(remove) > 0 && len(add) > 0:
		todo = "remove " + strings.Join(remove, " ") + " from the network's bootstrap and add these"
	case len(remove) > 0:
		todo, shown = "remove these from the network's bootstrap", remove
	}
	var next []string
	saved, err := editNetworks(ctx, todo, map[string]any{"id": id, "bootstrap": shown}, false, nil, func(list []any) ([]any, error) {
		for _, it := range list {
			m, ok := it.(map[string]any)
			if !ok || m["id"] != id {
				continue
			}
			var cur []string
			if bs, _ := m["bootstrap"].([]any); bs != nil {
				for _, b := range bs {
					if str, ok := b.(string); ok {
						cur = append(cur, str)
					}
				}
			}
			var err error
			if next, err = p2p.ChangeBootstrap(cur, add, remove, self); err != nil {
				return nil, err
			}
			if len(next) == 0 {
				delete(m, "bootstrap")
			} else {
				m["bootstrap"] = slices.Clone(next)
			}
			return list, nil
		}
		return nil, p2p.Coded(codes.NotFound, fmt.Errorf("p2p: network %s is not in the saved settings file; set bootstrap in the config by hand", id))
	})
	if err != nil {
		return nil, err
	}
	return &p2pv1.SetNetworkBootstrapResponse{Network: id, Bootstrap: next, Settings: saved, RestartRequired: true}, nil
}

// pinNetworkFingerprint sets the fingerprint of network id, which the saved settings file
// already holds, so a half join that predates the pin gets one (issue #383).
func pinNetworkFingerprint(ctx context.Context, id, ca, fingerprint string) (string, error) {
	entry := map[string]any{"id": id, "ca": ca, "fingerprint": fingerprint}
	return editNetworks(ctx, "set the network's fingerprint", entry, false, nil, func(list []any) ([]any, error) {
		for _, it := range list {
			if m, ok := it.(map[string]any); ok && m["id"] == id {
				m["fingerprint"] = fingerprint
				return list, nil
			}
		}
		return nil, p2p.CodedReason(codes.FailedPrecondition, ReasonNetworkNotSaved, fmt.Errorf("p2p: network %s is not in the saved settings file; add fingerprint: %s to it by hand", id, fingerprint))
	})
}

// editNetworks is the shared edit of the saved settings file: apply changes the saved
// p2p.networks list. When a config file sets p2p.networks the edit is the person's to make:
// the error tells them todo ("add the network") and shows entry.
//
// The edit is read, change, write: settingsMu keeps two of them in one process (two
// gateway calls) from losing each other's network.
func editNetworks(ctx context.Context, todo string, entry map[string]any, enable bool, move *announceMove, apply func([]any) ([]any, error)) (string, error) {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	tracer, ok := config.FromContext[Tracer](ctx)
	if !ok || tracer.SavedFile == "" {
		return "", p2p.Coded(codes.FailedPrecondition, fmt.Errorf("p2p: no saved settings file; set %sSETTINGS_FILE, or %s in your config by hand", EnvPrefix, todo))
	}
	traced, err := tracer.Trace(ctx, nil)
	if err != nil {
		// The settings do not load as they stand: the saved file is the usual cause.
		return "", p2p.CodedReason(codes.FailedPrecondition, ReasonSettingsInvalid, err)
	}
	for _, t := range traced {
		if k := t.Key(); (k == "p2p.networks" || enable && k == "p2p.enabled") && t.Layer != "" && t.Layer != tracer.SavedFile {
			hint, err := config.Marshal(map[string]any{"p2p": map[string]any{"networks": []any{entry}}})
			if err != nil {
				return "", err
			}
			return "", p2p.Coded(codes.FailedPrecondition, fmt.Errorf("p2p: %s is set in %s; %s there by hand:\n%s", k, t.Layer, todo, hint))
		}
	}
	old, err := os.ReadFile(tracer.SavedFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", p2p.Coded(codes.Internal, err)
	}
	existed := err == nil
	var tree map[string]any
	if err := config.LoadDocument(old, &tree); err != nil {
		return "", p2p.Coded(codes.FailedPrecondition, fmt.Errorf("p2p: the saved file does not read: %w", err))
	}
	var list []any
	if p, ok := tree["p2p"].(map[string]any); ok {
		list, _ = p["networks"].([]any)
	}
	before := len(list)
	list, err = apply(list)
	if err != nil {
		return "", err
	}
	values := map[string]any{"p2p.networks": list}
	var reset []string
	if len(list) > before {
		if reset, err = moveAnnounceInto(tree, list, before, move); err != nil {
			return "", err
		}
	}
	if enable {
		values["p2p.enabled"] = true
	} else if len(list) == 0 {
		// The last network left (forgetNetwork): serve refuses p2p.enabled with no network.
		values["p2p.enabled"] = false
	}
	next, err := config.Edit(old, values, reset)
	if err != nil {
		return "", p2p.Coded(codes.Internal, err)
	}
	if _, err := tracer.Trace(ctx, next); err != nil {
		return "", p2p.CodedReason(codes.FailedPrecondition, ReasonSettingsInvalid, fmt.Errorf("p2p: the settings with network %s do not hold: %w", entry["id"], err))
	}
	if err := settings.WriteFile(tracer.SavedFile, next); err != nil {
		return "", p2p.Coded(codes.Internal, err)
	}
	if e, ok := config.FromContext[*settings.Edit](ctx); ok && e != nil { // a call of the running gateway: beginChange
		if e.Next == nil {
			e.Old, e.Existed = old, existed
		}
		e.Next = next
	}
	return tracer.SavedFile, nil
}

// announceMove is what a caller of saveNetwork says about a global p2p.announce: Allow lets
// it move into the one network already saved, and To is the id it moved into.
type announceMove struct {
	Allow bool
	To    string
}

// moveAnnounceInto handles a global p2p.announce in the saved file when a network was added
// (list is longer than before): with exactly one network there before, the announce moves into
// that network's own entry when move allows it, else the add is refused with settings_invalid
// and metadata can_move_announce=true; with more it is left for the settings check, which
// refuses it. It returns the keys to take out of the saved file.
func moveAnnounceInto(tree map[string]any, list []any, before int, move *announceMove) ([]string, error) {
	p, _ := tree["p2p"].(map[string]any)
	global, _ := p["announce"].([]any)
	if len(global) == 0 || before != 1 {
		return nil, nil
	}
	first, ok := list[0].(map[string]any)
	if !ok {
		return nil, nil
	}
	id := fmt.Sprint(first["id"])
	if move == nil || !move.Allow {
		return nil, p2p.CodedReasonMeta(codes.FailedPrecondition, ReasonSettingsInvalid, map[string]string{"can_move_announce": "true"},
			fmt.Errorf("p2p: p2p.announce is set, and with a second network each network sets its own announce; call again with move_announce to move it into network %s", id))
	}
	own, _ := first["announce"].([]any)
	for _, a := range global {
		if !slices.Contains(own, a) {
			own = append(own, a)
		}
	}
	first["announce"] = own
	move.To = id
	log.Info().Str("network", id).Int("announce", len(global)).Msg("p2p: moved the global announce into the network's own entry")
	return []string{"p2p.announce"}, nil
}

// settingsWithSaved is the running p2p settings plus network id when only the saved file
// names it: a gateway that joined the network after it started has it there alone. The paths
// are defaulted, as serve will see them at its next start.
func settingsWithSaved(ctx context.Context, id string) p2p.Settings {
	cfg, _ := config.FromContext[Settings](ctx)
	s := cfg.P2P
	if _, err := s.Network(id); err == nil {
		return s
	}
	tracer, ok := config.FromContext[Tracer](ctx)
	if !ok || tracer.SavedFile == "" {
		return s
	}
	data, err := os.ReadFile(tracer.SavedFile)
	if err != nil {
		return s
	}
	var doc struct {
		P2P struct {
			Networks []p2p.Network `yaml:"networks"`
		} `yaml:"p2p"`
	}
	if err := config.LoadDocument(data, &doc); err != nil {
		return s
	}
	s.Networks = slices.Clone(s.Networks)
	for _, n := range doc.P2P.Networks {
		if n.ID == id {
			s.Networks = append(s.Networks, n)
		}
	}
	s.SetDefaults()
	return s
}

// settingsMu serializes the edits of the saved settings file in this process.
var settingsMu sync.Mutex

// withInvite is text when the invite has an id (older invites have none, and cannot be spent).
func withInvite(id, text string) string {
	if id == "" {
		return ""
	}
	return text
}

// freeListenFor is listen addresses for one more network when the saved settings already hold
// one that listens on p2p.listen, else nil (the first network keeps the default). tcpOnly is for a psk network.
func freeListenFor(ctx context.Context, tcpOnly bool) ([]string, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	s := cfg.P2P
	if saved, ok, err := reloadSettings(ctx); ok && err == nil {
		s = saved.P2P
	}
	s.SetDefaults()
	if s.Mode != p2p.ModeServer || !slices.ContainsFunc(s.Networks, func(n p2p.Network) bool { return len(n.Listen) == 0 }) {
		return nil, nil
	}
	return freePorts(s, tcpOnly)
}

// freePorts is p2p.Settings.FreeListen, a variable so a test can make it fail.
var freePorts = p2p.Settings.FreeListen

// The ErrorInfo reasons of CreateNetwork and JoinNetwork (docs/p2p.md), with the gRPC code of each.
const (
	ReasonSettingsInvalid = "settings_invalid"  // FAILED_PRECONDITION: the settings with the new network do not load; the message names the field
	ReasonNetworkNotSaved = "network_not_saved" // FAILED_PRECONDITION: the saved file does not hold the network
	ReasonNetworkRequired = "network_required"  // INVALID_ARGUMENT: no network id
	ReasonNetworkInvalid  = "network_invalid"   // INVALID_ARGUMENT: the id is not a valid network name
	ReasonNoFreePort      = "no_free_port"      // FAILED_PRECONDITION: no free port for the network
	ReasonInviteInvalid   = "invite_invalid"    // INVALID_ARGUMENT: the invite does not read, verify or is expired
	ReasonJoinConflict    = "join_conflict"     // FAILED_PRECONDITION: the network is in the settings with another CA, fingerprint, or joined already
	ReasonJoinWriteFailed = "join_write_failed" // INTERNAL: the log or a key could not be written
)

// The reasons CreateNetwork gives when identity_authority was asked and not done.
const (
	ReasonAuthorityNeedsInvites = "needs_takes_invites"
	ReasonAuthorityExists       = "authority_exists:" // followed by the network id
	ReasonAuthorityRaced        = "authority_exists"  // FAILED_PRECONDITION: another create became the authority between the check and the save
)

// authorityBlocked is "" when no saved network is the identity authority, else the reason
// (authority_exists:<id>): authority.member may be set on one network only. The saved file
// and the running settings are both read.
func authorityBlocked(ctx context.Context) string {
	cfg, _ := config.FromContext[Settings](ctx)
	nets := cfg.P2P.Networks
	if saved, ok, err := reloadSettings(ctx); ok && err == nil {
		nets = append(slices.Clone(nets), saved.P2P.Networks...)
	}
	for _, n := range nets {
		if n.Authority.Member {
			return ReasonAuthorityExists + n.ID
		}
	}
	return ""
}

// networkLocks holds one mutex per network id, for the span that makes a network's files and
// saves it (createNetwork, `ahto p2p ca init`).
var networkLocks sync.Map

// lockNetwork locks network id and returns the unlock. It guards one process; a create in
// another process is caught by undoUnlessSaved.
func lockNetwork(id string) func() {
	m, _ := networkLocks.LoadOrStore(id, new(sync.Mutex))
	mu := m.(*sync.Mutex) //nolint:forcetypeassert // only this function stores
	mu.Lock()
	return mu.Unlock
}

// afterInitCA is called between the CA step and the save (nil outside tests).
var afterInitCA func()

// undoUnlessSaved removes what made created, unless the saved settings file (read directly,
// under settingsMu) names network id with this CA: a create that saved first owns those files.
// A saved file that cannot be read or parsed is not evidence the CA is unused, so the key and
// genesis stay (the owner's key rule): it logs a warning naming the paths and returns the
// sentence for the error. A file that reads cleanly and does not name the network is undone.
func undoUnlessSaved(ctx context.Context, made madeCA, id string) string {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	keep := func(why error) string {
		log.Warn().Err(why).Str("network", id).Str("ca_key", made.KeyPath).Str("log", made.LogPath).
			Msg("p2p: the saved settings cannot be read, so the CA key and the log of the failed create were kept")
		return fmt.Sprintf("the saved settings could not be read (%v), so the CA key %s and the log %s were kept", why, made.KeyPath, made.LogPath)
	}
	if tracer, ok := config.FromContext[Tracer](ctx); ok && tracer.SavedFile != "" {
		data, err := os.ReadFile(tracer.SavedFile)
		switch {
		case errors.Is(err, fs.ErrNotExist): // nothing saved: the CA is unused
		case err != nil:
			return keep(err)
		default:
			var doc struct {
				P2P struct {
					Networks []p2p.Network `yaml:"networks"`
				} `yaml:"p2p"`
			}
			if err := config.LoadDocument(data, &doc); err != nil {
				return keep(err)
			}
			for _, n := range doc.P2P.Networks {
				if n.ID == id && n.CA == made.CA {
					return ""
				}
			}
		}
	}
	made.Undo()
	return ""
}

// createdNetwork is a made network. Fingerprint is set for one that takes invites.
type createdNetwork struct {
	Network, PeerID, Saved, Fingerprint, MovedAnnounceTo string
	Authority                                            bool   // saved with authority.member and founded
	AuthorityWhy                                         string // why a requested authority was not made
}

// createParams is the input of createNetwork.
type createParams struct {
	ID           string
	Listen       []string
	TakesInvites bool // also make the CA key and the log's genesis, and save the ca line
	MoveAnnounce bool // move a lone global p2p.announce into the one network already saved
	Authority    bool // also make it the identity authority (authority.member and the founding log), when none is
}

// createNetwork adds a network to the saved settings and makes this node's key for it. By
// default it admits from a peer list (no CA); with TakesInvites it also makes the CA key and the
// membership log's genesis (initCA, the same as `ahto p2p ca init`) and saves the ca line. A
// failure at any step removes the CA key and log this call made. It is the one implementation
// behind `ahto p2p init --save` and the service.
func createNetwork(ctx context.Context, p createParams) (createdNetwork, error) {
	id := p.ID
	if id == "" {
		return createdNetwork{}, p2p.CodedReason(codes.InvalidArgument, ReasonNetworkRequired, errors.New("p2p: give the network id"))
	}
	cfg, _ := config.FromContext[Settings](ctx)
	if _, err := cfg.P2P.Network(id); err == nil {
		return createdNetwork{}, p2p.Coded(codes.AlreadyExists, fmt.Errorf("p2p: network %s exists already", id))
	}
	s, n, err := networkByID(ctx, id)
	if err != nil {
		return createdNetwork{}, p2p.CodedReason(codes.InvalidArgument, ReasonNetworkInvalid, err)
	}
	entry := map[string]any{"id": id}
	listen := p.Listen
	if len(listen) == 0 { // another network holds the default ports: pick free ones (issue #1583)
		var err error
		if listen, err = freeListenFor(ctx, false); err != nil {
			return createdNetwork{}, p2p.CodedReason(codes.FailedPrecondition, ReasonNoFreePort, err)
		}
	}
	if len(listen) > 0 {
		entry["listen"] = listen
	}
	// One create per id runs from the CA to the save: two at once would each make files and
	// one's undo would take the other's CA.
	defer lockNetwork(id)()
	// The key first: settings that name a network with no key must not be left behind.
	_, statErr := os.Stat(s.KeyPath(n))
	keyMade := statErr != nil
	_, pid, err := p2p.LoadKey(s.KeyPath(n), true)
	if err != nil {
		return createdNetwork{}, p2p.Coded(codes.Internal, err)
	}
	// What a failure after the node key tells: the key stays, and a retry reuses it.
	failed := func(err error) error {
		if keyMade {
			return fmt.Errorf("%w (the node key was kept and will be reused)", err)
		}
		return err
	}
	res := createdNetwork{Network: id, PeerID: pid.String()}
	undo := func() string { return "" }
	if p.TakesInvites {
		// The CA and the genesis, then the ca line with the settings check; the check is the
		// last step that can refuse, and a refusal removes what this call made.
		made, err := initCA(s, n, "", n.CA)
		if err != nil {
			return createdNetwork{}, failed(p2p.Coded(codes.Internal, err))
		}
		// The creator is the network's first member: its relays give a slot only to a live node
		// the log names. Before the founding, which admits the log's members.
		self, _, err := admitSelf(s, n, made.KeyPath, "")
		if err != nil {
			made.Undo()
			return createdNetwork{}, failed(p2p.Coded(codes.Internal, err))
		}
		made.Log = self.Log
		entry["ca"] = made.CA
		res.Fingerprint = made.Log.Fingerprint()
		if p.Authority {
			// Opt-in: the setting is the owner's, and one network at most may hold it.
			if res.AuthorityWhy = authorityBlocked(ctx); res.AuthorityWhy == "" {
				n.Authority.Member = true
				if err := foundNetworkMade(s, n, &made); err != nil {
					made.Undo()
					return createdNetwork{}, failed(p2p.Coded(codes.Internal, err))
				}
				entry["authority"] = map[string]any{"member": true}
				res.Authority = true
			}
		}
		if afterInitCA != nil {
			afterInitCA()
		}
		undo = func() string { return undoUnlessSaved(ctx, made, id) }
	} else if p.Authority {
		res.AuthorityWhy = ReasonAuthorityNeedsInvites
	}
	move := &announceMove{Allow: p.MoveAnnounce}
	if res.Saved, err = saveNetwork(ctx, entry, !cfg.P2P.Enabled, move); err != nil {
		// Two creates that both asked for the authority: the one that saved second fails the
		// settings check. It gets the same reason as the up-front check, not settings_invalid.
		if res.Authority && p2p.ReasonOf(err) == ReasonSettingsInvalid {
			if why := authorityBlocked(ctx); why != "" {
				err = p2p.CodedReason(codes.FailedPrecondition, ReasonAuthorityRaced, fmt.Errorf("p2p: network %s is the identity authority already; %s was not made one", strings.TrimPrefix(why, ReasonAuthorityExists), id))
			}
		}
		if kept := undo(); kept != "" {
			err = fmt.Errorf("%w (%s)", err, kept)
		}
		return createdNetwork{}, failed(err)
	}
	res.MovedAnnounceTo = move.To
	return res, nil
}

// beginChange notes the network files there are, before a call that changes the saved networks,
// and returns its undo for when the change does not start: the saved file as it was, and
// without the files the call made for network id (p2p.DirMark: never one that was there
// before, nor one outside p2p.dir). When the saved file cannot be put back (another writer
// changed it since) it may still name the network, so every file stays too.
func beginChange(ctx context.Context, e *settings.Edit) p2p.Undo {
	files := func(id string) (out []string) {
		cfg, ok, err := reloadSettings(ctx)
		if !ok || err != nil {
			return nil
		}
		n, err := cfg.P2P.Network(id)
		if err != nil {
			return nil
		}
		for _, f := range cfg.P2P.Files(n) {
			out = append(out, f.Path)
		}
		return append(out, cfg.P2P.LogPath(n)+".lock", grantKeyPath(cfg.P2P, n), cfg.P2P.AuthorityDir(n))
	}
	mark := p2p.MarkDir("") // unsure, so nothing is removed, unless the settings name the folder
	if cfg, ok, err := reloadSettings(ctx); ok && err == nil {
		mark = p2p.MarkDir(cfg.P2P.Dir)
	}
	return func(id string, reload func() error) error {
		made := files(id) // while the saved file still names the network
		if e.Next != nil {
			tracer, _ := config.FromContext[Tracer](ctx)
			settingsMu.Lock()
			err := e.PutBack(tracer.SavedFile)
			settingsMu.Unlock()
			if err != nil {
				return fmt.Errorf("the saved settings could not be put back: %w", err)
			}
		}
		if err := reload(); err != nil { // the file is right again: what is still down starts at the next reload or start
			log.Error().Err(err).Msg("p2p: the networks did not load again after a change was undone")
		}
		if err := mark.RemoveNew(made...); err != nil { // the change is undone all the same
			log.Warn().Err(err).Str("network", id).Msg("p2p: files of a change that was undone may stay in p2p.dir")
		}
		return nil
	}
}

// p2pOps is the network, invite and join the gateway serves on P2PService, over the same functions as
// the commands. ctx is the serve context, which holds the settings and the saved file.
func p2pOps(ctx context.Context, who *signIn) p2p.Ops {
	// Every call works on the settings as they are saved now: networks start, stop and are
	// left while the gateway runs, so the ones of the start are soon wrong. Settings that do
	// not load leave the start's; a call that saves is refused then (settings_invalid).
	now := func() context.Context {
		if cfg, ok, err := reloadSettings(ctx); ok && err == nil {
			return config.WithContext(ctx, cfg)
		}
		return ctx
	}
	// The four calls the P2P server can undo note what they save. It runs them one at a time.
	var change *settings.Edit
	saving := func() context.Context { return config.WithContext(now(), change) }
	return p2p.Ops{
		Begin: func() p2p.Undo {
			change = new(settings.Edit)
			return beginChange(ctx, change)
		},
		Saved: func(context.Context) (p2p.Settings, error) {
			cfg, ok, err := reloadSettings(ctx)
			if !ok {
				return p2p.Settings{}, errors.New("p2p: this command cannot reload its config")
			}
			return cfg.P2P, err
		},
		Forget: func(_ context.Context, id string) error { return forgetNetwork(saving(), id) },
		SetBootstrap: func(_ context.Context, r *p2pv1.SetNetworkBootstrapRequest) (*p2pv1.SetNetworkBootstrapResponse, error) {
			return setBootstrap(now(), r.GetNetwork(), r.GetAdd(), r.GetRemove())
		},
		OpenInvite: openInviteInfo,
		RevokedPath: func(id string) string {
			cfg, _ := config.FromContext[Settings](ctx)
			return cfg.P2P.RevokedPath(p2p.Network{ID: id})
		},
		Create: func(_ context.Context, r *p2pv1.CreateNetworkRequest) (*p2pv1.CreateNetworkResponse, error) {
			res, err := createNetwork(saving(), createParams{ID: r.GetNetwork(), Listen: r.GetListen(), TakesInvites: r.GetTakesInvites(), MoveAnnounce: r.GetMoveAnnounce(), Authority: r.GetIdentityAuthority()})
			if err != nil {
				return nil, err
			}
			return &p2pv1.CreateNetworkResponse{Network: res.Network, PeerId: res.PeerID, Settings: res.Saved, RestartRequired: true,
				TakesInvites: r.GetTakesInvites(), Fingerprint: res.Fingerprint, MovedAnnounceTo: res.MovedAnnounceTo,
				IdentityAuthority: res.Authority, IdentityAuthorityReason: res.AuthorityWhy}, nil
		},
		Invite: func(_ context.Context, r *p2pv1.CreateInviteRequest) (*p2pv1.CreateInviteResponse, error) {
			res, err := createInvite(now(), inviteParams{
				Network:   r.GetNetwork(),
				TTL:       time.Duration(r.GetTtlSeconds()) * time.Second,
				TTLSet:    r.GetTtlSeconds() != 0,
				Bootstrap: r.GetBootstrap(),
			})
			if err != nil {
				return nil, err
			}
			return &p2pv1.CreateInviteResponse{Network: res.Network, Invite: res.Invite, Fingerprint: res.Fingerprint, NeedsPsk: res.NeedsPSK, HostOnly: res.HostOnly, Expires: timestamppb.New(res.Expires)}, nil
		},
		Join: func(_ context.Context, r *p2pv1.JoinNetworkRequest) (*p2pv1.JoinNetworkResponse, error) {
			given, err := readInvite(r.GetInvite(), r.GetFingerprint())
			if err != nil {
				return nil, err
			}
			if given.Fingerprint == "" {
				return nil, p2p.Coded(codes.InvalidArgument, errors.New("invite and fingerprint are required"))
			}
			res, err := joinNetwork(saving(), joinParams{
				Invite: given.Invite, Fingerprint: given.Fingerprint, Listen: r.GetListen(), MoveAnnounce: r.GetMoveAnnounce(),
			})
			if err != nil {
				return nil, err
			}
			return &p2pv1.JoinNetworkResponse{Network: res.Network, Fingerprint: res.Fingerprint, PeerId: res.PeerID, InviteId: res.InviteID, Settings: res.Saved, RestartRequired: true, GrantKey: res.GrantKey, MovedAnnounceTo: res.MovedAnnounceTo}, nil
		},
		Admit: func(_ context.Context, r *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error) {
			return admitMember(now(), r)
		},
		Revoke: func(_ context.Context, network string, id peer.ID) (int64, error) {
			s, n, err := networkByID(now(), network)
			if err != nil {
				return 0, err
			}
			// Asked again under the log's lock, as RevokeMember asked before it: sign-in may have gone on meanwhile.
			check := func(crypto.PrivKey, p2p.Settings, p2p.Network, peer.ID) (func(p2p.Entry, string) (string, error), error) {
				if live, _ := who.snapshot().Admits(id); live && who.member().network == network {
					return nil, p2p.CodedReason(codes.FailedPrecondition, p2p.ReasonIdentityMember, errors.New("sign-in went on meanwhile and the identity log admits this peer: revoke it there"))
				}
				return nil, nil
			}
			res, err := signEntry(s, n, caKeyOr("", s, n), id, p2p.Entry{Action: p2p.ActRevoke}, check)
			return int64(res.Added.Index), err //nolint:gosec // a log index
		},
		Publish: func(c context.Context, r *p2pv1.PublishLogRequest) (*p2pv1.PublishLogResponse, error) {
			s, n, err := networkByID(now(), r.GetNetwork())
			if err != nil {
				return nil, err
			}
			res, err := publishLog(c, s, n, r.GetTo())
			out := &p2pv1.PublishLogResponse{LogEntries: int64(res.Len), Head: res.Head, Fingerprint: res.Fingerprint}
			for _, t := range res.Targets {
				pt := &p2pv1.PublishTarget{PeerId: t.ID.String(), Ok: t.Err == nil}
				if t.Err != nil {
					pt.Error = t.Err.Error()
				}
				out.Targets = append(out.Targets, pt)
			}
			if err != nil {
				return nil, err
			}
			return out, nil
		},
		Finish: func(_ context.Context, r *p2pv1.FinishJoinRequest) (*p2pv1.FinishJoinResponse, error) {
			id, path, err := finishJoin(saving(), r.GetGrant())
			if err != nil {
				return nil, err
			}
			return &p2pv1.FinishJoinResponse{Network: id, PskFile: path, RestartRequired: true}, nil
		},
	}
}

// admitMember is AdmitMember: the admit command's work, from the request's fields.
func admitMember(ctx context.Context, r *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error) {
	id, err := peer.Decode(r.GetPeerId())
	if err != nil {
		return nil, fmt.Errorf("p2p admit: peer id: %w", err)
	}
	s, n, err := networkByID(ctx, r.GetNetwork())
	if err != nil {
		return nil, err
	}
	e := p2p.Entry{Action: p2p.ActAdmit, Name: r.GetName(), Roles: r.GetRoles(), Invite: r.GetInviteId()}
	if r.GetExpires() != nil {
		e.Expires = r.GetExpires().AsTime()
	}
	var hook signHook
	var grant string
	if gk := strings.TrimSpace(r.GetGrantKey()); gk != "" {
		ttl := invite.TTL
		if r.GetGrantTtlSeconds() != 0 {
			ttl = time.Duration(r.GetGrantTtlSeconds()) * time.Second
		}
		hook = grantHookFor(gk, ttl, &grant)
	}
	res, err := signEntry(s, n, caKeyOr("", s, n), id, e, hook)
	if err != nil {
		return nil, err
	}
	out := &p2pv1.AdmitMemberResponse{
		Network: n.ID, PeerId: res.Added.Peer, EntryIndex: int64(res.Added.Index), Roles: res.Member.Roles,
		LogEntries: int64(res.Len), Grant: grant,
	}
	if !res.Member.Expires.IsZero() {
		out.Expires = timestamppb.New(res.Member.Expires)
	}
	if grant != "" {
		if g, err := decodeGrant(grant); err == nil {
			out.GrantExpires = timestamppb.New(time.Unix(g.Expires, 0).UTC())
		}
	}
	return out, nil
}

// openInviteInfo is invite.Open as the join protocol and CreateInvite use it: the invite's id,
// network and expiry, with the error of a bad signature, expiry or fingerprint. The expiry is
// returned with an error too, so the caller can tell an expired invite from a bad one.
func openInviteInfo(text, fingerprint string, now time.Time) (p2p.InviteInfo, error) {
	inv, _, err := invite.Open(text, fingerprint, now)
	return p2p.InviteInfo{ID: inv.ID, Network: inv.Network, Expires: inv.Expires, Bootstrap: inv.Bootstrap}, err
}
