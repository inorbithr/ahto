package agent

import (
	"context"
	"errors"
	"io"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/runs"
)

// TestRunFirstEventIsState: the first message of a local Run is a state event that
// carries the run's id (the table's id when the server keeps one, "" when it does not),
// every later message carries the same id, and Ask returns no state event.
func TestRunFirstEventIsState(t *testing.T) {
	ctx := context.Background()
	for _, withTable := range []bool{true, false} {
		f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
			return []string{`{"choices":[{"delta":{"content":"Hi."}}]}`, `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`}
		}}
		srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
		if withTable {
			srv.SetRuns(Runs{Store: openRuns(t), Peer: "peer-a"})
		}
		c := dial(t, srv)
		stream, err := c.Run(ctx, &agentv1.RunRequest{Name: "default", Prompt: "hello", Model: "m1"})
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := drain[*agentv1.RunResponse](stream)
		if err != nil || len(msgs) < 2 {
			t.Fatalf("table %v: %d messages, %v", withTable, len(msgs), err)
		}
		first := msgs[0].GetEvent()
		st := first.GetState()
		if first.GetKind() != EventState || st == nil || st.GetPhase() != PhaseStarting || st.GetPeer() != "" || st.GetModel() != "m1" || first.GetTime() == nil {
			t.Fatalf("table %v: first event %v", withTable, first)
		}
		if withTable != (msgs[0].GetRunId() != "") || withTable != (st.GetState() == string(runs.Running)) {
			t.Errorf("table %v: run id %q, state %q", withTable, msgs[0].GetRunId(), st.GetState())
		}
		for _, m := range msgs[1:] {
			if m.GetRunId() != msgs[0].GetRunId() || m.GetEvent().GetKind() == EventState {
				t.Errorf("table %v: later message %v", withTable, m)
			}
		}
		ask, err := c.Ask(ctx, &agentv1.AskRequest{Name: "default", Prompt: "hello", Model: "m1"})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ask.GetEvents() {
			if e.GetKind() == EventState || e.GetState() != nil {
				t.Errorf("table %v: ask returned a state event %v", withTable, e)
			}
		}
	}
}

// acceptPeer takes a run, says so, and answers nothing more until release is closed.
type acceptPeer struct {
	agentv1.UnimplementedAgentServiceServer
	release chan struct{}
}

func (p acceptPeer) Dispatch(_ *agentv1.DispatchRequest, s grpc.ServerStreamingServer[agentv1.DispatchResponse]) error {
	if err := s.Send(&agentv1.DispatchResponse{Accepted: true, RunId: "r-peer", Peer: "peer-b", Model: "m-peer"}); err != nil {
		return err
	}
	select {
	case <-p.release:
	case <-s.Context().Done():
		return s.Context().Err()
	}
	return s.Send(&agentv1.DispatchResponse{Event: &agentv1.Event{Kind: EventDone, Text: "ok"}})
}

// TestDispatchStateEvents: a run on a peer sends a state event before the peer is
// dialled, with the run's id, and a second one once the peer accepts, with the peer's run
// id and model, both before any agent event.
func TestDispatchStateEvents(t *testing.T) {
	ctx := context.Background()
	release := make(chan struct{})
	caller, _ := newCaller(t, acceptPeer{release: release}, 0)
	dialed := make(chan struct{}) // the dial waits until the client has the first message
	inner := caller.dispatch().Dial
	caller.dispatch().Dial = func(ctx context.Context, p DispatchPeer) (grpc.ClientConnInterface, func() error, error) {
		<-dialed
		return inner(ctx, p)
	}
	stream, err := dial(t, caller).Run(asPerson(ctx, "p-admin"), &agentv1.RunRequest{
		Name: Claude, Prompt: "fix it", On: "linux", RepoUrl: testRepo, Commit: testCommit,
	})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if st := m1.GetEvent().GetState(); m1.GetEvent().GetKind() != EventState || m1.GetRunId() == "" ||
		st.GetState() != string(runs.Assigned) || st.GetPhase() != PhaseStarting || st.GetPeer() != "linux" || st.GetPeerRunId() != "" {
		t.Fatalf("first message %v", m1)
	}
	close(dialed) // only now is the peer dialled
	m2, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if st := m2.GetEvent().GetState(); m2.GetEvent().GetKind() != EventState || m2.GetRunId() != m1.GetRunId() ||
		st.GetPhase() != PhaseAccepted || st.GetPeerRunId() != "r-peer" || st.GetPeer() != "linux" {
		t.Fatalf("second message %v", m2)
	}
	close(release)
	rest, err := drain[*agentv1.RunResponse](stream)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range rest {
		if m.GetEvent().GetKind() == EventState {
			t.Errorf("a third state event %v", m)
		}
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Errorf("after the end: %v", err)
	}
}

// failStream reads a Run stream that must be one state event then an error: the state
// message first, then the error with the wanted code.
func failStream(t *testing.T, stream grpc.ServerStreamingClient[agentv1.RunResponse], wantID bool, want codes.Code) {
	t.Helper()
	m, err := stream.Recv()
	if err != nil || m.GetEvent().GetKind() != EventState || (m.GetRunId() != "") != wantID {
		t.Fatalf("first message %v, %v", m, err)
	}
	if _, err := stream.Recv(); code(err) != want {
		t.Errorf("then %v, want %v", err, want)
	}
}

// TestRunRefusedKeepsItsStatus: a local run the agent refuses (here off) sends no state
// event, so the stream starts with the error and REST answers with its HTTP status. The
// refusal comes after the row exists: the row does not stay running.
func TestRunRefusedKeepsItsStatus(t *testing.T) {
	srv := NewServer(NewRegistry(testSettings("http://127.0.0.1:1"), Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "peer-a"})
	stream, err := dial(t, srv).Run(context.Background(), &agentv1.RunRequest{Name: Mistral, Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if m, err := stream.Recv(); err == nil || code(err) != codes.FailedPrecondition {
		t.Fatalf("first message %v, %v: want the refusal and no state event", m, err)
	}
	list, err := st.List(context.Background(), runs.Filter{})
	if err != nil || len(list) != 1 || list[0].State == runs.Running {
		t.Errorf("rows %v, %v", list, err)
	}
}

// TestDispatchFailsAfterState: the state event goes out before the dial, so a dial that
// fails, a sign-in that fails and a peer that declines each answer a state event and
// then the error (a client reads the stream, not the status); with no run table the
// state event has an empty run id.
func TestDispatchFailsAfterState(t *testing.T) {
	ctx := asPerson(context.Background(), "p-admin")
	req := &agentv1.RunRequest{Name: Claude, Prompt: "fix it", On: "linux", RepoUrl: testRepo, Commit: testCommit}
	noRoute := func(context.Context, DispatchPeer) (grpc.ClientConnInterface, func() error, error) {
		return nil, nil, errors.New("no route")
	}
	t.Run("dial", func(t *testing.T) {
		caller, _ := newCaller(t, acceptPeer{}, 0)
		caller.dispatch().Dial = noRoute
		stream, err := dial(t, caller).Run(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		failStream(t, stream, true, codes.Unavailable)
	})
	t.Run("sign in", func(t *testing.T) {
		caller, _ := newCaller(t, acceptPeer{}, 0)
		caller.dispatch().SignIn = func(context.Context, grpc.ClientConnInterface, string) (string, error) {
			return "", status.Error(codes.PermissionDenied, "no")
		}
		stream, err := dial(t, caller).Run(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		failStream(t, stream, true, codes.PermissionDenied)
	})
	t.Run("peer declines", func(t *testing.T) {
		caller, _ := newCaller(t, agentv1.UnimplementedAgentServiceServer{}, 0)
		stream, err := dial(t, caller).Run(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		failStream(t, stream, true, codes.Unimplemented)
	})
	t.Run("no run table", func(t *testing.T) {
		s := testSettings("http://127.0.0.1:1")
		s.Dispatch.Peers = map[string]DispatchPeer{"linux": {URL: "http://127.0.0.1:1", PeerID: testPeerID}}
		caller := NewServer(NewRegistry(s, Options{Version: "test"}))
		caller.SetDispatch(DispatchOptions{Dial: noRoute})
		stream, err := dial(t, caller).Run(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		failStream(t, stream, false, codes.Unavailable)
	})
}
