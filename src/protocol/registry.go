package protocol

import (
	"context"
	"errors"
	"fmt"
	"github.com/graphql-go/graphql"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	rpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/inorbithr/ahto/sdk/go"
	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/base"
	"github.com/inorbithr/ahto/src/inproc"
	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/sandbox"
)

const (
	// loadTimeout bounds reading the descriptors of one backend.
	loadTimeout = 5 * time.Second
	// retryEvery is the shortest time between two tries to load a backend that failed.
	retryEvery = 5 * time.Second
)

// Options is what the gateway needs besides its settings.
type Options struct {
	// ConsoleToken is the token that marks a caller as the node's console (Caller.Console) when
	// it differs from the write token: a gateway with sign-in on and no allow_remote requires no
	// write token, but its console still proves itself with the kept one `ahto write-token`
	// prints. It never gates a write. Empty: the write token is used.
	ConsoleToken string
	// PublishedPeers are socket addresses a published port of a container arrives from
	// (history.container_peer): a request from one, with a loopback Host and Origin and no
	// forwarding header, is Caller.PublishedLocal. Each is one address (ParsePublishedPeers).
	PublishedPeers []netip.Prefix
	// Version and Environment are reported by the base service and the MCP server.
	Version, Environment string
	// Logger receives one line per forwarded call and the registry's warnings.
	Logger zerolog.Logger
	// Local are gRPC services served from inside the process, next to the base service.
	// Each is a backend: every surface offers its rpcs.
	Local []Local
	// Surfaces are added to the built-in ones. One with the name of a built-in surface
	// replaces it.
	Surfaces []Surface
	// Public is the program's public mode, which GetInfo reports.
	Public bool
	// Parsed are the languages the program parses, which GetInfo reports.
	Parsed []*basev1.ParsedLanguage
	// RestartsRecent and LastUncleanStop are the restart record GetInfo and /healthz?verbose
	// report (internal/restartlog).
	RestartsRecent  int
	LastUncleanStop string
	// Builds and SpillHits are the build record GetInfo and /healthz?verbose report
	// (buildhealth.Log.Builds and SpillCapHits). Nil reports none.
	Builds    func() []*basev1.BuildHealth
	SpillHits func() (total, lastHour int)
	// NamesVisible says whether the caller of ctx may see repository names in the build record,
	// as it may list repositories (identity.Service.MayListRepositories). Nil shows them (identity
	// off); a caller it refuses sees kinds, counts, times and outcomes only.
	NamesVisible func(ctx context.Context) bool
	// SessionError says why the session a request carries cannot make a call, nil when it
	// can or the request carries none (identity.Service.SessionError). The MCP transports
	// answer an error with HTTP 401, so a client that fetches its headers from a command
	// fetches them again. Nil checks nothing.
	SessionError func(c *Caller) error
	// Features names the optional things the settings switch on, for GetInfo capabilities
	// (base.Service.Features). Nil means none.
	Features func() []string
	// Sandbox is the host's sandbox probe, for GetSandbox (base.Service.Sandbox). Nil means
	// an empty report.
	Sandbox func() *sandbox.Report
	// NodeCredential is the gateway's own node key as a credential id in hex, for GetInfo
	// node_credential_id. Nil leaves it out.
	NodeCredential func() string
	// Binary are the rpcs that also answer in a binary format on the WebSocket surface,
	// for a call frame that asks for it (binary.go).
	Binary []Binary
	// MCPResult, when set, may change the answer a tool gives on MCP and add content parts
	// to it, such as an image (atlas/rfc/0066, phase 4). It gets the rpc and its JSON answer
	// and returns the text to send and the parts to send beside it. It runs only for the
	// rpcs of the program that set it, and must return raw as it was for any other.
	MCPResult func(ctx context.Context, rpc *transcode.Rpc, raw []byte) ([]byte, []mcp.Content)
	// Authorize, when set, decides every call before Invoke forwards it (principal.go).
	// Nil lets every call through, as the gateway did before sign-in.
	Authorize Authorize
	// Hide, when set, says whether MCP's tools/list leaves rpc out for the caller c, because
	// c may not call it (atlas/rfc/0047, D6). It only hides: Authorize still decides a call.
	// Nil lists every tool.
	Hide func(c *Caller, rpc *transcode.Rpc) bool
	// Holds, when set, says whether MCP's tools/list adds rpc, a tool the view does not
	// list, for the caller c: c holds the write grant rpc needs, so it may call it. Without
	// it a core list never shows task_add_task to a credential with tasks.write, and a client
	// that calls only listed tools cannot call it. Nil adds nothing.
	Holds func(c *Caller, rpc *transcode.Rpc) bool
	// Recheck, when set, asks again whether the caller of a stream that is still open may
	// still call its rpc, with the request Authorize let through. It runs on every message
	// the stream sends and at least every RecheckEvery while it is idle, and a refusal ends
	// the stream with that status (atlas/rfc/0047, P4). It decides as Authorize does and
	// journals nothing. Nil leaves a stream as Authorize found it when it opened.
	Recheck func(c *Caller, rpc *transcode.Rpc, req proto.Message) error
	// Tester, when set, names the person a signed-in caller is limited as: the id of a person
	// who may only read, "" for every other caller. Such a caller is counted by person against
	// protocol.limits.tester and not by address against the client limits. It is ignored unless protocol.limits.tester is set. It only raises a
	// rate; Authorize still decides every call, and a caller it names no one for is limited as
	// before (atlas/prd/0017).
	Tester func(c *Caller) string
	// Redact, when set, is asked once for each call Authorize let through and may return a
	// function that edits each answer of the call before any surface sends it, for the records the
	// caller may not see (identity.Service.Redact, the never_share list). An error it returns takes
	// the answer's place: it is the status of a call with one answer, and a stream goes on with its
	// next answer. Nil, or a nil return, leaves the answers as the backend sent them.
	Redact func(c *Caller, rpc *transcode.Rpc) func(proto.Message) error
	// RecheckEvery is the longest an idle stream goes between rechecks. 0 is
	// DefaultRecheckEvery.
	RecheckEvery time.Duration
	// Authority is the network authority the base service's WatchStatus reports
	// (identity.Service.AuthorityStatus). Nil leaves it out.
	Authority func() *identityv1.GetAuthorityStatusResponse
	// IdentityOff, when set, says why this gateway has no identity service (ReasonIdentityOff,
	// ReasonRestartRequired) and what to do; a call to an identity rpc then answers
	// FAILED_PRECONDITION with that reason, not a bare "no route". Unused while identity is on.
	IdentityOff func(ctx context.Context) (reason, message string)
	// Grants names the grants the caller of a GetInfo holds (identity.Service.Grants).
	Grants func(ctx context.Context) []string
	// UI is the built web app, answered at "/" with the gateway also below /api (ui.go).
	// Nil serves the gateway alone.
	UI fs.FS
	// Calls, when set, keeps the MCP tool calls per session for the Debugger
	// (calllog.go). Nil keeps none; a public or remote gateway passes nil.
	Calls *CallLog
	// ResolveRepo, when set, names the repository a name, id or identity key reaches
	// (source.Server.ResolveRepo), so a view pinned by name (?pin=1) accepts its id. Nil
	// compares the text.
	ResolveRepo func(name string) (id, key string, ok bool)
	// Builtin says whether a function name is a built-in of the function service
	// (function.Server.IsBuiltin). A Call of a built-in reads the lake and changes nothing,
	// so it needs no write token (ChangesNothing); a call of any other function does. Nil
	// treats every Call as a write.
	Builtin func(name string) bool
	// NotReady, when set, says why a backend that is connected still cannot answer every
	// call: it names the backend and the reason, or returns "" when all is ready. /readyz
	// answers 503 with the reason in that backend's error while it does. The source service
	// uses it while the heads of the repositories load after a start (source.Server.Loading),
	// so the port can open at once. Nil adds nothing.
	NotReady func() (backend, reason string)
	// Outcome tells the request record whether the change of a keyed call happened, when
	// the process that ran it stopped before it was recorded (atlas/rfc/0049, the restart
	// rule). A service with a natural identity for its change answers from it (for
	// example "is there an issue for this task"). Nil, or OutcomeUnknown, answers the
	// repeat operation_outcome_unknown and applies nothing.
	Outcome func(ctx context.Context, rpc *transcode.Rpc, req proto.Message) (Outcome, proto.Message)
	// Records is the table of the request record (atlas/rfc/0049). The gateway closes it.
	// Nil keeps the record in memory: a restart loses it. `ahto serve` gives a stored one.
	Records record.Table
}

// Local is one gRPC service that runs in this process, with no port.
type Local struct {
	// Name is the backend name: it starts every rpc name of the service.
	Name string
	// Desc and Impl are what the generated Register function passes to the server, for
	// example &foov1.FooService_ServiceDesc and the implementation.
	Desc *grpc.ServiceDesc
	Impl any
	// Files holds the descriptor of the service. Nil means the descriptors compiled
	// into the program, which carry no comments; a descriptor set built with source
	// info (pb.ParseFiles) gives the rpcs their descriptions.
	Files *protoregistry.Files
	// Timeout bounds one unary call. Zero means DefaultTimeout.
	Timeout time.Duration
	// Times are the unary methods of the service, by name, whose calls have a time of their own in place of Timeout.
	Times map[string]time.Duration
	// NoTools are methods of the service, by name, that no MCP tool offers to an agent: a person or
	// a program of theirs calls them.
	NoTools []string
	// ThisMachineOnly keeps the service for callers on this machine (Caller.ThisMachine; with
	// sign-in off they send the write token on every call, reads too) and out of MCP and
	// GraphQL: data that no one else may read and no tool may carry (history).
	ThisMachineOnly bool
}

// Gateway holds the backends and the table of what they offer.
type Gateway struct {
	streams      holds       // the open streams of each person
	open         openStreams // the rechecked streams of each person, for Kick
	settings     Settings
	opts         Options
	started      time.Time
	claimLimit   time.Duration  // bounds the record write of a key, and the Outcome call of a stale one
	trusted      []netip.Prefix // protocol.trusted_proxies, parsed
	signInPeer   []netip.Prefix // protocol.sign_in_peers, parsed
	consoleToken string         // the token behind Caller.Console: Options.ConsoleToken, else writeToken
	writeToken   string         // required in the Ahto-Write header on writes when identity is off (atlas/studies/0036)
	backends     []*backend     // base first, then by name; the slice never changes
	pipe         *inproc.Pipe   // the local services
	passthru     *grpc.Server   // the gRPC surface
	broker       broker         // the MQTT surface
	ctx          context.Context
	cancel       context.CancelFunc

	requests, calls, global, wrongTokens *limiter     // nil when off (atlas/rfc/0032)
	testerLink                           *testerLink  // a proxy's tester vouching, nil unless protocol.limits.tester_proxy is set
	testerRequests, testerCalls          *limiter     // the same limits of a signed-in tester, by person (atlas/prd/0017)
	rec                                  *recordStore // the stored request record (atlas/rfc/0049)

	mu      sync.Mutex // guards the mutable fields of the backends and lastTry
	lastTry time.Time
	table   atomic.Pointer[table]

	viewsMu sync.Mutex           // guards views and entries
	views   map[view]*mcp.Server // one MCP server per tool list asked for (mcpviews.go)
	entries []toolEntry          // the listed tools, set by each load
}

// backend is one gRPC server. name, address, descriptors, timeout and conn are set once.
type backend struct {
	name, address, descriptors string
	timeout                    time.Duration
	times                      map[string]time.Duration // Local.Times
	conn                       *grpc.ClientConn
	unary                      grpc.ClientConnInterface         // a Local's unary calls: inproc.Direct, in the caller's goroutine
	local                      []protoreflect.ServiceDescriptor // set for a Local
	here                       bool                             // Local.ThisMachineOnly
	noTools                    []string                         // Local.NoTools

	services []protoreflect.ServiceDescriptor
	err      error
	loaded   bool
}

// table is one consistent view of the backends: surfaces load it once per request.
type table struct {
	rpcs     []*transcode.Rpc          // the rpcs protocol.rpcs lets through
	denied   []string                  // the full proto names of those it refuses, sorted
	noFiles  bool                      // protocol.rpcs refuses fileRPC
	noMCP    bool                      // protocol.mcp refuses fileRPC
	names    map[string]*transcode.Rpc // by canonical, short and tool name
	tools    []*mcp.Tool               // the listed tools, by name
	backends []backendStatus
	failed   bool
	methods  map[string]*transcode.Rpc // by gRPC method path, "/pkg.Service/Method"
	graphql  *graphql.Schema           // nil when the surface is off or the schema did not build
}

type backendStatus struct {
	backend  *backend
	services []string
	err      string
	loaded   bool
}

// New connects the backends of the settings and the built-in base service, and reads
// their descriptors. A backend whose descriptors cannot be read does not stop the
// gateway: it is reported as not ready, has no tools, and is tried again later.
func New(ctx context.Context, settings Settings, opts Options) (*Gateway, error) {
	settings.SetDefaults()
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	console := opts.ConsoleToken
	if settings.WriteToken != "" {
		console = settings.WriteToken
	}
	g := &Gateway{consoleToken: console, settings: settings, opts: opts, started: time.Now(), claimLimit: DefaultTimeout, writeToken: settings.WriteToken,
		requests: newLimiter(settings.Limits.Requests), calls: newLimiter(settings.Limits.Calls), global: newLimiter(settings.Limits.Global),
		wrongTokens:    newLimiter(settings.Limits.WrongToken),
		testerRequests: newLimiter(settings.Limits.Tester.Requests), testerCalls: newLimiter(settings.Limits.Tester.Calls)}
	if !settings.Limits.Tester.On() {
		g.opts.Tester = nil // no tester tier unless the gateway sets protocol.limits.tester
	}
	var linkErr error
	if g.testerLink, linkErr = newTesterLink(settings.Limits.TesterProxy); linkErr != nil {
		return nil, linkErr
	}
	g.trusted, _ = ParseTrustedProxies(settings.TrustedProxies) // Validate ran above
	g.signInPeer, _ = ParseSignInPeers(settings.SignInPeers)
	g.ctx, g.cancel = context.WithCancel(context.WithoutCancel(ctx))
	var err error
	if g.rec, err = openRecords(ctx, opts.Records, settings.Limits.Idempotency, opts.Logger); err != nil {
		g.cancel()
		return nil, err
	}
	// A plain goroutine, not safego: safego links the restart log, the redactor and the git
	// package into the light build (+12 MB). pruneEvery recovers its own panic.
	go g.rec.pruneEvery(g.ctx)
	g.passthru = g.newPassthrough()

	// The local services run in this process, on a listener that lives in memory. The
	// base service is the first of them.
	files, err := pb.Files()
	if err != nil {
		return nil, fmt.Errorf("protocol: base service: %w", err)
	}
	locals := append([]Local{{
		Name: BaseBackend,
		Desc: &basev1.BaseService_ServiceDesc,
		Impl: &base.Service{
			Version: opts.Version, Environment: opts.Environment, Backends: g.Backends,
			Started: time.Now(), Listen: settings.Listen, AllowRemote: settings.AllowRemote,
			TLS: settings.TLS.CertFile != "", Surfaces: g.surfaceList, Public: opts.Public,
			Denied: g.Denied, Authority: opts.Authority, Grants: opts.Grants, Parsed: opts.Parsed,
			RestartsRecent: opts.RestartsRecent, LastUncleanStop: opts.LastUncleanStop,
			WritesNeedToken: g.WritesNeedToken, KeepsRecord: g.KeepsRecord, Features: opts.Features, Sandbox: opts.Sandbox, Person: func(ctx context.Context) bool { return FromGateway(ctx, MDPerson) != "" }, NodeCredential: opts.NodeCredential,
			Builds: opts.Builds, SpillHits: opts.SpillHits, NamesVisible: opts.NamesVisible,
		},
		Files: files,
	}}, opts.Local...)
	pipe, err := inproc.New(inproc.MaxRecvMsgSize(MaxLocalMsgBytes))
	if err != nil {
		g.Close()
		return nil, fmt.Errorf("protocol: local services: %w", err)
	}
	g.pipe = pipe
	for i, l := range locals {
		b, err := l.backend(pipe)
		_, configured := settings.Services[l.Name]
		taken := configured || (i > 0 && slices.ContainsFunc(g.backends, func(o *backend) bool { return o.name == l.Name }))
		if err == nil && taken {
			err = errors.New("the name is taken by another backend")
		}
		if err == nil {
			// One in-process server holds every local service, and it takes a gRPC
			// service name once.
			if _, twice := pipe.Server.GetServiceInfo()[l.Desc.ServiceName]; twice {
				err = fmt.Errorf("another local service already serves %s", l.Desc.ServiceName)
			}
		}
		if err != nil {
			g.backends = append(g.backends, &backend{conn: pipe.Conn})
			g.Close()
			return nil, fmt.Errorf("protocol: local service %q: %w", l.Name, err)
		}
		pipe.RegisterService(l.Desc, l.Impl)
		g.backends = append(g.backends, b)
	}
	pipe.Serve()

	for _, name := range slices.Sorted(maps.Keys(settings.Services)) {
		svc := settings.Services[name]
		conn, err := grpc.NewClient(svc.Address, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			g.Close()
			return nil, fmt.Errorf("protocol.services.%s.address %q: %w", name, svc.Address, err)
		}
		b := &backend{name: name, address: svc.Address, descriptors: svc.Descriptors, timeout: svc.Timeout, conn: conn}
		if b.descriptors == "" {
			b.descriptors = DescriptorsReflection
		}
		if b.timeout == 0 {
			b.timeout = DefaultTimeout
		}
		g.backends = append(g.backends, b)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.load(ctx)
	if open := g.openWrites(); len(open) > 0 {
		g.Close()
		return nil, openWritesError(open)
	}
	return g, nil
}

// openWrites lists the write rpcs a gateway would serve to anyone: with allow_remote,
// identity off and no write token, the listed rpcs that are not read-only. FunctionService.Call
// is left out when the gateway knows the built-ins: a built-in call reads, and allowWrite
// refuses the rest. It is empty for every other gateway. allowWrite refuses each of these
// at call time too; New refuses to start so the setting is fixed rather than every write
// failing (atlas/adr/0071).
func (g *Gateway) openWrites() []string {
	if !g.settings.AllowRemote || g.opts.Authorize != nil || g.writeToken != "" {
		return nil
	}
	var open []string
	for _, rpc := range g.table.Load().rpcs {
		if ReadOnly(rpc) || (g.opts.Builtin != nil && LowersToRead(rpc)) {
			continue
		}
		name := rpc.Short
		if name == "" {
			name = rpc.Name
		}
		open = append(open, name)
	}
	return open
}

// openWritesError is the refusal to start a gateway whose writes would be open to anyone.
func openWritesError(open []string) error {
	shown := open
	if len(shown) > 8 {
		shown = shown[:8]
	}
	more := ""
	if n := len(open) - len(shown); n > 0 {
		more = fmt.Sprintf(" and %d more", n)
	}
	return fmt.Errorf("protocol: refusing to start: protocol.allow_remote is on, sign-in is off and protocol.write_token is not set, "+
		"so anyone who reaches this gateway could call its %d write rpcs (%s%s). Fix one of: set protocol.write_token "+
		"(every write then needs it in the Ahto-Write header), turn sign-in on, or deny every write rpc in protocol.rpcs.deny",
		len(open), strings.Join(shown, ", "), more)
}

// Close stops the base service and closes every connection.
func (g *Gateway) Close() {
	g.cancel()
	for _, b := range g.backends {
		_ = b.conn.Close()
	}
	_ = g.rec.close()
	g.broker.close()
	if g.passthru != nil {
		g.passthru.Stop()
	}
	if g.pipe != nil {
		g.pipe.Close()
	}
}

// Refresh tries again the backends whose descriptors could not be read, at most once
// per retryEvery, and rebuilds the table when it did.
func (g *Gateway) Refresh(ctx context.Context) {
	if !g.mu.TryLock() {
		return
	}
	defer g.mu.Unlock()
	if time.Since(g.lastTry) < retryEvery {
		return
	}
	g.load(ctx)
}

// refreshSoon starts a Refresh in the background when a backend is waiting for one.
func (g *Gateway) refreshSoon() {
	if g.table.Load().failed {
		go g.Refresh(g.ctx)
	}
}

// load reads the descriptors of every backend that has none and stores a new table.
// The caller holds g.mu.
func (g *Gateway) load(ctx context.Context) {
	g.lastTry = time.Now()
	for _, b := range g.backends {
		if b.loaded {
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, loadTimeout)
		b.services, b.err = b.describe(lctx)
		cancel()
		b.loaded = b.err == nil
		if b.err != nil {
			g.opts.Logger.Warn().Str("backend", b.name).Str("address", b.address).Err(b.err).Msg("backend has no descriptors; it has no tools until they load")
		}
	}

	t := &table{names: map[string]*transcode.Rpc{}, methods: map[string]*transcode.Rpc{}}
	byName := t.names
	var all []*transcode.Rpc
	for _, b := range g.backends {
		st := backendStatus{backend: b, loaded: b.loaded}
		if b.err != nil {
			st.err = b.err.Error()
			t.failed = true
		}
		rpcs, err := transcode.Rpcs(b.name, b.services)
		if err != nil {
			st.err, st.loaded, rpcs = err.Error(), false, nil
			g.opts.Logger.Warn().Str("backend", b.name).Err(err).Msg("backend has a route the gateway cannot read")
		}
		if st.loaded {
			for _, sd := range b.services {
				st.services = append(st.services, string(sd.FullName()))
			}
		}
		for i := range rpcs {
			rpc := &rpcs[i]
			if _, taken := byName[rpc.Tool]; taken {
				// Two services of one backend have a method of the same name.
				long := b.name + "_" + transcode.Snake(string(rpc.Method.Parent().Name())) + "_" + transcode.Snake(string(rpc.Method.Name()))
				g.opts.Logger.Warn().Str("tool", rpc.Tool).Str("renamed", long).Str("rpc", rpc.FullMethod()).Msg("tool name is taken")
				rpc.Tool = long
			}
			if _, taken := byName[rpc.Tool]; taken {
				g.opts.Logger.Warn().Str("tool", rpc.Tool).Str("rpc", rpc.FullMethod()).Msg("tool name is taken; the rpc is left out")
				continue
			}
			if _, taken := byName[rpc.Name]; taken {
				// Two services of one backend have the same name, in different packages.
				g.opts.Logger.Warn().Str("name", rpc.Name).Str("rpc", rpc.FullMethod()).Msg("rpc name is taken; the rpc is left out")
				continue
			}
			byName[rpc.Tool], byName[rpc.Name] = rpc, rpc
			all = append(all, rpc)
		}
		t.backends = append(t.backends, st)
	}
	// The short name works only where it means one rpc.
	short := map[string]int{}
	for _, rpc := range all {
		short[rpc.Short]++
	}
	t.noFiles = !g.settings.Rpcs.Allows(fileRPC...)
	t.noMCP = !(Policy{Allow: g.settings.MCP.Allow, Deny: g.settings.MCP.Deny}).Allows(fileRPC...)
	for _, rpc := range all {
		if short[rpc.Short] > 1 {
			rpc.Short = ""
		}
		if !g.settings.Rpcs.Allows(rpc.Name, rpc.Short, rpc.Tool) {
			delete(byName, rpc.Tool)
			delete(byName, rpc.Name)
			t.denied = append(t.denied, string(rpc.Method.FullName()))
			continue
		}
		if rpc.Short != "" {
			byName[rpc.Short] = rpc
		}
		t.methods[rpc.FullMethod()] = rpc
		t.rpcs = append(t.rpcs, rpc)
	}
	slices.Sort(t.denied)
	g.buildMCP(t)
	g.buildGraphQL(t)
	g.table.Store(t)
}

// WriteToken is the token this gateway requires in the Ahto-Write header on writes
// when identity is off, or "" when it requires none: a client in the same process,
// such as the bench, sends it.
func (g *Gateway) WriteToken() string { return g.writeToken }

// fileRPC is the names of the rpc that reads a file, which a policy may write. A policy that
// refuses it also refuses what answers lines of files inside another rpc, such as a built-in
// (MDNoFiles), whether the rpc itself is in the table or not.
var fileRPC = []string{"source.SourceService.GetFile", "source.GetFile", "source_get_file"}

// noFiles is the setting that refuses fileRPC to a call on surface, "" when none does.
func (g *Gateway) noFiles(surface string) string {
	t := g.table.Load()
	switch {
	case t == nil:
	case t.noFiles:
		return "protocol.rpcs"
	case t.noMCP && (surface == SurfaceMCP || surface == SurfaceMCPSSE):
		return "protocol.mcp"
	}
	return ""
}

// Denied returns the full proto names of the rpcs protocol.rpcs refuses, sorted.
func (g *Gateway) Denied() []string {
	if t := g.table.Load(); t != nil {
		return t.denied
	}
	return nil
}

// Backends reports every backend and whether it is ready: its descriptors are loaded
// and its connection is not failing. A connection that was never used counts as ready.
func (g *Gateway) Backends() []*basev1.Backend {
	t := g.table.Load()
	if t == nil {
		return nil
	}
	out := make([]*basev1.Backend, len(t.backends))
	for i, st := range t.backends {
		state := st.backend.conn.GetState()
		out[i] = &basev1.Backend{
			Name:     st.backend.name,
			Address:  st.backend.address,
			Services: st.services,
			Ready:    st.loaded && state != connectivity.TransientFailure && state != connectivity.Shutdown,
			Error:    st.err,
		}
	}
	return out
}

// descriptorsLocal marks the backend of a Local: its descriptors are in the program.
const descriptorsLocal = "local"

// backend makes the backend of a local service on the in-process pipe.
func (l Local) backend(pipe *inproc.Pipe) (*backend, error) {
	if !serviceName.MatchString(l.Name) {
		return nil, fmt.Errorf("the name must match %s", serviceName)
	}
	if l.Desc == nil || l.Impl == nil {
		return nil, errors.New("the service description and the implementation are required")
	}
	files := l.Files
	if files == nil {
		files = protoregistry.GlobalFiles
	}
	d, err := files.FindDescriptorByName(protoreflect.FullName(l.Desc.ServiceName))
	if err != nil {
		return nil, err
	}
	sd, ok := d.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil, errors.New(l.Desc.ServiceName + " is not a service")
	}
	for name, t := range l.Times {
		if m := sd.Methods().ByName(protoreflect.Name(name)); m == nil || m.IsStreamingServer() || m.IsStreamingClient() || t <= 0 {
			return nil, fmt.Errorf("the time %s of %s: it takes a unary method of %s and a time above 0", t, name, l.Desc.ServiceName)
		}
	}
	b := &backend{name: l.Name, address: "in-process", descriptors: descriptorsLocal, timeout: l.Timeout, times: l.Times, conn: pipe.Conn, unary: pipe.Direct, local: []protoreflect.ServiceDescriptor{sd}, here: l.ThisMachineOnly, noTools: l.NoTools}
	if b.timeout <= 0 {
		b.timeout = DefaultTimeout
	}
	return b, nil
}

// describe reads the service descriptors of the backend from where its config says.
func (b *backend) describe(ctx context.Context) ([]protoreflect.ServiceDescriptor, error) {
	switch b.descriptors {
	case descriptorsLocal:
		return b.local, nil
	case DescriptorsReflection:
		return reflectServices(ctx, b.conn)
	case DescriptorsEmbedded:
		files, err := pb.Files()
		if err != nil {
			return nil, err
		}
		return services(files), nil
	}
	raw, err := os.ReadFile(b.descriptors) //nolint:gosec // the path comes from the operator's config
	if err != nil {
		return nil, err
	}
	files, err := pb.ParseFiles(raw)
	if err != nil {
		return nil, err
	}
	return services(files), nil
}

// services lists every service of a set of files, by full name.
func services(files *protoregistry.Files) []protoreflect.ServiceDescriptor {
	var out []protoreflect.ServiceDescriptor
	files.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		for i := range fd.Services().Len() {
			out = append(out, fd.Services().Get(i))
		}
		return true
	})
	slices.SortFunc(out, func(a, b protoreflect.ServiceDescriptor) int {
		return strings.Compare(string(a.FullName()), string(b.FullName()))
	})
	return out
}

// reflectServices asks a backend for its services over gRPC reflection (v1), leaving
// out reflection and health themselves.
func reflectServices(ctx context.Context, conn *grpc.ClientConn) ([]protoreflect.ServiceDescriptor, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := rpb.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
	if err != nil {
		return nil, fmt.Errorf("reflection: %w", err)
	}
	ask := func(req *rpb.ServerReflectionRequest) (*rpb.ServerReflectionResponse, error) {
		if err := stream.Send(req); err != nil {
			return nil, fmt.Errorf("reflection: %w", err)
		}
		resp, err := stream.Recv()
		if err != nil {
			return nil, fmt.Errorf("reflection: %w", err)
		}
		if e := resp.GetErrorResponse(); e != nil {
			return nil, fmt.Errorf("reflection: %s", e.GetErrorMessage())
		}
		return resp, nil
	}

	resp, err := ask(&rpb.ServerReflectionRequest{MessageRequest: &rpb.ServerReflectionRequest_ListServices{}})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, s := range resp.GetListServicesResponse().GetService() {
		if n := s.GetName(); !strings.HasPrefix(n, "grpc.reflection.") && !strings.HasPrefix(n, "grpc.health.") {
			names = append(names, n)
		}
	}
	slices.Sort(names)

	seen := map[string]*descriptorpb.FileDescriptorProto{}
	add := func(resp *rpb.ServerReflectionResponse) error {
		for _, raw := range resp.GetFileDescriptorResponse().GetFileDescriptorProto() {
			fd := &descriptorpb.FileDescriptorProto{}
			if err := proto.Unmarshal(raw, fd); err != nil {
				return fmt.Errorf("reflection: %w", err)
			}
			seen[fd.GetName()] = fd
		}
		return nil
	}
	for _, n := range names {
		resp, err := ask(&rpb.ServerReflectionRequest{MessageRequest: &rpb.ServerReflectionRequest_FileContainingSymbol{FileContainingSymbol: n}})
		if err != nil {
			return nil, err
		}
		if err := add(resp); err != nil {
			return nil, err
		}
	}
	// A server may answer with the one file only: fetch the imports it left out.
	for {
		var missing []string
		for _, fd := range seen {
			for _, dep := range fd.GetDependency() {
				if _, ok := seen[dep]; !ok {
					missing = append(missing, dep)
				}
			}
		}
		if len(missing) == 0 {
			break
		}
		for _, dep := range missing {
			resp, err := ask(&rpb.ServerReflectionRequest{MessageRequest: &rpb.ServerReflectionRequest_FileByFilename{FileByFilename: dep}})
			if err != nil {
				return nil, err
			}
			if err := add(resp); err != nil {
				return nil, err
			}
			if _, ok := seen[dep]; !ok {
				return nil, fmt.Errorf("reflection: the backend did not send %s", dep)
			}
		}
	}

	set := &descriptorpb.FileDescriptorSet{}
	for _, name := range slices.Sorted(maps.Keys(seen)) {
		set.File = append(set.File, seen[name])
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, fmt.Errorf("reflection: %w", err)
	}
	out := make([]protoreflect.ServiceDescriptor, 0, len(names))
	for _, n := range names {
		d, err := files.FindDescriptorByName(protoreflect.FullName(n))
		if err != nil {
			return nil, fmt.Errorf("reflection: %w", err)
		}
		sd, ok := d.(protoreflect.ServiceDescriptor)
		if !ok {
			return nil, errors.New("reflection: " + n + " is not a service")
		}
		out = append(out, sd)
	}
	return out, nil
}

// noTool reports whether no MCP tool may offer rpc (Local.ThisMachineOnly, Local.NoTools).
func (g *Gateway) noTool(rpc *transcode.Rpc) bool {
	if g.thisMachineOnly(rpc) {
		return true
	}
	i := slices.IndexFunc(g.backends, func(b *backend) bool { return b.name == rpc.Backend })
	return i >= 0 && slices.Contains(g.backends[i].noTools, rpc.Name[strings.LastIndexByte(rpc.Name, '.')+1:])
}

// thisMachineOnly reports whether rpc belongs to a Local.ThisMachineOnly service.
func (g *Gateway) thisMachineOnly(rpc *transcode.Rpc) bool {
	for _, b := range g.backends {
		if b.name == rpc.Backend {
			return b.here
		}
	}
	return false
}
