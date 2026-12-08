package debug

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// The agent session log needs no debug store, is off without a log, and is refused on a
// public or remote gateway. The calls it keeps are tested in protocol (calllog_test.go).
func TestAgentSessions(t *testing.T) {
	ctx := t.Context()
	s := NewServer(nil, nil, nil)
	if r, err := s.ListAgentSessions(ctx, &debugv1.ListAgentSessionsRequest{}); err != nil || r.GetEnabled() || len(r.GetSessions()) != 0 {
		t.Fatalf("no log: %v %v", r, err)
	}
	if _, err := s.GetAgentSession(ctx, &debugv1.GetAgentSessionRequest{Id: "x"}); status.Code(err) != codes.NotFound {
		t.Fatalf("no log, get: %v", err)
	}
	s.SetCalls(protocol.NewCallLog())
	if r, err := s.ListAgentSessions(ctx, &debugv1.ListAgentSessionsRequest{}); err != nil || !r.GetEnabled() || len(r.GetSessions()) != 0 {
		t.Fatalf("empty log: %v %v", r, err)
	}
	if _, err := s.GetAgentSession(ctx, &debugv1.GetAgentSessionRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no id: %v", err)
	}
	if _, err := s.GetAgentSession(ctx, &debugv1.GetAgentSessionRequest{Id: "nope"}); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown id: %v", err)
	}
	for name, set := range map[string]func(bool){"public": s.SetPublic, "remote": s.AllowRemote} {
		set(true)
		if _, err := s.ListAgentSessions(ctx, &debugv1.ListAgentSessionsRequest{}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s list: %v", name, err)
		}
		if _, err := s.GetAgentSession(ctx, &debugv1.GetAgentSessionRequest{Id: "x"}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s get: %v", name, err)
		}
		set(false)
	}
}

// The person and the grant of a logged call reach the API (atlas/rfc/0047, P7).
func TestAgentCallShowsPersonAndGrant(t *testing.T) {
	got := agentCall(protocol.LoggedCall{Tool: "task_set_state", Person: "p1", Grant: "tasks.write"})
	if got.GetPerson() != "p1" || got.GetGrant() != "tasks.write" || got.GetTool() != "task_set_state" {
		t.Errorf("agentCall = %v", got)
	}
}
