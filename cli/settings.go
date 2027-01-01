package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	rtdebug "runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/debug"
	"github.com/inorbithr/ahto/src/decide"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/function"
	historystore "github.com/inorbithr/ahto/src/history"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/logger"
	"github.com/inorbithr/ahto/src/mail"
	"github.com/inorbithr/ahto/src/monitor"
	"github.com/inorbithr/ahto/src/nodestats"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/picture/pictureservice"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/record/duck"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/safego"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/firecracker"
	"github.com/inorbithr/ahto/src/selfreview"
	"github.com/inorbithr/ahto/src/settings"
	"github.com/inorbithr/ahto/src/source"
	"github.com/inorbithr/ahto/src/task"
	"github.com/inorbithr/ahto/src/webui"
)

// Settings is what the ahto command line loads: the base config and one section per
// part of the system.
type Settings struct {
	config.Config `yaml:",inline"`

	// Public is public mode, for a gateway others reach: errors leave out what only
	// helps on the owner's machine, such as DuckDB's text for a failed query. Off by
	// default; AHTO_PUBLIC turns it on.
	Public bool `yaml:"public"`

	// NeverShare are repository identity-key globs (host/path) that no share glob, scoped
	// grant, dispatch list, bundle publish or peer fetch may let out of this node, kept apart
	// from the membership log because it describes this node's own data (atlas/rfc/0062). The
	// owner on this machine still reads them. Empty by default; a change is taken on a reload (SIGHUP) and is checked by Validate first.
	NeverShare []string `yaml:"never_share"`

	// Protocol is the gateway.
	Protocol protocol.Settings `yaml:"protocol"`

	// Adapters are the databases and files ahto reads and writes, by name; see
	// package adapters. `ahto migrate` runs their schema migrations.
	Adapters adapters.Settings `yaml:"adapters"`

	// Lake is where crawled repositories are kept; see package lake.
	Lake lake.Settings `yaml:"lake"`

	// P2P is the peer-to-peer node `ahto serve` runs when p2p.enabled is set; see
	// package p2p and atlas/rfc/0008.
	P2P p2p.Settings `yaml:"p2p"`

	// Agents are the coding agents the gateway runs for loopback clients; see package
	// agent and atlas/rfc/0016. A key comes from the environment, for example
	// AHTO_AGENTS_DEEPSEEK_API_KEY, or AHTO_AGENTS_MY_LLM_API_KEY for agents.custom.my-llm.
	Agents agent.Settings `yaml:"agents"`

	// Decide is the typed decision service: a state and typed questions in, answers with
	// probabilities out; see package decide and atlas/rfc/0039. The hosted provider's key
	// comes from the environment as AHTO_DECIDE_JEV_API_KEY. A change needs a restart.
	Decide decide.Settings `yaml:"decide"`

	// Tasks is the node's task tree; see package task and atlas/rfc/0020. Only
	// `ahto serve` opens its file.
	Tasks task.Settings `yaml:"tasks"`

	// Source is what the source service asks outside the lake: source.pulls (atlas/rfc/0071).
	Source source.Settings `yaml:"source"`

	// Debug is the debugger's store of telemetry and crashes; see package debug and
	// atlas/rfc/0021. Only `ahto serve` opens its file.
	Debug debug.Settings `yaml:"debug"`

	// Runs is the node's run table: every agent run the gateway starts is a row with
	// its events; see package runs and atlas/rfc/0024. Only `ahto serve` opens its file.
	Runs runs.Settings `yaml:"runs"`

	// History keeps what the owner's agent programs sent and got back, on this machine; see
	// package history and atlas/rfc/0053. Off by default; only `ahto serve` opens its file.
	History historystore.Settings `yaml:"history"`

	// SelfReview is the nightly self-review switch; see atlas/rfc/0040. Off by default.
	SelfReview selfreview.Settings `yaml:"self_review"`

	// Identity is the node's sign-in settings: the company sign-in providers' client secret
	// files (atlas/rfc/0059) and the command line's own owner key (ownerKey, ADR 0087); see
	// package identity.
	Identity identity.Settings `yaml:"identity"`

	// Monitors are the checks the gateway runs on a timer and keeps a series of; see
	// package monitor and atlas/rfc/0057. With none, nothing runs and no file is made.
	Monitors monitor.Settings `yaml:"monitors"`

	// Mail is the SMTP server mail goes through; see package mail and atlas/rfc/0072.
	// Off unless mail.smtp.host is set. No web page and no API may change it.
	Mail mail.Settings `yaml:"mail"`
}

// WithholdSecrets keeps the variables that hold a secret only ahto reads from every
// program it starts (load calls it).
func (s Settings) WithholdSecrets() { s.Mail.Withhold() }

// PublicMode reports public mode, for what runs before the gateway is built (startPerf).
func (s *Settings) PublicMode() bool { return s.Public }

// SetDefaults fills the settings env starts from.
func (s *Settings) SetDefaults(env config.Environment) {
	s.Config.SetDefaults(env)
	s.Protocol.SetDefaults()
	s.Lake.SetDefaults()
	s.P2P.SetDefaults()
	s.Agents.SetDefaults()
	s.Decide.SetDefaults()
	s.Tasks.SetDefaults()
	s.Debug.SetDefaults()
	s.Runs.SetDefaults()
	s.History.SetDefaults()
	s.Monitors.SetDefaults()
	s.Mail.SetDefaults()
}

// printOnlyKey marks a context whose command only prints the settings (printOnly).
type printOnlyKey struct{}

// printOnly reports whether ctx belongs to a command that only prints the settings. Before sets it
// for `config`, so the loader skips the checks that read this machine's key files.
func printOnly(ctx context.Context) bool { v, _ := ctx.Value(printOnlyKey{}).(bool); return v }

// Validate reports every problem of the settings, with the host-state checks.
func (s Settings) Validate() error { return s.ValidateContext(context.Background()) }

// ValidateContext is Validate; for a print-only command (printOnly) it leaves out the check of the
// CA key file, which lives in one user's data dir (the shape checks stay).
func (s Settings) ValidateContext(ctx context.Context) error {
	// The query engine may read every file under lake.dir (query.Engine.LockDown), so
	// the run table, which holds prompts and tool output, must live elsewhere.
	return errors.Join(s.Config.Validate(), s.Protocol.Validate(), s.Adapters.Validate(), s.Lake.Validate(), s.P2P.Validate(), s.Agents.Validate(), s.Decide.Validate(), s.Tasks.Validate(), s.Source.Validate(), s.Debug.Validate(), s.Runs.Validate(), s.Runs.Outside("lake.dir", s.Lake.Dir), s.Monitors.Validate(), s.History.Validate(), s.History.Outside("lake.dir", s.Lake.Dir), p2p.CheckNeverShare(s.NeverShare, s.P2P.Networks, s.Agents.Dispatch.Repos), s.Mail.Validate(), s.Mail.CheckOrigin(s.Protocol.Origins), s.neverNeedsSignIn(), s.publicAuthority(!printOnly(ctx)))
}

// neverNeedsSignIn refuses never_share on a gateway others reach (public, or protocol.allow_remote)
// with sign-in off: without identity it cannot tell a remote caller from the owner, so the list
// would bar nothing there (atlas/rfc/0062). Sign-in is on when p2p runs a network whose
// authority member this node is.
func (s Settings) neverNeedsSignIn() error {
	if len(s.NeverShare) == 0 || (!s.Public && !s.Protocol.AllowRemote) {
		return nil
	}
	if s.P2P.Enabled && slices.ContainsFunc(s.P2P.Networks, func(n p2p.Network) bool { return n.Authority.Member }) {
		return nil
	}
	return errors.New("never_share is set on a gateway others reach (public or protocol.allow_remote) with sign-in off, where it would bar nothing: turn sign-in on (p2p authority member) or keep the gateway on loopback")
}

// publicAuthority keeps a public node's sign-in apart from any network it only belongs to (atlas/rfc/0059,
// section 14). A public node that is also a relay or bootstrap member of a network someone else runs must
// never take that network's membership log as its identity: whoever admins that network would then admin
// the node, and every person it signs in would join that network. So the network whose authority.member is
// set must be one this node founded, shown by the CA key it holds: the key file at p2p's CAKeyPath must
// load and its public key must be the network's ca. A bootstrap node's entry (id, ca, announce, listen) has
// no bootstrap list either, so the list proves nothing. No other network of the node may be the same one
// (same id or ca). Key material is never printed. holdsKey false skips the CA key check, for a command
// that only prints the settings, which may run as another user than the node's.
func (s Settings) publicAuthority(holdsKey bool) error {
	if !s.Public || !s.P2P.Enabled {
		return nil
	}
	var errs []error
	for i, n := range s.P2P.Networks {
		if !n.Authority.Member {
			continue
		}
		if holdsKey && !s.holdsOwnCA(n) {
			errs = append(errs, fmt.Errorf("p2p.networks[%d] (%s): a public node's sign-in network must be one this node founded, but this node holds no CA key that matches its ca (%s): a public node that relays for another network must not use that network as its identity; give the node its own network for sign-in", i, n.ID, s.P2P.CAKeyPath(n)))
		}
		for j, o := range s.P2P.Networks {
			if j != i && (o.ID == n.ID || n.CA != "" && o.CA == n.CA) {
				errs = append(errs, fmt.Errorf("p2p.networks[%d] (%s) is the same network as p2p.networks[%d] (%s): a public node's sign-in network must not be one of its other p2p networks", i, n.ID, j, o.ID))
			}
		}
	}
	return errors.Join(errs...)
}

// holdsOwnCA reports whether the CA key file of n loads and its public key is n's ca.
func (s Settings) holdsOwnCA(n p2p.Network) bool {
	k, _, err := p2p.LoadEd25519(s.P2P.CAKeyPath(n), false)
	return err == nil && n.CA != "" && p2p.FormatCA(k.Public().(ed25519.PublicKey)) == n.CA
}

// debuggerOnly are the Debugger's RPCs no MCP client may call. A probe goes live only
// when a person approves it in the browser: an agent may ask for one, never approve it
// (atlas/studies/0030). The agent session log and the agent tap are what agents did: the
// Debugger reads them, an agent never reads another one's, and only a loopback gateway
// serves them (atlas/prd/0005, RFC 0045).
var debuggerOnly = []string{
	"debug.ApproveProbe",
	"debug.ListAgentSessions", "debug.GetAgentSession",
	"debug.ListAgentTraffic", "debug.WatchAgentTraffic", "debug.GetAgentTurn", "debug.GetAgentEfficiency",
}

// gateway builds the gateway from the settings in the context, with the source service
// over the lake (src/source) and the function service (src/function) over its functions
// folder. With m (identity on) it serves m's IdentityService and authorizes every call
// with it. net is the P2PService over the running networks; nil serves one with none.
// start loads both and answers the source service's warm-up signal (source.Server.Warmed);
// closeAll closes everything.
func gateway(ctx context.Context, cmd *ucli.Command, m *member, net *p2p.Server) (g *protocol.Gateway, start func() <-chan struct{}, closeAll func(), err error) {
	cfg, _ := config.FromContext[Settings](ctx)
	if cmd.IsSet("listen") {
		cfg.Protocol.Listen = cmd.String("listen")
	}
	// A stdio client is the process that started this one, and no port is bound: it has
	// the rights of a loopback client, whatever the listen address and allow_remote say.
	if cmd.IsSet("stdio") && cmd.Bool("stdio") {
		cfg.Protocol.Listen, cfg.Protocol.AllowRemote = protocol.DefaultListen, false
	}
	// Without identity the gateway has no caller to authorize, so it mints a write token:
	// every write (a non-read-only rpc, on every surface) must carry it in the Ahto-Write
	// header (atlas/studies/0036). With allow_remote it is minted too, with identity on as
	// well: there it is what proves a caller is on this machine (atlas/adr/0071). It is set
	// before the settings service reads it.
	if token, minted, notKept := resolveWriteTokenKept(cfg, m != nil); token != "" {
		cfg.Protocol.WriteToken = token
		if minted {
			logWriteTokenMinted(cfg.Protocol.AllowRemote, notKept)
		} else {
			warnShortWriteToken(token)
		}
	}
	// The console token marks the node's own console for the founder sign-in. With sign-in on and
	// no allow_remote no write token is required, so it is the kept one `ahto write-token` prints;
	// it never gates a write. Not kept: no console token, and the founder claim is refused with
	// write_token_required (set protocol.write_token or AHTO_WRITE_TOKEN).
	consoleToken := cfg.Protocol.WriteToken
	if consoleToken == "" && m != nil {
		if t, _, notKept := resolveWriteTokenKept(cfg, false); notKept == nil {
			consoleToken = t
		}
	}
	src, fns, closeBack, err := backends(ctx, cmd, cfg)
	if err != nil {
		return nil, nil, nil, err
	}
	// AddRepository and function Add may read a folder on this machine only while no
	// remote client can ask.
	src.AllowLocalFolders(!cfg.Protocol.AllowRemote)
	fns.AllowLocalFolders(!cfg.Protocol.AllowRemote)
	// local_roots bounds which folders a local-folder write (add repo, add function) may
	// reach; empty keeps the current behaviour of any absolute path.
	src.SetLocalRoots(cfg.Protocol.LocalRoots)
	fns.SetLocalRoots(cfg.Protocol.LocalRoots)
	src.SetPublic(cfg.Public)
	fns.SetPublic(cfg.Public)
	// ahto's GitHub token may read more than a caller may see, so GetPulls asks who it is
	// (atlas/rfc/0071). Without sign-in, on a gateway others reach, only what the lake holds.
	src.SetPulls(cfg.Source.Pulls.Repos, &forge.Client{Token: task.TokenSource(cfg.Tasks.Issues, cfg.Lake.Git)}, func(ctx context.Context, repo, now string) bool {
		if m != nil {
			return m.svc.MayReadRepo(ctx, repo, now)
		}
		if !cfg.Public && !cfg.Protocol.AllowRemote {
			return true
		}
		_, _, held := src.ResolveRepo(repo)
		return held
	})
	agents := agent.NewRegistry(cfg.Agents, agent.Options{Version: cmd.Root().Version, SavedMCP: savedMCP(ctx)})
	ags := agent.NewServer(agents)
	ags.SetPublic(cfg.Public)
	ags.AllowRemote(cfg.Protocol.AllowRemote)
	if m != nil {
		ags.SetStanding(m.svc.Standing) // a caller that is not an admin reads the runs it started
	}
	dec := decide.NewServer(cfg.Decide, ags)
	dec.SetPublic(cfg.Public)
	dec.SetWarn(func(msg string) { log.Warn().Msg(msg) })
	dec.AllowRemote(cfg.Protocol.AllowRemote)
	set, err := settingsService(ctx, cmd, cfg, agents, m, net)
	if err != nil {
		closeBack()
		return nil, nil, nil, err
	}
	mons, err := monitorService(ctx, cmd, cfg, set, m)
	if err != nil {
		closeBack()
		return nil, nil, nil, err
	}
	closeBack0 := closeBack
	closeBack = func() { mons.Close(); closeBack0() }
	ts, peer, identifyTasks, closeTasks := taskService(ctx, cmd, cfg, func(name string) (string, bool) {
		_, key, ok := src.ResolveRepo(name)
		return key, ok
	})
	ts.SetPublic(cfg.Public)
	// The full view of a role is the tasks.write grant's; with sign-in off every caller is
	// the owner's own machine and has it.
	ts.WithRoleView(func(ctx context.Context) bool { return m == nil || m.svc.MayWriteTask(ctx, "") })
	ts.WithBlobView(func(ctx context.Context, sha string) bool { return m == nil || m.svc.MayReadBlob(ctx, sha) })
	ags.SetTasks(func(ctx context.Context, id string) (bool, error) { // a run ties to a task the caller may write
		_, ok := ts.RepositoryOf(id)
		return ok && (m == nil || m.svc.MayWriteTask(ctx, id)), nil
	})
	closeTable, closeDispatch := runTable(ctx, cmd, cfg, ags, dec, src, m, peer), dispatch(ctx, cmd, cfg, ags, m, net, src.ResolveRepo)
	closeRuns := func() { closeDispatch(); closeTable() }
	dbg, closeDebug, err := debugService(ctx, cmd, cfg, src, memberSnapshot(m))
	if err != nil {
		closeRuns()
		closeTasks()
		closeBack()
		return nil, nil, nil, err
	}
	// The debugger has no sign-in: a public gateway, or one remote clients reach, leaves
	// its rpcs out of the catalog (base.Info lists them in denied_rpcs), and the service
	// refuses them as well in case a policy lets them back in.
	// GetNodeStats is the exception (atlas/rfc/0037): with sign-in on an admin may still
	// read it, so there only the other rpcs are denied, by name; without sign-in it is
	// denied with the rest.
	if cfg.Public || (cfg.Protocol.AllowRemote && m == nil) {
		cfg.Protocol.Rpcs.Deny = append(slices.Clip(cfg.Protocol.Rpcs.Deny), debugDeny(m != nil)...)
	}
	// The P2PService names this node's peer IDs, addresses and members in each network:
	// without identity to say who is an admin, only a loopback caller may read it.
	if net == nil {
		net = p2p.NewServer(nil, nil)
	}
	net.WithOps(p2pOps(ctx))
	if denyP2P(cfg, m != nil) {
		cfg.Protocol.Rpcs.Deny = append(slices.Clip(cfg.Protocol.Rpcs.Deny), p2p.Name+".*", p2p.PhoneLinkName+".*", pictureservice.Name+".*") // the phone link follows the same rule (RFC 0052, issue #1574), and so does the picture service (RFC 0060)
	}
	cfg.Protocol.MCP.Deny = append(slices.Clip(cfg.Protocol.MCP.Deny), debuggerOnly...)
	cfg.Protocol.MCP.Deny = append(cfg.Protocol.MCP.Deny, pictureservice.Name+".*") // the terminal app's loopback channel, not an agent tool (RFC 0060)
	var calls *protocol.CallLog
	if !cfg.Public && !cfg.Protocol.AllowRemote {
		calls = protocol.NewCallLog()
	}
	dbg.SetCalls(calls)
	if m != nil {
		dbg.SetAudit(func(action, person, target string, err error) { m.svc.Note(action, person, target, err) })
		dbg.RequireSignIn(true)
	} else {
		dbg.SetAudit(func(action, person, target string, err error) {
			log.Info().Str("action", action).Str("person", person).Str("probe", target).AnErr("error", err).Msg("debugger")
		})
	}
	started := time.Now()
	setStats := func(s p2p.Settings) {
		cfg := cfg
		cfg.P2P = s
		dbg.SetNodeStats(nodeStats(cmd, cfg, m, net, started))
	}
	setStats(cfg.P2P)
	if net != nil { // networking goes on and off while the gateway runs: these follow the node's key
		net.OnApplied(func(s p2p.Settings) { identifyTasks(s); setStats(s) })
	}
	hist, closeHistory := historyService(ctx, cmd, cfg)
	closeSources := closeBack
	closeBack = func() { closeDebug(); closeSources(); closeRuns(); closeTasks(); closeHistory() }
	local := make([]protocol.Local, 0, 10)
	for _, l := range []func() (protocol.Local, error){src.Local, src.Security().Local, src.Deps().Local, fns.Local, set.Local, ags.Local, dec.Local, ts.Local, ts.Artifacts().Local, dbg.Local, net.Local, mons.Local, pictureservice.New().Local, hist.Local} {
		one, err := l()
		if err != nil {
			closeBack()
			return nil, nil, nil, err
		}
		local = append(local, one)
	}
	ph := net.Phone() // RFC 0052: always served by `ahto serve`; off, it answers phone_link_disabled with why
	if ph != nil {
		one, err := ph.Local()
		if err != nil {
			closeBack()
			return nil, nil, nil, err
		}
		local = append(local, one)
	}
	surfaces := append(src.Surfaces(), fns.Surfaces()...)
	if m != nil { // the browser's two routes of the provider sign-in, on the one mux (RFC 0059)
		sf, err := wireSignIn(cfg, m, ph)
		if err != nil {
			closeBack()
			return nil, nil, nil, err
		}
		if sf != nil {
			surfaces = append(surfaces, sf)
		}
	}
	if cmd.Name == "serve" { // the host probe runs once, off the request path, so GetSandbox only reads it
		go sandbox.Probe(sandboxProbeOptions(cfg))
	}
	opts := protocol.Options{
		ConsoleToken:    consoleToken,
		Version:         cmd.Root().Version,
		Environment:     string(cfg.Env),
		Logger:          log.Logger,
		Public:          cfg.Public,
		Parsed:          parsedLanguages(),
		RestartsRecent:  restartsFrom(ctx).Recent,
		LastUncleanStop: restartsFrom(ctx).LastUncleanText(),
		Builds:          src.BuildLog().Builds,
		SpillHits:       src.BuildLog().SpillCapHits,
		Surfaces:        surfaces,
		Binary:          src.Binaries(),
		MCPResult:       ts.Artifacts().MCPResult,
		UI:              webApp(cmd),
		Calls:           calls,
		Features:        features(cfg, m, net),
		Sandbox:         func() *sandbox.Report { return sandbox.Probe(sandboxProbeOptions(cfg)) },
		Builtin:         fns.IsBuiltin,
		ResolveRepo:     src.ResolveRepo, // the one hook: identity's scoped roles and the pin both use it
		NotReady: func() (string, string) { // the heads first, then the authority (sign-in needs its genesis)
			if r := src.Loading(); r != "" {
				return source.Name, r
			}
			if m != nil {
				if r := m.svc.NotReady(); r != "" {
					return "identity", r
				}
			}
			return "", ""
		},
	}
	if net != nil {
		logUnmatchedNever(net.Shares(), src.AnyRepoKey)
	}
	if m != nil {
		opts.NodeCredential = func() string { return hex.EncodeToString(m.owner) }
		m.svc.Public, m.svc.Origins, m.svc.TesterLimits = cfg.Public, cfg.Protocol.Origins, cfg.Protocol.Limits.Tester
		m.svc.Owner, m.svc.Remote = m.owner, cfg.Protocol.AllowRemote // a gateway open to remote callers mints no one-time code
		m.svc.Builtin = fns.IsBuiltin
		m.svc.AnyRepoKey = src.AnyRepoKey
		m.svc.Resolve = opts.ResolveRepo                      // a scoped role holds for the repository a call resolves to
		m.svc.Shares, m.svc.Network = net.Shares(), m.network // a member reads what the share list gives its network
		m.svc.TaskRepo = ts.RepositoryOf                      // and a scoped tasks.write for the tasks of the repositories its glob matches
		m.svc.TaskRepos, m.svc.ArtifactRepos, m.svc.BlobBarred = ts.RepositoriesOf, ts.ArtifactRepositoriesOf, ts.BlobBarred
		local = append(local, m.svc.Local())
		opts.Authorize, opts.Hide, opts.Holds, opts.Recheck, opts.Authority, opts.Grants = m.svc.Authorize, m.svc.Hide, m.svc.Holds, m.svc.Reauthorize, m.svc.AuthorityStatus, m.svc.Grants
		opts.NamesVisible, opts.Redact, opts.SessionError = m.svc.MayListRepositories, m.svc.Redact, m.svc.SessionError
		opts.Tester = m.svc.Tester
		dbg.SetOpenRepository(m.svc.OpenRepository)
	}
	if m == nil { // no identity service: an identity call says why, and whether a restart brings it (RFC 0059)
		opts.IdentityOff = identityOffReason(ctx)
	}
	opts.Local = local
	if opts.PublishedPeers, err = protocol.ParsePublishedPeers("history.container_peer", cfg.History.ContainerPeer); err != nil {
		closeBack()
		return nil, nil, nil, err
	}
	// Only `ahto serve` keeps the request record in a file (it holds the file lock, as for
	// the task store and the run table); any other gateway keeps it in memory.
	if cmd.Name == "serve" && cfg.Protocol.Limits.Idempotency.Path == "" {
		cfg.Protocol.Limits.Idempotency.Path = protocol.RecordPath()
	}
	if cmd.Name == "serve" {
		tbl, err := duck.Open(ctx, cfg.Protocol.Limits.Idempotency.Path, storeLimits(cfg))
		if err != nil {
			closeBack()
			return nil, nil, nil, err
		}
		opts.Records = tbl
	}
	g, err = protocol.New(ctx, cfg.Protocol, opts)
	if err != nil {
		if opts.Records != nil {
			_ = opts.Records.Close()
		}
		closeBack()
		return nil, nil, nil, err
	}
	if m != nil {
		m.svc.Kick = g.Kick // a removal ends the person's open streams at once, not at the next recheck
	}
	start = func() <-chan struct{} {
		if cmd.Name == "serve" { // only `ahto serve` runs checks: bench and the other in-process gateways make none
			mons.Start(ctx)
		}
		src.Start()
		fns.Start(ctx)
		if !cmd.Bool("stdio") {
			// Only `ahto serve` syncs: bench and the other in-process gateways must not
			// download feeds or hold the lake's write lock.
			startFeeds(ctx, src.Security(), cmd.Name == "serve")
		}
		return src.Warmed()
	}
	return g, start, func() { g.Close(); closeBack() }, nil
}

// logWriteTokenMinted says a write token was created and how to read it, or, when notKept
// is set, that it lasts this run only and why. The token is a secret that gates writes
// (ADR 0027), so its value is never logged: anything that captures stderr (a terminal,
// journald, a log file) would otherwise be able to write.
func logWriteTokenMinted(remote bool, notKept error) {
	what := "identity is off: created a write token for this loopback gateway"
	needs := "A write needs it in the Ahto-Write header"
	if remote {
		what = "protocol.allow_remote is on: created a write token for this gateway"
		needs = "With sign-in off every write needs it in the Ahto-Write header, and a caller counts as on this machine only with it"
	}
	if notKept != nil {
		log.Warn().Msgf("%s, not kept: %v. It lasts this run only and `ahto write-token` cannot print it; %s. Set protocol.write_token or AHTO_WRITE_TOKEN to give clients a token that lasts", what, notKept, needs)
		return
	}
	log.Info().Msgf("%s, kept at %s. %s; `ahto write-token` prints it", what, lakedir.DefaultWriteToken(), needs)
}

// minWriteTokenLen is the length under which a configured write token gets a warning. The
// minted token is 64 hex characters (256 bits).
const minWriteTokenLen = 32

// warnShortWriteToken logs a plain warning when a token the person set (protocol.write_token
// or AHTO_WRITE_TOKEN) is shorter than minWriteTokenLen characters. It never refuses it, so
// no running install breaks, and never logs the token or its length.
func warnShortWriteToken(token string) {
	if len(token) < minWriteTokenLen {
		log.Warn().Msg("the configured write token is shorter than 32 characters; it may be guessed. Use a longer one, or remove it so the gateway mints a 256-bit token (`ahto write-token` prints it)")
	}
}

// resolveWriteToken returns the write token the gateway requires in the Ahto-Write header,
// and whether this call minted it. It is empty only when identity is on and the gateway
// takes no remote callers. With protocol.allow_remote it is minted as for a loopback
// gateway, so an install that opens the gateway is closed for writes from its first start
// and never refuses to start for want of a token (protocol.New refuses that combination for
// a gateway built without the CLI): with sign-in off every write needs it, and with sign-in
// on it is what proves a caller is on this machine (atlas/adr/0071). Order: the config's own
// value, then $AHTO_WRITE_TOKEN, then a token minted once and kept at 0600 under the data
// dir (`ahto write-token` prints it).
func resolveWriteToken(cfg Settings, identity bool) (string, bool) {
	t, minted, _ := resolveWriteTokenKept(cfg, identity)
	return t, minted
}

// resolveWriteTokenKept is resolveWriteToken that also says why a minted token could not be
// kept under the data dir (nil when it was kept, or did not need to be).
func resolveWriteTokenKept(cfg Settings, identity bool) (string, bool, error) {
	if cfg.Protocol.WriteToken != "" {
		return cfg.Protocol.WriteToken, false, nil
	}
	if identity && !cfg.Protocol.AllowRemote {
		return "", false, nil
	}
	if t := strings.TrimSpace(os.Getenv("AHTO_WRITE_TOKEN")); t != "" {
		return t, false, nil
	}
	return persistedWriteToken()
}

// persistedWriteToken reads the write token kept beside the lake under the data dir,
// minting and writing one (0600) the first time. With no data dir, or a data dir it cannot
// write, it mints an in-memory token that lasts the run and says why it was not kept.
func persistedWriteToken() (token string, minted bool, notKept error) {
	path := lakedir.DefaultWriteToken()
	if path == "" {
		return mintToken(), true, errors.New("no data dir (set HOME or XDG_DATA_HOME)")
	}
	t, made, err := lakedir.ReadOrMintToken(path, mintToken)
	if err == nil {
		return t, made, nil
	}
	return mintToken(), true, fmt.Errorf("could not write %s: %w", path, err)
}

// mintToken is 32 random bytes as hex.
func mintToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// taskService is the task service. Of the commands that build the gateway only `ahto
// serve` opens the store, read-write; any other one, or a serve whose store does not
// open (another process holds the file), serves it closed, each call answering
// UNAVAILABLE with the reason. `ahto task` opens it itself (task.go).
//
// peer is the node's id: the one the task store writes its ops as, else its p2p peer
// id, else "local". The run table assigns the node's runs to it, for the life of the process.
// identify gives the store the identity the settings name, as a restart with them would.
func taskService(ctx context.Context, cmd *ucli.Command, cfg Settings, resolve task.RepoResolver) (srv *task.Server, peer string, identify func(p2p.Settings), closeFn func()) {
	o := taskOptions(cfg)
	peer = o.PeerID
	if peer == "" {
		peer = "local"
	}
	if cmd.Name != "serve" {
		return task.NewServer(nil, nil), peer, func(p2p.Settings) {}, func() {}
	}
	cfg.Tasks.Limits = storeLimits(cfg)
	st, err := task.Open(ctx, cfg.Tasks, o)
	if err != nil {
		log.Warn().Err(err).Msg("the task store is not open; the task service answers UNAVAILABLE")
		return task.NewServer(nil, err), peer, func(p2p.Settings) {}, func() {}
	}
	y := task.NewIssueSync(st, &forge.Client{Token: task.TokenSource(cfg.Tasks.Issues, cfg.Lake.Git)}, cfg.Tasks.Issues).SetResolver(resolve)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	safego.Go("issue sync", func() { defer close(done); y.Run(runCtx) })
	swept := make(chan struct{})
	safego.Go("artifact blob sweep", func() {
		defer close(swept)
		st.RunBlobSweep(runCtx, task.BlobGrace, func(err error) { log.Warn().Err(err).Msg("artifact blob sweep failed") })
	})
	identify = func(s p2p.Settings) {
		o := taskOptions(Settings{P2P: s})
		if err := st.SetIdentity(ctx, o.PeerID, o.Sign); err != nil {
			log.Error().Err(err).Msg("the task store keeps the node id it had until the next restart")
		}
	}
	return task.NewServer(st, nil).WithIssues(y), st.PeerID(), identify, func() { stop(); <-done; <-swept; _ = st.Close() }
}

// runTable gives the agent service its run table (package runs, atlas/rfc/0024). Only
// `ahto serve` opens it; any other command records no runs, and the run rpcs answer
// UNAVAILABLE. At start every run still assigned or running is marked lost, whatever
// its peer: serve holds the file lock, so it is the table's only writer, and this
// process holds no run yet, so they died with the last one. (The peer id can change
// between starts: it falls back to "local" while the task store is held.) A ticker then marks
// lost every run whose lease ran out, every runs.expire_every, and another deletes the
// runs that ended more than runs.keep ago, at start and every hour. A table that does not open
// (another process holds the file) leaves Run and Ask answering UNAVAILABLE with the
// reason, rather than run agents nothing records.
func runTable(ctx context.Context, cmd *ucli.Command, cfg Settings, ags *agent.Server, dec *decide.Server, src *source.Server, m *member, peer string) func() {
	if cmd.Name != "serve" {
		return func() {}
	}
	cfg.Runs.Limits = storeLimits(cfg)
	st, err := runs.Open(ctx, cfg.Runs, runs.Options{})
	if err != nil {
		log.Warn().Err(err).Msg("the run table is not open; agent runs answer UNAVAILABLE")
		ags.SetRuns(agent.Runs{Down: err})
		return func() {}
	}
	lost, err := st.LoseMissing(ctx, "", nil, time.Now(), "ahto restarted: the run was not running any more")
	logLost(lost, err)
	ictx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		defer safego.Recover("run expire")
		st.ExpireEvery(ictx, cfg.Runs.ExpireEvery, logLost)
	})
	wg.Go(func() {
		defer safego.Recover("run prune")
		st.PruneEvery(ictx, runs.PruneEvery, cfg.Runs.Keep, func(n int64, err error) {
			if err != nil {
				log.Warn().Err(err).Msg("the run table did not prune its old runs")
				return
			}
			log.Info().Int64("runs", n).Dur("keep", cfg.Runs.Keep).Msg("pruned old runs")
		})
	})
	dec.SetLog(st, func(err error) { log.Warn().Err(err).Msg("the run table missed a decision") })
	ags.SetRuns(agent.RunsFrom(st, cfg.Runs, peer, func(id string, err error) {
		log.Warn().Err(err).Str("run", id).Msg("the run table missed a write")
	}))
	// A network admin reads the table with SQL and the run built-ins (RFC 0033): the
	// agent service's own check, and with identity on a fresh admin session. A member
	// reads the runs it started through the two run built-ins only (RFC 0042, G23).
	src.SetRuns(st, func(ctx context.Context) (string, bool, error) {
		if err := ags.Refuse(ctx); err != nil {
			return "", false, err
		}
		if m != nil {
			return m.svc.Standing(ctx)
		}
		return "", true, nil
	})
	return func() {
		// The runs that outlived their call stop first, and write their final state while the table is open.
		if n := ags.StopKept(); n > 0 {
			log.Warn().Int("runs", n).Dur("waited", agent.KeptStopWait).Msg("kept runs still going at close; their rows are marked lost when their lease runs out")
		}
		src.SetRuns(nil, nil)
		dec.SetLog(nil, nil)
		cancel()
		wg.Wait()
		_ = st.Close()
	}
}

// dispatch sets how the agent service of `ahto serve` sends runs to the peers in
// agents.dispatch.peers, signing in at each with the node key m holds, and takes runs from
// them into Firecracker microVMs when agents.dispatch.accept is on (RFC 0030). With
// host_socket set the sandboxes run in the sandbox host (`ahto sandbox host`), the one
// process that runs as root, and this gateway runs as its user (RFC 0028). The gateway
// never opens the provider itself, so it never needs root.
func dispatch(ctx context.Context, cmd *ucli.Command, cfg Settings, ags *agent.Server, m *member, net *p2p.Server, resolve func(string) (string, string, bool)) func() {
	ags.SetDispatch(dispatchOptions(ctx, cmd, cfg, m, net, resolve))
	return func() {}
}

// dispatchOptions builds the options dispatch sets: empty unless the command is `ahto serve`.
func dispatchOptions(ctx context.Context, cmd *ucli.Command, cfg Settings, m *member, net *p2p.Server, resolve func(string) (string, string, bool)) agent.DispatchOptions {
	if cmd.Name != "serve" {
		return agent.DispatchOptions{}
	}
	o := memberDispatch(m, net)
	o.MCPBase, o.MCPCredential = sandboxMCP(cfg, resolve)
	fc := cfg.Agents.Dispatch.Firecracker
	switch {
	case !cfg.Agents.Dispatch.Accept:
	case fc.HostSocket != "":
		// The sandbox host runs as root; this gateway reaches it as its own user.
		p, err := firecracker.NewRemote(ctx, fc.HostSocket)
		if err != nil {
			log.Warn().Err(err).Msg("the sandbox host is not reachable; this peer takes no dispatched run")
			break
		}
		o.Providers = map[string]sandbox.Provider{agent.DefaultProvider: p}
	case fc.Kernel != "" || fc.Rootfs != "" || fc.Jailer != "":
		// The gateway never runs the jailer itself: that would run all of it as root.
		log.Warn().Msg("agents.dispatch.firecracker names the jailer's files; run `ahto sandbox host` with them " +
			"and set host_socket instead; this peer takes no dispatched run")
	}
	return o
}

// memberDispatch is the part of the dispatch options that comes from m, the identity of
// this node: how it signs in at a peer, when a run it took stops, and the network and
// share list that gate a run a peer sends it. Without identity (m nil) it is empty, and a
// node with no identity takes no dispatched run at all.
func memberDispatch(m *member, net *p2p.Server) agent.DispatchOptions {
	var o agent.DispatchOptions
	if m == nil {
		return o
	}
	o.SignIn = func(ctx context.Context, cc grpc.ClientConnInterface, peerID string) (string, error) {
		fp, err := m.svc.Fingerprint()
		if err != nil {
			return "", err
		}
		return identity.SignIn(ctx, cc, m.key, fp, peerID)
	}
	// A run another peer dispatched here stops once its caller is no longer an admin.
	o.Recheck = m.svc.Recheck
	shareGate(&o, m, net)
	return o
}

// shareGate has o ask the share list of m's network before it runs work for a caller:
// a caller is a member of m's network, so that network's list gates its runs.
func shareGate(o *agent.DispatchOptions, m *member, net *p2p.Server) {
	if m != nil && net != nil {
		o.Network, o.Shares = m.network, net.Shares()
	}
}

// logLost logs the runs the run table marked lost.
func logLost(lost []runs.Run, err error) {
	for _, r := range lost {
		log.Warn().Str("run", r.ID).Str("agent", r.Agent).Str("reason", r.Error).Msg("run lost")
	}
	if err != nil {
		log.Warn().Err(err).Msg("the run table could not mark lost runs")
	}
}

// denyP2P reports whether the gateway leaves the P2P, phone-link and picture services out of its
// catalog: on a public node always, sign-in on or off (a role does not make a public node's peer
// IDs, addresses and members any safer to list, and the admin who needs them has the CLI on the
// machine, atlas/rfc/0059 section of 2026-12-17), and with protocol.allow_remote while sign-in
// is off, where nothing says who is an admin.
func denyP2P(cfg Settings, signIn bool) bool {
	return cfg.Public || (cfg.Protocol.AllowRemote && !signIn)
}

// debugDeny names the debugger rpcs a public or remote gateway leaves out of its
// catalog: all of them without sign-in, and with it every unary and streaming rpc but
// GetNodeStats, which an admin may read.
func debugDeny(signIn bool) []string {
	if !signIn {
		return []string{"debug.*"}
	}
	d := &debugv1.DebugService_ServiceDesc
	deny := make([]string, 0, len(d.Methods)+len(d.Streams))
	for _, m := range d.Methods {
		if m.MethodName != "GetNodeStats" {
			deny = append(deny, "debug."+m.MethodName)
		}
	}
	for _, st := range d.Streams {
		deny = append(deny, "debug."+st.StreamName)
	}
	return deny
}

// debugService is the debugger (package debug). Like the task service only `ahto serve`
// opens its store. A store that does not open (another process holds the file) serves
// it closed, each call answering UNAVAILABLE with the reason, and the next call tries to
// open it again, so a freed file heals without a restart. A serve on a port also takes
// OTLP/HTTP on --otlp-listen and runs the agent tap on --tap-listen (both loopback only,
// never in public mode or with protocol.allow_remote without sign-in), and prunes the
// store to its retention every hour.
func debugService(ctx context.Context, cmd *ucli.Command, cfg Settings, src debug.Source, snap func() *p2p.Snapshot) (*debug.Server, func(), error) {
	// A token that is missing or too short stops the start, not the first debug call that
	// opens the store.
	var tok string
	if in := cfg.Debug.Ingest; in.On() && cmd.Name == "serve" && !cfg.Public {
		var err error
		if tok, err = in.Token(); err != nil {
			return nil, nil, err
		}
	}
	// With sign-in on (snap is set: the gateway has identity) allow_remote does not close the
	// debugger: the gateway's authorizer answers who may read (atlas/rfc/0021, issue #780).
	remoteClosed := cfg.Protocol.AllowRemote && snap == nil
	if cmd.Name != "serve" || cfg.Public || remoteClosed {
		// Closed: with public mode or allow_remote without sign-in every call is refused, so
		// the store is not even opened, and a receiver or a tap asked for by name is an error.
		for _, f := range []string{"otlp-listen", "tap-listen"} {
			if namedListen(cmd, f) {
				return nil, nil, fmt.Errorf("--%s is off in public mode and with protocol.allow_remote: it has no sign-in", f)
			}
		}
		srv := debug.NewServer(nil, nil, nil)
		srv.SetPublic(cfg.Public)
		srv.AllowRemote(cfg.Protocol.AllowRemote)
		if in := cfg.Debug.Ingest; in.On() && cmd.Name == "serve" {
			if cfg.Public {
				return nil, nil, errors.New("debug.ingest.listen is off in public mode")
			}
			// allow_remote: the debug service stays closed (every read refused), but the
			// token-guarded write-only intake feeds the store (atlas/rfc/0021, 2026-12-04).
			cfg.Debug.Limits = storeLimits(cfg)
			stop, err := remoteIngest(ctx, cfg.Debug, tok)
			return srv, stop, err
		}
		return srv, func() {}, nil
	}
	var (
		mu       sync.Mutex
		closed   bool
		stops    []func()
		stopping = errors.New("the gateway is stopping")
		tap      *agenttap.Tap
	)
	stop := func() {
		mu.Lock()
		defer mu.Unlock()
		closed = true
		for _, f := range stops {
			f()
		}
		stops = nil
	}
	// run starts what an open store needs, the hourly prune and the OTLP receiver, and
	// answers the receiver's address ("" when it is off).
	run := func(srv *debug.Server, st *debug.Store) (string, error) {
		mu.Lock()
		if closed {
			mu.Unlock()
			_ = st.Close()
			return "", stopping
		}
		ictx, cancel := context.WithCancel(ctx)
		stops = append(stops, func() { cancel(); _ = st.Close() })
		mu.Unlock()
		if tap != nil {
			st.SetTap(tap.Ring()) // Claude Code's hook and MCP events become tap packets
		}
		// On a loopback gateway the intake runs beside the loopback receiver.
		if err := startStore(ictx, st, cfg.Debug.Ingest, tok, snap); err != nil {
			return "", err
		}
		addr, err := otlpListen(ictx, cmd, st)
		if addr != "" {
			srv.SetIngest(addr)
			log.Info().Str("addr", "http://"+addr+"/v1/traces").Msg("OTLP/HTTP receiver listening")
		}
		return addr, err
	}
	// Agent calls are read on a loopback gateway only (debug.Server.agentAllowed), so with
	// allow_remote the tap stays off: it would keep what nobody may read.
	if cfg.Protocol.AllowRemote {
		if namedListen(cmd, "tap-listen") {
			return nil, nil, errors.New("--tap-listen is off with protocol.allow_remote: agent traffic is read on this machine only")
		}
	} else {
		var tapStop func()
		var err error
		if tap, tapStop, err = tapListen(ctx, cmd, &cfg.Agents); err != nil {
			return nil, nil, err
		}
		stops = append(stops, tapStop)
	}
	cfg.Debug.Limits = storeLimits(cfg)
	st, err := debug.Open(ctx, cfg.Debug)
	if err != nil {
		log.Warn().Err(err).Msg("the debug store is not open; the debug service answers UNAVAILABLE and tries again on the next call")
		srv := debug.NewServer(nil, err, src)
		srv.SetTap(tap)
		srv.AllowRemote(cfg.Protocol.AllowRemote)
		srv.Reopen(func(rctx context.Context) (*debug.Store, error) {
			st, err := debug.Open(rctx, cfg.Debug)
			if err != nil {
				return nil, err
			}
			if _, err := run(srv, st); err != nil {
				if errors.Is(err, stopping) {
					return nil, err
				}
				log.Warn().Err(err).Msg("the OTLP/HTTP receiver is off")
			}
			log.Info().Str("path", cfg.Debug.Path).Msg("the debug store is open")
			return st, nil
		})
		return srv, stop, nil
	}
	srv := debug.NewServer(st, nil, src)
	srv.SetTap(tap)
	srv.AllowRemote(cfg.Protocol.AllowRemote)
	if _, err := run(srv, st); err != nil {
		stop()
		return nil, nil, err
	}
	return srv, stop, nil
}

// namedListen reports whether serve was given listener flag f by name, with an address.
func namedListen(cmd *ucli.Command, f string) bool {
	a := cmd.String(f)
	return cmd.Name == "serve" && cmd.IsSet(f) && a != "" && a != "off"
}

// startStore runs what an open debug store needs until ctx ends: the hourly prune and,
// when debug.ingest is on, the token-guarded write-only intake.
func startStore(ctx context.Context, st *debug.Store, in debug.Ingest, token string, snap func() *p2p.Snapshot) error {
	safego.Go("debug prune", func() { st.PruneEvery(ctx, time.Hour) })
	if !in.On() {
		return nil
	}
	addr, err := st.ListenIngest(ctx, in, token, senderCheck(snap))
	if err != nil {
		return err
	}
	log.Info().Str("addr", addr).Msg("debug ingest listening (token required, write only)")
	return nil
}

// remoteIngest opens the debug store for a gateway that allows remote callers and serves the
// token-guarded write-only intake from it (startStore). The debug service itself stays
// closed, so nothing can be read back through the gateway. The returned stop closes both.
func remoteIngest(ctx context.Context, set debug.Settings, token string) (func(), error) {
	st, err := debug.Open(ctx, set)
	if err != nil {
		return nil, err
	}
	ictx, cancel := context.WithCancel(ctx)
	if err := startStore(ictx, st, set.Ingest, token, nil); err != nil {
		cancel()
		_ = st.Close()
		return nil, err
	}
	return func() { cancel(); _ = st.Close() }, nil
}

// otlpListen starts the OTLP/HTTP receiver --otlp-listen asks for and answers its
// address, or "" when it is off ("" or "off", or --stdio). The default port may be another
// collector's: then the gateway runs without ingest and says so; an address asked for by
// name that does not bind is an error.
func otlpListen(ctx context.Context, cmd *ucli.Command, st *debug.Store) (string, error) {
	addr := cmd.String("otlp-listen")
	if addr == "" || addr == "off" || cmd.Bool("stdio") {
		return "", nil
	}
	bound, err := st.Listen(ctx, addr)
	if err != nil && !cmd.IsSet("otlp-listen") {
		log.Warn().Err(err).Msg("the OTLP/HTTP receiver is off")
		return "", nil
	}
	return bound, err
}

// storeLimits are the threads and memory the small DuckDB stores (tasks, runs, debug) open
// with: lake.Limits.StoreEngine, the one rule beside the lake engines' (EngineThreads).
func storeLimits(cfg Settings) duckdb.StoreLimits {
	t, m := cfg.Lake.Limits.StoreEngine(runtime.GOMAXPROCS(0), lake.HostMemory())
	return duckdb.StoreLimits{Threads: t, MemoryLimit: m}
}

// taskOptions are what the node gives its task store: with p2p on and its key there, ops
// carry the node's peer id and are signed with its key. `ahto serve` and `ahto task`
// open the store with them.
func taskOptions(cfg Settings) task.Options {
	o := task.Options{Verify: verifyPeer}
	if cfg.P2P.Enabled {
		if n, err := keyNetwork(cfg.P2P); err == nil {
			if key, id, err := p2p.LoadKey(cfg.P2P.KeyPath(n), false); err == nil {
				o.PeerID, o.Sign = id.String(), key.Sign
			}
		}
	}
	return o
}

// verifyPeer checks a signature against the key inside a peer id. An id that holds none (a
// node without p2p names itself local-...) is task.ErrNoKey.
func verifyPeer(id string, msg, sig []byte) error {
	pid, err := peer.Decode(id)
	if err != nil {
		return task.ErrNoKey
	}
	key, err := pid.ExtractPublicKey()
	if err != nil {
		return task.ErrNoKey
	}
	if ok, err := key.Verify(msg, sig); err != nil || !ok {
		return errors.New("the signature is missing or wrong")
	}
	return nil
}

// savedMCP reads agents.mcp.servers as the settings give it now, the saved file included,
// for TestMCPServer: a server added or changed here waits for a restart to run, and the
// test is of what it will run. Nil without a settings tracer in the context.
func savedMCP(ctx context.Context) func(context.Context) (map[string]agent.MCPServer, error) {
	tracer, ok := config.FromContext[Tracer](ctx)
	if !ok {
		return nil
	}
	return func(ctx context.Context) (map[string]agent.MCPServer, error) {
		traced, err := tracer.Trace(ctx, nil)
		if err != nil {
			return nil, err
		}
		for _, t := range traced {
			if t.Key() != "agents.mcp.servers" {
				continue
			}
			data, err := yaml.Marshal(t.Value)
			if err != nil {
				return nil, err
			}
			var servers map[string]agent.MCPServer
			return servers, yaml.Unmarshal(data, &servers)
		}
		return nil, nil
	}
}

// liveSettings are the keys a saved change applies to while the gateway runs. Every
// other key waits for a restart.
var liveSettings = append([]string{"log.level", "log.format"}, append(slices.Clone(p2pKeys), agent.LiveKeys()...)...)

// p2pKeys turn networking, the phone link and what it carries on and off.
var p2pKeys = []string{"p2p.enabled", "p2p.phone.enabled", "p2p.phone.agents", "p2p.phone.terminals", "p2p.phone.requests", "p2p.phone.views"}

// networksInEffect is next when the networks it lists are the ones that run, and else those: a
// network that is founded, joined or left needs no restart, one that carries sign-in does. With
// networking off none runs, and the switch says so.
func networksInEffect(net *p2p.Server, next string) string {
	now := net.Applied()
	if !now.Enabled {
		return next
	}
	var s p2p.Settings
	if err := yaml.Unmarshal([]byte(next), &s.Networks); err != nil {
		return next
	}
	s.SetDefaults()
	held := p2p.Settings{Networks: slices.Clone(now.Networks)}
	held.SetDefaults() // one side may have a default the other leaves out
	if slices.EqualFunc(held.Networks, s.Networks, sameNetwork) {
		return next
	}
	return config.Text(now.Networks)
}

// sameNetwork is whether a and b say the same, both with their defaults. Text writes a list that is
// empty and one that is not there alike; a peer without the word enabled is an enabled one.
func sameNetwork(a, b p2p.Network) bool {
	text := func(n p2p.Network) string {
		n.Peers = slices.Clone(n.Peers) // shared with the settings that run
		for i := range n.Peers {
			on := n.Peers[i].On()
			n.Peers[i].Enabled = &on
		}
		return config.Text(n)
	}
	return text(a) == text(b)
}

// p2pInEffect are the values of p2pKeys and of the networks that hold now: the P2P service changes
// them too.
func p2pInEffect(net *p2p.Server) map[string]func(next string) string {
	of := func(f func(p2p.Settings) bool) func(string) string {
		return func(string) string { return config.Text(net != nil && f(net.Applied())) }
	}
	m := map[string]func(string) string{
		"p2p.enabled":         of(func(s p2p.Settings) bool { return s.Enabled }),
		"p2p.phone.enabled":   of(func(s p2p.Settings) bool { return s.Phone.Enabled }),
		"p2p.phone.agents":    of(func(s p2p.Settings) bool { return s.Phone.Agents }),
		"p2p.phone.terminals": of(func(s p2p.Settings) bool { return s.Phone.Terminals }),
		"p2p.phone.requests":  of(func(s p2p.Settings) bool { return s.Phone.Requests }),
		// On with no word in the settings, so also on where no networking runs.
		"p2p.phone.views": func(string) string { return config.Text(net == nil || net.Applied().Phone.ViewsOn()) },
	}
	if net != nil {
		m["p2p.networks"] = func(next string) string { return networksInEffect(net, next) }
	}
	return m
}

// features says what the settings switch on, for GetInfo capabilities, as it is at the call: the
// phone link goes on and off without a restart, and so do the sign-in providers (RFC 0059).
func features(cfg Settings, m *member, net *p2p.Server) func() []string {
	var link atomic.Pointer[[]string] // the settings of the start hold until the nodes run
	set := func(s p2p.Settings) { c := s.Capabilities(); link.Store(&c) }
	set(cfg.P2P)
	if net != nil {
		net.OnApplied(set)
	}
	return func() []string {
		out := slices.Clone(*link.Load())
		if m != nil {
			out = append(out, "identity")
			out = append(out, m.svc.SignInCapabilities()...)
		}
		return append(out, sandboxCapabilities(cfg)...)
	}
}

// settingsService lists the settings the gateway runs with and saves changes to the
// saved file (src/settings). A public gateway lists them read only. A saved agents key
// reloads agents. Custom agents and MCP servers are saved one entry at a time, and a
// secret (a key, an MCP header) may be saved, never read back, while no remote client
// can reach the gateway.
func settingsService(ctx context.Context, cmd *ucli.Command, cfg Settings, agents *agent.Registry, m *member, net *p2p.Server) (*settings.Server, error) {
	tracer, ok := config.FromContext[Tracer](ctx)
	if !ok {
		return nil, errors.New("cli: no settings tracer in the context")
	}
	var extra []config.Source
	if cmd.IsSet("listen") {
		extra = append(extra, config.Values("flags", map[string]any{"protocol.listen": cmd.String("listen")}))
	}
	trace := func(ctx context.Context, candidate []byte) ([]config.Traced, error) {
		return tracer.Trace(ctx, candidate, extra...)
	}
	running, err := trace(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := cmd.Root().ErrWriter
	caller := writeCaller(standingOf(m), cfg.Protocol.WriteToken != "", cfg.Protocol.AllowRemote)
	return settings.New(settings.Options{
		Trace:     trace,
		Running:   running,
		SavedFile: tracer.SavedFile,
		Public:    cfg.Public,
		Admin:     adminOf(m),
		EnvPrefix: EnvPrefix,
		Live:      liveSettings,
		FileLock:  &settingsMu,
		InEffect:  p2pInEffect(net),
		Apply: func(call context.Context, traced []config.Traced, changed []string) (wait []string, err error) {
			o := logger.Options{Level: cfg.Log.Level, Format: cfg.Log.Format, Output: out}
			ag := cfg.Agents
			for _, t := range traced {
				switch t.Key() {
				case "log.level":
					o.Level = config.Text(t.Value)
				case "log.format":
					o.Format = config.Text(t.Value)
				default:
					ag.SetLive(t.Key(), t.Value)
				}
			}
			if err := ag.Validate(); err != nil {
				return nil, err
			}
			if keys := slices.DeleteFunc(slices.Clone(changed), func(k string) bool { return !slices.Contains(p2pKeys, k) }); len(keys) > 0 { // first of the changes: it is the one that can fail
				if !liveNetworking(ctx, m, net) {
					wait = keys
				} else if err := net.Reload(call); err != nil {
					return nil, p2p.NotStarted("", err, nil)
				}
			}
			agents.Reload(ag)
			return wait, logger.Setup(o)
		},
		Caller:         caller,
		RestartBlocked: restartBlockedBy(restarterFrom(ctx)),
		Restart:        restartBy(restarterFrom(ctx), caller),
		Entries:        []string{"agents.custom", "agents.mcp.servers"},
		WriteSecrets:   !cfg.Protocol.AllowRemote,
		Locked:         lockedSettings(),
	})
}

// liveNetworking reports whether the saved p2p settings can take effect now. They cannot
// where this gateway cannot reload its networks, nor when they start or stop the network that
// carries the gateway's sign-in (authority.member): the identity is built once, at the start.
// ctx is serve's.
func liveNetworking(ctx context.Context, m *member, net *p2p.Server) bool {
	cfg, ok, err := reloadSettings(ctx)
	if !ok || err != nil || net == nil || !net.CanReload() {
		return false
	}
	if m != nil {
		return cfg.P2P.Enabled
	}
	if !cfg.P2P.Enabled || net.On() { // on already: a sign-in network saved since waits alone, the rest is live
		return true
	}
	return !slices.ContainsFunc(cfg.P2P.Networks, func(n p2p.Network) bool { return n.Authority.Member })
}

// lockedSettings are the settings no page and no API may save, with the reason.
func lockedSettings() map[string]string {
	locked := map[string]string{
		"env":                   "chosen by " + EnvPrefix + "ENV or --env",
		"public":                "set it in the config file or " + EnvPrefix + "PUBLIC: saving it here would lock these settings",
		"protocol.allow_remote": "set it in the config file or " + EnvPrefix + "PROTOCOL_ALLOW_REMOTE: it opens the gateway to the network",
	}
	// All of mail.*: who can change the server can read every sign-in mail (RFC 0072).
	for _, f := range config.Fields[Settings]() {
		if f.Path[0] == "mail" {
			locked[f.Key()] = "set it in the config file or " + EnvPrefix + strings.ToUpper(strings.Join(f.Path, "_")) + ": mail is set only where the gateway runs"
		}
	}
	return locked
}

// restartBlockedBy and restartBy give the settings service the restart of the `ahto serve`
// that built the gateway; a nil restarter (bench, mcp-tools, stdio) leaves them nil, so
// the service says it is not run by serve.
func restartBlockedBy(r *restarter) func() string {
	if r == nil {
		return nil
	}
	return func() string { return r.blocked }
}

// restartBy is the restart a caller asks for: allow decides first who may, then the
// restarter's own floors. The log line names who asked and over which surface.
func restartBy(r *restarter, allow func(ctx context.Context) (string, error)) func(context.Context) (string, error) {
	if r == nil {
		return nil
	}
	return func(ctx context.Context) (string, error) {
		person, err := allow(ctx)
		if err != nil {
			return "", err
		}
		return r.Request(person, protocol.FromGateway(ctx, protocol.MDSurface))
	}
}

// writeCaller decides who may change the gateway through the settings service (UpdateSettings
// and RestartGateway), on top of what Authorize and the write token gate decided. With
// sign-in on it is a person who holds admin network-wide (the same Standing check adminOf
// uses), and it answers the person's id. With sign-in off the call must come from this
// machine (the gateway's own loopback metadata) or the gateway must hold a write token,
// which allowWrite has then checked on every surface. With allow_remote (remote) the loopback
// metadata does not count here: only the token does, which allowWrite asks of every caller,
// a loopback one included (atlas/adr/0071). Anything else is refused: an anonymous remote
// caller can neither save settings nor restart the gateway.
func writeCaller(standing func(context.Context) (string, bool, error), hasToken, remote bool) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if standing != nil {
			if person, ok := adminStanding(standing)(ctx); ok {
				return person, nil
			}
			return "", status.Error(codes.PermissionDenied, "settings: only an admin changes settings or restarts the gateway")
		}
		if hasToken || (!remote && protocol.FromGateway(ctx, protocol.MDLoopback) == "1") {
			return "", nil
		}
		return "", status.Error(codes.PermissionDenied, "settings: sign-in is off, so a change must come from this machine or carry the gateway's write token")
	}
}

// standingOf is identity's Standing, nil without sign-in.
func standingOf(m *member) func(context.Context) (string, bool, error) {
	if m == nil {
		return nil
	}
	return m.svc.Standing
}

// adminOf says whether the caller of a context is an admin network-wide, for the settings
// that hide server paths from anyone else; nil without sign-in.
func adminOf(m *member) func(context.Context) bool {
	if m == nil {
		return nil
	}
	return adminFrom(standingOf(m))
}

// adminFrom builds the settings admin check on identity's Standing: a signed-in person who
// holds admin network-wide. A grant scoped to one repository does not count, and Standing's
// answer for identity off (no person, admin) does not either: it would show a public
// gateway's paths to everyone.
func adminFrom(standing func(context.Context) (string, bool, error)) func(context.Context) bool {
	check := adminStanding(standing)
	return func(ctx context.Context) bool { _, ok := check(ctx); return ok }
}

// adminStanding is adminFrom with the person's id: ok is true for a signed-in admin.
func adminStanding(standing func(context.Context) (string, bool, error)) func(context.Context) (string, bool) {
	return func(ctx context.Context) (string, bool) {
		person, admin, err := standing(ctx)
		return person, err == nil && admin && person != ""
	}
}

// setGoMemoryLimit sets the Go heap's soft limit (lake.Limits.GoMemoryLimit) from the
// host's memory, which a systemd MemoryMax or a container limit lowers, unless GOMEMLIMIT
// is set: the Go runtime reads no cgroup file, so a gateway under a 10 GiB unit let its
// heap grow past it and the kernel killed it. It logs the limit once.
func setGoMemoryLimit(l lake.Limits, total uint64, envSet bool, set func(int64) int64) {
	if envSet {
		return
	}
	n := l.GoMemoryLimit(total)
	if n <= 0 {
		return
	}
	set(n)
	log.Info().Int64("go_memory_limit", n).Uint64("host_memory", total).Str("query_memory", l.QueryMemory).
		Msg("startup: Go memory limit set from the host's memory")
}

// backends opens the source service over the lake and the function service over its
// functions folder, with the built-ins of the source service. The gateway serves both;
// `ahto function` calls the function service in this process. closeBack closes both.
func backends(ctx context.Context, cmd *ucli.Command, cfg Settings) (src *source.Server, fns *function.Server, closeBack func(), err error) {
	setGoMemoryLimit(cfg.Lake.Limits, lake.HostMemory(), os.Getenv("GOMEMLIMIT") != "", rtdebug.SetMemoryLimit)
	src, err = source.New(cfg.Lake, cmd.Root().Version, log.Logger)
	if err != nil {
		return nil, nil, nil, err
	}
	lakeDir := cfg.Lake.Dir
	if lakeDir == "" {
		lakeDir = lake.DefaultDir()
	}
	// Compiled modules stay in the lake's cache, so a later process (each `ahto function`
	// command is one) loads them instead of compiling every module again.
	answers := cfg.Lake.Limits.Answers()
	if answers == (lake.AnswerBudget{}) {
		answers.Builtin, answers.Wasm = -1, -1 // answer_memory 0MiB: no byte bound, not the default
	}
	fns, err = function.NewServer(function.ServerOptions{
		Dir:               function.Dir(lakeDir),
		BuiltinCacheBytes: answers.Builtin,
		WasmCacheBytes:    answers.Wasm,
		CompileDir:        filepath.Join(lakeDir, lakedir.Cache, "wasm"),
		Blobs:             src.FunctionBlobs(),
		SQL:               src.FunctionSQL(),
		Resolve:           src.FunctionResolve(),
		RepoOf:            src.FunctionRepoOf(),
		Builtins:          src.Builtins(),
		Logger:            log.Logger,
	})
	if err != nil {
		_ = src.Close()
		return nil, nil, nil, err
	}
	src.SetColumnDocs(fns.ColumnDocs)
	return src, fns, func() { _ = fns.Close(context.WithoutCancel(ctx)); _ = src.Close() }, nil
}

// webApp is the web app built into this binary, for `serve` on a port without --no-ui;
// nil for every other command, and for a build without it (scripts/build.sh embeds it).
func webApp(cmd *ucli.Command) fs.FS {
	if cmd.Name != "serve" || cmd.Bool("stdio") || cmd.Bool("no-ui") {
		return nil
	}
	ui, ok := webui.FS()
	if !ok {
		log.Debug().Msg("this build has no web app; `mise run dev:all` serves it from ui/app")
		return nil
	}
	return ui
}

// feedSyncer is the part of the security service `ahto serve` needs at startup.
type feedSyncer interface {
	FeedNotice(context.Context) string
	FirstSync(context.Context) (bool, advisory.Report, error)
}

// startFeeds handles the advisory feeds at startup (#777). When no feed has ever synced and
// lake.security.first_sync is on, it syncs the default feeds in the background with the same
// sync `ahto security sync` runs: it never blocks startup, and logs one line when it starts
// and one when it ends. Otherwise it logs the one startup line that says no feed has synced
// (or the sync is stale) and names `ahto security sync`.
func startFeeds(ctx context.Context, sec feedSyncer, first bool) {
	if !first {
		logFeedNotice(ctx, sec)
		return
	}
	go func() {
		// FirstSync checks the state itself; the notice covers every case it skips.
		ran, rep, err := sec.FirstSync(ctx)
		switch {
		case !ran && err == nil:
			logFeedNotice(ctx, sec)
		case err != nil:
			log.Warn().Err(err).Msg("security: the first advisory sync failed; run `ahto security sync` to retry")
		default:
			log.Info().Int("advisories", int(rep.Advisories)).Msg("security: the first advisory sync is done")
		}
	}()
}

// logFeedNotice logs the one startup line that says no advisory feed has synced (or the
// sync is stale) and names `ahto security sync`.
func logFeedNotice(ctx context.Context, sec interface{ FeedNotice(context.Context) string }) {
	if msg := sec.FeedNotice(ctx); msg != "" {
		log.Warn().Msg(msg)
	}
}

// stdioWarmWait is how long `ahto serve --stdio` and the bench's local gateway wait for the
// heads of every repository before they take calls: no port or probe tells their callers to
// wait, so they do not answer a cold repository Unavailable (the old --warm-wait default).
const stdioWarmWait = 2 * time.Minute

// awaitWarm holds `ahto serve` until the heads of the first manifest are loaded (warmed
// closes) or max has passed, so the first calls find every default branch head ready. It
// answers false when the process is stopped while it waits (a clean stop: the port never
// opens); max 0, the default since #1422, does not wait: the port opens at once and
// /readyz and source.Server.Loading say when the heads are in.
func awaitWarm(ctx context.Context, warmed <-chan struct{}, max time.Duration) bool {
	if max <= 0 {
		return true
	}
	select {
	case <-warmed:
		return true
	default:
	}
	began := time.Now()
	log.Info().Dur("max", max).Msg("gateway: waiting for the heads before listening")
	t := time.NewTimer(max)
	defer t.Stop()
	select {
	case <-warmed:
		log.Info().Dur("waited", time.Since(began)).Msg("gateway: heads ready, listening")
	case <-t.C:
		log.Warn().Dur("waited", time.Since(began)).Msg("gateway: heads still loading, listening anyway (--warm-wait)")
	case <-ctx.Done():
		return false
	}
	return true
}

// ServeCommand returns the "serve" command, which runs the gateway until interrupted, or
// with --stdio serves MCP to the process that started it.
func ServeCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "serve",
		Usage:       "run the gateway: every API and the MCP tools on one port",
		Description: "MCP, JSON-RPC, WebSocket, GraphQL, MQTT, gRPC, OpenAPI and the REST routes of every backend, on one port, with sign-in only on an authority member (p2p.networks[].authority.member), and the built-in web app at / with the API also below /api (--no-ui leaves it out). --stdio serves the MCP tools over stdin and stdout instead.",
		Category:    "Start here",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "listen", Usage: "host:port to bind (or protocol.listen; default " + protocol.DefaultListen + ")"},
			&ucli.BoolFlag{Name: "stdio", Usage: "serve MCP over stdin and stdout instead of a port, until stdin closes; logs go to stderr"},
			&ucli.BoolFlag{Name: "background", Aliases: []string{"b"}, Usage: "start the server detached from the terminal, return once it answers /healthz, and print the address and the PID; the log and the pid file are in $XDG_STATE_HOME/ahto (else ~/.local/state/ahto). Stop it with --stop, see it with --status; a log over 10 MiB is moved to serve-<port>.log.1 at the next start"},
			&ucli.BoolFlag{Name: "stop", Usage: "stop the background server on the --listen port (default " + protocol.DefaultListen + ") and wait for it to exit"},
			&ucli.BoolFlag{Name: "status", Usage: "print the PID, address and uptime of the background server on the --listen port, or say there is none (exit code 1)"},
			&ucli.BoolFlag{Name: "no-ui", Usage: "leave the built-in web app out: only the gateway answers, at / and not below /api"},
			&ucli.DurationFlag{Name: "warm-wait", Value: 0, Sources: ucli.EnvVars(EnvPrefix + "WARM_WAIT"), Usage: "how long the port stays closed while the heads of every repository load (head, default branch chain, head_reach). The default 0 opens the port at once: /healthz answers, /readyz says 503 until the heads are loaded, a call that names a repository still loading answers Unavailable with Retry-After, and the others answer. A duration (2m) keeps the port closed that long, so no call finds a repository cold; the rest of the warm-up runs after the port opens. Not with --stdio"},
			&ucli.StringFlag{Name: "otlp-listen", Value: debug.DefaultListen, Sources: ucli.EnvVars(EnvPrefix + "OTLP_LISTEN"), Usage: "loopback host:port that takes OpenTelemetry traces and logs over OTLP/HTTP for the debugger (/v1/traces, /v1/logs); \"off\" turns it off. Never in public mode or with protocol.allow_remote"},
			tapListenFlag(),
			&ucli.BoolFlag{Name: "tap-bodies", Sources: ucli.EnvVars(EnvPrefix + "TAP_BODIES"), Usage: "the agent tap keeps each request body, and each reply body that was not streamed, masked and cut to 4 KiB; off, it keeps no prompt or output text"},
		},
		Action: restartable(func(ctx context.Context, cmd *ucli.Command) (err error) {
			if cmd.Bool("stop") {
				return serveStop(ctx, cmd)
			}
			if cmd.Bool("status") {
				return serveStatus(ctx, cmd)
			}
			if cmd.Bool("background") {
				if cmd.Bool("stdio") {
					return errors.New("serve: --background and --stdio cannot go together")
				}
				return serveBackground(ctx, cmd)
			}
			if cmd.Bool("stdio") {
				g, start, closeAll, err := gateway(ctx, cmd, nil, nil)
				if err != nil {
					return err
				}
				defer closeAll()
				// A stdio client sends its first call at once and has no readiness probe:
				// wait for the heads like the port-closed serve did (#1422), then read.
				if !awaitWarm(ctx, start(), stdioWarmWait) {
					return nil
				}
				in, out := cmd.Root().Reader, cmd.Root().Writer
				if in == nil {
					in = os.Stdin
				}
				if out == nil {
					out = os.Stdout
				}
				return g.ServeMCP(ctx, in, out)
			}
			// The restart record: a clean stop (the signal that ends serve) resets it, any
			// failure leaves it, so a loop of starts shows (issue 1148).
			cfg, _ := config.FromContext[Settings](ctx)
			listen := cfg.Protocol.Listen
			if cmd.IsSet("listen") {
				listen = cmd.String("listen")
			}
			ctx, run := beginRestarts(ctx, cfg, listen)
			if run != nil {
				defer func() { finishRun(ctx, run, err, recover()) }()
			}
			m, net, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			g, start, closeAll, err := gateway(ctx, cmd, m, net)
			if err != nil {
				return err
			}
			defer closeAll()
			if !awaitWarm(ctx, start(), cmd.Duration("warm-wait")) {
				return nil
			}
			actx, stopAdmin := context.WithCancel(ctx)
			waitAdmin := serveAdmin(actx, cmd, m, net)
			defer func() { stopAdmin(); waitAdmin() }()
			return protocol.Serve(ctx, g)
		}),
	}
}

// MCPToolsCommand returns the "mcp-tools" command, which prints the MCP tool table as
// JSON without serving it.
func MCPToolsCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "mcp-tools",
		Usage:    "print the MCP tools the gateway would list, as JSON",
		Category: "Gateway",
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, _, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			out, err := json.MarshalIndent(map[string]any{
				"server": map[string]string{"name": protocol.ServerName, "version": cmd.Root().Version},
				"tools":  g.Tools(),
			}, "", "  ")
			if err != nil {
				return err
			}
			_, err = cmd.Root().Writer.Write(append(out, '\n'))
			return err
		},
	}
}

// WriteTokenCommand prints the write token a loopback gateway without identity requires in
// the Ahto-Write header, minting and keeping it the first time, so an installer or a person
// can register an MCP client that may write (atlas/studies/0009). It prints nothing when
// the gateway does not use one.
func WriteTokenCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "write-token",
		Usage:    "print the Ahto-Write token a client needs to write to a loopback gateway",
		Category: "Gateway",
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			t, _, notKept := resolveWriteTokenKept(cfg, false)
			if notKept != nil {
				return fmt.Errorf("write-token: the gateway's token is not kept (%w), so each run makes its own and none can be printed; set protocol.write_token or AHTO_WRITE_TOKEN", notKept)
			}
			if t == "" {
				return nil
			}
			_, err := cmd.Root().Writer.Write([]byte(t + "\n"))
			return err
		},
	}
}

// nodeStats is the collector behind DebugService.GetNodeStats (atlas/rfc/0037), signing
// with the node key of the default network. It is nil, and the call answers UNAVAILABLE,
// where there is no such key.
func nodeStats(cmd *ucli.Command, cfg Settings, m *member, net *p2p.Server, started time.Time) *nodestats.Collector {
	// A gateway with no p2p server (serve --stdio, mcp-tools) has no fingerprint to sign
	// with, so it answers UNAVAILABLE rather than calling a method on a nil server.
	if m == nil && net == nil {
		return nil
	}
	k, _, err := nodeKey(cfg)
	if err != nil {
		return nil
	}
	n, err := keyNetwork(cfg.P2P)
	if err != nil {
		return nil
	}
	// The network's fingerprint is the one ListNetworks names and `node stats verify` matches
	// (invite and membership log: the v1 genesis hash, else the v2 one), not the sign-in
	// fingerprint a node with both logs also holds (m.svc.Fingerprint), issue #1851.
	fp := func() (string, error) { return net.Fingerprint(n.ID) }
	if net == nil {
		fp = m.svc.Fingerprint
	}
	return &nodestats.Collector{
		Version: cmd.Root().Version, Started: started,
		Paths:         map[string]string{"lake": cfg.Lake.Dir, "tasks": cfg.Tasks.Path, "runs": cfg.Runs.Path, "debug": cfg.Debug.Path, "history": cfg.History.Path},
		FilesystemDir: cfg.Lake.Dir,
		Signer:        k, Fingerprint: fp,
		Ingest: debug.IntakeStats().Snapshot,
	}
}

// memberSnapshot is the membership snapshot of m's log, the one the gateway authorizes with,
// or nil without identity.
func memberSnapshot(m *member) func() *p2p.Snapshot {
	if m == nil {
		return nil
	}
	return m.log.Snapshot
}

// senderCheck is the intake's per-sender credential check over snap (debug.VerifyToken), nil
// when there is no snapshot: then only the shared token opens the intake.
func senderCheck(snap func() *p2p.Snapshot) func(string) bool {
	if snap == nil {
		return nil
	}
	return func(tok string) bool { return debug.VerifyToken(tok, snap, time.Now()) == nil }
}

// DebugTokenCommand prints a sender token for the intake, signed with this node's key (a
// workload admitted with AdmitWorkload), to put in an OTel exporter's static header:
// OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $(ahto debug-token)".
func DebugTokenCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "debug-token",
		Usage:    "print a short-lived intake token signed with this node's key",
		Category: "Gateway",
		Flags:    []ucli.Flag{&ucli.DurationFlag{Name: "ttl", Value: 10 * time.Minute, Usage: "how long the token lives (at most 1h)"}},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			k, _, err := nodeKey(cfg)
			if err != nil {
				return err
			}
			t, err := debug.MintToken(k, cmd.Duration("ttl"), time.Now())
			if err != nil {
				return err
			}
			_, err = cmd.Root().Writer.Write([]byte(t + "\n"))
			return err
		},
	}
}
