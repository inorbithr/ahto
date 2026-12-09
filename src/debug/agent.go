package debug

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// SetCalls gives the server the gateway's MCP call log (protocol.CallLog) that
// ListAgentSessions and GetAgentSession read. Nil, the default, answers an empty list
// with enabled false.
func (s *Server) SetCalls(l *protocol.CallLog) { s.calls.Store(l) }

// agentAllowed refuses the agent log on a public gateway and on one taking remote
// clients, as every call that reads what the owner's own tools did.
func (s *Server) agentAllowed() error {
	switch {
	case s.public.Load():
		return status.Error(codes.PermissionDenied, "the agent session log is kept on a loopback gateway only; this gateway is public")
	case s.remote.Load():
		return status.Error(codes.PermissionDenied, "the agent session log is off while the gateway accepts remote clients (protocol.allow_remote)")
	}
	return nil
}

// ListAgentSessions lists the MCP sessions the gateway keeps calls for, the newest call
// first.
func (s *Server) ListAgentSessions(ctx context.Context, _ *debugv1.ListAgentSessionsRequest) (*debugv1.ListAgentSessionsResponse, error) {
	if err := s.agentAllowed(); err != nil {
		return nil, err
	}
	l := s.calls.Load()
	if l == nil {
		return &debugv1.ListAgentSessionsResponse{}, nil
	}
	out := &debugv1.ListAgentSessionsResponse{Enabled: true}
	for _, ss := range l.Sessions() {
		out.Sessions = append(out.Sessions, agentSession(ss))
	}
	return out, nil
}

// GetAgentSession is one session and the calls the log still keeps, oldest first.
func (s *Server) GetAgentSession(ctx context.Context, req *debugv1.GetAgentSessionRequest) (*debugv1.GetAgentSessionResponse, error) {
	if err := s.agentAllowed(); err != nil {
		return nil, err
	}
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}
	l := s.calls.Load()
	if l == nil {
		return nil, status.Error(codes.NotFound, "this gateway keeps no agent sessions")
	}
	ss, calls, ok := l.Session(req.GetId())
	if !ok {
		return nil, status.Errorf(codes.NotFound, "agent session %q is not in the log: the gateway restarted or dropped it", req.GetId())
	}
	out := &debugv1.GetAgentSessionResponse{Session: agentSession(ss)}
	for _, c := range calls {
		out.Calls = append(out.Calls, agentCall(c))
	}
	return out, nil
}

func agentSession(s protocol.LoggedSession) *debugv1.AgentSession {
	return &debugv1.AgentSession{
		Id: s.ID, Transport: s.Transport, Client: s.Client,
		StartTime: timestamppb.New(s.Start), LastTime: timestamppb.New(s.Last),
		Calls: int32(s.Calls), Errors: int32(s.Errors),
	}
}

// agentCall is one logged call as the API shows it, with who made it and the grant it
// relied on (atlas/rfc/0047, P7): the admin who reads the log sees who moved what.
func agentCall(c protocol.LoggedCall) *debugv1.AgentCall {
	return &debugv1.AgentCall{
		Seq: int32(c.Seq), Time: timestamppb.New(c.Time), Tool: c.Tool, DurationMs: c.Duration.Milliseconds(),
		Error: c.Error, Arguments: c.Arguments, ArgumentsCut: c.ArgumentsCut,
		Result: c.Result, ResultCut: c.ResultCut, ResultBytes: int64(c.ResultBytes),
		Person: c.Person, Grant: c.Grant,
	}
}
