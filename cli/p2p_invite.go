package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/libp2p/go-libp2p/core/peer"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/codes"

	"google.golang.org/protobuf/types/known/timestamppb"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/settings"
)

// Node invites (atlas/rfc/0034, "Join"). An admin's `ahto p2p invite` prints one line that
// carries what a new node needs to find and trust the network: its id, the genesis entry
// with the CA key, and the bootstrap addresses, signed by the CA and valid for a while.
// The fingerprint goes over another channel. `ahto p2p join` checks both, adds the
// network to the saved settings file and makes the node's key for it; the admin then
// admits the peer ID it prints. An invite grants nothing by itself: until admit, the
// network's peers refuse the node.

const (
	inviteVersion = 1
	// inviteDomain separates the CA's signature over an invite from its signatures over
	// log entries.
	inviteDomain = "ahto/p2p-invite/v1\n"
	inviteTTL    = 24 * time.Hour
	inviteMaxTTL = 7 * 24 * time.Hour
)

// nodeInvite is what `ahto p2p invite` prints, base64url JSON.
type nodeInvite struct {
	V         int       `json:"v"`
	ID        string    `json:"id,omitempty"` // random; `admit --invite` spends it in the log
	Network   string    `json:"network"`
	Genesis   p2p.Entry `json:"genesis"`
	Bootstrap []string  `json:"bootstrap"`
	Expires   time.Time `json:"expires"`
	// NeedsPSK says the network has a pre-shared key. The invite never carries it: the admin
	// wraps it to this node after admit (a grant, p2p_grant.go).
	NeedsPSK bool `json:"needs_psk,omitempty"`
	// LegacyPSK is only read, to refuse an invite of the earlier format that carried the key
	// sealed under a one-time code.
	LegacyPSK json.RawMessage `json:"psk,omitempty"`
	Sig       []byte          `json:"sig,omitempty"`
}

// signed is the text the CA signs: the domain, then the invite without its signature.
func (inv nodeInvite) signed() ([]byte, error) {
	inv.Sig = nil
	b, err := json.Marshal(inv)
	if err != nil {
		return nil, err
	}
	return append([]byte(inviteDomain), b...), nil
}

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
			&ucli.DurationFlag{Name: "ttl", Value: inviteTTL, Usage: "how long the invite is valid, at most 168h"},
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
		ttl = inviteTTL
	}
	if ttl <= 0 || ttl > inviteMaxTTL {
		return inviteResult{}, fmt.Errorf("p2p: --ttl %s: give more than 0 and at most %s", ttl, inviteMaxTTL)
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
	inv := nodeInvite{
		V:         inviteVersion,
		ID:        rand.Text(),
		Network:   n.ID,
		Genesis:   l.Since(0)[0],
		Bootstrap: boot,
		Expires:   time.Now().UTC().Add(ttl).Truncate(time.Second),
		NeedsPSK:  n.PSKFile != "",
	}
	msg, err := inv.signed()
	if err != nil {
		return inviteResult{}, err
	}
	if inv.Sig, err = key.Sign(msg); err != nil {
		return inviteResult{}, err
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return inviteResult{}, err
	}
	return inviteResult{Network: n.ID, Invite: base64.RawURLEncoding.EncodeToString(b), Fingerprint: l.Fingerprint(), NeedsPSK: inv.NeedsPSK, Expires: inv.Expires}, nil
}

func p2pJoinCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "join",
<<<<<<< Updated upstream
		Usage: "join a network from an invite, or finish a psk join with a grant",
		Description: "Checks the invite's signature and expiry and the network's fingerprint, adds the network and the " +
			"fingerprint to the saved settings file, writes the membership log's first entry and makes this node's key for it. " +
			"Run it again with the same invite (or a new one) after a crash to finish a half join. " +
			"It prints the peer ID for the admin to admit. For a network with a pre-shared key it also prints a grant key; " +
			"the admin's `admit --grant <key>` prints a grant, and `join --grant <grant>` writes the key. " +
			"Restart `ahto serve` to start the network.",
||||||| Stash base
		Usage: "join a network from an invite",
		Description: "Checks the invite's signature and expiry and the network's fingerprint, adds the network to " +
			"the saved settings file, writes the membership log's first entry and makes this node's key for it. " +
			"It prints the peer ID for the admin to admit. Restart `ahto serve` to start the network.",
=======
		Usage: "join a network from an invite",
		Description: "Checks the invite's signature and expiry and the network's fingerprint, adds the network and the " +
			"fingerprint to the saved settings file, writes the membership log's first entry and makes this node's key for it. " +
			"Run it again with the same invite (or a new one) after a crash to finish a half join. " +
			"It prints the peer ID for the admin to admit. Restart `ahto serve` to start the network.",
>>>>>>> Stashed changes
		ArgsUsage: "<invite>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "fingerprint", Usage: "the network's fingerprint, from the admin, sent apart from the invite (needed with an invite)"},
			&ucli.StringFlag{Name: "grant", Usage: "the grant `admit --grant` printed: opens the pre-shared key for a network this node joined, and writes it"},
			&ucli.StringSliceFlag{Name: "p2p-listen", Usage: "this network's own listen multiaddr; repeat for several (needed in server mode when the node is in another network)"},
		},
		Action: p2pJoin,
	}
}

func p2pJoin(ctx context.Context, cmd *ucli.Command) error {
	if cmd.String("grant") != "" {
		return p2pJoinGrant(ctx, cmd)
	}
	if cmd.Args().Len() != 1 || cmd.String("fingerprint") == "" {
		return errors.New("p2p: give the invite: ahto p2p join <invite> --fingerprint <fingerprint>")
	}
	res, err := joinNetwork(ctx, joinParams{
		Invite:      cmd.Args().First(),
		Fingerprint: cmd.String("fingerprint"),
		Listen:      cmd.StringSlice("p2p-listen"),
	})
	if err != nil {
		return err
	}
<<<<<<< Updated upstream
	grantKey, grantHint, grantNext := "", "", ""
	next := "Restart ahto serve to start the network. Until the admin admits this node, its peers refuse it.\n"
	if res.GrantKey != "" {
		grantKey, grantHint, grantNext = "grant key: "+res.GrantKey+"\n", " and the grant key", " --grant "+res.GrantKey
		next = "This network has a pre-shared key. The admin's admit prints a grant; give it here: ahto p2p join --grant <grant>\n" +
			"Then restart ahto serve. Until the key is written and the admin admits this node, the network refuses it.\n"
||||||| Stash base
	cfg, _ := config.FromContext[Settings](ctx)
	if slices.ContainsFunc(cfg.P2P.Networks, func(n p2p.Network) bool { return n.ID == inv.Network }) {
		return fmt.Errorf("p2p: this node is in network %s already", inv.Network)
	}
	var psk []byte
	if len(inv.PSK) > 0 {
		code, err := joinCode(cmd)
		if err != nil {
			return err
		}
		if psk, err = openPSK(inv.Network, code, inv.PSK); err != nil {
			return err
		}
	}
	entry := map[string]any{"id": inv.Network, "ca": inv.Genesis.Key, "bootstrap": inv.Bootstrap}
	if psk != nil {
		entry["psk_file"] = inv.Network + ".psk"
	}
	if ls := cmd.StringSlice("p2p-listen"); len(ls) > 0 {
		entry["listen"] = ls
	}
	// The paths serve will use for the new network: the same settings plus it, defaulted.
	s := cfg.P2P
	pn := p2p.Network{ID: inv.Network, CA: inv.Genesis.Key}
	if psk != nil {
		pn.PSKFile = inv.Network + ".psk"
	}
	s.Networks = append(slices.Clone(s.Networks), pn)
	s.SetDefaults()
	n := s.Networks[len(s.Networks)-1]
	if psk != nil {
		if err := writePSKFile(s.PSKPath(n), psk); err != nil {
			return err
		}
	}
	saved, err := saveNetwork(ctx, entry, !cfg.P2P.Enabled)
	if err != nil {
		if psk != nil {
			_ = os.Remove(s.PSKPath(n))
		}
		return err
	}
	if err := l.Save(s.LogPath(n)); err != nil {
		return err
	}
	_, id, err := p2p.LoadKey(s.KeyPath(n), true)
	if err != nil {
		return err
=======
	cfg, _ := config.FromContext[Settings](ctx)
	// The paths serve will use for the network: the same settings plus it, defaulted.
	s := cfg.P2P
	s.Networks = slices.Clone(s.Networks)
	have := slices.IndexFunc(s.Networks, func(n p2p.Network) bool { return n.ID == inv.Network })
	resume := have >= 0
	if !resume {
		pn := p2p.Network{ID: inv.Network, CA: inv.Genesis.Key, Fingerprint: l.Fingerprint()}
		if len(inv.PSK) > 0 {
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
			return err
		}
	}
	var psk []byte
	if len(inv.PSK) > 0 && (!resume || !pskPresent(s, n)) {
		code, err := joinCode(cmd)
		if err != nil {
			return err
		}
		if psk, err = openPSK(inv.Network, code, inv.PSK); err != nil {
			return err
		}
	}
	saved := "unchanged (the network was in it already; this finished the join)"
	if !resume {
		entry := map[string]any{"id": inv.Network, "ca": inv.Genesis.Key, "fingerprint": l.Fingerprint(), "bootstrap": inv.Bootstrap}
		if psk != nil {
			entry["psk_file"] = inv.Network + ".psk"
		}
		if ls := cmd.StringSlice("p2p-listen"); len(ls) > 0 {
			entry["listen"] = ls
		}
		if psk != nil {
			if err := writePSKFile(s.PSKPath(n), psk); err != nil {
				return err
			}
		}
		var err error
		if saved, err = saveNetwork(ctx, entry, !cfg.P2P.Enabled); err != nil {
			if psk != nil {
				_ = os.Remove(s.PSKPath(n))
			}
			return err
		}
	} else if psk != nil {
		if err := writePSKFile(s.PSKPath(n), psk); err != nil {
			return err
		}
	}
	// A log file with entries is kept: only a missing or empty one gets the genesis.
	if held, err := p2p.ReadEntries(s.LogPath(n)); err != nil {
		return err
	} else if len(held) == 0 {
		if err := l.Save(s.LogPath(n)); err != nil {
			return err
		}
	}
	_, id, err := p2p.LoadKey(s.KeyPath(n), true)
	if err != nil {
		return err
>>>>>>> Stashed changes
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, `network: %s
fingerprint: %s
peer id: %s
%ssettings: %s

Send the peer ID%s%s to the network's admin: ahto p2p admit %s --network %s%s%s --name <label>, then ahto p2p publish.
%s`, res.Network, res.Fingerprint, res.PeerID, grantKey, res.Saved, withInvite(res.InviteID, " and the invite id"), grantHint, res.PeerID, res.Network, withInvite(res.InviteID, " --invite "+res.InviteID), grantNext, next)
	return err
}

<<<<<<< Updated upstream
// joinParams is what a join is made from: the arguments of `ahto p2p join`, or the fields
// of P2PService.JoinNetwork. A network with a pre-shared key needs nothing more here: the key
// arrives later, as a grant (finishJoin).
type joinParams struct {
	Invite, Fingerprint string
	Listen              []string
}
||||||| Stash base
// joinCode reads the invite code from --code-file (a path, or - for stdin), else from
// --code or the environment.
// maxCodeRead caps what --code-file reads: the code is 22 characters.
const maxCodeRead = 4096
=======
// checkHalfJoin says whether network n, which the settings already name, is a join that
// stopped before its log and key were written, and the invite finishes it: the invite's CA
// and genesis must be the ones the settings hold, and the node must lack the log or the
// key. A network with both is joined (issue #362).
func checkHalfJoin(s p2p.Settings, n p2p.Network, inv nodeInvite, l *p2p.Log) error {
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

// pskPresent reports whether the network's psk file is on disk.
func pskPresent(s p2p.Settings, n p2p.Network) bool {
	_, err := os.Stat(s.PSKPath(n))
	return err == nil
}

// joinCode reads the invite code from --code-file (a path, or - for stdin), else from
// --code or the environment.
// maxCodeRead caps what --code-file reads: the code is 22 characters.
const maxCodeRead = 4096
>>>>>>> Stashed changes

// joinResult is a finished join.
type joinResult struct {
	Network, Fingerprint, PeerID, Saved, InviteID string
	// GrantKey is the key an admin's `admit --grant` seals the pre-shared key to; empty for a network without one.
	GrantKey string
}

// joinNetwork adds the network an invite names to the saved settings, with this node's key
// and the log's first entry. It is the one implementation behind the command and the
// service.
func joinNetwork(ctx context.Context, p joinParams) (joinResult, error) {
	inv, l, err := openInvite(p.Invite, p.Fingerprint, time.Now())
	if err != nil {
		return joinResult{}, err
	}
	cfg, _ := config.FromContext[Settings](ctx)
	// The paths serve will use for the network: the same settings plus it, defaulted.
	s := cfg.P2P
	s.Networks = slices.Clone(s.Networks)
	have := slices.IndexFunc(s.Networks, func(n p2p.Network) bool { return n.ID == inv.Network })
	resume := have >= 0
	saved := "unchanged (the network was in it already; this finished the join)"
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
			return joinResult{}, err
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
		if ls := p.Listen; len(ls) > 0 {
			entry["listen"] = ls
		}
		var err error
		if saved, err = saveNetwork(ctx, entry, !cfg.P2P.Enabled); err != nil {
			return joinResult{}, err
		}
	}
	// A log file with entries is kept: only a missing or empty one gets the genesis.
	if held, err := p2p.ReadEntries(s.LogPath(n)); err != nil {
		return joinResult{}, err
	} else if len(held) == 0 {
		if err := l.Save(s.LogPath(n)); err != nil {
			return joinResult{}, err
		}
	}
	grantPub := ""
	if inv.NeedsPSK {
		// Made before the node key, so a rerun after a crash finds the node key missing and
		// finishes the join, never a node key with no grant key.
		gk, err := loadGrantKey(grantKeyPath(s, n), true)
		if err != nil {
			return joinResult{}, err
		}
		grantPub = base64.RawURLEncoding.EncodeToString(gk.PublicKey().Bytes())
	}
	_, id, err := p2p.LoadKey(s.KeyPath(n), true)
	if err != nil {
		return joinResult{}, err
	}
	return joinResult{Network: inv.Network, Fingerprint: l.Fingerprint(), PeerID: id.String(), Saved: saved, InviteID: inv.ID, GrantKey: grantPub}, nil
}

// checkHalfJoin says whether network n, which the settings already name, is a join that
// stopped before its log and key were written, and the invite finishes it: the invite's CA
// and genesis must be the ones the settings hold, and the node must lack the log or the
// key. A network with both is joined (issue #362).
func checkHalfJoin(s p2p.Settings, n p2p.Network, inv nodeInvite, l *p2p.Log) error {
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

// openInvite decodes an invite and checks it: its version, the CA's signature, its expiry
// at now, and the fingerprint of the genesis it carries. It returns the one-entry log.
func openInvite(text, fingerprint string, now time.Time) (nodeInvite, *p2p.Log, error) {
	var inv nodeInvite
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return inv, nil, fmt.Errorf("p2p: the invite does not read: %w", err)
	}
	if err := json.Unmarshal(b, &inv); err != nil {
		return inv, nil, fmt.Errorf("p2p: the invite does not read: %w", err)
	}
	if len(inv.LegacyPSK) > 0 {
		return inv, nil, errors.New("p2p: this invite carries a pre-shared key sealed under a code, a format ahto no longer reads; " +
			"ask the admin for a new invite: the node joins with it, prints a grant key, and the admin's `admit --grant <key>` prints a grant for `ahto p2p join --grant <grant>`")
	}
	if inv.V != inviteVersion {
		return inv, nil, fmt.Errorf("p2p: invite version %d; this ahto reads %d", inv.V, inviteVersion)
	}
	ca, err := p2p.ParseCA(inv.Genesis.Key)
	if err != nil {
		return inv, nil, fmt.Errorf("p2p: the invite's CA: %w", err)
	}
	msg, err := inv.signed()
	if err != nil {
		return inv, nil, err
	}
	if !ed25519.Verify(ca, msg, inv.Sig) {
		return inv, nil, errors.New("p2p: the invite's signature does not verify; ask the admin for a new one")
	}
	if !now.Before(inv.Expires) {
		return inv, nil, fmt.Errorf("p2p: the invite expired at %s; ask the admin for a new one", inv.Expires.Format(time.RFC3339))
	}
	l := p2p.NewLog(inv.Network, ca)
	if _, err := l.Merge([]p2p.Entry{inv.Genesis}); err != nil {
		return inv, nil, fmt.Errorf("p2p: the invite's genesis: %w", err)
	}
	if got, want := l.Fingerprint(), strings.ToLower(strings.TrimSpace(fingerprint)); got != want {
		return inv, nil, fmt.Errorf("p2p: the network's fingerprint is %s, not %s; do not join, and check with the admin", got, want)
	}
	return inv, l, nil
}

// saveNetwork appends a network to p2p.networks in the saved settings file, and with
// enable sets p2p.enabled, the way the settings service saves (src/settings). The file
// keeps its other keys; comments in it are not kept. It refuses when a config file sets
// p2p.networks, since the saved file would then hide those networks. It returns the
// file's path.
func saveNetwork(ctx context.Context, entry map[string]any, enable bool) (string, error) {
	return editNetworks(ctx, entry, enable, func(list []any) ([]any, error) {
		// A running gateway holds the networks it started with: one joined since is in the file only.
		for _, it := range list {
			if m, ok := it.(map[string]any); ok && m["id"] == entry["id"] {
				return nil, p2p.Coded(codes.AlreadyExists, fmt.Errorf("p2p: network %v is in the saved settings already; restart ahto serve to start it", entry["id"]))
			}
		}
		return append(list, entry), nil
	})
}

// pinNetworkFingerprint sets the fingerprint of network id, which the saved settings file
// already holds, so a half join that predates the pin gets one (issue #383).
func pinNetworkFingerprint(ctx context.Context, id, ca, fingerprint string) (string, error) {
	entry := map[string]any{"id": id, "ca": ca, "fingerprint": fingerprint}
	return editNetworks(ctx, entry, false, func(list []any) ([]any, error) {
		for _, it := range list {
			if m, ok := it.(map[string]any); ok && m["id"] == id {
				m["fingerprint"] = fingerprint
				return list, nil
			}
		}
		return nil, fmt.Errorf("p2p: network %s is not in the saved settings file; add fingerprint: %s to it by hand", id, fingerprint)
	})
}

// editNetworks is the shared edit of the saved settings file: apply changes the saved
// p2p.networks list, and entry is what the by-hand hint shows when a config file sets
// p2p.networks.
//
// The edit is read, change, write: settingsMu keeps two of them in one process (two
// gateway calls) from losing each other's network.
func editNetworks(ctx context.Context, entry map[string]any, enable bool, apply func([]any) ([]any, error)) (string, error) {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	tracer, ok := config.FromContext[Tracer](ctx)
	if !ok || tracer.SavedFile == "" {
		return "", p2p.Coded(codes.FailedPrecondition, errors.New("p2p: no saved settings file; set "+EnvPrefix+"SETTINGS_FILE, or add the network to your config by hand"))
	}
	traced, err := tracer.Trace(ctx, nil)
	if err != nil {
		// The settings do not load as they stand: the saved file is the usual cause.
		return "", p2p.Coded(codes.FailedPrecondition, err)
	}
	for _, t := range traced {
		if k := t.Key(); (k == "p2p.networks" || enable && k == "p2p.enabled") && t.Layer != "" && t.Layer != tracer.SavedFile {
			hint, err := config.Marshal(map[string]any{"p2p": map[string]any{"networks": []any{entry}}})
			if err != nil {
				return "", err
			}
			return "", p2p.Coded(codes.FailedPrecondition, fmt.Errorf("p2p: %s is set in %s; add the network there by hand:\n%s", k, t.Layer, hint))
		}
	}
	old, err := os.ReadFile(tracer.SavedFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", p2p.Coded(codes.Internal, err)
	}
	var tree map[string]any
	if err := config.LoadDocument(old, &tree); err != nil {
		return "", p2p.Coded(codes.FailedPrecondition, fmt.Errorf("p2p: the saved file does not read: %w", err))
	}
	var list []any
	if p, ok := tree["p2p"].(map[string]any); ok {
		list, _ = p["networks"].([]any)
	}
	list, err = apply(list)
	if err != nil {
		return "", err
	}
	values := map[string]any{"p2p.networks": list}
	if enable {
		values["p2p.enabled"] = true
	}
	next, err := config.Edit(old, values, nil)
	if err != nil {
		return "", p2p.Coded(codes.Internal, err)
	}
	if _, err := tracer.Trace(ctx, next); err != nil {
		return "", fmt.Errorf("p2p: the settings with network %s do not hold: %w", entry["id"], err)
	}
	if err := settings.WriteFile(tracer.SavedFile, next); err != nil {
		return "", p2p.Coded(codes.Internal, err)
	}
	return tracer.SavedFile, nil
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

// createdNetwork is a made Personal network.
type createdNetwork struct{ Network, PeerID, Saved string }

// createNetwork adds a network that admits from a peer list (no CA) to the saved settings and
// makes this node's key for it. It is the one implementation behind `ahto p2p init --save`
// and the service.
func createNetwork(ctx context.Context, id string, listen []string) (createdNetwork, error) {
	if id == "" {
		return createdNetwork{}, errors.New("p2p: give the network id")
	}
	cfg, _ := config.FromContext[Settings](ctx)
	if _, err := cfg.P2P.Network(id); err == nil {
		return createdNetwork{}, p2p.Coded(codes.AlreadyExists, fmt.Errorf("p2p: network %s exists already", id))
	}
	s, n, err := networkByID(ctx, id)
	if err != nil {
		return createdNetwork{}, err
	}
	entry := map[string]any{"id": id}
	if len(listen) > 0 {
		entry["listen"] = listen
	}
	// The key first: settings that name a network with no key must not be left behind.
	_, pid, err := p2p.LoadKey(s.KeyPath(n), true)
	if err != nil {
		return createdNetwork{}, p2p.Coded(codes.Internal, err)
	}
	saved, err := saveNetwork(ctx, entry, !cfg.P2P.Enabled)
	if err != nil {
		return createdNetwork{}, err
	}
	return createdNetwork{Network: id, PeerID: pid.String(), Saved: saved}, nil
}

// p2pOps is the network, invite and join the gateway serves on P2PService, over the same functions as
// the commands. ctx is the serve context, which holds the settings and the saved file.
func p2pOps(ctx context.Context) p2p.Ops {
	return p2p.Ops{
		Create: func(_ context.Context, r *p2pv1.CreateNetworkRequest) (*p2pv1.CreateNetworkResponse, error) {
			res, err := createNetwork(ctx, r.GetNetwork(), r.GetListen())
			if err != nil {
				return nil, err
			}
			return &p2pv1.CreateNetworkResponse{Network: res.Network, PeerId: res.PeerID, Settings: res.Saved, RestartRequired: true}, nil
		},
		Invite: func(_ context.Context, r *p2pv1.CreateInviteRequest) (*p2pv1.CreateInviteResponse, error) {
			res, err := createInvite(ctx, inviteParams{
				Network:   r.GetNetwork(),
				TTL:       time.Duration(r.GetTtlSeconds()) * time.Second,
				TTLSet:    r.GetTtlSeconds() != 0,
				Bootstrap: r.GetBootstrap(),
			})
			if err != nil {
				return nil, err
			}
			return &p2pv1.CreateInviteResponse{Network: res.Network, Invite: res.Invite, Fingerprint: res.Fingerprint, NeedsPsk: res.NeedsPSK, Expires: timestamppb.New(res.Expires)}, nil
		},
		Join: func(_ context.Context, r *p2pv1.JoinNetworkRequest) (*p2pv1.JoinNetworkResponse, error) {
			res, err := joinNetwork(ctx, joinParams{
				Invite: r.GetInvite(), Fingerprint: r.GetFingerprint(), Listen: r.GetListen(),
			})
			if err != nil {
				return nil, err
			}
			return &p2pv1.JoinNetworkResponse{Network: res.Network, Fingerprint: res.Fingerprint, PeerId: res.PeerID, InviteId: res.InviteID, Settings: res.Saved, RestartRequired: true, GrantKey: res.GrantKey}, nil
		},
		Admit: func(_ context.Context, r *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error) {
			return admitMember(ctx, r)
		},
		Publish: func(c context.Context, r *p2pv1.PublishLogRequest) (*p2pv1.PublishLogResponse, error) {
			s, n, err := networkByID(ctx, r.GetNetwork())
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
			id, path, err := finishJoin(ctx, r.GetGrant())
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
		ttl := inviteTTL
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
