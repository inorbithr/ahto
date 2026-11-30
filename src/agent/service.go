package agent

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the backend name of the agent service in the gateway.
const Name = "agent"

// Server is the agent service (proto/ahto/agent/v1) over a Registry.
type Server struct {
	agentv1.UnimplementedAgentServiceServer

	reg *Registry
	// public is public mode (SetPublic); remote is protocol.allow_remote (AllowRemote).
	// Either refuses every call: an agent spends the owner's subscription or key and
	// reads the owner's disk, and there is no sign-in.
	public, remote atomic.Bool
	// runs is the run table every run is recorded in (SetRuns); nil records nothing.
	runs *Runs
}

// NewServer serves the agents of reg.
func NewServer(reg *Registry) *Server { return &Server{reg: reg} }

// SetPublic turns public mode on or off.
func (s *Server) SetPublic(on bool) { s.public.Store(on) }

// AllowRemote says whether the gateway takes clients from other machines.
func (s *Server) AllowRemote(on bool) { s.remote.Store(on) }

// Local is the service for the gateway.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &agentv1.AgentService_ServiceDesc, Impl: s, Files: files}, nil
}

func (s *Server) refuse() error {
	switch {
	case s.public.Load():
		return status.Error(codes.PermissionDenied, "agents run on the owner's machine only; this gateway is public")
	case s.remote.Load():
		return status.Error(codes.PermissionDenied, "agents are off while the gateway accepts remote clients (protocol.allow_remote): there is no sign-in")
	}
	return nil
}

func (s *Server) ListAgents(ctx context.Context, _ *agentv1.ListAgentsRequest) (*agentv1.ListAgentsResponse, error) {
	if err := s.refuse(); err != nil {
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
}

// start checks the request, makes the run's row and starts the agent. The channel ends
// after the row does; the string is the run's id, "" when the server keeps no table.
func (s *Server) start(ctx context.Context, req task) (<-chan Event, string, error) {
	if err := s.refuse(); err != nil {
		return nil, "", err
	}
	if req.GetPrompt() == "" {
		return nil, "", status.Error(codes.InvalidArgument, "give a prompt")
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
	name := a.Info().Name
	rec, err := s.begin(ctx, name, req)
	if err != nil {
		return nil, "", err
	}
	t := Task{
		Prompt: req.GetPrompt(), Model: req.GetModel(), System: req.GetSystem(),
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
	return rec.follow(ctx, t, name, ch), rec.ID(), nil
}

func (s *Server) Run(req *agentv1.RunRequest, stream grpc.ServerStreamingServer[agentv1.RunResponse]) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	ch, id, err := s.start(ctx, req)
	if err != nil {
		return err
	}
	for e := range ch {
		if err := stream.Send(&agentv1.RunResponse{Event: eventPB(e), RunId: id}); err != nil {
			cancel()
			for range ch { // let the run stop and close its channel
			}
			return err
		}
	}
	return nil
}

func (s *Server) Ask(ctx context.Context, req *agentv1.AskRequest) (*agentv1.AskResponse, error) {
	ch, id, err := s.start(ctx, req)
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
		if e.Kind != EventDelta {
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
	return out
}

func usagePB(u *Usage) *agentv1.Usage {
	if u == nil {
		return nil
	}
	return &agentv1.Usage{
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CachedTokens: u.CachedTokens,
		CostUsd: u.CostUSD, Turns: int32(u.Turns),
	}
}
