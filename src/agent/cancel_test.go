package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
)

// lastState is the state a watcher's last row names.
func lastState(t *testing.T, msgs []*agentv1.WatchRunResponse) string {
	t.Helper()
	if len(msgs) == 0 {
		t.Fatal("the watcher got no row")
	}
	e := msgs[len(msgs)-1].GetEvent()
	if e.GetKind() != runs.KindState {
		t.Fatalf("the last row is %s, not a state row", e.GetKind())
	}
	return e.GetState().GetState()
}

// startRun starts a Run as person and returns its id, its stream and the cancel of its call.
func startRun(t *testing.T, c agentv1.AgentServiceClient, person string, req *agentv1.RunRequest) (string, grpc.ServerStreamingClient[agentv1.RunResponse], context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(asPerson(context.Background(), person))
	t.Cleanup(cancel)
	stream, err := c.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	m, err := stream.Recv() // the state event: the run's id
	if err != nil || m.GetRunId() == "" {
		t.Fatalf("first message %v %v", m, err)
	}
	return m.GetRunId(), stream, cancel
}

// A cancel on a local run ends it cancelled, with the answer-less events it had; the
// request is a cancel row; a stream of the call ends with the cancelled event before done;
// asking again, after the end, or for another person's run is as the RFC says.
func TestCancelLocalRun(t *testing.T) {
	_, srv, st := newGated(t, "never")
	srv.SetStanding(func(ctx context.Context) (string, bool, error) {
		return protocol.FromGateway(ctx, protocol.MDPerson), false, nil
	})
	c := dial(t, srv)
	id, stream, _ := startRun(t, c, "p1", &agentv1.RunRequest{Prompt: "go"})

	// A watcher is attached: it must see the cancel as its last row.
	watch, err := c.WatchRun(asPerson(context.Background(), "p1"), &agentv1.WatchRunRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	watched := make(chan []*agentv1.WatchRunResponse, 1)
	go func() { msgs, _ := drain[*agentv1.WatchRunResponse](watch); watched <- msgs }()

	// Another person's run, and an unknown one, are NOT_FOUND with the reason.
	for _, other := range []struct{ person, id string }{{"p2", id}, {"p1", "nope"}} {
		_, err := c.CancelRun(asPerson(context.Background(), other.person), &agentv1.CancelRunRequest{Id: other.id})
		if r, _ := reason(t, err); code(err) != codes.NotFound || r != ReasonRunNotFound {
			t.Errorf("cancel of %s by %s: %v", other.id, other.person, err)
		}
	}
	time.Sleep(100 * time.Millisecond) // a refused cancel changes nothing
	if r, _ := st.Get(context.Background(), id); r.State.Final() {
		t.Fatalf("a refused cancel ended the run: %s", r.State)
	}

	resp, err := c.CancelRun(asPerson(context.Background(), "p1"), &agentv1.CancelRunRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetRun().GetId() != id || (resp.GetRun().GetState() == "running") != resp.GetStopping() {
		t.Errorf("answer %v, stopping %v", resp.GetRun(), resp.GetStopping())
	}
	if again, err := c.CancelRun(asPerson(context.Background(), "p1"), &agentv1.CancelRunRequest{Id: id}); err != nil {
		t.Fatal(err)
	} else if again.GetRun().GetState() != "cancelled" && !again.GetStopping() {
		t.Errorf("a second request while stopping: %v", again)
	}

	r := waitFinal(t, st, id)
	if r.State != runs.Cancelled || r.EndedAt.IsZero() || !r.LeaseUntil.IsZero() {
		t.Fatalf("row %+v", r)
	}
	msgs, _ := drain[*agentv1.RunResponse](stream)
	var kinds []string
	for _, m := range msgs {
		kinds = append(kinds, m.GetEvent().GetKind())
	}
	if n := len(kinds); n < 2 || kinds[n-2] != EventCancelled || kinds[n-1] != EventDone {
		t.Errorf("the call's events %v end with cancelled, done", kinds)
	}
	k, _ := eventKindsAs(t, c, "p1", id)
	if !strings.HasPrefix(k, "state:queued,state:assigned,state:running,prompt") || !strings.Contains(k, ",cancel,") || !strings.HasSuffix(k, "state:cancelled") {
		t.Errorf("log %s", k)
	}
	if got := lastState(t, <-watched); got != "cancelled" {
		t.Errorf("the watcher's last row is %s", got)
	}

	// Cancelled again, or cancelling a finished run, answers the row unchanged.
	again, err := c.CancelRun(asPerson(context.Background(), "p1"), &agentv1.CancelRunRequest{Id: id})
	if err != nil || again.GetRun().GetState() != "cancelled" || again.GetStopping() {
		t.Errorf("cancelled again: %v %v", again, err)
	}
	if k2, _ := eventKindsAs(t, c, "p1", id); k2 != k {
		t.Errorf("a cancel of a cancelled run changed its log: %s", k2)
	}
	g2, srv2, st2 := newGated(t, "ok")
	c2 := dial(t, srv2)
	id2, _, _ := startRun(t, c2, "p1", &agentv1.RunRequest{Prompt: "go"})
	g2.release()
	if fin := waitFinal(t, st2, id2); fin.State != runs.Finished {
		t.Fatalf("run ended %s", fin.State)
	}
	done, err := c2.CancelRun(asPerson(context.Background(), "p1"), &agentv1.CancelRunRequest{Id: id2})
	if err != nil || done.GetRun().GetState() != "finished" || done.GetStopping() {
		t.Errorf("cancel after finish: %v %v", done, err)
	}
	// An admin (no person on a gateway with identity off) cancels any run.
}

// A kept run that no call holds is cancelled the same way, and an admin reads and cancels
// the run of another person.
func TestCancelKeptRunAsAdmin(t *testing.T) {
	_, srv, st := newGated(t, "never")
	srv.SetStanding(func(ctx context.Context) (string, bool, error) {
		p := protocol.FromGateway(ctx, protocol.MDPerson)
		return p, p == "admin", nil
	})
	c := dial(t, srv)
	id, _, leave := startRun(t, c, "p1", &agentv1.RunRequest{Prompt: "go", KeepRunning: true})
	leave()
	if _, err := c.CancelRun(asPerson(context.Background(), "p2"), &agentv1.CancelRunRequest{Id: id}); code(err) != codes.NotFound {
		t.Fatalf("another person cancelled: %v", err)
	}
	if _, err := c.CancelRun(asPerson(context.Background(), "admin"), &agentv1.CancelRunRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if r := waitFinal(t, st, id); r.State != runs.Cancelled {
		t.Fatalf("kept run ended %s", r.State)
	}
	for range 100 { // its place under the caps is given back
		if detachedCount(t, c, "p1").GetGateway() == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the kept run's place was not given back")
}

// A run that is not final and that this gateway does not run answers NOT_FOUND, never hangs.
func TestCancelRunNotHeld(t *testing.T) {
	_, srv, st := newGated(t, "x")
	r, err := st.Create(context.Background(), runs.New{Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = dial(t, srv).CancelRun(context.Background(), &agentv1.CancelRunRequest{Id: r.ID})
	if reason, _ := reason(t, err); code(err) != codes.NotFound || reason != ReasonRunNotFound {
		t.Fatalf("cancel of a run no one holds: %v", err)
	}
	bare := NewServer(NewRegistry(testSettings("http://127.0.0.1:1"), Options{Version: "test"}))
	_, err = dial(t, bare).CancelRun(context.Background(), &agentv1.CancelRunRequest{Id: r.ID})
	if reason, _ := reason(t, err); code(err) != codes.Unavailable || reason != ReasonNoRunTable {
		t.Fatalf("cancel with no run table: %v", err)
	}
}

// accepted reads the stream up to the state event that says the peer took the run.
func accepted(t *testing.T, stream grpc.ServerStreamingClient[agentv1.RunResponse]) {
	t.Helper()
	for {
		m, err := stream.Recv()
		if err != nil {
			t.Fatalf("the peer did not take the run: %v", err)
		}
		if m.GetEvent().GetState().GetPhase() == PhaseAccepted {
			return
		}
	}
}

// A cancel that comes before the peer took the run ends the run cancelled, not failed.
func TestCancelBeforeAccepted(t *testing.T) {
	p := &slowPeer{finish: make(chan struct{})}
	caller, st := newCaller(t, p, 0)
	rec, err := caller.begin(context.Background(), runs.New{Agent: Claude}, "linux", "")
	if err != nil {
		t.Fatal(err)
	}
	rec.live = &liveRun{id: rec.id, cancel: func() {}}
	rec.live.request()
	rec.refused(errors.New("the peer could not be reached"))
	if r, _ := st.Get(context.Background(), rec.id); r.State != runs.Cancelled {
		t.Errorf("a refused run that was cancelled ended %s", r.State)
	}
	rec2, err := caller.begin(context.Background(), runs.New{Agent: Claude}, "linux", "")
	if err != nil {
		t.Fatal(err)
	}
	rec2.live = &liveRun{id: rec2.id, cancel: func() {}}
	rec2.live.request()
	rec2.declined(errors.New("the peer said no"))
	if r, _ := st.Get(context.Background(), rec2.id); r.State != runs.Cancelled {
		t.Errorf("a declined run that was cancelled ended %s", r.State)
	}
}

// cancelDispatched starts a run on the peer "linux" whose agent waits in box, cancels it
// and returns what the caller saw.
func cancelDispatched(t *testing.T, box *fakeBox, started <-chan struct{}) (callerSt, peerSt *runs.Store, id string, msgs []*agentv1.RunResponse, c agentv1.AgentServiceClient, peerRows []runs.Run) {
	t.Helper()
	peer, pst := newPeer(t, peerSettings(), box)
	caller, cst := newCaller(t, peer, 0)
	caller.runs.MaxDiff, caller.runs.DiffBudget = 1<<20, 1<<20
	c = dial(t, caller)
	id, stream, _ := startRun(t, c, "p-admin", &agentv1.RunRequest{
		Name: Claude, Prompt: "fix it", On: "linux", RepoUrl: testRepo, Commit: testCommit,
	})
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the agent did not start")
	}
	resp, err := c.CancelRun(asPerson(context.Background(), "p-admin"), &agentv1.CancelRunRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetRun().GetState() == "running" && !resp.GetStopping() {
		t.Errorf("running but not stopping: %v", resp)
	}
	waitFinal(t, cst, id)
	msgs, _ = drain[*agentv1.RunResponse](stream)
	rows, err := pst.List(context.Background(), runs.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		waitFinal(t, pst, r.ID)
	}
	rows, _ = pst.List(context.Background(), runs.Filter{})
	return cst, pst, id, msgs, c, rows
}

// A run on a peer is stopped through the peer: the agent's command is killed, the peer
// collects what it wrote, sends it as a partial patch and the cancelled event, and
// destroys the sandbox only after the copy-out. The caller's row is cancelled and keeps
// the patch and its diff; the peer's row is cancelled too.
func TestCancelDispatchedRunKeepsPatch(t *testing.T) {
	box, started := blockingBox()
	box.diff = []byte("+half a file\n")
	cst, _, id, msgs, c, prows := cancelDispatched(t, box, started)

	r, err := cst.Get(context.Background(), id)
	if err != nil || r.State != runs.Cancelled {
		t.Fatalf("caller row %+v %v", r, err)
	}
	var kinds []string
	var patch *agentv1.Patch
	for _, m := range msgs {
		kinds = append(kinds, m.GetEvent().GetKind())
		if p := m.GetEvent().GetPatch(); p != nil {
			patch = p
		}
	}
	if n := len(kinds); n < 3 || !slices.Equal(kinds[n-3:], []string{EventPatch, EventCancelled, EventDone}) {
		t.Errorf("the call's events %v end with patch, cancelled, done", kinds)
	}
	if patch == nil || !patch.GetPartial() || string(patch.GetDiff()) != "+half a file\n" {
		t.Fatalf("patch %v", patch)
	}
	got, err := c.GetRun(asPerson(context.Background(), "p-admin"), &agentv1.GetRunRequest{Id: id})
	if err != nil || string(got.GetRun().GetPatchDiff()) != "+half a file\n" || got.GetRun().GetState() != "cancelled" {
		t.Fatalf("GetRun %v %v", got.GetRun(), err)
	}
	k, evs := eventKinds(t, c, id)
	if !strings.Contains(k, ",cancel,") || !strings.Contains(k, "patch,cancelled,state:cancelled") && !strings.HasSuffix(k, "patch,state:cancelled") {
		t.Errorf("caller log %s", k)
	}
	if i := slices.IndexFunc(evs, func(e *agentv1.RunEvent) bool { return e.GetKind() == runs.KindPatch }); i < 0 || !strings.Contains(evs[i].GetText(), "partial") {
		t.Errorf("the patch row does not say it is partial: %v", evs)
	}
	if len(prows) != 1 || prows[0].State != runs.Cancelled {
		t.Errorf("peer rows %+v", prows)
	}
	box.mu.Lock()
	defer box.mu.Unlock()
	if !slices.Equal(box.order, []string{"collect", "destroy"}) {
		t.Errorf("sandbox order %v: the copy-out comes first, then the destroy", box.order)
	}
}

// A collect that fails still ends the run cancelled, with the reason in the cancelled event
// and no patch.
func TestCancelDispatchedCollectFails(t *testing.T) {
	box, started := blockingBox()
	box.collectErr = errors.New("the guest is gone")
	cst, _, id, msgs, c, _ := cancelDispatched(t, box, started)

	if r, _ := cst.Get(context.Background(), id); r.State != runs.Cancelled {
		t.Fatalf("caller row %s", r.State)
	}
	var text string
	for _, m := range msgs {
		if e := m.GetEvent(); e.GetPatch() != nil {
			t.Errorf("a patch came with a failed collect: %v", e)
		} else if e.GetKind() == EventCancelled {
			text = e.GetText()
		}
	}
	if !strings.Contains(text, "the partial patch was not kept") || !strings.Contains(text, "guest is gone") {
		t.Errorf("cancelled event %q", text)
	}
	if k, _ := eventKinds(t, c, id); !strings.HasSuffix(k, "cancelled,state:cancelled") {
		t.Errorf("caller log %s", k)
	}
	if !box.destroyed {
		t.Error("the sandbox is left")
	}
}

// slowPeer accepts a run and holds it; CancelDispatch answers as its fields say.
type slowPeer struct {
	agentv1.UnimplementedAgentServiceServer
	cancelErr error         // answered by CancelDispatch; nil blocks it until the call ends
	finish    chan struct{} // closed to end the run by itself
	mu        sync.Mutex
	cancelled int
}

func (p *slowPeer) Dispatch(_ *agentv1.DispatchRequest, s grpc.ServerStreamingServer[agentv1.DispatchResponse]) error {
	if err := s.Send(&agentv1.DispatchResponse{Accepted: true, RunId: "r-peer", Peer: "peer-b"}); err != nil {
		return err
	}
	select {
	case <-p.finish:
		return s.Send(&agentv1.DispatchResponse{Event: &agentv1.Event{Kind: EventDone, Text: "finished by itself"}})
	case <-s.Context().Done():
		return s.Context().Err()
	}
}

func (p *slowPeer) CancelDispatch(ctx context.Context, _ *agentv1.CancelDispatchRequest) (*agentv1.CancelDispatchResponse, error) {
	p.mu.Lock()
	p.cancelled++
	p.mu.Unlock()
	if p.cancelErr != nil {
		return nil, p.cancelErr
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// A peer that does not answer the cancel within the bound is cut off: the call to it is
// closed (which stops the run there), and the row ends cancelled with no patch and an event
// that says why. A second request while it waits asks the peer nothing.
func TestCancelPeerNeverAnswers(t *testing.T) {
	old := cancelBound
	cancelBound = 200 * time.Millisecond
	t.Cleanup(func() { cancelBound = old })
	p := &slowPeer{finish: make(chan struct{})}
	caller, st := newCaller(t, p, 0)
	c := dial(t, caller)
	id, stream, _ := startRun(t, c, "p-admin", &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit})
	accepted(t, stream)

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if _, err := c.CancelRun(asPerson(context.Background(), "p-admin"), &agentv1.CancelRunRequest{Id: id}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	r := waitFinal(t, st, id)
	_, _ = drain[*agentv1.RunResponse](stream)
	if r.State != runs.Cancelled {
		t.Fatalf("row %+v", r)
	}
	p.mu.Lock()
	asked := p.cancelled
	p.mu.Unlock()
	if asked != 1 {
		t.Errorf("the peer was asked %d times", asked)
	}
	_, evs := eventKinds(t, c, id)
	if !slices.ContainsFunc(evs, func(e *agentv1.RunEvent) bool {
		return e.GetKind() == EventCancelled && strings.Contains(e.GetText(), "the partial patch was not kept: the peer did not answer")
	}) {
		t.Errorf("no event says the patch was lost: %v", evs)
	}
}

// A peer that says it holds no such run (it ended first) takes the cancel back: the run ends
// as it ended, and the row is read again.
func TestCancelRaceWithTheEnd(t *testing.T) {
	p := &slowPeer{finish: make(chan struct{}), cancelErr: protocol.ReasonStatus(codes.NotFound, ReasonDispatchNotFound, "ended", nil)}
	caller, st := newCaller(t, p, 0)
	c := dial(t, caller)
	id, stream, _ := startRun(t, c, "p-admin", &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit})
	accepted(t, stream)
	if _, err := c.CancelRun(asPerson(context.Background(), "p-admin"), &agentv1.CancelRunRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	close(p.finish)
	if r := waitFinal(t, st, id); r.State != runs.Finished {
		t.Fatalf("the run ended before the cancel, so it is %s", r.State)
	}
	_, _ = drain[*agentv1.RunResponse](stream)
}

// The old rule: a caller that ends its call without CancelRun, and without keep_running,
// still stops the run and it ends failed.
func TestCallerLeavingStillFailsRun(t *testing.T) {
	box, started := blockingBox()
	peer, _ := newPeer(t, peerSettings(), box)
	caller, st := newCaller(t, peer, 0)
	c := dial(t, caller)
	id, _, leave := startRun(t, c, "p-admin", &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit})
	<-started
	leave()
	if r := waitFinal(t, st, id); r.State != runs.Failed {
		t.Fatalf("a run whose caller left ended %s", r.State)
	}
}

// CancelDispatch finds a run by the caller's person and run id: another person, an unknown
// id and a run that ended are NOT_FOUND with the reason; no person is refused.
func TestCancelDispatchRights(t *testing.T) {
	box, started := blockingBox()
	peer, _ := newPeer(t, peerSettings(), box)
	c := dial(t, peer)
	ctx, cancel := context.WithCancel(asPerson(context.Background(), "p-admin"))
	defer cancel()
	stream, err := c.Dispatch(ctx, dispatchReq(nil))
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil || !first.GetAccepted() {
		t.Fatalf("%v %v", first, err)
	}
	<-started
	req := &agentv1.CancelDispatchRequest{RunId: first.GetRunId(), CallerRunId: "r-caller"}
	for _, bad := range []struct {
		person string
		req    *agentv1.CancelDispatchRequest
	}{
		{"p-other", req},
		{"p-admin", &agentv1.CancelDispatchRequest{RunId: first.GetRunId(), CallerRunId: "r-unknown"}},
		{"p-admin", &agentv1.CancelDispatchRequest{RunId: "not-this-run", CallerRunId: "r-caller"}},
	} {
		_, err := c.CancelDispatch(asPerson(context.Background(), bad.person), bad.req)
		if r, _ := reason(t, err); code(err) != codes.NotFound || r != ReasonDispatchNotFound {
			t.Errorf("cancel by %s of %v: %v", bad.person, bad.req, err)
		}
	}
	if _, err := c.CancelDispatch(context.Background(), req); code(err) != codes.PermissionDenied {
		t.Errorf("cancel with no person: %v", err)
	}
	if _, err := c.CancelDispatch(asPerson(context.Background(), "p-admin"), req); err != nil {
		t.Fatal(err)
	}
	msgs, err := drain[*agentv1.DispatchResponse](stream)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, m := range msgs {
		if k := m.GetEvent().GetKind(); k != "" {
			kinds = append(kinds, k)
		}
	}
	if n := len(kinds); n < 3 || !slices.Equal(kinds[n-3:], []string{EventPatch, EventCancelled, EventDone}) {
		t.Errorf("the Dispatch stream's events %v end with patch, cancelled, done", kinds)
	}
	for range 100 { // the run is gone once its stream ended
		if _, err := c.CancelDispatch(asPerson(context.Background(), "p-admin"), req); code(err) == codes.NotFound {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("a cancel of an ended run was not NOT_FOUND")
}

// A stop ends the agent's command only: the caller leaving, the run's own context, still
// kills the run with no patch and a destroyed sandbox, as before.
func TestSandboxedStopAndLeave(t *testing.T) {
	srv := NewServer(NewRegistry(peerSettings(), Options{Version: "test"}))
	a, _ := srv.reg.Get(Claude)
	ca := a.(*claudeAgent)
	cred, err := ca.credential()
	if err != nil {
		t.Fatal(err)
	}
	run := func(stop context.Context, ctx context.Context, box *fakeBox) Result {
		res, _ := Collect(context.Background(), sandboxed(ctx, sandboxRun{prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"}, stop: stop}))
		return res
	}

	// Stopped: a partial patch and a cancelled event, the sandbox destroyed after the copy-out.
	box, started := blockingBox()
	box.diff = []byte("+x\n")
	stopCtx, stop := context.WithCancel(context.Background())
	go func() { <-started; stop() }()
	var kinds []string
	var patch *Patch
	for _, e := range run(stopCtx, context.Background(), box).Events {
		kinds = append(kinds, e.Kind)
		if e.Patch != nil {
			patch = e.Patch
		}
	}
	if got := strings.Join(kinds, ","); got != "patch,cancelled,done" || patch == nil || !patch.Partial {
		t.Errorf("stopped run: events %s, patch %+v", got, patch)
	}
	if !slices.Equal(box.order, []string{"collect", "destroy"}) {
		t.Errorf("order %v", box.order)
	}

	// The caller leaves: no patch, an error, a destroyed sandbox.
	box2, started2 := blockingBox()
	ctx, leave := context.WithCancel(context.Background())
	go func() { <-started2; leave() }()
	res := run(context.Background(), ctx, box2)
	for _, e := range res.Events {
		if e.Kind == EventPatch || e.Kind == EventCancelled {
			t.Errorf("a run whose caller left has a %s event", e.Kind)
		}
	}
	if !box2.destroyed {
		t.Error("the sandbox is left")
	}
}

// sandboxedRun runs a sandboxed run on box with the given stop and run contexts, and
// answers what it sent.
func sandboxedRun(t *testing.T, stop, ctx context.Context, box *fakeBox) (Result, error) {
	t.Helper()
	srv := NewServer(NewRegistry(peerSettings(), Options{Version: "test"}))
	a, _ := srv.reg.Get(Claude)
	ca := a.(*claudeAgent)
	cred, err := ca.credential()
	if err != nil {
		t.Fatal(err)
	}
	return Collect(context.Background(), sandboxed(ctx, sandboxRun{prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"}, stop: stop}))
}

// eventKindList is the kinds of a result's events, comma separated.
func eventKindList(res Result) string {
	var kinds []string
	for _, e := range res.Events {
		kinds = append(kinds, e.Kind)
	}
	return strings.Join(kinds, ",")
}

// A stop that comes during the boot or the copy-in ends the run at once, not when the agent
// would have started: cancelled and done, no patch, the sandbox destroyed. The hooks wait for
// the call's context, so they only return if the stop reaches the setup (RFC 0030, C).
func TestSandboxedStopDuringSetup(t *testing.T) {
	stall := func(started chan<- struct{}) func(context.Context) error {
		var once sync.Once
		return func(ctx context.Context) error {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return ctx.Err()
		}
	}
	for _, c := range []struct {
		name string
		set  func(b *fakeBox, hook func(context.Context) error)
	}{
		{"boot", func(b *fakeBox, h func(context.Context) error) { b.createHook = h }},
		{"copy-in", func(b *fakeBox, h func(context.Context) error) { b.copyInHook = h }},
	} {
		t.Run(c.name, func(t *testing.T) {
			started := make(chan struct{})
			box := &fakeBox{}
			c.set(box, stall(started))
			stopCtx, stop := context.WithCancel(context.Background())
			go func() { <-started; stop() }()
			type out struct {
				res Result
				err error
			}
			done := make(chan out, 1)
			go func() { res, err := sandboxedRun(t, stopCtx, context.Background(), box); done <- out{res, err} }()
			select {
			case o := <-done:
				if got := eventKindList(o.res); got != "cancelled,done" || o.err != nil {
					t.Errorf("events %s, error %v", got, o.err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the stop was not seen during the setup")
			}
			if c.name == "copy-in" && !box.destroyed {
				t.Error("the sandbox is left")
			}
			if slices.Contains(box.order, "collect") {
				t.Error("a run stopped before the agent collected a patch")
			}
		})
	}
}

// A guest that stalls the diff's collection after a stop holds the run for
// stoppedCollectTimeout only: it then ends cancelled with an event that the patch was lost.
func TestSandboxedStopCollectBound(t *testing.T) {
	old := stoppedCollectTimeout
	stoppedCollectTimeout = 200 * time.Millisecond
	t.Cleanup(func() { stoppedCollectTimeout = old })
	box, started := blockingBox()
	box.collectHook = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	stopCtx, stop := context.WithCancel(context.Background())
	go func() { <-started; stop() }()
	begin := time.Now()
	res, err := sandboxedRun(t, stopCtx, context.Background(), box)
	if d := time.Since(begin); d > 5*time.Second {
		t.Errorf("the stalled collect held the run for %s", d)
	}
	if got := eventKindList(res); got != "cancelled,done" || err != nil {
		t.Fatalf("events %s, error %v", got, err)
	}
	if !strings.Contains(res.Events[0].Text, "the partial patch was not kept") {
		t.Errorf("the cancelled event does not say the patch was lost: %q", res.Events[0].Text)
	}
	if !box.destroyed {
		t.Error("the sandbox is left")
	}
}

// settle makes the cancel final: a stop that hears "the run ended first" before the recorder
// settled takes the cancel back, after it does not (the run is then cancelled in the row and
// in every read of it).
func TestLiveRunSettleClosesTheWindow(t *testing.T) {
	ended := protocol.ReasonStatus(codes.NotFound, ReasonDispatchNotFound, "ended", nil)
	for _, c := range []struct{ settleFirst, want bool }{{false, false}, {true, true}} {
		l := &liveRun{id: "r", cancel: func() {}}
		l.setPeerStop(func(context.Context) error {
			if c.settleFirst && !l.settle() {
				t.Error("settle did not see the cancel")
			}
			return ended
		})
		if !l.request() {
			t.Fatal("first request not taken")
		}
		l.stop(time.Second)
		if got := l.settle(); got != c.want {
			t.Errorf("settled first %v: cancel kept %v, want %v", c.settleFirst, got, c.want)
		}
		// Whatever settle read stays the answer, however often it is asked.
		for range 3 {
			if l.settle() != c.want {
				t.Fatal("a settled cancel changed")
			}
		}
	}
}

// Two cancels, one after the other and at once, stop the run once: one cancel row, one ask
// to the peer, the answer after the end is the row as it is.
func TestCancelTwice(t *testing.T) {
	p := &slowPeer{finish: make(chan struct{})}
	caller, st := newCaller(t, p, 0)
	c := dial(t, caller)
	id, stream, _ := startRun(t, c, "p-admin", &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit})
	accepted(t, stream)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := c.CancelRun(asPerson(context.Background(), "p-admin"), &agentv1.CancelRunRequest{Id: id}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if r := waitFinal(t, st, id); r.State != runs.Cancelled {
		t.Fatalf("row %+v", r)
	}
	_, _ = drain[*agentv1.RunResponse](stream)
	again, err := c.CancelRun(asPerson(context.Background(), "p-admin"), &agentv1.CancelRunRequest{Id: id})
	if err != nil || again.GetRun().GetState() != "cancelled" || again.GetStopping() {
		t.Errorf("a cancel after the end: %v %v", again, err)
	}
	p.mu.Lock()
	asked := p.cancelled
	p.mu.Unlock()
	if asked != 1 {
		t.Errorf("the peer was asked %d times", asked)
	}
	_, evs := eventKinds(t, c, id)
	n := 0
	for _, e := range evs {
		if e.GetKind() == RunEventCancel {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d cancel rows, want 1", n)
	}
}

// A cancel of a run that is already final (finished, failed, cancelled) answers the row as it
// is and changes nothing: no cancel row, no new event, the state and the end stay.
func TestCancelFinalRun(t *testing.T) {
	g, srv, st := newGated(t, "the answer")
	c := dial(t, srv)
	idOK, _, _ := startRun(t, c, "p1", &agentv1.RunRequest{Prompt: "go"})
	g.release()
	waitFinal(t, st, idOK)
	g2, srv2, st2 := newGated(t, "x")
	g2.fail = true
	c2 := dial(t, srv2)
	idBad, _, _ := startRun(t, c2, "p1", &agentv1.RunRequest{Prompt: "go"})
	g2.release()
	waitFinal(t, st2, idBad)
	_, srv3, st3 := newGated(t, "never")
	c3 := dial(t, srv3)
	idCut, _, _ := startRun(t, c3, "p1", &agentv1.RunRequest{Prompt: "go"})
	if _, err := c3.CancelRun(asPerson(context.Background(), "p1"), &agentv1.CancelRunRequest{Id: idCut}); err != nil {
		t.Fatal(err)
	}
	waitFinal(t, st3, idCut)
	for _, x := range []struct {
		c    agentv1.AgentServiceClient
		st   *runs.Store
		id   string
		want runs.State
	}{{c, st, idOK, runs.Finished}, {c2, st2, idBad, runs.Failed}, {c3, st3, idCut, runs.Cancelled}} {
		before, _ := x.st.Get(context.Background(), x.id)
		k, _ := eventKindsAs(t, x.c, "p1", x.id)
		for range 2 {
			resp, err := x.c.CancelRun(asPerson(context.Background(), "p1"), &agentv1.CancelRunRequest{Id: x.id})
			if err != nil || resp.GetRun().GetState() != string(x.want) || resp.GetStopping() {
				t.Errorf("cancel of a %s run: %v %v", x.want, resp, err)
			}
		}
		after, _ := x.st.Get(context.Background(), x.id)
		if after.State != x.want || after.Error != before.Error || !after.EndedAt.Equal(before.EndedAt) {
			t.Errorf("a cancel changed a %s run: %+v -> %+v", x.want, before, after)
		}
		if k2, _ := eventKindsAs(t, x.c, "p1", x.id); k2 != k {
			t.Errorf("a cancel of a %s run changed its log: %s -> %s", x.want, k, k2)
		}
	}
}

// A cancel that races the natural end of a local run lands on one of two ends, never a mix:
// finished (the answer, no cancel) or cancelled (a cancelled event, no finished row).
// Run it with -race -count=20.
func TestCancelRacesNaturalFinish(t *testing.T) {
	g, srv, st := newGated(t, "all done")
	c := dial(t, srv)
	id, stream, _ := startRun(t, c, "p1", &agentv1.RunRequest{Prompt: "go"})
	var wg sync.WaitGroup
	wg.Go(g.release)
	wg.Go(func() {
		if _, err := c.CancelRun(asPerson(context.Background(), "p1"), &agentv1.CancelRunRequest{Id: id}); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	r := waitFinal(t, st, id)
	msgs, _ := drain[*agentv1.RunResponse](stream)
	var seen []string
	for _, m := range msgs {
		seen = append(seen, m.GetEvent().GetKind())
	}
	cancelledEvent := slices.Contains(seen, EventCancelled)
	k, _ := eventKindsAs(t, c, "p1", id)
	switch r.State {
	case runs.Finished:
		if cancelledEvent || strings.Contains(k, "state:cancelled") {
			t.Errorf("a finished run shows a cancel: stream %v, log %s", seen, k)
		}
		if !strings.Contains(k, ",answer") {
			t.Errorf("a finished run has no answer row: %s", k)
		}
	case runs.Cancelled:
		if !cancelledEvent || !strings.HasSuffix(k, "state:cancelled") || strings.Contains(k, "state:finished") {
			t.Errorf("a cancelled run is inconsistent: stream %v, log %s", seen, k)
		}
	default:
		t.Errorf("the run ended %s", r.State)
	}
}

// A cancel that comes after the recorder settled the run as not cancelled is too late: it
// takes nothing, so the row cannot end cancelled after the client saw the run finish.
func TestLiveRunLateRequest(t *testing.T) {
	l := &liveRun{id: "r", cancel: func() { t.Error("a late cancel stopped the run") }}
	if l.settle() {
		t.Fatal("settled as cancelled with no request")
	}
	if l.request() {
		t.Error("a request after the settle was taken")
	}
	if l.settle() {
		t.Error("the settled answer changed")
	}
}

// CancelRun reads the row, then the registry of live runs; a run that ends between the two
// leaves the registry after it wrote its row, so the cancel must answer the final row, not
// NOT_FOUND (a flake of TestCancelLocalRun on a loaded host). Callers that cancel again and
// again while the first cancel ends the run must each get the run, never an error.
func TestCancelRacingTheRunsEndAnswersTheRow(t *testing.T) {
	_, srv, st := newGated(t, "never")
	srv.SetStanding(func(ctx context.Context) (string, bool, error) {
		return protocol.FromGateway(ctx, protocol.MDPerson), false, nil
	})
	c := dial(t, srv)
	id, _, _ := startRun(t, c, "p1", &agentv1.RunRequest{Prompt: "go"})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				resp, err := c.CancelRun(asPerson(context.Background(), "p1"), &agentv1.CancelRunRequest{Id: id})
				if err != nil {
					t.Errorf("cancel while the run ends: %v", err)
					return
				}
				if resp.GetRun().GetState() == "cancelled" {
					return
				}
			}
		})
	}
	wg.Wait()
	if r := waitFinal(t, st, id); r.State != runs.Cancelled {
		t.Errorf("run ended %s", r.State)
	}
}
