package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"go.yaml.in/yaml/v4"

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
	Network   string    `json:"network"`
	Genesis   p2p.Entry `json:"genesis"`
	Bootstrap []string  `json:"bootstrap"`
	Expires   time.Time `json:"expires"`
	Sig       []byte    `json:"sig,omitempty"`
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
			"Joining grants nothing until you admit the peer ID the node prints.",
		Flags: []ucli.Flag{
			network, caKeyFlag,
			&ucli.DurationFlag{Name: "ttl", Value: inviteTTL, Usage: "how long the invite is valid, at most 168h"},
			&ucli.StringSliceFlag{Name: "bootstrap", Usage: "a bootstrap multiaddr ending in /p2p/<id>; repeat for several (default: the network's bootstrap)"},
		},
		Action: p2pInvite,
	}
}

func p2pInvite(ctx context.Context, cmd *ucli.Command) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	ttl := cmd.Duration("ttl")
	if ttl <= 0 || ttl > inviteMaxTTL {
		return fmt.Errorf("p2p: --ttl %s: give more than 0 and at most %s", ttl, inviteMaxTTL)
	}
	if n.PSKFile != "" {
		return fmt.Errorf("p2p: network %s uses a pre-shared key; an invite cannot carry it, so copy the psk file and the config by hand", n.ID)
	}
	boot := cmd.StringSlice("bootstrap")
	if len(boot) == 0 {
		boot = n.Bootstrap
	}
	if len(boot) == 0 {
		return fmt.Errorf("p2p: network %s has no bootstrap peers; give --bootstrap <multiaddr>/p2p/<id>", n.ID)
	}
	keyPath := caKeyPath(cmd, s, n)
	key, _, err := p2p.LoadKey(keyPath, false)
	if err != nil {
		return err
	}
	ca, err := p2p.PublicCA(key)
	if err != nil {
		return err
	}
	l, err := openLog(s.LogPath(n), n)
	if err != nil {
		return err
	}
	if l.Len() == 0 {
		return fmt.Errorf("p2p: network %s has no membership log yet; run `ahto p2p ca init` first", n.ID)
	}
	if l.CA() != ca {
		return fmt.Errorf("p2p: the log of network %s starts with CA %s, but the key at %s is %s", n.ID, l.CA(), keyPath, ca)
	}
	inv := nodeInvite{
		V:         inviteVersion,
		Network:   n.ID,
		Genesis:   l.Since(0)[0],
		Bootstrap: boot,
		Expires:   time.Now().UTC().Add(ttl).Truncate(time.Second),
	}
	msg, err := inv.signed()
	if err != nil {
		return err
	}
	if inv.Sig, err = key.Sign(msg); err != nil {
		return err
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, `invite: %s
fingerprint: %s (send it apart from the invite, by another channel)
expires: %s

On the new node: ahto p2p join <invite> --fingerprint <fingerprint>
It prints its peer ID; then here: ahto p2p admit <peer id> --network %s --name <label>, and ahto p2p publish.
`, base64.RawURLEncoding.EncodeToString(b), l.Fingerprint(), inv.Expires.Format(time.RFC3339), n.ID)
	return err
}

func p2pJoinCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "join",
		Usage: "join a network from an invite",
		Description: "Checks the invite's signature and expiry and the network's fingerprint, adds the network to " +
			"the saved settings file, writes the membership log's first entry and makes this node's key for it. " +
			"It prints the peer ID for the admin to admit. Restart `ahto serve` to start the network.",
		ArgsUsage: "<invite>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "fingerprint", Required: true, Usage: "the network's fingerprint, from the admin, sent apart from the invite"},
			&ucli.StringSliceFlag{Name: "p2p-listen", Usage: "this network's own listen multiaddr; repeat for several (needed in server mode when the node is in another network)"},
		},
		Action: p2pJoin,
	}
}

func p2pJoin(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New("p2p: give the invite: ahto p2p join <invite> --fingerprint <fingerprint>")
	}
	inv, l, err := openInvite(cmd.Args().First(), cmd.String("fingerprint"), time.Now())
	if err != nil {
		return err
	}
	cfg, _ := config.FromContext[Settings](ctx)
	if slices.ContainsFunc(cfg.P2P.Networks, func(n p2p.Network) bool { return n.ID == inv.Network }) {
		return fmt.Errorf("p2p: this node is in network %s already", inv.Network)
	}
	entry := map[string]any{"id": inv.Network, "ca": inv.Genesis.Key, "bootstrap": inv.Bootstrap}
	if ls := cmd.StringSlice("p2p-listen"); len(ls) > 0 {
		entry["listen"] = ls
	}
	saved, err := saveNetwork(ctx, entry, !cfg.P2P.Enabled)
	if err != nil {
		return err
	}
	// The paths serve will use for the new network: the same settings plus it, defaulted.
	s := cfg.P2P
	s.Networks = append(slices.Clone(s.Networks), p2p.Network{ID: inv.Network, CA: inv.Genesis.Key})
	s.SetDefaults()
	n := s.Networks[len(s.Networks)-1]
	if err := l.Save(s.LogPath(n)); err != nil {
		return err
	}
	_, id, err := p2p.LoadKey(s.KeyPath(n), true)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, `network: %s
fingerprint: %s
peer id: %s
settings: %s

Send the peer ID to the network's admin: ahto p2p admit %s --network %s --name <label>, then ahto p2p publish.
Restart ahto serve to start the network. Until the admin admits this node, its peers refuse it.
`, inv.Network, l.Fingerprint(), id, saved, id, inv.Network)
	return err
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
	tracer, ok := config.FromContext[Tracer](ctx)
	if !ok || tracer.SavedFile == "" {
		return "", errors.New("p2p: no saved settings file; set " + EnvPrefix + "SETTINGS_FILE, or add the network to your config by hand")
	}
	traced, err := tracer.Trace(ctx, nil)
	if err != nil {
		return "", err
	}
	for _, t := range traced {
		if k := t.Key(); (k == "p2p.networks" || enable && k == "p2p.enabled") && t.Layer != "" && t.Layer != tracer.SavedFile {
			hint, err := config.Marshal(map[string]any{"p2p": map[string]any{"networks": []any{entry}}})
			if err != nil {
				return "", err
			}
			return "", fmt.Errorf("p2p: %s is set in %s; add the network there by hand:\n%s", k, t.Layer, hint)
		}
	}
	old, err := os.ReadFile(tracer.SavedFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if len(bytes.TrimSpace(old)) == 0 {
		old = nil // an empty or blank file holds no document
	}
	var tree map[string]any
	if old != nil {
		if err := yaml.Load(old, &tree); err != nil {
			return "", fmt.Errorf("p2p: the saved file does not read: %w", err)
		}
	}
	var list []any
	if p, ok := tree["p2p"].(map[string]any); ok {
		list, _ = p["networks"].([]any)
	}
	values := map[string]any{"p2p.networks": append(list, entry)}
	if enable {
		values["p2p.enabled"] = true
	}
	next, err := config.Edit(old, values, nil)
	if err != nil {
		return "", err
	}
	if _, err := tracer.Trace(ctx, next); err != nil {
		return "", fmt.Errorf("p2p: the settings with network %s do not hold: %w", entry["id"], err)
	}
	return tracer.SavedFile, settings.WriteFile(tracer.SavedFile, next)
}
