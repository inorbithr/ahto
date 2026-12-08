package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/filelock"
	"github.com/inorbithr/ahto/src/identity"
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
			"--grants says which rights that credential holds: member (the default, same as --member), tasks\n" +
			"(read and tasks.write), source (read and source.write) or a list of grant names; each has a key and a session of its own.\n" +
			"It runs where the node's key and config are. For a gateway in a container, run it there:\n" +
			"docker exec ahto ahto mcp-headers (ahto setup --helper-prefix \"docker exec ahto\" writes that).",
		Flags: []ucli.Flag{listenFlag, memberFlag, grantsFlag},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			agent, err := agentGrantsOf(cmd)
			if err != nil {
				return err
			}
			h, err := mcpHeaders(ctx, cfg, gatewayTarget(cfg, cmd), agent)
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

// grantsFlag picks the rights of the agent credential: a preset or a list of grant names.
var grantsFlag = &ucli.StringFlag{Name: "grants", Usage: "sign in with the agent credential holding these grants: a preset (" + strings.Join(identity.AgentPresets(), ", ") + ") or a list such as read,tasks.write, instead of the node's key"}

// agentGrantsOf is the agent credential --member or --grants names, nil for the node's key.
// --member is --grants member; naming both with different rights is an error.
func agentGrantsOf(cmd *ucli.Command) (*identity.AgentGrants, error) {
	spec := cmd.String("grants")
	switch {
	case spec == "" && !cmd.Bool("member"):
		return nil, nil
	case spec == "":
		spec = "member"
	}
	g, err := identity.ParseAgentGrants(spec)
	if err != nil {
		return nil, fmt.Errorf("--grants: %w", plain(err))
	}
	if cmd.Bool("member") && g.Key != "member" {
		return nil, fmt.Errorf("--member is --grants member, which differs from --grants %s", spec)
	}
	return &g, nil
}

// mcpHeaders is the headers for the gateway at addr: the session when identity is on, else
// the write token. With agent, the session is that agent credential's. An error never
// carries a secret.
func mcpHeaders(ctx context.Context, cfg Settings, addr string, agent *identity.AgentGrants) (map[string]string, error) {
	if !protocol.LoopbackAddr(addr) {
		return nil, fmt.Errorf("mcp-headers signs in only to a gateway on this machine, not %s: run it where the gateway and the node key are", addr)
	}
	conn, err := gatewayConn(addr, cfg.Protocol.TLS.CertFile)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if agent != nil {
		return headersWith(ctx, cfg, conn, addr, lakedir.AgentSession(agent.Key), func(ctx context.Context) (string, error) {
			return memberSession(ctx, cfg, conn, addr, lakedir.AgentKey(agent.Key), *agent)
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
		return nil, dialFailed(addr, err)
	}
	if err != nil {
		return nil, plain(err)
	}
	h := map[string]string{}
	switch {
	case session != "":
		h[protocol.SessionHeader] = session
	default:
		// No session: either identity is off, or this machine cannot sign in (a gateway in a
		// container, with no network key here). Ask the gateway, so the second is never
		// mistaken for the first and answered with a write token it ignores.
		if on, _ := identityOn(ctx, cfg, addr); on {
			return nil, errNoSignIn(addr)
		}
		// identity off: a loopback gateway asks writes for its token
		if t, _ := resolveWriteToken(cfg, false); t != "" {
			h[protocol.WriteHeader] = t
		}
	}
	return h, nil
}

// identityOn asks the gateway at addr whether it asks for a sign-in (probeIdentity).
func identityOn(ctx context.Context, cfg Settings, addr string) (bool, error) {
	scheme := "http"
	if cfg.Protocol.TLS.CertFile != "" {
		scheme = "https"
	}
	return probeIdentity(ctx, scheme+"://"+addr+"/mcp")
}

// errNoSignIn is what a caller reads when the gateway asks for a sign-in and this machine
// has no key to make one: the gateway's node key lives where the gateway runs.
func errNoSignIn(addr string) error {
	return plain(fmt.Errorf("the gateway at %s asks for a sign-in, and this machine has no network key to sign in with (the gateway runs elsewhere, such as in a container): "+
		"set the agent up again with the helper run where the gateway is, ahto setup --identity on --helper-prefix \"docker exec <container>\" (it admits the agent's own member key there)", addr))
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
// admitted with the grants g names (ADR 0062; member reads and cannot write). With no key
// yet it makes one: the node's key signs in as the owner, invites for g, and the new key
// joins with the invite. A key that exists but is refused (an owner removed it) is not
// admitted again, since that would undo the removal: the error says so. "" means identity
// is off, or the gateway is not on this machine.
func memberSession(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, keyPath string, g identity.AgentGrants) (string, error) {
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
		return admitAgentKey(ctx, cfg, cc, addr, keyPath, self, g)
	}
	s, refused, err := signInOutcome(identity.SignIn(ctx, cc, k, "", self))
	if refused {
		return "", fmt.Errorf("the gateway refused the agent credential (%s): an owner may have removed it; delete that file to admit a new one: %w", keyPath, plain(err))
	}
	return s, err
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
	if err := filelock.Lock(ctx, f, time.Minute); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("another ahto process is admitting the agent credential: %w", err)
	}
	return func() { _ = f.Close() }, nil
}

// admitAgentKey makes the agent credential at keyPath and has the owner admit it with g's
// grants. The key file is removed again when the join fails, so the next call tries again.
func admitAgentKey(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, keyPath, self string, g identity.AgentGrants) (string, error) {
	owner, err := localSession(ctx, cfg, cc, addr)
	if err != nil || owner == "" {
		return "", err
	}
	inv, err := identityv1.NewIdentityServiceClient(cc).CreateInvite(
		metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, owner),
		&identityv1.CreateInviteRequest{Role: g.Role(), Grants: g.Grants, Ttl: durationpb.New(time.Minute)})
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

// runCredential is the agent.RunCredential for a gateway at addr: a new credential for one
// sandboxed run, admitted through admitAgentKey, that holds read on the one repository whose
// identity key is key and nothing network-wide (RFC 0030, issue 1253, chunk 3). Its device
// key lives in a folder of its own, removed again by revoke, which ends the person it made.
// It never replaces, rotates or touches an existing key, session or token. With identity
// off, or no node key here, it makes none: session "" and a revoke that does nothing.
func runCredential(cfg Settings, cc grpc.ClientConnInterface, addr string, resolve func(repo string) (key string, ok bool)) func(ctx context.Context, repo string) (string, func(context.Context), error) {
	nop := func(context.Context) {}
	return func(ctx context.Context, repo string) (string, func(context.Context), error) {
		if !protocol.LoopbackAddr(addr) {
			return "", nop, nil
		}
		_, self, err := nodeKey(cfg)
		if err != nil {
			return "", nop, nil //nolint:nilerr // no network key: identity cannot be on for this node
		}
		key, ok := resolve(repo)
		if !ok {
			return "", nop, fmt.Errorf("the gateway does not know the repository %s", repo)
		}
		dir, err := os.MkdirTemp("", "ahto-run-credential-*")
		if err != nil {
			return "", nop, err
		}
		keyPath := filepath.Join(dir, "key")
		read, _ := identity.ParseAgentGrants("member")
		session, err := admitAgentKey(ctx, cfg, cc, addr, keyPath, self, read)
		if err != nil || session == "" {
			_ = os.RemoveAll(dir)
			return "", nop, err
		}
		ic := identityv1.NewIdentityServiceClient(cc)
		person := ""
		revoke := func(ctx context.Context) {
			defer func() { _ = os.RemoveAll(dir) }()
			if person == "" {
				return
			}
			owner, err := localSession(ctx, cfg, cc, addr)
			if err != nil || owner == "" {
				return
			}
			_, _ = ic.Revoke(metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, owner),
				&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: person}, Reason: "a sandboxed run ended"})
		}
		// The key joined with network-wide read, the only grant an invite can carry: take that
		// back and grant read on the one repository, before the session is handed on.
		s, err := ic.GetSession(metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, session), &identityv1.GetSessionRequest{})
		if err == nil {
			person = s.GetPerson().GetId()
			err = scopeRead(ctx, cfg, cc, addr, person, key)
		}
		if err != nil {
			revoke(context.WithoutCancel(ctx))
			return "", nop, fmt.Errorf("could not scope the run's credential: %w", plain(err))
		}
		return session, revoke, nil
	}
}

// scopeRead takes network-wide read from person and gives read on the repositories whose
// identity key matches key, as the owner.
func scopeRead(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, person, key string) error {
	if person == "" {
		return fmt.Errorf("the gateway named no person for the credential")
	}
	owner, err := localSession(ctx, cfg, cc, addr)
	if err != nil || owner == "" {
		return cmp.Or(err, errNoSignIn(addr))
	}
	ctx = metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, owner)
	ic := identityv1.NewIdentityServiceClient(cc)
	if _, err := ic.RevokeRole(ctx, &identityv1.RevokeRoleRequest{PrincipalId: person, Grants: []string{"read"}}); err != nil {
		return err
	}
	_, err = ic.GrantRole(ctx, &identityv1.GrantRoleRequest{PrincipalId: person, Role: identityv1.Role_ROLE_MEMBER, Resource: key})
	return err
}
