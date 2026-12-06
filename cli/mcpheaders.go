package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/p2p"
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
			"With --member it signs in with the agent credential instead, a device key admitted as a member\n" +
			"(reads only), made the first time (the owner's sign-in invites it) and kept 0600 in the data folder.\n" +
			"It runs where the node's key and config are. For a gateway in a container, run it there:\n" +
			"docker exec ahto ahto mcp-headers (ahto setup --helper-prefix \"docker exec ahto\" writes that).",
		Flags: []ucli.Flag{listenFlag, memberFlag},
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
			h, err := mcpHeaders(ctx, cfg, addr, cmd.Bool("member"))
			if err != nil {
				return err
			}
			b, _ := json.Marshal(h)
			_, err = fmt.Fprintf(cmd.Root().Writer, "%s\n", b)
			return err
		},
	}
}

// memberFlag picks the agent credential (a member who only reads) over the node's key.
var memberFlag = &ucli.BoolFlag{Name: "member", Usage: "sign in with the agent credential, a member who may only read, instead of the node's key (the network owner)"}

// mcpHeaders is the headers for the gateway at addr: the session when identity is on, else
// the write token. With member, the session is the agent credential's. An error never
// carries a secret.
func mcpHeaders(ctx context.Context, cfg Settings, addr string, member bool) (map[string]string, error) {
	if !protocol.LoopbackAddr(addr) {
		return nil, fmt.Errorf("mcp-headers signs in only to a gateway on this machine, not %s: run it where the gateway and the node key are", addr)
	}
	conn, err := gatewayConn(addr, cfg.Protocol.TLS.CertFile)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if member {
		return headersWith(ctx, cfg, conn, addr, lakedir.DefaultMemberSession(), func(ctx context.Context) (string, error) {
			return memberSession(ctx, cfg, conn, addr, lakedir.DefaultAgentKey())
		})
	}
	return mcpHeadersOn(ctx, cfg, conn, addr, lakedir.DefaultMCPSession())
}

func mcpHeadersOn(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, cache string) (map[string]string, error) {
	return headersWith(ctx, cfg, cc, addr, cache, func(ctx context.Context) (string, error) { return localSession(ctx, cfg, cc, addr) })
}

// headersWith is the headers for a session that sign makes when none is kept.
func headersWith(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, cache string, sign func(context.Context) (string, error)) (map[string]string, error) {
	session, err := liveSession(ctx, cc, addr, cache, sign)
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
// knows it, else a new sign-in (sign: localSession or memberSession), kept for the next
// call. "" means identity is off.
func liveSession(ctx context.Context, cc grpc.ClientConnInterface, addr, cache string, sign func(context.Context) (string, error)) (string, error) {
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
	s, err := sign(ctx)
	if err != nil || s == "" || cache == "" {
		return s, err
	}
	b, _ := json.Marshal(cachedSession{Addr: addr, Session: s})
	if err := writePrivate(cache, b); err != nil {
		return "", fmt.Errorf("could not keep the session: %w", err)
	}
	return s, nil
}

// memberSession signs in with the agent credential at keyPath: a device key of its own,
// admitted as a member (ADR 0062), so the session reads and cannot write. With no key yet
// it makes one: the node's key signs in as the owner, invites a member, and the new key
// joins with the invite. A key that exists but is refused (an owner removed it) is not
// admitted again, since that would undo the removal: the error says so. "" means identity
// is off, or the gateway is not on this machine.
func memberSession(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, keyPath string) (string, error) {
	if !protocol.LoopbackAddr(addr) || keyPath == "" {
		return "", nil
	}
	_, self, err := nodeKey(cfg)
	if err != nil {
		return "", nil //nolint:nilerr // no network key: nothing to sign in with
	}
	unlock, err := lockAgentKey(ctx, keyPath)
	if err != nil {
		return "", err
	}
	defer unlock()
	k, _, err := p2p.LoadEd25519(keyPath, false)
	if err != nil {
		if _, serr := os.Stat(keyPath); serr == nil {
			return "", err // a key that cannot be read is not replaced
		}
		return admitAgentKey(ctx, cfg, cc, addr, keyPath, self)
	}
	s, err := identity.SignIn(ctx, cc, k, "", self)
	switch status.Code(err) {
	case codes.OK:
		return s, nil
	case codes.FailedPrecondition, codes.Unimplemented:
		return "", nil // identity is off
	case codes.Unavailable:
		return "", err
	}
	return "", fmt.Errorf("the gateway refused the agent credential (%s): an owner may have removed it; delete that file to admit a new one: %w", keyPath, plain(err))
}

// lockAgentKey takes a lock on a file beside the agent credential, so that several helpers
// started at once (Claude Code may start more than one) make and admit the key one at a
// time: the second finds the key the first admitted. The lock is held across the key's
// whole first-run life, since a key that exists but is not admitted yet is refused. The
// returned func releases it.
func lockAgentKey(ctx context.Context, keyPath string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(keyPath+".lock", os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // beside the agent key, in the data folder
	if err != nil {
		return nil, err
	}
	if err := lake.LockFile(ctx, f, time.Minute); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("another ahto process is admitting the agent credential: %w", err)
	}
	return func() { _ = f.Close() }, nil
}

// admitAgentKey makes the agent credential at keyPath and has the owner admit it as a member.
// The key file is removed again when the join fails, so the next call tries again.
func admitAgentKey(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, keyPath, self string) (string, error) {
	owner, err := localSession(ctx, cfg, cc, addr)
	if err != nil || owner == "" {
		return "", err
	}
	inv, err := identityv1.NewIdentityServiceClient(cc).CreateInvite(
		metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, owner),
		&identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(time.Minute)})
	if err != nil {
		return "", fmt.Errorf("could not invite the agent credential: %w", plain(err))
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return "", err
	}
	if _, _, err := p2p.LoadKey(keyPath, true); err != nil {
		return "", err
	}
	k, _, err := p2p.LoadEd25519(keyPath, false)
	if err == nil {
		err = identity.JoinWithKey(ctx, cc, k, inv.GetToken())
	}
	if err != nil {
		_ = os.Remove(keyPath)
		return "", fmt.Errorf("could not admit the agent credential: %w", plain(err))
	}
	return identity.SignIn(ctx, cc, k, "", self)
}
