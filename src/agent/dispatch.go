package agent

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/repoglob"
	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/workspace"
)

// DefaultProvider is the sandbox provider a dispatched run uses when it names none.
const DefaultProvider = "firecracker"

// MaxEgressHosts is the most egress_hosts a dispatched run may name.
const MaxEgressHosts = 16

// MaxEditPaths is the most edit_paths a dispatched run may declare. Each changed path is
// checked against every declared one, so the list is kept short.
const MaxEditPaths = 64

// DispatchOptions is what runs agents on other peers and for them (RFC 0030).
type DispatchOptions struct {
	// Providers are the sandbox providers this peer runs dispatched runs in, by name.
	// None means it takes no dispatched run, whatever agents.dispatch.accept says;
	// accept on with none answers FAILED_PRECONDITION.
	Providers map[string]sandbox.Provider
	// SignIn signs in at the peer gateway behind cc, whose node id is peerID, and answers
	// the session to send with Dispatch; nil sends none (a peer with identity off then
	// refuses the call).
	SignIn func(ctx context.Context, cc grpc.ClientConnInterface, peerID string) (string, error)
	// Dial reaches a peer's gateway; nil dials p.URL.
	Dial func(ctx context.Context, p DispatchPeer) (grpc.ClientConnInterface, func() error, error)
	// Fetch answers the tree of repo at commit as a tar; nil fetches it with git.
	Fetch func(ctx context.Context, repo, commit string) ([]byte, error)
	// Recheck says whether the caller of a dispatched run, as the gateway's metadata in
	// ctx names it, is still a signed-in admin of the network. The peer asks at every
	// heartbeat and stops the run once it is not. Nil asks nothing.
	Recheck func(ctx context.Context) error
	// Network is the p2p network whose membership log signs in the callers of dispatched
	// runs, and Shares is what this node shares with each network. A run is taken only
	// when Shares gives Network run access to its repository, on top of agents.dispatch.repos.
	// A nil Shares shares nothing, so the peer takes no run.
	Network string
	Shares  *p2p.Shares
	// MCPBase is this gateway's own loopback base URL for the MCP route ("http://127.0.0.1:8088"),
	// and MCPCredential makes a run's ahto credential (cli.runCredential). A run that asks
	// for MCP (the run asks with the caller's mcp flag AND this peer allows it with agents.claude.sandbox_mcp) gets ahto's MCP in
	// its sandbox, pinned to its repository; with MCPBase empty such a run is refused
	// (RFC 0030, issue 1253). A nil MCPCredential leaves only the pin.
	MCPBase       string
	MCPCredential RunCredential
}

// SetDispatch sets how runs go to other peers and come from them. Call it before serving.
func (s *Server) SetDispatch(o DispatchOptions) { s.dispatch = o }

// dialPeer reaches the gateway at p.URL: TLS for https, trusting p.CAFile or the system
// roots, and plain gRPC for http, which peerURL allows to a loopback host only.
func dialPeer(_ context.Context, p DispatchPeer) (grpc.ClientConnInterface, func() error, error) {
	u, err := peerURL(p.URL)
	if err != nil {
		return nil, nil, err
	}
	addr := u.Host
	var creds credentials.TransportCredentials
	if u.Scheme == "https" {
		if u.Port() == "" {
			addr = net.JoinHostPort(u.Hostname(), "443")
		}
		conf := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}
		if p.CAFile != "" {
			pem, err := os.ReadFile(p.CAFile)
			if err != nil {
				return nil, nil, err
			}
			conf.RootCAs = x509.NewCertPool()
			if !conf.RootCAs.AppendCertsFromPEM(pem) {
				return nil, nil, fmt.Errorf("%s holds no PEM certificate", p.CAFile)
			}
		}
		creds = credentials.NewTLS(conf)
	}
	conn, err := protocol.Dial(addr, creds)
	if err != nil {
		return nil, nil, err
	}
	return conn, conn.Close, nil
}

// checkDispatch checks the parts of a run for another peer that both ends check: the
// caller before it sends the run, the peer before it takes it. The peer never sees a
// path of the caller: a run names a repository by URL and commit, never by dir.
func checkDispatch(req task) error {
	bad := func(format string, a ...any) error {
		return status.Errorf(codes.InvalidArgument, format, a...)
	}
	if req.GetDir() != "" {
		return bad("dir is a path on this machine and a run on another peer cannot use it: give repo_url and commit")
	}
	if req.GetMaxTurns() < 0 {
		return bad("max_turns is negative")
	}
	if req.GetRepoUrl() == "" || req.GetCommit() == "" {
		return bad("a run on another peer needs repo_url and commit")
	}
	n, err := git.NormalizeURL(req.GetRepoUrl())
	if err != nil {
		return bad("repo_url: %v", err)
	}
	if n.Scheme != "https" && n.Scheme != "ssh" {
		return bad("repo_url is an https or ssh URL, not %s", n.Scheme)
	}
	if n.User != nil {
		return bad("repo_url holds a login; the peer uses its own")
	}
	if _, _, err := git.ParseOID(req.GetCommit()); err != nil {
		return bad("commit is a full commit hash: %v", err)
	}
	if p := req.GetProvider(); p != "" && !sandbox.ValidID(p) {
		return bad("provider %q is not a provider name", p)
	}
	hosts := req.GetEgressHosts()
	if len(hosts) > MaxEgressHosts {
		return bad("at most %d egress_hosts", MaxEgressHosts)
	}
	for _, h := range hosts {
		if err := egressName(h); err != nil {
			return bad("%v", err)
		}
	}
	if len(req.GetEditPaths()) > MaxEditPaths {
		return bad("at most %d edit_paths", MaxEditPaths)
	}
	if _, err := workspace.ParseScope(req.GetEditPaths()); err != nil {
		return bad("edit_paths: %v", err)
	}
	return nil
}

// egressName checks one egress host: a host name, not a wildcard or an address.
func egressName(h string) error {
	switch {
	case strings.Contains(h, "*"):
		return fmt.Errorf("egress host %q is a wildcard; name each host", h)
	case net.ParseIP(strings.Trim(h, "[]")) != nil:
		return fmt.Errorf("egress host %q is an address; name the host", h)
	case !egress.ValidName(h):
		return fmt.Errorf("egress host %q is not a host name", h)
	}
	return nil
}

// dispatchTo runs req on the peer it names: it makes the run's row here assigned to that
// peer, signs in at the peer's gateway, calls Dispatch and follows the run there. The
// row is renewed only while the peer answers; once it stops, the row is left to its
// lease and ends lost (runs.Store.ExpireEvery).
func (s *Server) dispatchTo(ctx context.Context, h *hold, req task, job string, onState func(id string, e Event)) (<-chan Event, string, error) {
	on := req.GetOn()
	peer, ok := s.reg.Dispatch().Peers[on]
	if !ok {
		return nil, "", status.Errorf(codes.NotFound, "no peer %q in agents.dispatch.peers", on)
	}
	if err := checkDispatch(req); err != nil {
		return nil, "", err
	}
	name := req.GetName()
	if name == "" || name == "default" {
		name = s.reg.Default()
	}
	lease := s.lease()
	n, err := s.tie(ctx, req)
	if err != nil {
		return nil, "", err
	}
	n.Agent, n.BaseCommit, n.Provider, n.Repo = name, req.GetCommit(), cmp.Or(req.GetProvider(), DefaultProvider), req.GetRepoUrl()
	rec, err := s.begin(ctx, n, on, req.GetModel())
	if err != nil {
		return nil, "", err
	}
	rec.hold(h)
	// The first state event goes out before the peer is dialled: the client has the run's
	// id at once, not with the agent's first event.
	if onState != nil {
		onState(rec.ID(), stateEvent(rec, runs.Assigned, &State{Phase: PhaseStarting, Peer: on, Model: req.GetModel()}))
	}
	dial := s.dispatch.Dial
	if dial == nil {
		dial = dialPeer
	}
	cc, closeConn, err := dial(ctx, peer)
	if err != nil {
		err = status.Errorf(codes.Unavailable, "peer %s: %v", on, err)
		rec.refused(err)
		return nil, "", err
	}
	sctx, cancel := context.WithCancel(ctx)
	stop := func() { cancel(); _ = closeConn() }
	if s.dispatch.SignIn != nil {
		sess, err := s.dispatch.SignIn(sctx, cc, peer.PeerID)
		if err != nil {
			stop()
			err = peerErr(on, "signing in", err)
			rec.declined(err)
			return nil, "", err
		}
		sctx = metadata.AppendToOutgoingContext(sctx, protocol.SessionHeader, sess)
	}

	// The peer sends a message at least every third of the lease; none for a whole lease
	// means it is gone, and the call is ended.
	var last atomic.Int64
	var broken atomic.Bool
	touch := func() { last.Store(time.Now().UnixNano()) }
	touch()
	quiet := func() bool { return time.Since(time.Unix(0, last.Load())) >= lease }
	watch := make(chan struct{})
	go func() {
		tick.Until(sctx, min(lease/6, time.Second), watch, func(context.Context) bool {
			if quiet() {
				broken.Store(true)
				cancel()
				return false
			}
			return true
		})
	}()

	run := &agentv1.RunRequest{
		Name: name, Prompt: req.GetPrompt(), Model: req.GetModel(), System: req.GetSystem(),
		MaxTurns: req.GetMaxTurns(), Provider: req.GetProvider(), RepoUrl: req.GetRepoUrl(),
		Commit: req.GetCommit(), EgressHosts: req.GetEgressHosts(), EditPaths: req.GetEditPaths(), Mcp: req.GetMcp(),
	}
	stream, err := agentv1.NewAgentServiceClient(cc).Dispatch(sctx, &agentv1.DispatchRequest{
		Run: run, LeaseUntil: timestamppb.New(time.Now().Add(lease)), CallerRunId: rec.ID(), Job: job,
	})
	var first *agentv1.DispatchResponse
	if err == nil {
		first, err = stream.Recv()
		if err == nil && !first.GetAccepted() {
			err = status.Error(codes.Internal, "the peer answered without taking the run")
		}
	}
	if err != nil {
		close(watch)
		stop()
		err = peerErr(on, "dispatching", err)
		rec.declined(err)
		return nil, "", err
	}
	touch()
	// The peer says which model it resolved: the row and the task carry it, not "".
	model := cmp.Or(first.GetModel(), req.GetModel())
	if rec != nil {
		rec.model = model
		rec.held = func() bool { return !broken.Load() && !quiet() }
		if rec.live != nil {
			// CancelRun asks the peer to stop the run: it then sends its partial patch, a
			// cancelled event and done on the stream above. The session of the call goes along.
			md, _ := metadata.FromOutgoingContext(sctx)
			peerRun, callerRun := first.GetRunId(), rec.ID()
			rec.live.setPeerStop(func(ctx context.Context) error {
				_, err := agentv1.NewAgentServiceClient(cc).CancelDispatch(metadata.NewOutgoingContext(ctx, md),
					&agentv1.CancelDispatchRequest{RunId: peerRun, CallerRunId: callerRun})
				return err
			})
		}
	}
	if onState != nil {
		onState(rec.ID(), stateEvent(rec, runs.Assigned, &State{Phase: PhaseAccepted, Peer: on, Model: model, PeerRunID: first.GetRunId()}))
	}

	em := newEmitter(ctx)
	go func() {
		defer stop()
		defer close(watch)
		var (
			done    *Event
			errText string
		)
		for {
			m, err := stream.Recv()
			if err != nil {
				switch {
				case errors.Is(err, io.EOF) && done != nil:
					var runErr error
					if errText != "" {
						runErr = errors.New(errText)
					}
					em.finish(done.Text, runErr, done.ExitCode)
				case ctx.Err() != nil:
					// The caller left: the call's end stops the run on the peer too.
					em.finish("", ctx.Err(), nil)
				default:
					broken.Store(true)
					if errors.Is(err, io.EOF) {
						err = errors.New("the stream ended before the run did")
					}
					em.finish("", fmt.Errorf("peer %s stopped answering: %w", on, err), nil)
				}
				return
			}
			touch()
			pe := m.GetEvent()
			if pe == nil {
				continue
			}
			e := EventFromPB(pe)
			switch e.Kind {
			case EventError:
				errText = e.Text
				continue
			case EventDone:
				done = &e
				continue
			}
			if !em.send(e) {
				cancel()
			}
		}
	}()
	return rec.follow(ctx, Task{
		Prompt: req.GetPrompt(), Model: model, Job: job, System: req.GetSystem(), MaxTurns: int(req.GetMaxTurns()),
		EditPaths: req.GetEditPaths(),
	}, name, em.ch), rec.ID(), nil
}

// peerErr is a peer's error with the peer named, keeping its status code, and with no
// control characters: the message is the peer's text and may end up on a terminal.
func peerErr(peer, doing string, err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return status.Errorf(codes.Unavailable, "peer %s: %s: %s", peer, doing, words.Printable(err.Error()))
	}
	return status.Errorf(st.Code(), "peer %s: %s: %s", peer, doing, words.Printable(st.Message()))
}

// Dispatch runs an agent for another peer, in a sandbox (RFC 0030). The gateway has
// already checked the caller's session, that it is a member of the network in the
// membership log and an admin, and that this peer holds its authority lease
// (identity.Authorize); the metadata it read that from cannot be set by a client.
func (s *Server) Dispatch(req *agentv1.DispatchRequest, stream grpc.ServerStreamingServer[agentv1.DispatchResponse]) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	d := s.reg.Dispatch()
	switch {
	case s.public.Load():
		return status.Error(codes.PermissionDenied, "this gateway is public and runs no agents")
	case !d.Accept:
		return status.Error(codes.PermissionDenied, "this peer takes no dispatched runs (agents.dispatch.accept)")
	case len(s.dispatch.Providers) == 0:
		return status.Error(codes.FailedPrecondition, "no sandbox provider is configured on this peer (agents.dispatch.accept is on)")
	case protocol.FromGateway(ctx, protocol.MDPerson) == "":
		return status.Error(codes.PermissionDenied, "Dispatch needs a signed-in admin of the network; turn identity on")
	}
	until := req.GetLeaseUntil()
	if until == nil || !until.AsTime().After(time.Now()) {
		return status.Error(codes.FailedPrecondition, "the caller's lease on the run has passed")
	}
	// A lease longer than this peer's own would space the heartbeats, and with them the
	// recheck of the caller, as far apart as the caller likes.
	if time.Until(until.AsTime()) > s.lease()+leaseSkew {
		return status.Errorf(codes.InvalidArgument, "the caller's lease runs past this peer's lease of %s", s.lease())
	}
	run := req.GetRun()
	switch {
	case run == nil:
		return status.Error(codes.InvalidArgument, "give the run")
	case run.GetOn() != "":
		return status.Error(codes.InvalidArgument, "on is set: a dispatched run is not sent further")
	case run.GetPrompt() == "":
		return status.Error(codes.InvalidArgument, "give a prompt")
	}
	if err := checkDispatch(run); err != nil {
		return err
	}
	n, _ := git.NormalizeURL(run.GetRepoUrl())
	if !repoglob.AllowAny(d.Repos, n.IdentityKey) {
		return status.Errorf(codes.PermissionDenied, "repository %s is not in agents.dispatch.repos", n.IdentityKey)
	}
	if err := s.shareErr(n.IdentityKey); err != nil {
		return err
	}
	for _, h := range run.GetEgressHosts() {
		if !d.egressAllowed(h) {
			return status.Errorf(codes.PermissionDenied, "egress host %s is not in agents.dispatch.egress_hosts", h)
		}
	}
	if id := req.GetCallerRunId(); !p2p.Text(id, maxCallerRunID) {
		return status.Errorf(codes.InvalidArgument, "caller_run_id is at most %d characters of plain text", maxCallerRunID)
	}
	pname := run.GetProvider()
	if pname == "" {
		pname = DefaultProvider
	}
	prov := s.dispatch.Providers[pname]
	if prov == nil {
		return status.Errorf(codes.FailedPrecondition, "this peer has no sandbox provider %q", pname)
	}
	a, err := s.reg.Get(run.GetName())
	if err != nil {
		return status.Errorf(codes.FailedPrecondition, "this peer has no agent %q", run.GetName())
	}
	ca, ok := a.(*claudeAgent)
	if !ok || ca.name != Claude {
		return status.Errorf(codes.FailedPrecondition, "agent %s does not run in a sandbox; claude does (point agents.claude.base_url at a local Anthropic-compatible model to use one)", a.Info().Name)
	}
	if !ca.on {
		return status.Errorf(codes.FailedPrecondition, "agent %s is disabled in the settings", Claude)
	}
	// The peer's own list decides, like the egress hosts: a caller cannot ask this
	// machine for a model its owner did not allow.
	job := cmp.Or(req.GetJob(), JobRun)
	if job != JobAsk && job != JobRun {
		return status.Errorf(codes.InvalidArgument, "job %q is not ask or run", job)
	}
	model, allowed := ca.Info().ResolveModel(job, run.GetModel())
	if !allowed {
		return status.Errorf(codes.PermissionDenied, "model %s is not in agents.claude.models on this peer", run.GetModel())
	}
	if model == "" {
		return status.Errorf(codes.FailedPrecondition, "agent %s has no model on this peer", Claude)
	}
	cred, err := ca.credential()
	if err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	// ahto's MCP in the sandbox needs both sides: the run asks and this peer allows. A peer's
	// own default-off protects it from another caller's flag, so a flag alone is refused.
	if run.GetMcp() && !ca.cfg.SandboxMCP {
		return status.Error(codes.FailedPrecondition, "the peer does not allow ahto MCP for sandboxed runs (agents.claude.sandbox_mcp is off)")
	}
	wantMCP := run.GetMcp() && ca.cfg.SandboxMCP
	if wantMCP && s.dispatch.MCPBase == "" {
		return status.Error(codes.FailedPrecondition, "this peer cannot give a run ahto's MCP: its gateway is not on a loopback http address")
	}
	person := protocol.FromGateway(ctx, protocol.MDPerson)
	// A cancel of the run (CancelDispatch) ends this context, which stops the agent's command
	// only: the run then collects its patch and ends. It is not the call's own context.
	stopCtx, stopRun := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRun()
	release, err := s.hold(person, req.GetCallerRunId(), d.maxRuns(), stopRun)
	if err != nil {
		return err
	}
	defer release()
	row := s.label(run)
	row.Agent, row.BaseCommit, row.Provider, row.Repo = Claude, run.GetCommit(), pname, run.GetRepoUrl()
	rec, err := s.begin(ctx, row, s.peer(), model)
	if err != nil {
		return err
	}
	s.setDispatchedRun(person, req.GetCallerRunId(), rec.ID())
	if rec != nil {
		rec.add(context.WithoutCancel(ctx), RunEventDispatched, "by "+person+", caller run "+cmp.Or(req.GetCallerRunId(), "none"))
	}
	var sendMu sync.Mutex
	send := func(m *agentv1.DispatchResponse) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(m)
	}
	if err := send(&agentv1.DispatchResponse{Accepted: true, RunId: rec.ID(), Peer: s.peer(), Model: model}); err != nil {
		rec.refused(err)
		return err
	}
	t := Task{Prompt: run.GetPrompt(), Model: model, Job: job, System: run.GetSystem(), MaxTurns: int(run.GetMaxTurns()), EditPaths: run.GetEditPaths()}
	fetch := s.dispatch.Fetch
	if fetch == nil {
		fetch = fetchTree
	}
	// The share list is asked again at the fetch: a reload may have removed the share
	// since the check above.
	fetchShared := func(ctx context.Context, repo, commit string) ([]byte, error) {
		if err := s.shareErr(n.IdentityKey); err != nil {
			return nil, err
		}
		return fetch(ctx, repo, commit)
	}
	if s.afterAccept != nil {
		s.afterAccept()
	}
	sr := sandboxRun{
		prov: prov, fetch: fetchShared, agent: ca, cred: cred, repo: run.GetRepoUrl(), commit: run.GetCommit(),
		hosts: run.GetEgressHosts(), task: t, stop: stopCtx,
	}
	if wantMCP {
		sr.mcpBase, sr.mcpCred = s.dispatch.MCPBase, s.dispatch.MCPCredential
	}
	rec.noDiff = true // the caller's row keeps the diff
	ch := rec.follow(ctx, t, Claude, sandboxed(ctx, sr))

	// Heartbeats tell the caller this peer still runs it while the agent is quiet. Each
	// one first asks whether the caller is still an admin of the network: once removed
	// or demoted, or once its session ends, the run stops.
	beat := heartbeat(time.Until(until.AsTime()))
	hb := make(chan struct{})
	var revoked atomic.Pointer[error]
	// admitted asks Recheck; a caller that fails it stops the run for good. The beat and
	// the send of every event both ask it (Recheck reads the local log, so it is cheap).
	admitted := func() bool {
		if revoked.Load() != nil {
			return false
		}
		if rc := s.dispatch.Recheck; rc != nil {
			if err := rc(ctx); err != nil {
				err = status.Errorf(codes.PermissionDenied, "the caller may no longer run agents here, so the run was stopped: %s", status.Convert(err).Message())
				revoked.Store(&err)
				cancel()
				return false
			}
		}
		return true
	}
	go func() {
		tick.Until(context.Background(), beat, hb, func(context.Context) bool {
			if !admitted() {
				return false
			}
			if send(&agentv1.DispatchResponse{}) != nil {
				cancel()
				return false
			}
			return true
		})
	}()
	defer close(hb)
	var sendErr error
	for e := range ch {
		if sendErr != nil || revoked.Load() != nil {
			continue // let the run stop and close its channel
		}
		if !admitted() {
			continue // the caller was removed: it gets no event after that, the patch least of all
		}
		if sendErr = send(&agentv1.DispatchResponse{Event: eventPB(e)}); sendErr != nil {
			cancel()
		}
	}
	if err := revoked.Load(); err != nil {
		return *err
	}
	return sendErr
}

// shareErr is nil when this node shares repo (an identity key) with the dispatch network
// for run access. Dispatch asks it before the run starts and the fetch asks it again.
func (s *Server) shareErr(repo string) error {
	if s.dispatch.Shares.Barred(repo) {
		return status.Errorf(codes.PermissionDenied, "repository %s is private to this node (never_share)", repo)
	}
	if s.dispatch.Shares.Allows(s.dispatch.Network, repo, p2p.AccessRun) {
		return nil
	}
	return status.Errorf(codes.PermissionDenied, "repository %s is not shared with network %q for run access (p2p.networks share)", repo, s.dispatch.Network)
}

// maxCallerRunID is the longest caller_run_id a peer takes.
const maxCallerRunID = 64

// dispatched is a dispatched run running here: its id in this peer's table, and the stop
// that ends its agent so the run sends its partial patch (CancelDispatch).
type dispatched struct {
	runID string
	stop  context.CancelFunc
}

// hold counts a dispatched run in until release: it refuses one over max with
// RESOURCE_EXHAUSTED, and a second one of the same caller run (person and id) while the
// first runs with ALREADY_EXISTS. A run with no caller id is only counted. stop is what
// CancelDispatch calls for it.
func (s *Server) hold(person, callerRun string, max int, stop context.CancelFunc) (release func(), err error) {
	key := dispatchKey(person, callerRun)
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.live == nil {
		s.live = map[string]*dispatched{}
	}
	switch {
	case key != "" && s.live[key] != nil:
		return nil, status.Errorf(codes.AlreadyExists, "run %s of this caller already runs here", callerRun)
	case s.running >= max:
		return nil, status.Errorf(codes.ResourceExhausted, "this peer runs %d dispatched runs at once (agents.dispatch.max_runs); try again later", max)
	}
	s.running++
	if key != "" {
		s.live[key] = &dispatched{stop: stop}
	}
	return func() {
		s.liveMu.Lock()
		defer s.liveMu.Unlock()
		s.running--
		delete(s.live, key)
	}, nil
}

// dispatchKey is how a caller's run is found: its person and its id in the caller's table.
func dispatchKey(person, callerRun string) string {
	if callerRun == "" {
		return ""
	}
	return person + "\x00" + callerRun
}

// setDispatchedRun records the run's id in this peer's table for the caller's run.
func (s *Server) setDispatchedRun(person, callerRun, id string) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if d := s.live[dispatchKey(person, callerRun)]; d != nil {
		d.runID = id
	}
}

// stopDispatch stops the run this peer holds for person's callerRun, and says whether it
// held one. A run id that is given must be the run's own.
func (s *Server) stopDispatch(person, callerRun, runID string) bool {
	s.liveMu.Lock()
	d := s.live[dispatchKey(person, callerRun)]
	s.liveMu.Unlock()
	if d == nil || (runID != "" && d.runID != "" && d.runID != runID) {
		return false
	}
	d.stop()
	return true
}

// leaseSkew is how far a caller's clock may run ahead of this peer's.
const leaseSkew = 10 * time.Second

// maxBeat is the longest wait between two heartbeats, and so between two rechecks of
// the caller.
const maxBeat = 30 * time.Second

// lease is how long this peer holds a run without a renewal.
func (s *Server) lease() time.Duration {
	if s.runs != nil {
		return s.runs.Lease
	}
	return runs.DefaultLease
}

// heartbeat is the wait between two heartbeats for a lease that ends in d: a third of it,
// at least a second and at most maxBeat.
func heartbeat(d time.Duration) time.Duration { return min(maxBeat, max(time.Second, d/3)) }

// credential is what lets the CLI reach the model from a sandbox: an API key, or the
// OAuth token of a subscription (`claude setup-token`) from the gateway's own
// environment. It never enters the sandbox: the gate's Route adds it on the host, and
// the agent's exec holds only that route's per-run token (RFC 0030).
func (a *claudeAgent) credential() (secret, error) {
	if a.cfg.Auth == AuthAPIKey {
		if a.cfg.APIKey == "" {
			return secret{}, fmt.Errorf("agents.%s.api_key is empty", Claude)
		}
		return secret{name: "ANTHROPIC_API_KEY", value: a.cfg.APIKey}, nil
	}
	if v := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); v != "" {
		return secret{name: "CLAUDE_CODE_OAUTH_TOKEN", value: v}, nil
	}
	return secret{}, errors.New("a subscription runs in a sandbox with CLAUDE_CODE_OAUTH_TOKEN (claude setup-token) in the gateway's environment, or set auth to api_key")
}

// secret is a credential and the environment variable the CLI reads it from.
type secret struct{ name, value string }

// route is api with the credential set the way the CLI would send it: the API key in
// api's header, or the OAuth token as a bearer.
func (c secret) route(api egress.Route) egress.Route {
	api.Header, api.Value = cmp.Or(api.Header, "x-api-key"), c.value
	if c.name == "CLAUDE_CODE_OAUTH_TOKEN" {
		api.Header, api.Value = "Authorization", "Bearer "+c.value
	}
	return api
}

// env is the variable with token, the route's per-run token, in place of the credential.
func (c secret) env(token string) string { return c.name + "=" + token }
