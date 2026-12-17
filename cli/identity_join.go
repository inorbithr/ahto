package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// Flags of `ahto identity join` and `ahto identity login`, which sign in at a gateway on
// another machine with a device key kept in a file (a tester's, docs/identity.md).
var (
	remoteURLFlag  = &ucli.StringFlag{Name: "url", Usage: "the gateway's base URL, for example https://demo.example"}
	remoteKeyFlag  = &ucli.StringFlag{Name: "key", Usage: "the device key file (Ed25519, mode 0600)"}
	remotePeerFlag = &ucli.StringFlag{Name: "peer", Usage: "the gateway's peer id, to pin; without it the first challenge's audience is trusted (trust on first use)"}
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
			"already exists unless --force is given. Sign in again later with `ahto identity login`. A browser passkey\n" +
			"gives a cookie, not a header secret (docs/identity.md#give-a-tester-a-key).",
		Flags: []ucli.Flag{remoteURLFlag, remoteKeyFlag, remotePeerFlag,
			&ucli.StringFlag{Name: "invite", Usage: "the invite token the admin sent (shown once, works once)"},
			&ucli.BoolFlag{Name: "force", Usage: "replace the key file if it exists (the old key is lost)"},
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
		Flags:  []ucli.Flag{remoteURLFlag, remoteKeyFlag, remotePeerFlag},
		Action: identityLogin,
	}
}

// remoteBase is the --url value as a base URL, warning on stderr when the secret would cross a network in clear.
func remoteBase(cmd *ucli.Command, name string) (string, error) {
	raw := strings.TrimRight(cmd.String("url"), "/")
	u, err := url.Parse(raw)
	if raw == "" || err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("identity %s: --url must be the gateway's http(s) base URL", name)
	}
	if addr, err := urlDialAddr(raw); u.Scheme == "http" && (err != nil || !protocol.LoopbackAddr(addr)) {
		_, _ = fmt.Fprintln(cmd.ErrWriter, "warning: this URL is not https; the session secret crosses the network in clear")
	}
	return raw, nil
}

func identityJoin(ctx context.Context, cmd *ucli.Command) error {
	base, err := remoteBase(cmd, "join")
	if err != nil {
		return err
	}
	file, token := cmd.String("key"), strings.TrimSpace(cmd.String("invite"))
	if file == "" || token == "" {
		return errors.New("identity join: give --url, --invite and --key")
	}
	if _, err := os.Stat(file); err == nil {
		if !cmd.Bool("force") {
			return fmt.Errorf("identity join: %s exists; pass --force to replace it (the old key is lost) or use `ahto identity login`", file)
		}
		if err := os.Remove(file); err != nil {
			return fmt.Errorf("identity join: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("identity join: %w", err)
	}
	k, _, err := p2p.LoadEd25519(file, true)
	if err != nil {
		return fmt.Errorf("identity join: %w", err)
	}
	audience, err := identity.JoinHTTP(ctx, base, k, token)
	if err != nil {
		return fmt.Errorf("identity join: %w (the key file %s was made; nothing is bound to it unless the invite was accepted)", err, file)
	}
	_, _ = fmt.Fprintf(cmd.ErrWriter, "joined %s with the key in %s\n", base, file)
	return printSession(ctx, cmd, base, file, cmp.Or(cmd.String("peer"), audience))
}

func identityLogin(ctx context.Context, cmd *ucli.Command) error {
	base, err := remoteBase(cmd, "login")
	if err != nil {
		return err
	}
	file := cmd.String("key")
	if file == "" {
		return errors.New("identity login: give --url and --key")
	}
	peer := cmd.String("peer")
	if peer == "" {
		if peer, err = identity.AudienceHTTP(ctx, base); err != nil {
			return fmt.Errorf("identity login: %w", err)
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
	if err != nil {
		return fmt.Errorf("identity %s: %w", cmd.Name, err)
	}
	_, _ = fmt.Fprintf(cmd.ErrWriter, "signed in; the session secret goes in the ahto-session header (peer %s)\n", peer)
	_, err = fmt.Fprintln(cmd.Writer, session)
	return err
}
