package cli

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/proto"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// UICommand returns the "ui" command: it asks the running gateway for a one-time code
// that signs the browser in as this node's owner (RFC 0014), and prints it with the
// address to open.
func UICommand() *ucli.Command {
	return &ucli.Command{
		Name:     "ui",
		Category: "Gateway",
		Usage:    "open the web UI in the browser, signed in as this node's owner",
		Description: "With identity on, the gateway asks every caller for a session. `ahto ui` signs a " +
			"challenge with this node's key, over loopback, and prints a code that works once, for " +
			"five minutes, from this machine only. A new code replaces the last. A gateway with " +
			"protocol.allow_remote set mints none. It opens the sign-in address in the default " +
			"browser when it can (best effort, never an error), and prints the code and the address. " +
			"It signs this machine's browser in. --phone signs a phone in instead: it makes a member " +
			"invite, which works once for ten minutes, and prints its link and a QR of it, in a terminal " +
			"only, for a gateway with an https origin in protocol.origins; the phone opens the link and " +
			"registers a passkey there. The one-time code is never minted for a remote client. " +
			"--print only prints; --url puts another origin in the address.",
		Flags: []ucli.Flag{listenFlag,
			&ucli.BoolFlag{Name: "print", Usage: "print the code and address; do not open a browser"},
			&ucli.StringFlag{Name: "url", Usage: "origin the browser reaches the gateway at (default: the address this machine dials; with --phone, an https origin of protocol.origins)"},
			&ucli.BoolFlag{Name: "phone", Usage: "print a QR of an invite link for a phone to join and register a passkey, at an https origin of protocol.origins"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			base, err := gatewayBase(ctx, cmd)
			if err != nil {
				return err
			}
			if cmd.Bool("phone") {
				return uiPhone(ctx, cmd, base)
			}
			res, err := mintCode(ctx, base)
			if err != nil {
				return err
			}
			origin := base
			if u := cmd.String("url"); u != "" {
				origin = strings.TrimRight(u, "/")
			}
			w := cmd.Root().Writer
			link := origin + "/#" + res.GetCode()
			_, _ = fmt.Fprintf(w, "code: %s (works once, until %s)\nopen: %s\n",
				res.GetCode(), res.GetExpiresAt().AsTime().Local().Format(time.TimeOnly), link)
			if !cmd.Bool("print") && canOpenBrowser() {
				openLink(w, link)
			}
			return nil
		},
	}
}

// openLink tries the browser on link: a failure is a note, never an error.
func openLink(w io.Writer, link string) {
	if err := openBrowser(link); err != nil {
		_, _ = fmt.Fprintf(w, "(could not open a browser: %v)\n", err)
	}
}

// canOpenBrowser reports whether opening a browser can plausibly work: output is a
// terminal, this is not a container, and on Linux a display exists.
func canOpenBrowser() bool {
	if !stdoutTTY() {
		return false
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return false
	}
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false
	}
	return true
}

// openBrowser opens link in the default browser; a variable so tests do not launch one.
var openBrowser = func(link string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", link) //nolint:gosec // link is our own origin and code, passed as one argument, no shell
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", link) //nolint:gosec // link is our own origin and code, passed as one argument, no shell
	default:
		c = exec.Command("xdg-open", link) //nolint:gosec // link is our own origin and code, passed as one argument, no shell
	}
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

var listenFlag = gatewayFlag("")

// gatewayFlag is the one flag of a command that dials a running gateway: --listen, with
// --gateway kept as its older name. usage says what it replaces, and is the default text
// when empty.
func gatewayFlag(usage string) ucli.Flag {
	if usage == "" {
		usage = "host:port of the running gateway (or protocol.listen; default " + protocol.DefaultListen + ")"
	}
	return &ucli.StringFlag{Name: "listen", Aliases: []string{"gateway"}, Usage: usage}
}

// gatewayDialed reports whether the person named a gateway with --listen (or --gateway).
func gatewayDialed(cmd *ucli.Command) bool { return cmd.IsSet("listen") }

// gatewayListen is the address of the gateway a client command calls, as written:
// --listen, else a protocol.listen that is not the default, else the address the running
// gateway on this machine recorded when it started (restartlog), else the default.
func gatewayListen(cfg Settings, cmd *ucli.Command) string {
	if gatewayDialed(cmd) {
		return cmd.String("listen")
	}
	if cfg.Protocol.Listen != "" && cfg.Protocol.Listen != protocol.DefaultListen {
		return cfg.Protocol.Listen
	}
	if rec := recordedListen(cfg); rec != "" {
		return rec
	}
	return cfg.Protocol.Listen
}

// gatewayTarget is gatewayListen as this machine dials it: the default when empty, a
// wildcard host on 127.0.0.1. Every client command turns its settings into an address here.
func gatewayTarget(cfg Settings, cmd *ucli.Command) string {
	return listenTarget(gatewayListen(cfg, cmd))
}

// listenTarget is a listen address as this machine dials it: the default when empty, a
// wildcard host on 127.0.0.1.
func listenTarget(listen string) string {
	if listen == "" {
		listen = protocol.DefaultListen
	}
	return gatewayAddr(listen)
}

// urlDialAddr is the host:port to dial for the URL raw: its host and port, else the port of
// its scheme (443 for https, 80 for any other), with an IPv6 host kept in brackets. A URL
// with no host is an error. mcp-proxy, mcp-headers' callers and setup all turn an MCP URL
// into an address here.
func urlDialAddr(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%q is not a URL: %w", raw, err)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("%q has no host", raw)
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

// gatewayBase is the running gateway as this machine reaches it: --listen, else
// protocol.listen.
func gatewayBase(ctx context.Context, cmd *ucli.Command) (string, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	return loopbackURL(gatewayListen(cfg, cmd))
}

// ownerSession signs this node's owner in at the gateway at base, over loopback, and is the
// session secret. It is localSession's sign-in (ownerSignIn) over HTTP, and an error when
// there is no key or identity is off, since its callers need a session.
func ownerSession(ctx context.Context, base string) (string, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	addr, err := urlDialAddr(base)
	if err != nil {
		return "", fmt.Errorf("ui: %w", err)
	}
	s, err := ownerSignIn(cfg, addr, func(k crypto.Signer, self string) (string, error) {
		return identity.SignInHTTP(ctx, base, k, "", self)
	})
	switch {
	case errors.Is(err, errNoNodeKey):
		return "", err
	case s == "" && err == nil:
		return "", fmt.Errorf("ui: the gateway at %s is not on this machine or has no sign-in", base)
	}
	return s, serveHint(err)
}

// loopbackURL is the gateway at addr as this machine reaches it: a wildcard or empty host
// is dialed on 127.0.0.1.
func loopbackURL(addr string) (string, error) {
	if _, _, err := net.SplitHostPort(listenTarget(addr)); err != nil {
		return "", fmt.Errorf("ui: listen %q: %w", addr, err)
	}
	return "http://" + listenTarget(addr), nil
}

// mintCode asks the gateway at base for a one-time code, signing its challenge with the
// key of the network the gateway serves.
func mintCode(ctx context.Context, base string) (*identityv1.CreateOneTimeCodeResponse, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	nk, self, err := nodeKey(cfg)
	if err != nil {
		return nil, err
	}
	nonce, proof, err := identity.ChallengeProofHTTP(ctx, base, nk, "", self)
	if err != nil {
		return nil, serveHint(err)
	}
	var res identityv1.CreateOneTimeCodeResponse
	req := &identityv1.CreateOneTimeCodeRequest{Nonce: nonce, Key: proof}
	if err := postProto(ctx, base+"/v1/identity/signin/code", req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// nodeKey is this node's key on the network it serves, its credential in the log, and its
// peer id, the audience of its own gateway's sign-in challenges.
func nodeKey(cfg Settings) (ed25519.PrivateKey, string, error) {
	n, err := keyNetwork(cfg.P2P)
	if err != nil {
		return nil, "", err
	}
	k, id, err := p2p.LoadEd25519(cfg.P2P.KeyPath(n), false)
	return k, id.String(), err
}

// keyNetwork is the network whose node key the command line signs in with: the only one, else the
// one sign-in is served for (authority.member), so a node that also relays for another network
// still finds its own key.
func keyNetwork(s p2p.Settings) (p2p.Network, error) {
	n, err := s.Network("")
	if err == nil {
		return n, nil
	}
	var signIn []p2p.Network
	for _, m := range s.Networks {
		if m.Authority.Member {
			signIn = append(signIn, m)
		}
	}
	if len(signIn) == 1 {
		return signIn[0], nil
	}
	return p2p.Network{}, err
}

// postProto POSTs in to url as protobuf JSON and reads the answer into out, or the gateway's
// problem as the error.
func postProto(ctx context.Context, url string, in, out proto.Message) error {
	_, err := callProto(ctx, http.MethodPost, url, "", in, out)
	return err
}

// callProto is identity.CallJSON with the hint a refused connection needs.
func callProto(ctx context.Context, method, target, session string, in, out proto.Message) (string, error) {
	s, err := identity.CallJSON(ctx, method, target, session, in, out)
	if err != nil {
		return "", serveHint(err)
	}
	return s, nil
}

// serveHint adds the hint a refused connection needs to err, and is err otherwise.
func serveHint(err error) error {
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		return fmt.Errorf("ui: is `ahto serve` running? %w", err)
	}
	return err
}
