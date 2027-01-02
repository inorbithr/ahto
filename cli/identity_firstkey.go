package cli

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/buildinfo"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// firstKeyCapability is what a program and a gateway with this command are known by.
const firstKeyCapability = "identity.first_key"

func init() { buildinfo.Declare(firstKeyCapability) }

func identityFirstKeyCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "first-key",
		Usage: "turn sign-in on with a person's own key as the first, while the gateway runs",
		Description: "For a network of this node that takes invites and has no sign-in yet (RFC 0059). `--begin` prints the " +
			"network, the node's peer id, the membership log's fingerprint, a nonce that lives five minutes and works " +
			"once, and the state: none, waiting (a start that did not finish; the keys in it are named) or on. An app " +
			"signs the text of six lines with the person's key and shows the key's fingerprint and a code. " +
			"`--finish --from <file>` takes `key`, `signature`, `nonce` and `code` as `name: value` lines (`-` for stdin), " +
			"adds this node's own signature and turns sign-in on: from then on every call needs a session. " +
			"`--discard` sets a start that did not finish aside, for a key that is gone. It runs where the gateway " +
			"and its key are (also `docker exec` into a container).",
		Flags: []ucli.Flag{listenFlag,
			&ucli.BoolFlag{Name: "begin", Usage: "print what the app signs, and how far the network is"},
			&ucli.BoolFlag{Name: "finish", Usage: "turn sign-in on with the key the app made"},
			&ucli.BoolFlag{Name: "discard", Usage: "set the founding of a start that did not finish aside"},
			&ucli.StringFlag{Name: "network", Usage: "the network, when more than one here takes invites"},
			&ucli.StringFlag{Name: "from", Usage: "a file (`-` for stdin) of `name: value` lines for key, signature, nonce and code"},
			&ucli.StringFlag{Name: "key", Usage: "the new key's id in hex: its type byte, then the raw public key"},
			&ucli.StringFlag{Name: "signature", Usage: "the new key's signature of the text in hex (P-256 as r||s, 64 bytes)"},
			&ucli.StringFlag{Name: "nonce", Usage: "the nonce `--begin` printed, in hex"},
			&ucli.StringFlag{Name: "code", Usage: "the code the app shows for this key"},
		},
		Action: identityFirstKey,
	}
}

func identityFirstKey(ctx context.Context, cmd *ucli.Command) error {
	modes := 0
	for _, m := range []string{"begin", "finish", "discard"} {
		if cmd.Bool(m) {
			modes++
		}
	}
	if modes != 1 {
		return errors.New("identity first-key: give one of --begin, --finish and --discard")
	}
	base, err := gatewayBase(ctx, cmd)
	if err != nil {
		return err
	}
	if addr, err := urlDialAddr(base); err != nil || !protocol.LoopbackAddr(addr) {
		return fmt.Errorf("identity first-key: the gateway at %s is not on this machine", base)
	}
	return withP2PGateway(ctx, cmd, p2pv1.NewP2PServiceClient, func(ctx context.Context, c p2pv1.P2PServiceClient) error {
		switch {
		case cmd.Bool("begin"):
			return firstKeyBegin(ctx, cmd, c)
		case cmd.Bool("discard"):
			return firstKeyDiscard(ctx, cmd, c)
		}
		return firstKeyFinish(ctx, cmd, c)
	})
}

func keyFingerprints(keys [][]byte) string {
	fps := make([]string, len(keys))
	for i, k := range keys {
		fps[i] = identity.KeyFingerprint(k)
	}
	return strings.Join(fps, ", ")
}

func firstKeyBegin(ctx context.Context, cmd *ucli.Command, c p2pv1.P2PServiceClient) error {
	st, err := c.BeginFirstKey(ctx, &p2pv1.BeginFirstKeyRequest{Network: cmd.String("network")})
	if err != nil {
		return err
	}
	w := cmd.Writer
	_, _ = fmt.Fprintf(w, "network: %s\npeer: %s\nfingerprint: %s\nstate: %s\n", st.GetNetwork(), st.GetPeerId(), st.GetFingerprint(),
		strings.ToLower(strings.TrimPrefix(st.GetState().String(), "FIRST_KEY_STATE_")))
	if len(st.GetKeys()) > 0 {
		_, _ = fmt.Fprintf(w, "keys: %s\n", keyFingerprints(st.GetKeys()))
	}
	if len(st.GetNonce()) > 0 {
		_, _ = fmt.Fprintf(w, "nonce: %s\nexpires: %s\n", hex.EncodeToString(st.GetNonce()), st.GetExpiresAt().AsTime().UTC().Format(time.RFC3339))
	}
	return nil
}

// firstKeyHere is this machine's own part, read from its files as the OS user who runs the
// command: the text without nonce and key, and the node key that signs beside the person's.
func firstKeyHere(ctx context.Context, id string) (text identity.FirstKey, node ed25519.PrivateKey, err error) {
	s, n, _, err := newFirstKeys(ctx, nil).network(id)
	if err == nil {
		text, err = firstKeyText(s, n)
	}
	if err == nil {
		node, _, err = p2p.LoadEd25519(s.KeyPath(n), false)
	}
	if err != nil {
		return text, nil, fmt.Errorf("identity first-key: this machine's own part: %w", err)
	}
	return text, node, nil
}

func firstKeyFinish(ctx context.Context, cmd *ucli.Command, c p2pv1.P2PServiceClient) error {
	in, err := addKeyInputs(cmd)
	if err != nil {
		return err
	}
	k, err := newKeyOf(cmd, in)
	if err != nil {
		return err
	}
	text, node, err := firstKeyHere(ctx, cmd.String("network"))
	if err != nil {
		return err
	}
	text.Nonce, text.Key = k.nonce, k.key
	if !text.SignedBy(k.key, k.sig) {
		return fmt.Errorf("identity first-key: the signature is not one of key %s for network %s, this node, its log and this nonce; nothing was changed", identity.KeyFingerprint(k.key), text.Network)
	}
	res, err := c.FinishFirstKey(ctx, &p2pv1.FinishFirstKeyRequest{Nonce: k.nonce, Key: k.key, Signature: k.sig, NodeSignature: text.SignNode(node)})
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.Writer, "network: %s\nstate: on\nsign_in_fingerprint: %s\nkeys: %s\n", res.GetNetwork(), res.GetSignInFingerprint(), keyFingerprints(res.GetKeys()))
	return nil
}

func firstKeyDiscard(ctx context.Context, cmd *ucli.Command, c p2pv1.P2PServiceClient) error {
	st, err := c.BeginFirstKey(ctx, &p2pv1.BeginFirstKeyRequest{Network: cmd.String("network")})
	if err != nil {
		return err
	}
	if st.GetState() != p2pv1.FirstKeyState_FIRST_KEY_STATE_WAITING {
		return fmt.Errorf("identity first-key: no start waits in network %s; nothing was changed", st.GetNetwork())
	}
	here, node, err := firstKeyHere(ctx, st.GetNetwork())
	if err != nil {
		return err
	}
	text := identity.FirstKeyDiscard{Network: here.Network, Peer: here.Peer, Founding: st.GetFoundingSha256(), Nonce: st.GetNonce()}
	res, err := c.DiscardFirstKey(ctx, &p2pv1.DiscardFirstKeyRequest{Nonce: st.GetNonce(), NodeSignature: text.SignNode(node)})
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.Writer, "network: %s\nkeys: %s\nset_aside: %s\n", st.GetNetwork(), keyFingerprints(st.GetKeys()), res.GetSetAside())
	return nil
}
