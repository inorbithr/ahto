package cli

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/proto"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
)

// The guardian commands (atlas/rfc/0014, d4b). The guardians are the keys that sign a new
// guardian set, a rehearsal and the network's recovery. The commands call the running
// gateway as this node's owner over loopback, the way `ahto ui` signs in, so the gateway
// writes the log; `sign` also loads this node's key to sign with.

func p2pGuardianCommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:  "guardian",
		Usage: "the guardians that sign the network's recovery: list, set, rehearse, sign, cancel",
		Commands: []*ucli.Command{
			{
				Name: "list", Usage: "the guardians, the threshold, the last rehearsal and the open requests",
				Flags:  []ucli.Flag{listenFlag, outputFlag()},
				Action: p2pGuardianList,
			},
			{
				Name:      "set",
				Usage:     "ask for a new guardian set: each new key must sign the request, and k of the current guardians",
				ArgsUsage: "<key[=label]>...",
				Description: "A key is 64 hex digits of an Ed25519 key or a peer ID. The request opens for " +
					p2p.MaxQuorumAge.String() + "; `ahto p2p guardian sign` adds each signature.",
				Flags: []ucli.Flag{
					listenFlag,
					&ucli.IntFlag{Name: "k", Usage: "how many guardians must sign: more than half of the keys, and 2k - n above 1 (3 of 4 is the smallest set)", Required: true},
				},
				Action: p2pGuardianSet,
			},
			{
				Name: "rehearse", Usage: "ask the guardians to rehearse a recovery with a throwaway key; it changes nothing",
				Flags:  []ucli.Flag{listenFlag},
				Action: p2pGuardianRehearse,
			},
			{
				Name:      "sign",
				Usage:     "sign an open request with this node's key",
				ArgsUsage: "<request id>",
				Description: "Reads the request from the gateway, signs it with the node key of --network, " +
					"and submits the signature. --print only prints the signature in hex; --signature and --key " +
					"submit one made elsewhere. --payload gives the request's payload in hex, for a guardian " +
					"that cannot reach a gateway.",
				Flags: []ucli.Flag{
					network, listenFlag,
					&ucli.BoolFlag{Name: "print", Usage: "print the signature in hex and submit nothing"},
					&ucli.StringFlag{Name: "signature", Usage: "submit this signature (hex) instead of signing; needs --key"},
					&ucli.StringFlag{Name: "key", Usage: "the guardian's key (hex or peer ID) for --signature"},
					&ucli.StringFlag{Name: "payload", Usage: "the request's payload in hex, instead of reading it from the gateway"},
				},
				Action: p2pGuardianSign,
			},
			{
				Name: "cancel", Usage: "cancel an open request, which frees its slot", ArgsUsage: "<request id>",
				Flags:  []ucli.Flag{listenFlag},
				Action: p2pGuardianCancel,
			},
		},
	}
}

// gwSession is a signed-in owner session at the running gateway.
type gwSession struct{ base, session string }

func openGateway(ctx context.Context, cmd *ucli.Command) (gwSession, error) {
	base, err := gatewayBase(ctx, cmd)
	if err != nil {
		return gwSession{}, err
	}
	session, err := ownerSession(ctx, base)
	return gwSession{base, session}, err
}

func (g gwSession) call(ctx context.Context, method, path string, in, out proto.Message) error {
	_, err := callProto(ctx, method, g.base+path, g.session, in, out)
	return err
}

func (g gwSession) list(ctx context.Context) (*identityv1.ListGuardiansResponse, error) {
	var res identityv1.ListGuardiansResponse
	return &res, g.call(ctx, http.MethodGet, "/v1/identity/guardians", nil, &res)
}

func p2pGuardianList(ctx context.Context, cmd *ucli.Command) error {
	gw, err := openGateway(ctx, cmd)
	if err != nil {
		return err
	}
	l, err := gw.list(ctx)
	if err != nil {
		return err
	}
	type guardianRow struct {
		Fingerprint string `json:"fingerprint"`
		Label       string `json:"label,omitempty"`
		LastSigned  string `json:"last_signed,omitempty"`
	}
	type requestRow struct {
		ID      string   `json:"id"`
		Kind    string   `json:"kind"`
		State   string   `json:"state"`
		Signers []string `json:"signers"`
		Needs   int32    `json:"needs"`
		Expires string   `json:"expires"`
		Payload []byte   `json:"payload"` // what a guardian signs; JSON shows it as base64
	}
	var gs []guardianRow
	gt := newTable(len(l.GetGuardians()), "GUARDIAN", "LABEL", "LAST SIGNED")
	for _, g := range l.GetGuardians() {
		r := guardianRow{Fingerprint: g.GetFingerprint(), Label: g.GetLabel()}
		if g.GetLastSignedAt() != nil {
			r.LastSigned = g.GetLastSignedAt().AsTime().UTC().Format(time.RFC3339)
		}
		gs = append(gs, r)
		gt.Add(r.Fingerprint, r.Label, cmp.Or(r.LastSigned, "never"))
	}
	var rs []requestRow
	rt := newTable(len(l.GetOpenRequests()), "REQUEST", "KIND", "STATE", "SIGNED", "EXPIRES")
	for _, q := range l.GetOpenRequests() {
		r := requestRow{
			ID: q.GetId(), Kind: kindText(q), State: stateText(q), Signers: q.GetSigners(), Needs: q.GetThreshold(),
			Expires: q.GetExpiresAt().AsTime().UTC().Format(time.RFC3339), Payload: q.GetPayload(),
		}
		rs = append(rs, r)
		rt.Add(r.ID, r.Kind, r.State, fmt.Sprintf("%d of %d", len(r.Signers), r.Needs), r.Expires)
	}
	rehearsal := "never"
	if l.GetLastRehearsalAt() != nil {
		rehearsal = l.GetLastRehearsalAt().AsTime().UTC().Format(time.RFC3339)
	}
	recovery, _ := recoveryState(l)
	if !textOutput(cmd) {
		doc := map[string]any{"threshold": l.GetThreshold(), "last_rehearsal": rehearsal, "recovery": recovery, "guardians": gs, "open_requests": rs}
		return printRecords(cmd, gs, doc, gt)
	}
	w := cmd.Writer
	if _, err := fmt.Fprintf(w, "threshold: %d of %d\nlast rehearsal: %s\nrecovery: %s\n\n", l.GetThreshold(), len(gs), rehearsal, recovery); err != nil {
		return err
	}
	if err := writeTable(w, gt); err != nil {
		return err
	}
	if len(rs) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	return writeTable(w, rt)
}

// recoveryState says whether the guardian set can recover the network (p2p.RecoveryReady):
// "ready", or the reason it cannot yet.
func recoveryState(l *identityv1.ListGuardiansResponse) (string, bool) {
	if err := p2p.RecoveryReady(len(l.GetGuardians()), int(l.GetThreshold()), l.GetLastRehearsalAt() != nil); err != nil {
		return err.Error(), false
	}
	return "ready", true
}

// recoveryPoll is how often waitRecovery asks the gateway; tests shorten it.
var recoveryPoll = 2 * time.Second

// waitRecovery asks the running gateway until the guardian set can recover the network,
// printing each new state. While the node is down or still starting it waits quietly.
func waitRecovery(ctx context.Context, cmd *ucli.Command) error {
	var gw gwSession
	last := ""
	tick := time.NewTicker(recoveryPoll)
	defer tick.Stop()
	for {
		if gw.session == "" {
			if g, err := openGateway(ctx, cmd); err == nil {
				gw = g
			}
		}
		if gw.session != "" {
			l, err := gw.list(ctx)
			if err != nil {
				gw = gwSession{} // sign in again on the next tick
			} else {
				state, ready := recoveryState(l)
				if state != last {
					if _, err := fmt.Fprintf(cmd.Writer, "recovery: %s\n", state); err != nil {
						return err
					}
					last = state
				}
				if ready {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func p2pGuardianSet(ctx context.Context, cmd *ucli.Command) error {
	var guardians []*identityv1.Guardian
	for _, a := range cmd.Args().Slice() {
		k, label, _ := strings.Cut(a, "=")
		key, err := parseGuardianKey(k)
		if err != nil {
			return err
		}
		guardians = append(guardians, &identityv1.Guardian{Label: label, KeyType: identityv1.KeyType_KEY_TYPE_ED25519, PublicKey: key})
	}
	if len(guardians) == 0 {
		return errors.New("guardian set: give the keys of the new guardians")
	}
	gw, err := openGateway(ctx, cmd)
	if err != nil {
		return err
	}
	var res identityv1.SetGuardiansResponse
	err = gw.call(ctx, http.MethodPost, "/v1/identity/guardians",
		&identityv1.SetGuardiansRequest{Guardians: guardians, Threshold: int32(min(cmd.Int("k"), 1<<20))}, &res) //nolint:gosec // bounded
	if err != nil {
		return err
	}
	return printRequest(cmd, res.GetRequest())
}

func p2pGuardianRehearse(ctx context.Context, cmd *ucli.Command) error {
	gw, err := openGateway(ctx, cmd)
	if err != nil {
		return err
	}
	var res identityv1.StartRecoveryRehearsalResponse
	if err := gw.call(ctx, http.MethodPost, "/v1/identity/guardians/rehearsal", &identityv1.StartRecoveryRehearsalRequest{}, &res); err != nil {
		return err
	}
	return printRequest(cmd, res.GetRequest())
}

func p2pGuardianCancel(ctx context.Context, cmd *ucli.Command) error {
	id, err := requestID(cmd)
	if err != nil {
		return err
	}
	gw, err := openGateway(ctx, cmd)
	if err != nil {
		return err
	}
	var res identityv1.CancelQuorumRequestResponse
	if err := gw.call(ctx, http.MethodPost, "/v1/identity/quorum/"+id+"/cancel", &identityv1.CancelQuorumRequestRequest{Id: id}, &res); err != nil {
		return err
	}
	return printRequest(cmd, res.GetRequest())
}

func p2pGuardianSign(ctx context.Context, cmd *ucli.Command) error {
	id, err := requestID(cmd)
	if err != nil {
		return err
	}
	var key, sig []byte
	if cmd.IsSet("signature") {
		if !cmd.IsSet("key") || cmd.Bool("print") {
			return errors.New("guardian sign: --signature needs --key and is not for --print")
		}
		if key, err = parseGuardianKey(cmd.String("key")); err != nil {
			return err
		}
		if sig, err = hex.DecodeString(cmd.String("signature")); err != nil || len(sig) != ed25519.SignatureSize {
			return errors.New("guardian sign: --signature is 128 hex digits")
		}
	} else {
		if key, sig, err = signRequest(ctx, cmd, id); err != nil {
			return err
		}
		if cmd.Bool("print") {
			_, err = fmt.Fprintln(cmd.Writer, hex.EncodeToString(sig))
			return err
		}
	}
	gw, err := openGateway(ctx, cmd)
	if err != nil {
		return err
	}
	var res identityv1.SignQuorumRequestResponse
	err = gw.call(ctx, http.MethodPost, "/v1/identity/quorum/"+id+"/sign",
		&identityv1.SignQuorumRequestRequest{Id: id, Fingerprint: hex.EncodeToString(p2p.TagEd25519(key)), Signature: sig}, &res)
	if err != nil {
		return err
	}
	return printRequest(cmd, res.GetRequest())
}

// signRequest signs request id with this node's key as the guardian of --network, and is
// that key's public half and the signature. The payload is --payload, else the open
// request's at the gateway.
func signRequest(ctx context.Context, cmd *ucli.Command, id string) (key, sig []byte, err error) {
	var payload []byte
	if cmd.IsSet("payload") {
		if payload, err = hex.DecodeString(cmd.String("payload")); err != nil {
			return nil, nil, errors.New("guardian sign: --payload is hex")
		}
	} else {
		gw, err := openGateway(ctx, cmd)
		if err != nil {
			return nil, nil, err
		}
		l, err := gw.list(ctx)
		if err != nil {
			return nil, nil, err
		}
		i := slices.IndexFunc(l.GetOpenRequests(), func(q *identityv1.QuorumRequest) bool { return q.GetId() == id })
		if i < 0 {
			return nil, nil, fmt.Errorf("guardian sign: no open request %s", id)
		}
		payload = l.GetOpenRequests()[i].GetPayload()
	}
	// The payload is what gets signed, so it must be request id, and the guardian sees the
	// set it vouches for before the key signs it.
	q, network, err := p2p.ParseQuorum(payload)
	if err != nil {
		return nil, nil, fmt.Errorf("guardian sign: %w", err)
	}
	if hex.EncodeToString(q.ID[:]) != id {
		return nil, nil, fmt.Errorf("guardian sign: the payload is request %x, not %s", q.ID, id)
	}
	if err = describeQuorum(cmd.ErrWriter, q, network); err != nil {
		return nil, nil, err
	}
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return nil, nil, err
	}
	pk, _, err := p2p.LoadKey(s.KeyPath(n), false)
	if err != nil {
		return nil, nil, err
	}
	nk, err := p2p.Ed25519(pk)
	if err != nil {
		return nil, nil, err
	}
	g, root, err := openGuardian(s, n, nk)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = root.Close() }()
	sig, err = g.SignQuorum(payload, time.Now())
	return nk[ed25519.SeedSize:], sig, err
}

// describeQuorum says what a guardian is about to sign: the request, its network, the
// threshold and every key it names, with its label.
func describeQuorum(w io.Writer, q p2p.Quorum, network string) error {
	kind := p2p.QuorumKindName(q.Kind)
	if q.Kind == p2p.KindRekey {
		// One tagged key, not a set: say it, and what it ends, before a guardian signs.
		_, err := fmt.Fprintf(w, "signing %s %x for network %q: the new CA key is ed25519:%s, expires %s\n"+
			"  it replaces the CA key in force, ends every delegation and every admin signing key, and voids every session opened before it completes\n",
			kind, q.ID, network, base64.StdEncoding.EncodeToString(q.Keys[1:]), time.Unix(q.Expires, 0).UTC().Format(time.RFC3339))
		return err
	}
	n := len(q.Keys) / ed25519.PublicKeySize
	_, err := fmt.Fprintf(w, "signing %s %x for network %q: %d of %d guardians, expires %s\n",
		kind, q.ID, network, q.K, n, time.Unix(q.Expires, 0).UTC().Format(time.RFC3339))
	for i := 0; err == nil && i < n; i++ {
		line := fmt.Sprintf("  %x", q.Keys[i*ed25519.PublicKeySize:(i+1)*ed25519.PublicKeySize])
		if i < len(q.Labels) && q.Labels[i] != "" {
			line += fmt.Sprintf(" %q", q.Labels[i]) // quoted: a payload from elsewhere is not yet checked as text
		}
		_, err = fmt.Fprintln(w, line)
	}
	return err
}

// requestID is the one argument, a request's id in 64 hex digits.
func requestID(cmd *ucli.Command) (string, error) {
	id := cmd.Args().First()
	if b, err := hex.DecodeString(id); err != nil || len(b) != 32 || cmd.Args().Len() != 1 {
		return "", errors.New("give the request's id, 64 hex digits (see `ahto p2p guardian list`)")
	}
	return id, nil
}

// parseGuardianKey is the raw Ed25519 key in s: 64 hex digits, or a peer ID.
func parseGuardianKey(s string) ([]byte, error) {
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return b, nil
	}
	if id, err := peer.Decode(s); err == nil {
		if k, ok := p2p.IDKey(id); ok {
			return []byte(k), nil
		}
	}
	return nil, fmt.Errorf("%q is not an Ed25519 key: give 64 hex digits or an ed25519 peer ID", s)
}

func kindText(q *identityv1.QuorumRequest) string {
	return strings.ToLower(strings.TrimPrefix(q.GetKind().String(), "KIND_"))
}

func stateText(q *identityv1.QuorumRequest) string {
	return strings.ToLower(strings.TrimPrefix(q.GetState().String(), "STATE_"))
}

// printRequest says what became of a request: its id, state and signatures.
func printRequest(cmd *ucli.Command, q *identityv1.QuorumRequest) error {
	w := cmd.Writer
	_, err := fmt.Fprintf(w, "request: %s\nkind: %s\nstate: %s\nsigned: %d of %d\nexpires: %s\n",
		q.GetId(), kindText(q), stateText(q), len(q.GetSigners()), q.GetThreshold(),
		q.GetExpiresAt().AsTime().UTC().Format(time.RFC3339))
	if err == nil && q.GetError() != "" {
		_, err = fmt.Fprintf(w, "error: %s\n", q.GetError())
	}
	return err
}
