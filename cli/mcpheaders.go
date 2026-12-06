package cli

import (
	"context"
	"encoding/json"
	"fmt"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/protocol"
)

// MCPHeadersCommand is `ahto mcp-headers`: the headers an MCP client needs at the gateway,
// as one JSON object, for a client that runs a command to get them (Claude Code's
// headersHelper). atlas/adr/0062.
func MCPHeadersCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "mcp-headers",
		Usage:    "print the headers an MCP client needs at the gateway, as JSON",
		Category: "Gateway",
		Description: "With identity on, signs in with this node's key (the same sign-in as ahto agent and ahto task)\n" +
			"and prints {\"ahto-session\": \"...\"}; the session is kept (0600, beside the write token) and reused\n" +
			"while the gateway still holds it, so a call does not open a new session each time. With identity\n" +
			"off it prints {\"Ahto-Write\": \"...\"}, the write token, or {} when the gateway uses none.\n" +
			"The node's key signs in as the network owner: the session carries the owner's rights.\n" +
			"It runs where the node's key and config are. For a gateway in a container, run it there:\n" +
			"docker exec ahto ahto mcp-headers (ahto setup --helper-prefix \"docker exec ahto\" writes that).",
		Flags: []ucli.Flag{listenFlag},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			addr := cfg.Protocol.Listen
			if cmd.IsSet("listen") {
				addr = cmd.String("listen")
			}
			if addr == "" {
				addr = protocol.DefaultListen
			}
			addr = gatewayAddr(addr)
			h, err := mcpHeaders(ctx, cfg, addr)
			if err != nil {
				return err
			}
			b, _ := json.Marshal(h)
			_, err = fmt.Fprintf(cmd.Root().Writer, "%s\n", b)
			return err
		},
	}
}

// mcpHeaders is the headers for the gateway at addr: the session when identity is on, else
// the write token. An error never carries a secret.
func mcpHeaders(ctx context.Context, cfg Settings, addr string) (map[string]string, error) {
	if !protocol.LoopbackAddr(addr) {
		return nil, fmt.Errorf("mcp-headers signs in only to a gateway on this machine, not %s: run it where the gateway and the node key are", addr)
	}
	conn, err := gatewayConn(addr, cfg.Protocol.TLS.CertFile)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	return mcpHeadersOn(ctx, cfg, conn, addr, lakedir.DefaultMCPSession())
}

func mcpHeadersOn(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, cache string) (map[string]string, error) {
	session, err := liveSession(ctx, cfg, cc, addr, cache)
	if status.Code(err) == codes.Unavailable {
		return nil, fmt.Errorf("the gateway at %s did not answer: %w", addr, plain(err))
	}
	if err != nil {
		return nil, plain(err)
	}
	h := map[string]string{}
	switch {
	case session != "":
		h[protocol.SessionHeader] = session
	default: // identity off: a loopback gateway asks writes for its token
		if t, _ := resolveWriteToken(cfg, false); t != "" {
			h[protocol.WriteHeader] = t
		}
	}
	return h, nil
}

// cachedSession is what the session file keeps: the secret and the gateway it is for.
type cachedSession struct {
	Addr    string `json:"addr"`
	Session string `json:"session"`
}

// liveSession is a session the gateway at addr holds: the kept one when the gateway still
// knows it, else a new sign-in (localSession, the one sign-in path), kept for the next call.
// "" means identity is off.
func liveSession(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, cache string) (string, error) {
	if cache != "" {
		b, _ := readIfAny(cache)
		var c cachedSession
		if json.Unmarshal(b, &c) == nil && c.Addr == addr && c.Session != "" {
			switch _, err := identityv1.NewIdentityServiceClient(cc).GetSession(
				metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, c.Session), &identityv1.GetSessionRequest{}); status.Code(err) {
			case codes.OK:
				return c.Session, nil
			case codes.FailedPrecondition, codes.Unimplemented:
				return "", nil // identity went off
			case codes.Unavailable:
				return "", err
			}
			// Any other answer, the session ended or idled out included: sign in again.
		}
	}
	s, err := localSession(ctx, cfg, cc, addr)
	if err != nil || s == "" || cache == "" {
		return s, err
	}
	b, _ := json.Marshal(cachedSession{Addr: addr, Session: s})
	if err := writePrivate(cache, b); err != nil {
		return "", fmt.Errorf("could not keep the session: %w", err)
	}
	return s, nil
}
