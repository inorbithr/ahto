package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/encoding/protojson"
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
		Usage:    "print a one-time code that signs the web UI in as this node's owner",
		Description: "With identity on, the gateway asks every caller for a session. `ahto ui` signs a " +
			"challenge with this node's key, over loopback, and prints a code that works once, for " +
			"five minutes, from this machine only. A new code replaces the last. A gateway with " +
			"protocol.allow_remote set mints none.",
		Flags: []ucli.Flag{listenFlag},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			base, err := gatewayBase(ctx, cmd)
			if err != nil {
				return err
			}
			res, err := mintCode(ctx, base)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.Root().Writer, "code: %s (works once, until %s)\nopen: %s/#%s\n",
				res.GetCode(), res.GetExpiresAt().AsTime().Local().Format(time.TimeOnly), base, res.GetCode())
			return err
		},
	}
}

var listenFlag = &ucli.StringFlag{Name: "listen", Usage: "host:port of the running gateway (or protocol.listen; default " + protocol.DefaultListen + ")"}

// gatewayBase is the running gateway as this machine reaches it: --listen, else
// protocol.listen.
func gatewayBase(ctx context.Context, cmd *ucli.Command) (string, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	addr := cfg.Protocol.Listen
	if cmd.IsSet("listen") {
		addr = cmd.String("listen")
	}
	return loopbackURL(addr)
}

// gatewayError is a gateway's answer other than 200: its HTTP status and what it said.
type gatewayError struct {
	status int
	msg    string
}

func (e *gatewayError) Error() string { return e.msg }

// ownerSession signs this node's owner in at the gateway at base, over loopback, and is the
// session secret.
func ownerSession(ctx context.Context, base string) (string, error) {
	code, err := mintCode(ctx, base)
	if err != nil {
		return "", err
	}
	in := &identityv1.VerifySignInRequest{Proof: &identityv1.VerifySignInRequest_OneTimeCode{OneTimeCode: code.GetCode()}}
	session, err := callProto(ctx, http.MethodPost, base+"/v1/identity/signin", "", in, &identityv1.VerifySignInResponse{})
	if err != nil {
		return "", err
	}
	if session == "" {
		return "", fmt.Errorf("ui: the gateway signed nobody in")
	}
	return session, nil
}

// loopbackURL is the gateway at addr as this machine reaches it: a wildcard or empty host
// is dialed on 127.0.0.1.
func loopbackURL(addr string) (string, error) {
	if addr == "" {
		addr = protocol.DefaultListen
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return "", fmt.Errorf("ui: listen %q: %w", addr, err)
	}
	return "http://" + gatewayAddr(addr), nil
}

// mintCode asks the gateway at base for a one-time code, signing its challenge with the
// key of the network the gateway serves.
func mintCode(ctx context.Context, base string) (*identityv1.CreateOneTimeCodeResponse, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	nk, self, err := nodeKey(cfg)
	if err != nil {
		return nil, err
	}
	var ch identityv1.CreateSignInChallengeResponse
	if err := postProto(ctx, base+"/v1/identity/signin/challenge", &identityv1.CreateSignInChallengeRequest{}, &ch); err != nil {
		return nil, err
	}
	// No Origin header goes out, so the challenge is bound to the empty origin; the key
	// signs for this node's own gateway only.
	if ch.GetAudience() != self {
		return nil, identity.ErrOtherPeer
	}
	proof, err := identity.SignKeyChallenge(nk, ch.GetNetworkFingerprint(), ch.GetNonce(), "", self)
	if err != nil {
		return nil, err
	}
	var res identityv1.CreateOneTimeCodeResponse
	req := &identityv1.CreateOneTimeCodeRequest{Nonce: ch.GetNonce(), Key: proof}
	if err := postProto(ctx, base+"/v1/identity/signin/code", req, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// nodeKey is this node's key on the network it serves, its credential in the log, and its
// peer id, the audience of its own gateway's sign-in challenges.
func nodeKey(cfg Settings) (ed25519.PrivateKey, string, error) {
	n, err := cfg.P2P.Network("")
	if err != nil {
		return nil, "", err
	}
	pk, id, err := p2p.LoadKey(cfg.P2P.KeyPath(n), false)
	if err != nil {
		return nil, "", err
	}
	k, err := p2p.Ed25519(pk)
	return k, id.String(), err
}

// postProto POSTs in to url as protobuf JSON and reads the answer into out, or the gateway's
// problem as the error.
func postProto(ctx context.Context, url string, in, out proto.Message) error {
	_, err := callProto(ctx, http.MethodPost, url, "", in, out)
	return err
}

// callProto sends in (nil for none) to url as protobuf JSON with method, as the session
// whose secret is given ("" for none), reads the answer into out and returns the session
// secret the gateway set, "" for none. A refusal is the gateway's problem as the error.
func callProto(ctx context.Context, method, url, session string, in, out proto.Message) (string, error) {
	var body io.Reader
	if in != nil {
		b, err := protojson.Marshal(in)
		if err != nil {
			return "", err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.Header.Set(protocol.SessionHeader, session) // not a browser: the header, not the cookie
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("ui: is `ahto serve` running? %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		var p protocol.Problem
		if json.Unmarshal(b, &p) != nil || p.Message == "" {
			return "", &gatewayError{res.StatusCode, fmt.Sprintf("ui: %s: %s", req.URL.Path, res.Status)}
		}
		return "", &gatewayError{res.StatusCode, "ui: " + p.Message}
	}
	for _, c := range res.Cookies() {
		if c.Name == protocol.SessionCookie {
			session = c.Value
		}
	}
	return session, protojson.Unmarshal(b, out)
}
