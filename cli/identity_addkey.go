package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
)

// IdentityCommand returns the "identity" command group: what the owner does to the
// network's identity from the machine the gateway runs on.
func IdentityCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "identity",
		Category: "Gateway",
		Usage:    "add a device key to this node's owner",
		Commands: []*ucli.Command{{
			Name:  "add-key",
			Usage: "add a device key, proved by the key, as a credential of this node's owner",
			Description: "Adds a key made in another app, such as the terminal app, so it signs in as the owner " +
				"with its own key (RFC 0047). Two steps. `--begin` prints the challenge: the network " +
				"fingerprint and a nonce that lives five minutes and works once. The app signs " +
				"SHA-256(\"ahto-poc\" || fingerprint bytes || nonce || key id) with the new key and shows " +
				"the key's fingerprint and a code. `--finish --key <hex> --signature <hex> --nonce <hex> " +
				"--code <code>` takes what the app made and the code the owner read on its screen: it adds the key " +
				"only when the code is the one this machine computes for that key and nonce. It signs in as " +
				"this node's owner over loopback with the node key, as `ahto ui` does, so it runs where the " +
				"gateway and its key are (also `docker exec` into a container). It refuses a key that is " +
				"already a credential of anyone. The key fingerprint and the code are printed; no secret is.",
			Flags: []ucli.Flag{listenFlag,
				&ucli.BoolFlag{Name: "begin", Usage: "print the challenge the app signs"},
				&ucli.BoolFlag{Name: "finish", Usage: "add the key the app made"},
				&ucli.StringFlag{Name: "key", Usage: "the new key's id in hex: its type byte (01 Ed25519, 02 P-256, 03 ML-DSA-65), then the raw public key"},
				&ucli.StringFlag{Name: "signature", Usage: "the new key's possession signature in hex (P-256 as r||s, 64 bytes)"},
				&ucli.StringFlag{Name: "nonce", Usage: "the nonce `--begin` printed, in hex"},
				&ucli.StringFlag{Name: "code", Usage: "the code the app shows for this key (five hex characters, a dash, five more)"},
				&ucli.StringFlag{Name: "label", Usage: "a name for the credential, at most 64 bytes (not kept)"},
			},
			Action: identityAddKey,
		}},
	}
}

func identityAddKey(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Bool("begin") == cmd.Bool("finish") {
		return errors.New("identity add-key: give --begin or --finish")
	}
	base, err := gatewayBase(ctx, cmd)
	if err != nil {
		return err
	}
	w := cmd.Writer
	if cmd.Bool("begin") {
		var ch identityv1.CreateSignInChallengeResponse
		if err := postProto(ctx, base+"/v1/identity/signin/challenge", &identityv1.CreateSignInChallengeRequest{}, &ch); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(w, "fingerprint: %s\nnonce: %s\nexpires: %s\nsign SHA-256(\"ahto-poc\" || fingerprint bytes || nonce || key id) with the new key, then run `ahto identity add-key --finish`\n",
			ch.GetNetworkFingerprint(), hex.EncodeToString(ch.GetNonce()), ch.GetExpiresAt().AsTime().Local().Format(time.TimeOnly))
		return nil
	}
	return identityAddKeyFinish(ctx, cmd, base)
}

func identityAddKeyFinish(ctx context.Context, cmd *ucli.Command, base string) error {
	key, err := hex.DecodeString(cmd.String("key"))
	if err != nil || len(key) < 2 {
		return errors.New("identity add-key: --key is the key id in hex: the type byte, then the raw public key")
	}
	sig, err := hex.DecodeString(cmd.String("signature"))
	if err != nil || len(sig) == 0 {
		return errors.New("identity add-key: --signature is the signature in hex")
	}
	nonce, err := hex.DecodeString(cmd.String("nonce"))
	if err != nil || len(nonce) == 0 {
		return errors.New("identity add-key: --nonce is the nonce --begin printed, in hex")
	}
	w := cmd.Writer
	fp, code := identity.KeyFingerprint(key), identity.AddKeyCode(nonce, key)
	_, _ = fmt.Fprintf(w, "key: %s\ncode: %s\n", fp, code)
	if !strings.EqualFold(strings.TrimSpace(cmd.String("code")), code) {
		return fmt.Errorf("identity add-key: the code is not %s: it is not the key the app shows, or not this challenge; nothing was added", code)
	}
	// The same trust as `ahto ui`: the node key, read by this OS user, signs in over loopback,
	// fresh each time (AddCredential wants a sign-in from the last five minutes).
	session, err := ownerSession(ctx, base)
	if err != nil {
		return err
	}
	req := &identityv1.AddCredentialRequest{Nonce: nonce, Credential: &identityv1.NewCredential{
		Label: cmd.String("label"),
		Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{
			KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig,
		}},
	}}
	var res identityv1.AddCredentialResponse
	if _, err := callProto(ctx, http.MethodPost, base+"/v1/identity/credentials", session, req, &res); err != nil {
		if strings.Contains(err.Error(), "bound already") {
			return fmt.Errorf("identity add-key: key %s is a credential already: %w", fp, err)
		}
		return fmt.Errorf("identity add-key: %w", err)
	}
	_, _ = fmt.Fprintf(w, "added: key %s is now a credential of %s\n", fp, res.GetCredential().GetPersonId())
	return nil
}
