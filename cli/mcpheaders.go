package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/agent"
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
			"(read and tasks.write), source (read and source.write), network (read and network.read, the P2P listing calls), phone (read and phone.link, the phone link calls) or a list of grant names; each has a key and a session of its own.\n" +
			"It runs where the node's key and config are. For a gateway in a container, run it there:\n" +
			"docker exec ahto ahto mcp-headers (ahto setup --helper-prefix \"docker exec ahto\" writes that).\n" +
			"With --url <gateway> it is for a gateway on another machine you joined (`ahto identity join`): it prints the\n" +
			"session kept for that gateway and, when the gateway no longer knows it, signs in again with the key and keeps the new one.",
		Flags: []ucli.Flag{listenFlag, memberFlag, grantsFlag, remoteHeadersFlag},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			agent, err := agentGrantsOf(cmd)
			if err != nil {
				return err
			}
			if u := cmd.String("url"); u != "" {
				base, file, err := remoteSessionOf(u)
				if err != nil || file == "" {
					if err == nil {
						err = errNoKeyFor(base)
					}
					return err
				}
				h, err := remoteHeaders(ctx, base, file)
				if err != nil {
					return err
				}
				b, _ := json.Marshal(h)
				_, err = fmt.Fprintf(cmd.Root().Writer, "%s\n", b)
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

// remoteHeadersFlag is --url of mcp-headers: a gateway on another machine, joined with the
// default key file, whose kept session is used instead of this node's key.
var remoteHeadersFlag = &ucli.StringFlag{Name: "url", Usage: "the gateway's URL (its MCP endpoint is fine) when you joined it with `ahto identity join`: print its kept session, signing in again if it ended"}

// errNoKeyFor is the answer for a remote gateway nothing was joined at.
func errNoKeyFor(base string) error {
	host := base
	if u, err := url.Parse(base); err == nil {
		host = u.Host
	}
	return fmt.Errorf("no key for %s: run `ahto identity join --url %s --invite <token>`", host, base)
}

// remoteSessionOf is the gateway base of a --url (an MCP endpoint's path and query dropped) and
// the default key file kept for it by `ahto identity join`, "" when there is none. Plain http to
// another machine is refused, as join and login refuse it.
func remoteSessionOf(raw string) (base, file string, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "", fmt.Errorf("--url %q is not an http(s) address", raw)
	}
	base = u.Scheme + "://" + u.Host
	// A host with no key file name, no config folder or no key there: nothing joined, so none kept.
	if file, err = savedKeyFile(base); err != nil || !fileExists(file) {
		return base, "", nil //nolint:nilerr // see above
	}
	if base, err = identity.GatewayBase(base, false); err != nil {
		return "", "", err
	}
	return base, file, nil
}

// remoteHeaders is the ahto-session header of the gateway at base from the session kept beside
// the key file. A session the gateway no longer knows (or none kept) is replaced by signing in
// again with the key, at the gateway pinned in <key>.peer, and kept. The secret is never printed
// by anything but the caller's JSON on stdout.
func remoteHeaders(ctx context.Context, base, file string) (map[string]string, error) {
	if s, ok, err := identity.LoadSession(file); err != nil {
		return nil, err
	} else if ok {
		var got identityv1.GetSessionResponse
		_, err := identity.CallJSON(ctx, http.MethodGet, base+"/v1/identity/session", s, nil, &got)
		var se *identity.StatusError
		switch {
		case err == nil:
			return map[string]string{protocol.SessionHeader: s}, nil
		case !errors.As(err, &se) || se.Status != http.StatusUnauthorized && se.Status != http.StatusForbidden && se.Status != http.StatusNotFound:
			return nil, err // the gateway did not answer: the session may be fine
		}
	}
	peer, have, err := identity.LoadPeer(file)
	if err != nil {
		return nil, err
	}
	if !have {
		return nil, fmt.Errorf("no %s: run `ahto identity login --url %s`", identity.PeerFile(file), base)
	}
	s, err := signInRemote(ctx, base, file, peer)
	if err != nil {
		return nil, fmt.Errorf("sign in again at %s: %w", base, err)
	}
	if err := identity.SaveSession(file, s); err != nil {
		return nil, err
	}
	return map[string]string{protocol.SessionHeader: s}, nil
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
	if agent != nil {
		// No network key here (the gateway runs in a container): the agent key that ahto setup
		// admitted with identity.owner_key_file signs in. With none kept, the usual path says why.
		if _, _, err := nodeKey(cfg); err != nil {
			if h, ok, err := hostAgentHeaders(ctx, cfg, addr, agent); ok || err != nil {
				return h, err
			}
		}
	}
	conn, err := gatewayConn(addr, cfg.Protocol.TLS.CertFile, "")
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
		"set the agent up again, either here with an admin key of that network used once: ahto setup --identity on --owner-key <admin key file> --gateway-peer <peer id> --gateway-network <fingerprint> "+
		"(it admits the agent's own key at the gateway and keeps it in the config folder; take the admin key off this user's disk afterwards, onto removable media or another OS user), "+
		"or with the helper run where the gateway is, ahto setup --identity on --helper-prefix \"docker exec <container>\" (it admits the agent's own member key there)", addr))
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
	var replaced string // the id of the idle session a new sign-in replaces
	if cache != "" {
		b, _ := readIfAny(cache)
		var c cachedSession
		if json.Unmarshal(b, &c) == nil && c.Addr == addr && c.Session != "" {
			resp, err := identityv1.NewIdentityServiceClient(cc).GetSession(
				metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, c.Session), &identityv1.GetSessionRequest{})
			switch status.Code(err) {
			case codes.OK:
				// GetSession answers for an idle session too (it is one of the two calls an idle
				// session may make), so an answer is not proof the next call passes.
				if !sessionIdle(resp.GetSession(), time.Now()) {
					return c.Session, nil
				}
				replaced = resp.GetSession().GetId()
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
	endReplaced(ctx, cc, s, replaced)
	return s, nil
}

// endReplaced ends the session a new sign-in replaced (its id, from GetSession), as the new
// session of the same key, so sessions do not pile up per key. Only that session is ended;
// a failure is logged and never fails the sign-in.
func endReplaced(ctx context.Context, cc grpc.ClientConnInterface, session, id string) {
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, revokeTimeout)
	defer cancel()
	if _, err := identityv1.NewIdentityServiceClient(cc).RevokeSession(
		metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, session), &identityv1.RevokeSessionRequest{Id: id}); err != nil {
		log.Warn().Err(err).Msg("the session this sign-in replaced was not ended; it expires by itself")
	}
}

// sessionIdle says whether the gateway reports s as past its idle limit: it needs a
// reauthentication, or its idle expiry is set and passed. Every other call then fails.
func sessionIdle(s *identityv1.Session, now time.Time) bool {
	if s.GetNeedsReauth() {
		return true
	}
	return s.GetIdleExpiresAt() != nil && s.GetIdleExpiresAt().AsTime().Before(now)
}

// memberSession signs in with the agent credential at keyPath: a device key of its own,
// admitted with the grants g names (ADR 0062; member reads and cannot write). With no key
// yet it makes one: the node's key signs in as the owner, invites for g, and the new key
// joins with the invite. A key that exists but is refused (an owner removed it) is not
// admitted again, since that would undo the removal: the error says so. "" means identity
// is off, or the gateway is not on this machine.
func memberSession(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, keyPath string, g identity.AgentGrants) (string, error) {
	s, err := memberSessionOf(ctx, cfg, cc, addr, keyPath, g)
	if err != nil || s == "" {
		return s, err
	}
	// The agent reaches a gateway in a container through its published port, so the gateway
	// sees no caller on its own machine. This node's own list of agent credentials, which the
	// gateway reads, says this one is the node's own agent (identity.LocalAgents, study 0115).
	if err := listLocalAgent(ctx, cfg, cc, addr, keyPath); err != nil {
		return "", err
	}
	return s, nil
}

// listLocalAgent puts the agent credential at keyPath on this node's own list, under the
// name of its key file, so a credential it replaced is dropped. It is done by the process
// that holds the node's key and files, after the owner's sign-in here succeeded; the gateway
// has no call that adds to the list.
func listLocalAgent(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, keyPath string) error {
	n, err := cfg.P2P.Network("")
	if err != nil {
		return fmt.Errorf("the node's own agent list cannot be placed: %w", err)
	}
	owner, err := localSession(ctx, cfg, cc, addr)
	if err != nil || owner == "" {
		return plain(fmt.Errorf("the agent credential is not on this node's own agent list: the node owner could not sign in here (%w)", cmp.Or(err, errNoSignIn(addr))))
	}
	k, _, err := p2p.LoadEd25519(keyPath, false)
	if err != nil {
		return fmt.Errorf("the agent credential is not on this node's own agent list: its key cannot be read: %w", err)
	}
	cred, err := p2p.KeyV2(k)
	if err != nil {
		return err
	}
	return identity.SetLocalAgent(ctx, cfg.P2P.LocalAgentsPath(n), filepath.Base(keyPath), cred)
}

func memberSessionOf(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, keyPath string, g identity.AgentGrants) (string, error) {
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
	return admitKey(ctx, cfg, cc, addr, keyPath, self, g, false)
}

// admitKey is admitAgentKey; with keep a failed join leaves the key file, since the gateway
// may have made the person and lost the answer, and only the key finds that person again
// (a run credential's caller removes the key once it knows the person is gone).
func admitKey(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, keyPath, self string, g identity.AgentGrants, keep bool) (string, error) {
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
		err = identity.JoinWithKey(ctx, cc, k, inv.GetToken(), "")
	}
	if err != nil {
		if !keep {
			_ = os.Remove(keyPath)
		}
		return "", fmt.Errorf("could not admit the agent credential: %w", plain(err))
	}
	return identity.SignIn(ctx, cc, k, "", self)
}

// runCredentialsDir holds one folder per run credential, each with the credential's device
// key and a lock held while its run lives. It is what makes a run credential recognisable:
// a sweep revokes the person whose key a folder holds, and no other person. A run killed
// with the gateway leaves its folder, and the next run's sweep ends it.
// It is in the gateway's data folder, next to the agent key, so a reboot or a temp cleaner
// does not lose it; with no data folder it falls back to the temp folder.
func runCredentialsDir() string {
	if k := lakedir.AgentKey("member"); k != "" {
		return filepath.Join(filepath.Dir(k), "run-credentials")
	}
	return filepath.Join(os.TempDir(), "ahto-run-credentials")
}

// revokeTimeout bounds the calls that end a run credential, which must not hang a run's end.
const revokeTimeout = 30 * time.Second

// repoKey adapts a ResolveRepo (id, key, ok), such as source.Server.ResolveRepo, to the
// (key, ok) runCredential asks for.
func repoKey(resolve func(string) (string, string, bool)) func(string) (string, bool) {
	return func(repo string) (string, bool) { _, key, ok := resolve(repo); return key, ok }
}

// runCredential is the agent.RunCredential for a gateway at addr: a new credential for one
// sandboxed run, admitted through admitAgentKey, that holds read on the one repository whose
// identity key resolve answers and nothing network-wide (RFC 0030, issue 1253, chunk 3). An
// invite cannot carry a scoped grant, so the key joins with network-wide read and the owner
// takes that back and grants the scoped read at once; any failure after the key joined ends
// the person (revokeRunKey, by the key, so even a join whose answer was lost is ended). It
// never replaces, rotates or touches an existing key, session or token. With identity off, or
// no node key, it makes none: session "" and a revoke that does nothing.
func runCredential(cfg Settings, cc grpc.ClientConnInterface, addr string, resolve func(repo string) (key string, ok bool)) func(ctx context.Context, repo string, ttl time.Duration) (string, func(context.Context), error) {
	nop := func(context.Context) {}
	return func(ctx context.Context, repo string, ttl time.Duration) (string, func(context.Context), error) {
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
		sweepRunCredentials(ctx, cfg, cc, addr, self)
		rc, err := newRunKey()
		if err != nil {
			return "", nop, err
		}
		end := func(ctx context.Context) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
			defer cancel()
			if err := revokeRunKey(ctx, cfg, cc, addr, self, rc.dir); err != nil {
				// The folder stays, so the next sweep tries again. The error has no secret.
				log.Warn().Err(err).Str("dir", rc.dir).Msg("a run's ahto credential was not revoked; the next run retries")
			}
			rc.release()
		}
		read, _ := identity.ParseAgentGrants("member")
		session, err := admitKey(ctx, cfg, cc, addr, rc.keyPath(), self, read, true)
		if err == nil && session != "" {
			err = scopeRunKey(ctx, cfg, cc, addr, session, key, ttl)
		}
		if err != nil || session == "" {
			end(ctx) // the key may have joined before it failed: end whoever it is
			return "", nop, err
		}
		return session, end, nil
	}
}

// runKey is a run credential's folder and the lock that says its run is alive.
type runKey struct {
	dir  string
	lock *os.File
}

func (k *runKey) keyPath() string { return filepath.Join(k.dir, "key") }

// liveRunKeys are the run keys whose lock is held, by folder. A lock lives as long as its open
// file, and an os.File that nothing refers to is closed by the garbage collector: a run
// whose credential is kept without its revoke func (a caller that dropped it) would then
// lose its lock at some collection, and the next sweep would revoke a live run (issue 1323).
// Holding the key here keeps the lock until release, whatever the caller keeps.
var liveRunKeys sync.Map // folder -> *runKey

// release lets go of the lock: the folder is then the sweep's, if it is still there.
func (k *runKey) release() {
	liveRunKeys.Delete(k.dir)
	_ = k.lock.Close()
}

func newRunKey() (*runKey, error) {
	base := runCredentialsDir()
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(base, "run-*")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // inside the run's own folder
	if err == nil {
		err = filelock.Lock(context.Background(), f, 5*time.Second) // a sweep may hold it for an instant
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	k := &runKey{dir: dir, lock: f}
	liveRunKeys.Store(dir, k)
	return k, nil
}

// scopeRunKey is the owner's step after the join: the person behind session loses
// network-wide read and gets read on the repository with identity key key.
func scopeRunKey(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, session, key string, ttl time.Duration) error {
	s, err := identityv1.NewIdentityServiceClient(cc).GetSession(
		metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, session), &identityv1.GetSessionRequest{})
	if err != nil {
		return fmt.Errorf("could not scope the run's credential: %w", plain(err))
	}
	if err := scopeRead(ctx, cfg, cc, addr, s.GetPerson().GetId(), key, ttl); err != nil {
		return fmt.Errorf("could not scope the run's credential: %w", plain(err))
	}
	return nil
}

// revokeRunKey ends the person the key in dir signs in as, then removes dir. A key that was
// never admitted, or whose person is already ended, is nothing to revoke. Any other failure
// leaves dir for the next sweep and is returned.
func revokeRunKey(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, self, dir string) error {
	k, _, err := p2p.LoadEd25519(filepath.Join(dir, "key"), false)
	if err != nil {
		return os.RemoveAll(dir) // no key was made: nothing joined
	}
	session, refused, err := signInOutcome(identity.SignIn(ctx, cc, k, "", self))
	switch {
	case err != nil && !refused:
		return plain(err)
	case refused, session == "": // not admitted, or already revoked, or identity is off
		return os.RemoveAll(dir)
	}
	ic := identityv1.NewIdentityServiceClient(cc)
	got, err := ic.GetSession(metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, session), &identityv1.GetSessionRequest{})
	if err != nil {
		return plain(err)
	}
	owner, err := localSession(ctx, cfg, cc, addr)
	if err != nil || owner == "" {
		return cmp.Or(plain(err), errNoSignIn(addr))
	}
	if _, err := ic.Revoke(metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, owner),
		&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: got.GetPerson().GetId()}, Reason: "a sandboxed run ended"}); err != nil {
		return plain(err)
	}
	return os.RemoveAll(dir)
}

// sweepRunCredentials revokes the credentials of runs that no longer live (the gateway was
// killed or restarted): every folder in runCredentialsDir whose lock is free. A folder in
// the middle of being made (no key yet, under a minute old) is left. Failures are logged.
func sweepRunCredentials(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, self string) {
	entries, _ := os.ReadDir(runCredentialsDir())
	for _, e := range entries {
		dir := filepath.Join(runCredentialsDir(), e.Name())
		f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR, 0) //nolint:gosec // a folder of this sweep's own directory
		if err != nil {
			continue
		}
		if filelock.Lock(ctx, f, 0) == nil {
			_, serr := os.Stat(filepath.Join(dir, "key"))
			if di, derr := e.Info(); serr == nil || (derr == nil && time.Since(di.ModTime()) > time.Minute) {
				c, cancel := context.WithTimeout(ctx, revokeTimeout)
				if err := revokeRunKey(c, cfg, cc, addr, self, dir); err != nil {
					log.Warn().Err(err).Str("dir", dir).Msg("a leftover run credential was not revoked")
				}
				cancel()
			}
		}
		_ = f.Close()
	}
}

// scopeRead takes network-wide read from person and gives read on the repositories whose
// identity key matches key, as the owner. A ttl above zero ends that grant by itself (the
// expiring grants of RFC 0047, D9); 0 gives it for good.
func scopeRead(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr, person, key string, ttl time.Duration) error {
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
	_, err = ic.GrantRole(ctx, &identityv1.GrantRoleRequest{PrincipalId: person, Role: identityv1.Role_ROLE_MEMBER, Resource: key, Ttl: durationpb.New(ttl)})
	return err
}

// sandboxMCP is what a sandboxed run needs to be given ahto's MCP (RFC 0030, issue 1253):
// the gateway's own loopback base URL for /mcp and the run credential for it. Both are empty
// when this gateway is not plain http on a loopback address (a TLS gateway, or one on another
// interface), and a run that asks for MCP is then refused. resolve is source.ResolveRepo.
func sandboxMCP(cfg Settings, resolve func(string) (string, string, bool)) (string, agent.RunCredential) {
	addr := gatewayAddr(cfg.Protocol.Listen)
	if resolve == nil || cfg.Protocol.TLS.CertFile != "" || !protocol.LoopbackAddr(addr) {
		return "", nil
	}
	mint := func(ctx context.Context, repo string, ttl time.Duration) (string, func(context.Context), error) {
		cc, err := gatewayConn(addr, "", "")
		if err != nil {
			return "", nil, err
		}
		session, revoke, err := runCredential(cfg, cc, addr, repoKey(resolve))(ctx, repo, ttl)
		if err != nil {
			_ = cc.Close()
			return "", nil, err
		}
		return session, func(ctx context.Context) { revoke(ctx); _ = cc.Close() }, nil
	}
	return "http://" + addr, mint
}
