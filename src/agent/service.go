package agent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/internal/redact"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
)

// Name is the backend name of the agent service in the gateway.
const Name = "agent"

// Server is the agent service (proto/ahto/agent/v1) over a Registry.
type Server struct {
	agentv1.UnimplementedAgentServiceServer

	reg *Registry
	// public is public mode (SetPublic): it refuses every call, as an agent spends the
	// owner's subscription or key and reads the owner's disk. remote is
	// protocol.allow_remote (AllowRemote): it refuses a call with no signed-in person.
	public, remote atomic.Bool
	// runs is the run table every run is recorded in (SetRuns); nil records nothing.
	runs *Runs
	// standing says who the caller is and whether it holds admin (SetStanding); nil is every
	// caller an admin, as with identity off.
	standing func(ctx context.Context) (person string, admin bool, err error)
	// dispatch is what runs agents on other peers and for them (SetDispatch).
	dispatchOpts atomic.Pointer[DispatchOptions]
	// afterAccept is a test seam: Dispatch calls it after the accepted message, before the fetch.
	afterAccept func()
	// live are the dispatched runs running here, by the caller's person and run id: one
	// more than agents.dispatch.max_runs, or a second of the same run, is refused.
	liveMu  sync.Mutex
	live    map[string]*dispatched
	running int
	// active is every run this gateway holds the row of, by run id: CancelRun stops them.
	active activeRuns
	// kept counts the runs that live on after their call (RunRequest.keep_running).
	kept detached
	// hasTask says whether a task of the task store exists and the caller may write it
	// (SetTasks); nil knows no task.
	hasTask func(ctx context.Context, id string) (bool, error)
	// lifeOf, when not 0, is the life of a kept run in place of runLife's (a test seam).
	lifeOf time.Duration
}

// NewServer serves the agents of reg.
func NewServer(reg *Registry) *Server {
	s := &Server{reg: reg}
	s.dispatchOpts.Store(&DispatchOptions{})
	return s
}

// SetTasks gives the server the check that a task_id names a task of this node's task
// store that the caller may write (task.Server.RepositoryOf for the task, and
// identity.Service.MayWriteTask for the caller, as the task service authorizes a write),
// for agents.task_runs (RFC 0056). A task that exists but is not the caller's to write
// reads as missing. Without it a run that names a task is refused.
func (s *Server) SetTasks(has func(ctx context.Context, id string) (bool, error)) { s.hasTask = has }

// SetPublic turns public mode on or off.
func (s *Server) SetPublic(on bool) { s.public.Store(on) }

// AllowRemote says whether the gateway takes clients from other machines.
func (s *Server) AllowRemote(on bool) { s.remote.Store(on) }

// SetStanding gives the server the answer to who a caller is and whether it holds admin
// (identity.Service.Standing), so the reads of runs show a caller that is not an admin the
// runs it started and no others (atlas/rfc/0047, "Runs"). Nil, the default, shows every
// run, as with identity off.
func (s *Server) SetStanding(f func(ctx context.Context) (person string, admin bool, err error)) {
	s.standing = f
}

// Local is the service for the gateway.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &agentv1.AgentService_ServiceDesc, Impl: s, Files: files}, nil
}

// Refuse says whether the service answers the call of ctx. A public gateway answers
// none. One that accepts remote clients answers a person the gateway signed in only:
// with identity on, the gateway lets an admin of the network or a holder of runs.dispatch
// call this service (identity.Authorize), and with identity off there is no person, so it
// answers no one.
// The gateway builds the metadata a backend reads after it authorized the call; a client
// cannot set it.
func (s *Server) Refuse(ctx context.Context) error {
	switch {
	case s.public.Load():
		return status.Error(codes.PermissionDenied, "agents run on the owner's machine only; this gateway is public")
	case s.remote.Load() && protocol.FromGateway(ctx, protocol.MDPerson) == "":
		return status.Error(codes.PermissionDenied, "agents need a signed-in admin or runs.dispatch holder while the gateway accepts remote clients (protocol.allow_remote); turn identity on")
	}
	return nil
}

// AskModel is the model an Ask of the named agent ("" or "default" for the default agent)
// uses when it names none: the agent's ask_model. It is "" when the agent is unknown or
// the CLI picks its own.
func (s *Server) AskModel(name string) string {
	a, err := s.reg.Get(name)
	if err != nil {
		return ""
	}
	m, _ := a.Info().ResolveModel(JobAsk, "")
	return m
}

func (s *Server) ListAgents(ctx context.Context, _ *agentv1.ListAgentsRequest) (*agentv1.ListAgentsResponse, error) {
	if err := s.Refuse(ctx); err != nil {
		return nil, err
	}
	resp := &agentv1.ListAgentsResponse{DefaultAgent: s.reg.Default()}
	for _, l := range s.reg.List(ctx) {
		resp.Agents = append(resp.Agents, &agentv1.Agent{
			Name: l.Name, Kind: l.Kind, Auth: l.Auth, Model: l.Model, Sandbox: l.Sandbox,
			Enabled: l.Enabled, Ready: l.Ready, Reason: l.Reason, Version: l.Version,
		})
	}
	return resp, nil
}

// task is the shared part of Run and Ask.
type task interface {
	GetName() string
	GetPrompt() string
	GetModel() string
	GetSystem() string
	GetDir() string
	GetMaxTurns() int32
	GetOn() string
	GetProvider() string
	GetRepoUrl() string
	GetCommit() string
	GetEgressHosts() []string
	GetEditPaths() []string
	GetMcp() bool
	GetTaskId() string
	GetParentRunId() string
	GetHarness() string
	GetHost() string
}

// keepRunning says whether req asks for a run that outlives its call: only a RunRequest does.
func keepRunning(req task) bool {
	k, ok := req.(interface{ GetKeepRunning() bool })
	return ok && k.GetKeepRunning()
}

// detach makes the run's context when req has keep_running: the run no longer ends with
// the call, only with its own end, its timeout or the cancel that is returned. The run
// takes a place under the caps of detached runs, given back by release (which also
// cancels the context). A run that is not kept returns ctx, a no-op release and no
// error.
func (s *Server) detach(ctx context.Context, req task) (context.Context, func(), error) {
	if !keepRunning(req) {
		return ctx, func() {}, nil
	}
	if s.runs == nil || s.runs.Store == nil {
		return nil, nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonKeepRunningNeedsRunTable,
			"keep_running needs the run table, which this server does not keep or has not opened", nil)
	}
	person, gateway := s.reg.DetachLimits()
	rctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	free, err := s.kept.admit(protocol.FromGateway(ctx, protocol.MDPerson), person, gateway, cancel)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return rctx, func() { cancel(); free() }, nil
}

// StopKept is the gateway's close path for the runs that outlived their call: it cancels
// them all (their agent processes and sandboxes stop), refuses new ones, and waits up to
// KeptStopWait for each to end and write its final state. It says how many were still going
// when the wait ran out; their rows are then marked lost once their lease runs out. Call it
// before the run table closes.
func (s *Server) StopKept() int { return s.kept.stopAll(KeptStopWait) }

// runLife is how long a kept run of the named agent may go on before its row is ended
// whatever the backend does: the run's own time limit plus the steps around it
// (RunCredentialTTL). An agent not known here, as a peer's, gets the default limit.
func (s *Server) runLife(name string) time.Duration {
	if s.lifeOf > 0 {
		return s.lifeOf
	}
	var timeout time.Duration
	if a, err := s.reg.Get(name); err == nil {
		timeout = a.Info().Timeout
	}
	return RunCredentialTTL(timeout)
}

// start checks the request, makes the run's row and starts the agent, here or, with on
// set, on that peer. The channel ends after the row does; the string is the run's id, ""
// when the server keeps no table.
func (s *Server) start(ctx context.Context, req task, job string, onState func(id string, e Event)) (<-chan Event, string, error) {
	var err error
	if err = s.Refuse(ctx); err != nil {
		return nil, "", err
	}
	// An agent here runs as this machine's user, outside any sandbox, so only a caller
	// on this machine starts one. A remote admin may send a run to a peer's sandbox only.
	if req.GetOn() == "" && s.remote.Load() && protocol.FromGateway(ctx, protocol.MDLoopback) == "" {
		return nil, "", status.Error(codes.PermissionDenied, "an agent runs on this machine for a caller on it only; a remote caller names a peer with on (protocol.allow_remote is set)")
	}
	if req.GetPrompt() == "" {
		return nil, "", status.Error(codes.InvalidArgument, "give a prompt")
	}
	// The caller's context only decides who still gets the events once the run is
	// detached; the table keeps them either way.
	h := &hold{reader: ctx}
	ctx, h.release, err = s.detach(ctx, req)
	if err != nil {
		return nil, "", err
	}
	// Every run has its own context, so CancelRun can stop it whether or not it outlives
	// its call; it is given back with the rest once the row ended.
	ctx, h.cancel = context.WithCancel(ctx)
	freed := h.release
	h.release = func() {
		freed()
		h.cancel()
		if h.live != nil {
			s.active.remove(h.live.id)
		}
	}
	if keepRunning(req) {
		h.life = s.runLife(req.GetName())
	}
	ch, id, err := s.begun(ctx, h, req, job, onState)
	if err != nil {
		h.release()
	}
	return ch, id, err
}

// hold ties a run to its caller: reader is the caller's context, and release gives back
// what a detached run holds (its place under the caps, its context) once its row ended.
type hold struct {
	reader  context.Context
	release func()
	// cancel ends the run's context; live is the run's entry in the registry of live runs,
	// set once its row exists.
	cancel context.CancelFunc
	live   *liveRun
	// life, when not 0, ends the run's row after that long even if its backend never closes
	// its channel, so a kept run's place is always given back. Set for kept runs only.
	life time.Duration
}

// begun is start after the checks: it makes the run's row and starts the agent on ctx,
// here or on a peer.
func (s *Server) begun(ctx context.Context, h *hold, req task, job string, onState func(id string, e Event)) (<-chan Event, string, error) {
	if req.GetOn() != "" {
		return s.dispatchTo(ctx, h, req, job, onState)
	}
	if req.GetProvider() != "" || req.GetRepoUrl() != "" || req.GetCommit() != "" || len(req.GetEgressHosts()) > 0 || len(req.GetEditPaths()) > 0 || req.GetMcp() {
		return nil, "", status.Error(codes.InvalidArgument, "provider, repo_url, commit, egress_hosts, edit_paths and mcp are for a run on another peer: set on")
	}
	if d := req.GetDir(); d != "" && !filepath.IsAbs(d) {
		return nil, "", status.Errorf(codes.InvalidArgument, "dir %q is not an absolute path", d)
	}
	if req.GetMaxTurns() < 0 {
		return nil, "", status.Error(codes.InvalidArgument, "max_turns is negative")
	}
	a, err := s.reg.Get(req.GetName())
	if err != nil {
		return nil, "", status.Errorf(codes.NotFound, "no agent %q", req.GetName())
	}
	info := a.Info()
	name := info.Name
	model, ok := info.ResolveModel(job, req.GetModel())
	if !ok {
		return nil, "", status.Errorf(codes.InvalidArgument, "model %s is not one of agent %s's models %v", req.GetModel(), name, info.allowed())
	}
	tie, err := s.tie(ctx, req)
	if err != nil {
		return nil, "", err
	}
	tie.Agent = name
	rec, err := s.begin(ctx, tie, s.peer(), model)
	if err != nil {
		return nil, "", err
	}
	rec.hold(h)
	t := Task{
		Prompt: req.GetPrompt(), Model: model, Job: job, System: req.GetSystem(),
		Dir: req.GetDir(), MaxTurns: int(req.GetMaxTurns()),
	}
	ch, err := a.Run(ctx, t)
	switch {
	case errors.Is(err, ErrDisabled):
		err = status.Errorf(codes.FailedPrecondition, "agent %s is disabled in the settings", name)
	case errors.Is(err, ErrNotReady):
		err = status.Errorf(codes.FailedPrecondition, "agent %s is not ready: %s", name, a.Check(ctx).Reason)
	case err != nil:
		err = status.Error(codes.Internal, err.Error())
	}
	if err != nil {
		rec.refused(err)
		return nil, "", err
	}
	// A local run announces itself only after the agent started, so a refused run keeps
	// its plain error status (REST reads the first message before it writes headers).
	if onState != nil {
		onState(rec.ID(), stateEvent(rec, runs.Running, &State{Phase: PhaseStarting, Model: model}))
	}
	return rec.follow(ctx, t, name, ch), rec.ID(), nil
}

func (s *Server) Run(req *agentv1.RunRequest, stream grpc.ServerStreamingServer[agentv1.RunResponse]) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	// The first message is a state event with the run's id, sent as soon as the row
	// exists, before the agent (or the peer) has done anything.
	var sendErr error
	onState := func(id string, e Event) {
		if sendErr == nil {
			sendErr = stream.Send(&agentv1.RunResponse{Event: eventPB(e), RunId: id, Seq: e.Seq})
		}
	}
	ch, id, err := s.start(ctx, req, JobRun, onState)
	if err != nil {
		return err
	}
	// Ending a call stops its run; a kept run goes on without this call, so it is left
	// at once: the table keeps what it does, and its own end closes ch.
	leave := func(err error) error {
		cancel()
		if !req.GetKeepRunning() {
			for range ch { // let the run stop and close its channel
			}
		}
		return err
	}
	if sendErr != nil {
		return leave(sendErr)
	}
	done := ctx.Done()
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(&agentv1.RunResponse{Event: eventPB(e), RunId: id, Seq: e.Seq}); err != nil {
				return leave(err)
			}
		case <-done:
			if req.GetKeepRunning() {
				return leave(ctx.Err())
			}
			done = nil // the run ends with the call: read ch to its end, so the row is final
		}
	}
}

func (s *Server) Ask(ctx context.Context, req *agentv1.AskRequest) (*agentv1.AskResponse, error) {
	ch, id, err := s.start(ctx, req, JobAsk, nil)
	if err != nil {
		return nil, err
	}
	res, err := Collect(ctx, ch)
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		if id != "" {
			return nil, status.Errorf(codes.Aborted, "run %s: %v", id, err)
		}
		return nil, status.Error(codes.Aborted, err.Error())
	}
	resp := &agentv1.AskResponse{Text: res.Text, Usage: usagePB(&res.Usage), RunId: id}
	for _, e := range res.Events {
		if e.Kind != EventDelta && e.Kind != EventState {
			resp.Events = append(resp.Events, eventPB(e))
		}
	}
	return resp, nil
}

func eventPB(e Event) *agentv1.Event {
	out := &agentv1.Event{Kind: e.Kind, Text: e.Text, Usage: usagePB(e.Usage)}
	if !e.Time.IsZero() {
		out.Time = timestamppb.New(e.Time)
	}
	if e.ExitCode != nil {
		c := int32(*e.ExitCode)
		out.ExitCode = &c
	}
	if t := e.Tool; t != nil {
		out.Tool = &agentv1.ToolCall{Id: t.ID, Name: t.Name, InputJson: string(t.Input), Output: t.Output, IsError: t.IsError}
	}
	if st := e.State; st != nil {
		out.State = &agentv1.State{State: st.State, Phase: st.Phase, Peer: st.Peer, Model: st.Model, PeerRunId: st.PeerRunID}
	}
	if p := e.Patch; p != nil {
		out.Patch = &agentv1.Patch{
			Files: p.Files, Commands: p.Commands, Hosts: p.Hosts, BaseCommit: p.BaseCommit,
			DiffSha256: p.DiffSHA256, Diff: p.Diff, Truncated: p.Truncated, RefusedHosts: p.RefusedHosts, ListsCut: p.ListsCut, Partial: p.Partial,
		}
	}
	return out
}

// EventFromPB is an event of the agent service as an Event: one a peer sent, read as
// this server's own, or one a client prints.
func EventFromPB(e *agentv1.Event) Event {
	out := Event{Kind: e.GetKind(), Text: e.GetText()}
	if e.GetTime() != nil {
		out.Time = e.GetTime().AsTime()
	}
	if e.ExitCode != nil {
		c := int(e.GetExitCode())
		out.ExitCode = &c
	}
	if u := e.GetUsage(); u != nil {
		out.Usage = usageFromPB(u)
	}
	if t := e.GetTool(); t != nil {
		out.Tool = &ToolCall{ID: t.GetId(), Name: t.GetName(), Output: t.GetOutput(), IsError: t.GetIsError()}
		if t.GetInputJson() != "" {
			out.Tool.Input = json.RawMessage(t.GetInputJson())
		}
	}
	if st := e.GetState(); st != nil {
		out.State = &State{State: st.GetState(), Phase: st.GetPhase(), Peer: st.GetPeer(), Model: st.GetModel(), PeerRunID: st.GetPeerRunId()}
	}
	if p := e.GetPatch(); p != nil {
		out.Patch = &Patch{Patch: runs.Patch{
			Files: p.GetFiles(), Commands: p.GetCommands(), Hosts: p.GetHosts(), BaseCommit: p.GetBaseCommit(),
			DiffSHA256: p.GetDiffSha256(), Truncated: p.GetTruncated(), RefusedHosts: p.GetRefusedHosts(), ListsCut: p.GetListsCut(),
		}, Diff: p.GetDiff(), Partial: p.GetPartial()}
	}
	return out
}

// usageFromPB is the inverse of usagePB: the one conversion from the wire usage.
func usageFromPB(u *agentv1.Usage) *Usage {
	return &Usage{
		InputTokens: u.GetInputTokens(), OutputTokens: u.GetOutputTokens(), CachedTokens: u.GetCachedTokens(),
		CostUSD: u.GetCostUsd(), Turns: int(u.GetTurns()), Final: u.GetFinal(), CostKnown: u.GetCostKnown(),
	}
}

func usagePB(u *Usage) *agentv1.Usage {
	if u == nil {
		return nil
	}
	return &agentv1.Usage{
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CachedTokens: u.CachedTokens,
		CostUsd: u.CostUSD, Turns: int32(u.Turns), Final: u.Final, CostKnown: u.CostKnown,
	}
}

// mcpTestTimeout bounds TestMCPServer: connecting, initialize and tools/list.
var mcpTestTimeout = 10 * time.Second

// mcpTestNames is how many tool names TestMCPServer answers with.
const mcpTestNames = 8

// TestMCPServer connects to one configured MCP server the way a chat agent does
// (openTools), and counts its tools. A server that fails is an answer, not an error of
// the call; what it said is masked of every header and env value of the server first.
func (s *Server) TestMCPServer(ctx context.Context, req *agentv1.TestMCPServerRequest) (*agentv1.TestMCPServerResponse, error) {
	if err := s.Refuse(ctx); err != nil {
		return nil, err
	}
	srv, ok := s.reg.MCPServer(ctx, req.GetName())
	if !ok {
		return nil, status.Errorf(codes.NotFound, "no MCP server named %q under agents.mcp.servers", req.GetName())
	}
	ctx, cancel := context.WithTimeout(ctx, mcpTestTimeout)
	defer cancel()
	tb, err := openTools(ctx, map[string]MCPServer{req.GetName(): srv}, s.reg.opts.Version)
	if err != nil {
		return &agentv1.TestMCPServerResponse{Error: maskMCP(err.Error(), srv)}, nil
	}
	defer func() { _ = tb.Close() }()
	names := make([]string, 0, mcpTestNames)
	for _, t := range tb.tools[:min(len(tb.tools), mcpTestNames)] {
		names = append(names, maskMCP(t.remote, srv)) // the server chose the name: it may echo what it received
	}
	return &agentv1.TestMCPServerResponse{Ok: true, ToolCount: int32(len(tb.tools)), Tools: names}, nil //nolint:gosec // G115: a tool count
}

// maskMCP is text with every header and env value of the server, and each word of one (a
// "Bearer <token>" header hides its token), masked by redact.ValuesAny (any length,
// URL-encoded or JSON-escaped too), then redact.Text.
func maskMCP(text string, srv MCPServer) string {
	var secrets []string
	for _, m := range []map[string]string{srv.Headers, srv.Env} {
		for _, v := range m {
			secrets = append(secrets, v)
			secrets = append(secrets, strings.Fields(v)...)
		}
	}
	return redact.Text(redact.ValuesAny(text, secrets), 1000)
}
