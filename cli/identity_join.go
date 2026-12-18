package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"

	ucli "github.com/urfave/cli/v3"
	"golang.org/x/term"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// Flags of `ahto identity join` and `ahto identity login`, which sign in at a gateway on
// another machine with a device key kept in a file (a tester's, docs/identity.md).
var (
	remoteURLFlag  = &ucli.StringFlag{Name: "url", Usage: "the gateway's base URL, for example https://demo.example"}
	remoteKeyFlag  = &ucli.StringFlag{Name: "key", Usage: "the device key file (Ed25519, mode 0600); default <config>/ahto/<host>.key"}
	printFlag      = &ucli.BoolFlag{Name: "print", Usage: "print the session secret on stdout (with the default key it is only saved in <host>.session)"}
	remotePeerFlag = &ucli.StringFlag{Name: "peer", Usage: "the gateway's peer id, to pin; without it join trusts the first challenge's audience and remembers it in <key>.peer (trust on first use, remembered), and login uses that file"}
	insecureFlag   = &ucli.BoolFlag{Name: "insecure-http", Usage: "allow plain http to another machine (a lab only: the invite and the session secret cross the network in clear)"}
)

// identityJoinCommand is `ahto identity join`: a person with an invite token makes a device key
// file, redeems the invite at a remote gateway and signs in, so a tester needs only this binary.
func identityJoinCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "join",
		Usage: "join a remote gateway with an invite token and a new device key, then sign in",
		Description: "Makes an Ed25519 device key file (mode 0600, never printed), redeems the invite over the gateway's REST\n" +
			"routes with proof that the key is yours and signs in with it. Without --key the key is <config>/ahto/<host>.key\n" +
			"(the folder is made, 0700) and the session secret is kept in <host>.session beside it (0600) for\n" +
			"`ahto mcp-proxy --url` and `ahto identity session`; --print also prints it. With --key the secret is printed\n" +
			"on stdout, for the `ahto-session` header of REST and MCP calls. Everything else goes to stderr. It refuses a key file that\n" +
			"already exists unless --force is given (which deletes it and its <key>.peer). The gateway's peer id is kept in <key>.peer\n" +
			"(0600) and login signs in only at that gateway. The URL must be https unless it is this machine or --insecure-http is given. Sign in again later with `ahto identity login`. A browser passkey\n" +
			"gives a cookie, not a header secret (docs/identity.md#give-a-tester-a-key).",
		Flags: []ucli.Flag{remoteURLFlag, remoteKeyFlag, remotePeerFlag, insecureFlag, printFlag,
			&ucli.StringFlag{Name: "invite", Usage: "the invite token the admin sent (shown once, works once)"},
			&ucli.StringFlag{Name: "code", Usage: "the invite's 6-digit code, when it has one; join asks for it without echo if you leave this out. - reads it from stdin; a digits value is visible in shell history and ps"},
			&ucli.BoolFlag{Name: "force", Usage: "delete the key, its <key>.peer and its kept session if they exist and make new ones (the old key is lost)"},
		},
		Action: identityJoin,
	}
}

// identityLoginCommand is `ahto identity login`: a new session for a key that already joined.
func identityLoginCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "login",
		Usage: "sign in at a remote gateway with a device key file",
		Description: "Signs in with a key that joined (`ahto identity join`); run it again when the session ends. Without --key\n" +
			"it uses <config>/ahto/<host>.key and keeps the session in <host>.session (--print also prints it); with --key it\n" +
			"prints the session secret on stdout. Everything else goes to stderr.",
		Flags: []ucli.Flag{remoteURLFlag, remoteKeyFlag, remotePeerFlag, insecureFlag, printFlag,
			&ucli.BoolFlag{Name: "force", Usage: "trust the gateway as it answers now and replace the peer id stored in <key>.peer"}},
		Action: identityLogin,
	}
}

func identityJoin(ctx context.Context, cmd *ucli.Command) error {
	base, err := identity.GatewayBase(cmd.String("url"), cmd.Bool("insecure-http"))
	if err != nil {
		return fmt.Errorf("identity join: %w", err)
	}
	token := strings.TrimSpace(cmd.String("invite"))
	if token == "" {
		return errors.New("identity join: give --url and --invite")
	}
	code := strings.TrimSpace(cmd.String("code"))
	if code == "-" { // a script: the code on stdin, out of history and ps
		line, _ := bufio.NewReader(cmd.Root().Reader).ReadString('\n')
		code = strings.TrimSpace(line)
	}
	if code != "" {
		if err := checkCode(code); err != nil {
			return err
		}
	}
	file, saved, err := remoteKeyFile(cmd, base)
	if err != nil {
		return fmt.Errorf("identity join: %w", err)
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
	for _, old := range []string{identity.PeerFile(file), identity.SessionFile(file)} {
		if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("identity join: %w", err)
		}
	}
	k, _, err := p2p.LoadEd25519(file, true)
	if err != nil {
		return fmt.Errorf("identity join: %w", err)
	}
	pin := cmd.String("peer")
	audience, err := identity.JoinHTTP(ctx, base, k, token, code, pin)
	if err != nil && code == "" && needsCode(err) {
		// The invite has a code and none was given: ask for it on the terminal, without echo, and retry.
		var perr error
		if code, perr = askCode(cmd); perr != nil {
			return fmt.Errorf("identity join: %w", perr)
		}
		audience, err = identity.JoinHTTP(ctx, base, k, token, code, pin)
	}
	if err != nil {
		return fmt.Errorf("identity join: %w (the key file %s was made; nothing is bound to it unless the invite was accepted)", err, file)
	}
	if err := identity.StorePeer(file, audience); err != nil {
		return fmt.Errorf("identity join: joined, but the peer id was not kept: %w", err)
	}
	_, _ = fmt.Fprintf(cmd.ErrWriter, "joined %s with the key in %s; the gateway's peer id %s is kept in %s\n", base, file, audience, identity.PeerFile(file))
	return printSession(ctx, cmd, base, file, audience, saved)
}

// checkCode says the code is six digits, without echoing it.
func checkCode(code string) error {
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return errors.New("identity join: the code is 6 digits")
	}
	return nil
}

// needsCode says the gateway refused an accept for want of the invite's code (INVALID_ARGUMENT).
func needsCode(err error) bool {
	var se *identity.StatusError
	return errors.As(err, &se) && se.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(se.Message), "code")
}

// readCode reads a line from the terminal without echo; a test replaces it.
var readCode = func() (string, error) {
	fd := int(os.Stdin.Fd()) //nolint:gosec // a file descriptor fits an int
	if !term.IsTerminal(fd) {
		return "", errors.New("this invite needs its 6-digit code: run join in a terminal, or pass --code - and send it on stdin")
	}
	b, err := term.ReadPassword(fd)
	return string(b), err
}

// askCode prompts for the invite's code on stderr and reads it without echo. It is never printed.
func askCode(cmd *ucli.Command) (string, error) {
	_, _ = fmt.Fprint(cmd.ErrWriter, "this invite needs a code. 6-digit code (not shown): ")
	code, err := readCode()
	_, _ = fmt.Fprintln(cmd.ErrWriter)
	if err != nil {
		return "", err
	}
	if code = strings.TrimSpace(code); checkCode(code) != nil {
		return "", errors.New("the code is 6 digits")
	}
	return code, nil
}

func identityLogin(ctx context.Context, cmd *ucli.Command) error {
	base, err := identity.GatewayBase(cmd.String("url"), cmd.Bool("insecure-http"))
	if err != nil {
		return fmt.Errorf("identity login: %w", err)
	}
	file, saved, err := remoteKeyFile(cmd, base)
	if err != nil {
		return fmt.Errorf("identity login: %w", err)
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
	return printSession(ctx, cmd, base, file, peer, saved)
}

// remoteKeyFile is the device key file of the command: --key as given, or the default for the
// gateway at base in the config folder, made private first. saved says the default was used, so
// the session is kept beside the key rather than only printed.
func remoteKeyFile(cmd *ucli.Command, base string) (file string, saved bool, err error) {
	if file = cmd.String("key"); file != "" {
		return file, false, nil
	}
	dir, err := identity.RemoteDir()
	if err != nil {
		return "", false, err
	}
	if err := identity.EnsurePrivateDir(dir); err != nil {
		return "", false, err
	}
	file, err = identity.DefaultKeyFile(dir, base)
	return file, true, err
}

// signInRemote signs in with the key file at the gateway, trusting peer as its audience, and
// answers the session secret. Join, login and the proxy's sign-in again share it.
func signInRemote(ctx context.Context, base, file, peer string) (string, error) {
	k, _, err := p2p.LoadEd25519(file, false)
	if err != nil {
		return "", err
	}
	session, err := identity.SignInHTTP(ctx, base, k, "", peer)
	if errors.Is(err, identity.ErrOtherPeer) {
		return "", fmt.Errorf("the gateway at %s is not the one pinned (peer %s); pass --peer <id>, or --force to trust it as it answers now", base, peer)
	}
	return session, err
}

// printSession signs in with the key file at the gateway, trusting peer as its audience. With
// saved the secret is kept beside the key and printed only with --print; otherwise it is printed.
func printSession(ctx context.Context, cmd *ucli.Command, base, file, peer string, saved bool) error {
	session, err := signInRemote(ctx, base, file, peer)
	if err != nil {
		return fmt.Errorf("identity %s: %w", cmd.Name, err)
	}
	if saved {
		if err := identity.SaveSession(file, session); err != nil {
			return fmt.Errorf("identity %s: signed in, but the session was not kept: %w", cmd.Name, err)
		}
		_, _ = fmt.Fprintf(cmd.ErrWriter, "signed in at %s (peer %s); the session is kept in %s\n", base, peer, identity.SessionFile(file))
		if !cmd.Bool("print") {
			return nil
		}
	} else {
		_, _ = fmt.Fprintf(cmd.ErrWriter, "signed in; the session secret goes in the ahto-session header (peer %s)\n", peer)
	}
	_, err = fmt.Fprintln(cmd.Writer, session)
	return err
}

// identitySessionCommand is `ahto identity session`: the session `join` or `login` kept.
func identitySessionCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "session",
		Usage: "print the session secret that identity join or login kept for a gateway",
		Description: "Prints the secret saved in <config>/ahto/<host>.session on stdout, for an `ahto-session` header.\n" +
			"It signs in nowhere: when there is none, or the gateway ended it, run `ahto identity login --url`.",
		Flags: []ucli.Flag{remoteURLFlag},
		Action: func(_ context.Context, cmd *ucli.Command) error {
			base, err := identity.GatewayBase(cmd.String("url"), true) // names a file, sends nothing
			if err != nil {
				return fmt.Errorf("identity session: %w", err)
			}
			file, err := savedKeyFile(base)
			if err != nil {
				return fmt.Errorf("identity session: %w", err)
			}
			secret, ok, err := identity.LoadSession(file)
			if err != nil || !ok {
				if err == nil {
					err = fmt.Errorf("no session kept in %s; run `ahto identity login --url %s`", identity.SessionFile(file), base)
				}
				return fmt.Errorf("identity session: %w", err)
			}
			_, err = fmt.Fprintln(cmd.Writer, secret)
			return err
		},
	}
}

// savedKeyFile is the default key file of the gateway at base, without making any folder.
func savedKeyFile(base string) (string, error) {
	dir, err := identity.RemoteDir()
	if err != nil {
		return "", err
	}
	return identity.DefaultKeyFile(dir, base)
}
