package cli

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// invitePSKTTL is the default life of an invite that carries a pre-shared key.
	invitePSKTTL = time.Hour
	// invitePSKDomain separates the key that seals a psk from every other use of the code.
	invitePSKDomain = "ahto/p2p-invite-psk/v1\n"
)

// nodeInvite is what `ahto p2p invite` prints, base64url JSON.
type nodeInvite struct {
	V         int       `json:"v"`
	ID        string    `json:"id,omitempty"` // random; `admit --invite` spends it in the log
	Network   string    `json:"network"`
	Genesis   p2p.Entry `json:"genesis"`
	Bootstrap []string  `json:"bootstrap"`
	Expires   time.Time `json:"expires"`
	// PSK is the network's pre-shared key sealed under the invite code (sealPSK). The code
	// travels apart from the invite, so the invite alone does not give the key away.
	PSK []byte `json:"psk,omitempty"`
	Sig []byte `json:"sig,omitempty"`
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
			"the invite carries the key sealed under a one-time code it prints; send the code apart from the invite and the fingerprint.",
		Flags: []ucli.Flag{
			network, caKeyFlag,
			&ucli.DurationFlag{Name: "ttl", Value: inviteTTL, Usage: "how long the invite is valid, at most 168h (1h by default for a psk network)"},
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
	joinHint := "ahto p2p join <invite> --fingerprint <fingerprint>"
	if res.Code != "" {
		joinHint += " --code-file <file>"
		if _, err = fmt.Fprintf(w, "code: %s (opens the pre-shared key in the invite; send it apart from the invite and the fingerprint)\n"+
			"The node gives the code with --code-file <file> (or - for stdin) or %sJOIN_CODE. --code also works but shows in ps and shell history.\n", res.Code, EnvPrefix); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(w, `
On the new node: %s
It prints its peer ID; then here: ahto p2p admit <peer id> --network %s --name <label>, and ahto p2p publish.
`, joinHint, res.Network)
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

// inviteResult is a made invite. Code is empty unless the network has a pre-shared key.
type inviteResult struct {
	Network, Invite, Fingerprint, Code string
	Expires                            time.Time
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
	if n.PSKFile != "" && !p.TTLSet {
		ttl = invitePSKTTL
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
	}
	var code string
	if n.PSKFile != "" {
		psk, err := p2p.LoadPSK(s.PSKPath(n))
		if err != nil {
			return inviteResult{}, err
		}
		if code, inv.PSK, err = sealPSK(n.ID, psk); err != nil {
			return inviteResult{}, err
		}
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
	return inviteResult{Network: n.ID, Invite: base64.RawURLEncoding.EncodeToString(b), Fingerprint: l.Fingerprint(), Code: code, Expires: inv.Expires}, nil
}

func p2pJoinCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "join",
		Usage: "join a network from an invite",
		Description: "Checks the invite's signature and expiry and the network's fingerprint, adds the network and the " +
			"fingerprint to the saved settings file, writes the membership log's first entry and makes this node's key for it. " +
			"Run it again with the same invite (or a new one) after a crash to finish a half join. " +
			"It prints the peer ID for the admin to admit. Restart `ahto serve` to start the network.",
		ArgsUsage: "<invite>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "code", Sources: ucli.EnvVars(EnvPrefix + "JOIN_CODE"), Usage: "the one-time code that opens the pre-shared key in the invite of a psk network, sent apart from the invite (shows in ps and shell history; prefer --code-file or " + EnvPrefix + "JOIN_CODE)"},
			&ucli.StringFlag{Name: "code-file", Usage: "read the one-time code from this file, or from stdin when it is - (wins over --code)"},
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
	res, err := joinNetwork(ctx, joinParams{
		Invite:      cmd.Args().First(),
		Fingerprint: cmd.String("fingerprint"),
		Listen:      cmd.StringSlice("p2p-listen"),
		Code:        func() (string, error) { return joinCode(cmd) },
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, `network: %s
fingerprint: %s
peer id: %s
settings: %s

Send the peer ID%s to the network's admin: ahto p2p admit %s --network %s%s --name <label>, then ahto p2p publish.
Restart ahto serve to start the network. Until the admin admits this node, its peers refuse it.
`, res.Network, res.Fingerprint, res.PeerID, res.Saved, withInvite(res.InviteID, " and the invite id"), res.PeerID, res.Network, withInvite(res.InviteID, " --invite "+res.InviteID))
	return err
}

// joinParams is what a join is made from: the arguments of `ahto p2p join`, or the fields
// of P2PService.JoinNetwork. Code is read only when the invite carries a pre-shared key.
type joinParams struct {
	Invite, Fingerprint string
	Listen              []string
	Code                func() (string, error)
}

// joinResult is a finished join.
type joinResult struct {
	Network, Fingerprint, PeerID, Saved, InviteID string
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
	var psk []byte
	if len(inv.PSK) > 0 && (!resume || !pskPresent(s, n)) {
		code, err := p.Code()
		if err != nil {
			return joinResult{}, err
		}
		if psk, err = openPSK(inv.Network, code, inv.PSK); err != nil {
			return joinResult{}, err
		}
	}
	if !resume {
		entry := map[string]any{"id": inv.Network, "ca": inv.Genesis.Key, "fingerprint": l.Fingerprint(), "bootstrap": inv.Bootstrap}
		if psk != nil {
			entry["psk_file"] = inv.Network + ".psk"
		}
		if ls := p.Listen; len(ls) > 0 {
			entry["listen"] = ls
		}
		if psk != nil {
			if err := writePSKFile(s.PSKPath(n), psk); err != nil {
				return joinResult{}, err
			}
		}
		var err error
		if saved, err = saveNetwork(ctx, entry, !cfg.P2P.Enabled); err != nil {
			if psk != nil {
				_ = os.Remove(s.PSKPath(n))
			}
			return joinResult{}, err
		}
	} else if psk != nil {
		if err := writePSKFile(s.PSKPath(n), psk); err != nil {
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
	_, id, err := p2p.LoadKey(s.KeyPath(n), true)
	if err != nil {
		return joinResult{}, err
	}
	return joinResult{Network: inv.Network, Fingerprint: l.Fingerprint(), PeerID: id.String(), Saved: saved, InviteID: inv.ID}, nil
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

// pskPresent reports whether the network's psk file is on disk.
func pskPresent(s p2p.Settings, n p2p.Network) bool {
	_, err := os.Stat(s.PSKPath(n))
	return err == nil
}

// joinCode reads the invite code from --code-file (a path, or - for stdin), else from
// --code or the environment.
// maxCodeRead caps what --code-file reads: the code is 22 characters.
const maxCodeRead = 4096

func joinCode(cmd *ucli.Command) (string, error) {
	f := cmd.String("code-file")
	if f == "" {
		return cmd.String("code"), nil
	}
	r := cmd.Root().Reader
	if f != "-" {
		file, err := os.Open(f)
		if err != nil {
			return "", fmt.Errorf("p2p: --code-file: %w", err)
		}
		defer func() { _ = file.Close() }()
		r = file
	}
	b, err := io.ReadAll(io.LimitReader(r, maxCodeRead+1))
	if err != nil {
		return "", fmt.Errorf("p2p: --code-file: %w", err)
	}
	if len(b) > maxCodeRead {
		return "", fmt.Errorf("p2p: --code-file: more than %d bytes; it holds the one-time code only", maxCodeRead)
	}
	return string(b), nil
}

// pskSealKey derives the key that seals a psk from the invite code. The code is 128 random
// bits, so one HKDF step is enough; the network id binds the seal to its network.
func pskSealKey(network, code string) ([]byte, error) {
	return hkdf.Key(sha256.New, []byte(code), nil, invitePSKDomain+network, 32)
}

// sealPSK seals the psk under a new random one-time code and returns the code and the
// sealed bytes (nonce then ciphertext). The psk is never written anywhere else.
func sealPSK(network string, psk []byte) (code string, sealed []byte, err error) {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // crypto/rand.Read never fails
	code = base64.RawURLEncoding.EncodeToString(raw)
	k, err := pskSealKey(network, code)
	if err != nil {
		return "", nil, err
	}
	blk, err := aes.NewCipher(k)
	if err != nil {
		return "", nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return "", nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce)
	return code, gcm.Seal(nonce, nonce, psk, []byte(network)), nil
}

// openPSK opens what sealPSK made. A wrong code, a changed invite and a short invite give
// the same error, which names neither the key nor the code.
func openPSK(network, code string, sealed []byte) ([]byte, error) {
	errBad := errors.New("p2p: the invite's pre-shared key does not open; give the --code the admin sent apart from the invite, or ask for a new invite")
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("p2p: this invite carries a pre-shared key; give --code-file (or - for stdin) or set " + EnvPrefix + "JOIN_CODE, the one-time code the admin sent apart from the invite")
	}
	k, err := pskSealKey(network, code)
	if err != nil {
		return nil, errBad
	}
	blk, err := aes.NewCipher(k)
	if err != nil {
		return nil, errBad
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil || len(sealed) < gcm.NonceSize() {
		return nil, errBad
	}
	psk, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], []byte(network))
	if err != nil || len(psk) != 32 {
		return nil, errBad
	}
	return psk, nil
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
			return &p2pv1.CreateInviteResponse{Network: res.Network, Invite: res.Invite, Fingerprint: res.Fingerprint, Code: res.Code, Expires: timestamppb.New(res.Expires)}, nil
		},
		Join: func(_ context.Context, r *p2pv1.JoinNetworkRequest) (*p2pv1.JoinNetworkResponse, error) {
			res, err := joinNetwork(ctx, joinParams{
				Invite: r.GetInvite(), Fingerprint: r.GetFingerprint(), Listen: r.GetListen(),
				Code: func() (string, error) { return r.GetCode(), nil },
			})
			if err != nil {
				return nil, err
			}
			return &p2pv1.JoinNetworkResponse{Network: res.Network, Fingerprint: res.Fingerprint, PeerId: res.PeerID, InviteId: res.InviteID, Settings: res.Saved, RestartRequired: true}, nil
		},
	}
}
