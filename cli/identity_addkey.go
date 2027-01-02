package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// IdentityCommand returns the "identity" command group: what the owner does to the
// network's identity from the machine the gateway runs on.
func IdentityCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "identity",
		Category: "Gateway",
		Usage:    "add a device key, show each sign-in path's key, or join a remote gateway",
		Commands: []*ucli.Command{identityStatusCommand(), identityJoinCommand(), identityLoginCommand(), identitySessionCommand(), identityAdmitWorkloadCommand(), {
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
				"already a credential of anyone. The key fingerprint is printed; the code never is, so a pasted key " +
				"that was swapped for another cannot be \"confirmed\" by reading it back. Arguments are visible to other " +
				"users in `ps`: `--from <file>` (or `-` for stdin) reads `key`, `signature`, `nonce`, `code` and " +
				"`label` as `name: value` lines instead, and a flag overrides the line. The owner session this " +
				"opens is ended when the command ends. `--new-key <file>` is the way back in when the node key " +
				"was revoked: it makes an Ed25519 key file (never printed) and prints one block, `credential_id`, " +
				"`nonce` and `signature`, that an admin client (the terminal app, with its own key) passes to " +
				"AddCredential within five minutes; then set identity.owner_key_file to the file (docs/identity.md).",
			Flags: []ucli.Flag{listenFlag,
				&ucli.BoolFlag{Name: "begin", Usage: "print the challenge the app signs"},
				&ucli.BoolFlag{Name: "finish", Usage: "add the key the app made"},
				&ucli.StringFlag{Name: "new-key", Usage: "make an Ed25519 owner key file here (mode 0600) if it is missing, and print its credential id, a fresh nonce and its possession signature for an admin client to bind with AddCredential; sign in with it by setting identity.owner_key_file"},
				&ucli.StringFlag{Name: "from", Usage: "a file (`-` for stdin) of `name: value` lines for key, signature, nonce, code and label, so none shows in the process list"},
				&ucli.StringFlag{Name: "key", Usage: "the new key's id in hex: its type byte (01 Ed25519, 02 P-256, 03 ML-DSA-65), then the raw public key"},
				&ucli.StringFlag{Name: "signature", Usage: "the new key's possession signature in hex (P-256 as r||s, 64 bytes)"},
				&ucli.StringFlag{Name: "nonce", Usage: "the nonce `--begin` printed, in hex"},
				&ucli.StringFlag{Name: "code", Usage: "the code the app shows for this key (five hex characters, a dash, five more)"},
				&ucli.StringFlag{Name: "label", Usage: "a name for the credential, at most 64 bytes (not kept)"},
			},
			Action: identityAddKey,
		}, identityFirstKeyCommand()},
	}
}

func identityAddKey(ctx context.Context, cmd *ucli.Command) error {
	newKey := cmd.String("new-key")
	if newKey != "" && (cmd.Bool("begin") || cmd.Bool("finish")) || newKey == "" && cmd.Bool("begin") == cmd.Bool("finish") {
		return errors.New("identity add-key: give --begin or --finish, or --new-key <file> alone")
	}
	base, err := gatewayBase(ctx, cmd)
	if err != nil {
		return err
	}
	// Both steps are for the machine the gateway runs on, so a challenge is never taken from, and
	// a key never sent to, a gateway somewhere else.
	if addr, err := urlDialAddr(base); err != nil || !protocol.LoopbackAddr(addr) {
		return fmt.Errorf("identity add-key: the gateway at %s is not on this machine", base)
	}
	w := cmd.Writer
	if cmd.Bool("begin") || newKey != "" {
		var ch identityv1.CreateSignInChallengeResponse
		if err := postProto(ctx, base+"/v1/identity/signin/challenge", &identityv1.CreateSignInChallengeRequest{}, &ch); err != nil {
			return err
		}
		if newKey != "" {
			return printNewKey(w, newKey, &ch)
		}
		_, _ = fmt.Fprintf(w, "fingerprint: %s\nnonce: %s\nexpires: %s\nsign SHA-256(\"ahto-poc\" || fingerprint bytes || nonce || key id) with the new key, then run `ahto identity add-key --finish`\n",
			ch.GetNetworkFingerprint(), hex.EncodeToString(ch.GetNonce()), ch.GetExpiresAt().AsTime().Local().Format(time.TimeOnly))
		return nil
	}
	return identityAddKeyFinish(ctx, cmd, base)
}

// addKeyInputs reads --from (a file, or - for stdin) as `name: value` lines. A flag the
// caller also gave wins, so a file can hold the secrets and the flags the rest.
func addKeyInputs(cmd *ucli.Command) (func(name string) string, error) {
	vals := map[string]string{}
	if from := cmd.String("from"); from != "" {
		var b []byte
		var err error
		if from == "-" {
			b, err = io.ReadAll(io.LimitReader(cmd.Reader, 1<<16))
		} else {
			b, err = os.ReadFile(from)
		}
		if err != nil {
			return nil, fmt.Errorf("identity %s: --from: %w", cmd.Name, err)
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok {
				vals[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
		}
	}
	return func(name string) string {
		if v := cmd.String(name); v != "" {
			return v
		}
		return vals[name]
	}, nil
}

// newKey is a key made in an app, as the owner of this machine hands it to --finish.
type newKey struct{ key, sig, nonce []byte }

// newKeyOf reads the key, its signature and the nonce, prints the key's fingerprint, and
// refuses a code that is not the one of this key and nonce.
func newKeyOf(cmd *ucli.Command, in func(string) string) (k newKey, err error) {
	name := "identity " + cmd.Name
	if k.key, err = hex.DecodeString(in("key")); err != nil || len(k.key) < 2 {
		return k, errors.New(name + ": --key is the key id in hex: the type byte, then the raw public key")
	}
	if k.sig, err = hex.DecodeString(in("signature")); err != nil || len(k.sig) == 0 {
		return k, errors.New(name + ": --signature is the signature in hex")
	}
	if k.nonce, err = hex.DecodeString(in("nonce")); err != nil || len(k.nonce) == 0 {
		return k, errors.New(name + ": --nonce is the nonce --begin printed, in hex")
	}
	// The key's fingerprint is shown so the owner can compare it with the app. The code is never
	// printed, not even on a mismatch: whoever swapped the pasted key would read the code of the
	// swapped key and type it.
	fp := identity.KeyFingerprint(k.key)
	_, _ = fmt.Fprintf(cmd.Writer, "key: %s\n", fp)
	if !strings.EqualFold(strings.TrimSpace(in("code")), identity.AddKeyCode(k.nonce, k.key)) {
		return k, fmt.Errorf("%s: code does not match for key %s: it is not the key the app shows, or not this challenge; nothing was added", name, fp)
	}
	return k, nil
}

func identityAddKeyFinish(ctx context.Context, cmd *ucli.Command, base string) (err error) {
	in, err := addKeyInputs(cmd)
	if err != nil {
		return err
	}
	k, err := newKeyOf(cmd, in)
	if err != nil {
		return err
	}
	w, key, sig, nonce, fp := cmd.Writer, k.key, k.sig, k.nonce, identity.KeyFingerprint(k.key)
	// The same trust as `ahto ui`: the node key, read by this OS user, signs in over loopback,
	// fresh each time (AddCredential wants a sign-in from the last five minutes).
	session, err := ownerSession(ctx, base)
	if err != nil {
		return err
	}
	// The session was opened for this one add: end it when the command ends, ok or not.
	defer func() {
		if rerr := endSession(ctx, base, session); rerr != nil && err == nil {
			err = rerr
		}
	}()
	req := &identityv1.AddCredentialRequest{Nonce: nonce, Credential: &identityv1.NewCredential{
		Label: in("label"),
		Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{
			KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig,
		}},
	}}
	var res identityv1.AddCredentialResponse
	if _, err := callProto(ctx, http.MethodPost, base+"/v1/identity/credentials", session, req, &res); err != nil {
		// The log's refusal of a bound key is the one FAILED_PRECONDITION AddCredential gives.
		if se := (*identity.StatusError)(nil); errors.As(err, &se) && se.Code == "failed_precondition" {
			return fmt.Errorf("identity add-key: key %s is a credential already: %w", fp, err)
		}
		return fmt.Errorf("identity add-key: %w", err)
	}
	_, _ = fmt.Fprintf(w, "added: key %s is now a credential of %s\n", fp, res.GetCredential().GetPersonId())
	return nil
}

// endSession revokes the session secret on the gateway, by the id the gateway gives it.
func endSession(ctx context.Context, base, session string) error {
	var cur identityv1.GetSessionResponse
	if _, err := callProto(ctx, http.MethodGet, base+"/v1/identity/session", session, nil, &cur); err != nil {
		return fmt.Errorf("identity add-key: ending the owner session: %w", err)
	}
	var none identityv1.RevokeSessionResponse
	if _, err := callProto(ctx, http.MethodPost, base+"/v1/identity/sessions/revoke", session, &identityv1.RevokeSessionRequest{Id: cur.GetSession().GetId()}, &none); err != nil {
		return fmt.Errorf("identity add-key: ending the owner session: %w", err)
	}
	return nil
}

// printNewKey makes the key file at path when it is missing, signs the possession of that
// key over challenge ch (identity.SignPossession) and prints the block an admin client
// passes to AddCredential: credential_id (the type byte 01, then the public key, in hex),
// nonce and signature, plus the network fingerprint, the expiry and the file. The private key
// is never printed. A key file that exists is used as it is, so a rerun signs a fresh challenge.
func printNewKey(w io.Writer, path string, ch *identityv1.CreateSignInChallengeResponse) error {
	k, _, err := p2p.LoadEd25519(path, true)
	if err != nil {
		return fmt.Errorf("identity add-key: --new-key: %w", err)
	}
	key, sig, err := identity.SignPossession(k, ch.GetNetworkFingerprint(), ch.GetNonce())
	if err != nil {
		return fmt.Errorf("identity add-key: %w", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	_, _ = fmt.Fprintf(w, "credential_id: %s\nnonce: %s\nsignature: %s\nnetwork_fingerprint: %s\nexpires: %s\nowner_key_file: %s\n"+
		"bind it as the owner with AddCredential (device_key: key_type 1, public_key = credential_id without its first byte, this signature and nonce) within five minutes, then set identity.owner_key_file to the file\n",
		hex.EncodeToString(key), hex.EncodeToString(ch.GetNonce()), hex.EncodeToString(sig), ch.GetNetworkFingerprint(),
		ch.GetExpiresAt().AsTime().UTC().Format(time.RFC3339), abs)
	return nil
}
