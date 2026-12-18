package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// Flags of `ahto identity join` and `ahto identity login`, which sign in at a gateway on
// another machine with a device key kept in a file (a tester's, docs/identity.md).
var (
	remoteURLFlag  = &ucli.StringFlag{Name: "url", Usage: "the gateway's base URL, for example https://demo.example"}
	remoteKeyFlag  = &ucli.StringFlag{Name: "key", Usage: "the device key file (Ed25519, mode 0600)"}
	remotePeerFlag = &ucli.StringFlag{Name: "peer", Usage: "the gateway's peer id, to pin; without it join trusts the first challenge's audience and remembers it in <key>.peer (trust on first use, remembered), and login uses that file"}
	insecureFlag   = &ucli.BoolFlag{Name: "insecure-http", Usage: "allow plain http to another machine (a lab only: the invite and the session secret cross the network in clear)"}
)

// identityJoinCommand is `ahto identity join`: a person with an invite token makes a device key
// file, redeems the invite at a remote gateway and signs in, so a tester needs only this binary.
func identityJoinCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "join",
		Usage: "join a remote gateway with an invite token and a new device key, then sign in and print the session secret",
		Description: "Makes an Ed25519 device key file (mode 0600, never printed), redeems the invite over the gateway's REST\n" +
			"routes with proof that the key is yours, signs in with it and prints the session secret on stdout, for the\n" +
			"`ahto-session` header of REST and MCP calls. Everything else goes to stderr. It refuses a key file that\n" +
			"already exists unless --force is given (which deletes it and its <key>.peer). The gateway's peer id is kept in <key>.peer\n" +
			"(0600) and login signs in only at that gateway. The URL must be https unless it is this machine or --insecure-http is given. Sign in again later with `ahto identity login`. A browser passkey\n" +
			"gives a cookie, not a header secret (docs/identity.md#give-a-tester-a-key).",
		Flags: []ucli.Flag{remoteURLFlag, remoteKeyFlag, remotePeerFlag, insecureFlag,
			&ucli.StringFlag{Name: "invite", Usage: "the invite token the admin sent (shown once, works once)"},
			&ucli.BoolFlag{Name: "force", Usage: "delete the file at --key and its <key>.peer if they exist and make new ones (the old key is lost)"},
		},
		Action: identityJoin,
	}
}

// identityLoginCommand is `ahto identity login`: a new session for a key that already joined.
func identityLoginCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "login",
		Usage: "sign in at a remote gateway with a device key file and print the session secret",
		Description: "Signs in with a key that joined (`ahto identity join`) and prints the session secret on stdout; run it\n" +
			"again when the session ends. Everything else goes to stderr.",
		Flags: []ucli.Flag{remoteURLFlag, remoteKeyFlag, remotePeerFlag, insecureFlag,
			&ucli.BoolFlag{Name: "force", Usage: "trust the gateway as it answers now and replace the peer id stored in <key>.peer"}},
		Action: identityLogin,
	}
}

func identityJoin(ctx context.Context, cmd *ucli.Command) error {
	base, err := identity.GatewayBase(cmd.String("url"), cmd.Bool("insecure-http"))
	if err != nil {
		return fmt.Errorf("identity join: %w", err)
	}
	file, token := cmd.String("key"), strings.TrimSpace(cmd.String("invite"))
	if file == "" || token == "" {
		return errors.New("identity join: give --url, --invite and --key")
	}
	if _, err := os.Stat(file); err == nil {
		if !cmd.Bool("force") {
			return fmt.Errorf("identity join: %s exists; pass --force to replace it and its .peer file (the old key is lost) or use `ahto identity login`", file)
		}
		if err := os.Remove(file); err != nil {
			return fmt.Errorf("identity join: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("identity join: %w", err)
	}
	// A new key never inherits an old pin.
	if err := os.Remove(identity.PeerFile(file)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("identity join: %w", err)
	}
	k, _, err := p2p.LoadEd25519(file, true)
	if err != nil {
		return fmt.Errorf("identity join: %w", err)
	}
	pin := cmd.String("peer")
	audience, err := identity.JoinHTTP(ctx, base, k, token, pin)
	if err != nil {
		return fmt.Errorf("identity join: %w (the key file %s was made; nothing is bound to it unless the invite was accepted)", err, file)
	}
	if err := identity.StorePeer(file, audience); err != nil {
		return fmt.Errorf("identity join: joined, but the peer id was not kept: %w", err)
	}
	_, _ = fmt.Fprintf(cmd.ErrWriter, "joined %s with the key in %s; the gateway's peer id %s is kept in %s\n", base, file, audience, identity.PeerFile(file))
	return printSession(ctx, cmd, base, file, audience)
}

func identityLogin(ctx context.Context, cmd *ucli.Command) error {
	base, err := identity.GatewayBase(cmd.String("url"), cmd.Bool("insecure-http"))
	if err != nil {
		return fmt.Errorf("identity login: %w", err)
	}
	file := cmd.String("key")
	if file == "" {
		return errors.New("identity login: give --url and --key")
	}
	peer := cmd.String("peer")
	stored, have, err := identity.LoadPeer(file)
	if err != nil {
		return fmt.Errorf("identity login: %w", err)
	}
	switch {
	case peer != "":
	case have && !cmd.Bool("force"):
		peer = stored
	default:
		if !have {
			_, _ = fmt.Fprintf(cmd.ErrWriter, "no %s: asking the gateway for its peer id (trust on first use)\n", identity.PeerFile(file))
		}
		if peer, err = identity.AudienceHTTP(ctx, base); err != nil {
			return fmt.Errorf("identity login: %w", err)
		}
		if have && peer != stored {
			_, _ = fmt.Fprintf(cmd.ErrWriter, "--force: replaced the stored pin %s with %s\n", stored, peer)
			if err := os.Remove(identity.PeerFile(file)); err != nil {
				return fmt.Errorf("identity login: %w", err)
			}
			if err := identity.StorePeer(file, peer); err != nil {
				return fmt.Errorf("identity login: %w", err)
			}
		} else if have {
			_, _ = fmt.Fprintf(cmd.ErrWriter, "--force: the stored pin %s is unchanged\n", stored)
		}
	}
	return printSession(ctx, cmd, base, file, peer)
}

// printSession signs in with the key file at the gateway, trusting peer as its audience, and prints the secret.
func printSession(ctx context.Context, cmd *ucli.Command, base, file, peer string) error {
	k, _, err := p2p.LoadEd25519(file, false)
	if err != nil {
		return fmt.Errorf("identity %s: %w", cmd.Name, err)
	}
	session, err := identity.SignInHTTP(ctx, base, k, "", peer)
	if errors.Is(err, identity.ErrOtherPeer) {
		return fmt.Errorf("identity %s: the gateway at %s is not the one pinned (peer %s); pass --peer <id>, or --force to trust it as it answers now", cmd.Name, base, peer)
	}
	if err != nil {
		return fmt.Errorf("identity %s: %w", cmd.Name, err)
	}
	_, _ = fmt.Fprintf(cmd.ErrWriter, "signed in; the session secret goes in the ahto-session header (peer %s)\n", peer)
	_, err = fmt.Fprintln(cmd.Writer, session)
	return err
}
