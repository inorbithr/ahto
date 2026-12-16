package agent

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"google.golang.org/grpc/metadata"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/sandbox"
)

// gated is a chat server whose answer waits for open: a run that lives until the test lets it end.
type gated struct {
	open chan struct{}
	once sync.Once
	body string
	fail bool // the answer is an error from the provider
}

func (g *gated) release() { g.once.Do(func() { close(g.open) }) }

func newGated(t *testing.T, body string) (*gated, *Server, *runs.Store) {
	t.Helper()
	g := &gated{open: make(chan struct{}), body: body}
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		<-g.open
		if g.fail {
			return []string{`{"error":{"message":"boom"}}`}
		}
		return []string{`{"choices":[{"delta":{"content":` + quote(g.body) + `}}]}`, `{"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":1}}`}
	}}
	url := f.start(t)
	t.Cleanup(g.release) // runs before the server closes
	srv := NewServer(NewRegistry(testSettings(url), Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "peer-a", MaxDiff: 1 << 20, DiffBudget: 1 << 20, MaxAnswer: 256 << 10})
	return g, srv, st
}

func quote(s string) string { return `"` + s + `"` }

// reason is the ErrorInfo of an error: its reason and metadata.
func reason(t *testing.T, err error) (string, map[string]string) {
	t.Helper()
	for _, d := range status.Convert(err).Details() {
		if ei, ok := d.(*errdetails.ErrorInfo); ok {
			return ei.GetReason(), ei.GetMetadata()
		}
	}
	t.Fatalf("no ErrorInfo in %v", err)
	return "", nil
}

func waitFinal(t *testing.T, st *runs.Store, id string) runs.Run {
	t.Helper()
	for range 400 {
		if r, err := st.Get(context.Background(), id); err == nil && r.State.Final() {
			return r
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("run %s did not end", id)
	return runs.Run{}
}

func detachedCount(t *testing.T, c agentv1.AgentServiceClient, person string) *agentv1.Detached {
	t.Helper()
	resp, err := c.ListRuns(asPerson(context.Background(), person), &agentv1.ListRunsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetDetached()
}

// A keep_running run goes on after the request context is cancelled, finishes in the table
// with its answer kept, and gives its place back; without keep_running the same cancel
// ends the run.
func TestKeepRunningSurvivesCaller(t *testing.T) {
	g, srv, st := newGated(t, "all done")
	c := dial(t, srv)
	start := func(keep bool) (string, context.CancelFunc) {
		ctx, cancel := context.WithCancel(asPerson(context.Background(), "p1"))
		stream, err := c.Run(ctx, &agentv1.RunRequest{Prompt: "go", KeepRunning: keep})
		if err != nil {
			t.Fatal(err)
		}
		m, err := stream.Recv() // the state event: the run's id
		if err != nil || m.GetRunId() == "" {
			t.Fatalf("first message %v %v", m, err)
		}
		return m.GetRunId(), cancel
	}

	id, cancel := start(true)
	if d := detachedCount(t, c, "p1"); d.GetMine() != 1 || d.GetGateway() != 1 || d.GetPerPersonLimit() != 2 || d.GetGatewayLimit() != 8 {
		t.Errorf("detached %v", d)
	}
	cancel()
	time.Sleep(200 * time.Millisecond)
	if r, err := st.Get(context.Background(), id); err != nil || r.State.Final() {
		t.Fatalf("the kept run after the call ended: %+v %v", r, err)
	}
	g.release()
	r := waitFinal(t, st, id)
	if r.State != runs.Finished {
		t.Fatalf("kept run ended %s: %s", r.State, r.Error)
	}
	got, err := c.GetRun(asPerson(context.Background(), "p1"), &agentv1.GetRunRequest{Id: id})
	if err != nil || got.GetRun().GetAnswer() != "all done" || got.GetRun().GetKeptUntil() == nil {
		t.Fatalf("GetRun %v %v", got, err)
	}
	for range 100 { // the place is given back once the row ended
		if detachedCount(t, c, "p1").GetGateway() == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d := detachedCount(t, c, "p1"); d.GetMine() != 0 || d.GetGateway() != 0 {
		t.Errorf("detached after the end: %v", d)
	}

	// The old rule: no keep_running, the cancel stops the run.
	g2, srv2, st2 := newGated(t, "never")
	_ = g2
	c2 := dial(t, srv2)
	ctx, cancel2 := context.WithCancel(asPerson(context.Background(), "p1"))
	stream, err := c2.Run(ctx, &agentv1.RunRequest{Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	cancel2()
	if r := waitFinal(t, st2, m.GetRunId()); r.State != runs.Failed {
		t.Errorf("run without keep_running ended %s", r.State)
	}
}

// The 3rd detached run of a person and the 9th of the gateway are refused, with the reason
// and the facts a program reads.
func TestDetachedCaps(t *testing.T) {
	_, srv, _ := newGated(t, "x")
	c := dial(t, srv)
	run := func(person string) error {
		ctx, cancel := context.WithCancel(asPerson(context.Background(), person))
		t.Cleanup(cancel)
		stream, err := c.Run(ctx, &agentv1.RunRequest{Prompt: "go", KeepRunning: true})
		if err != nil {
			return err
		}
		_, err = stream.Recv()
		return err
	}
	for range 2 {
		if err := run("p1"); err != nil {
			t.Fatal(err)
		}
	}
	err := run("p1")
	if code(err) != codes.ResourceExhausted {
		t.Fatalf("3rd run of a person: %v", err)
	}
	if r, md := reason(t, err); r != ReasonTooManyDetachedRuns || md["cap"] != "person" || md["limit"] != "2" || md["count"] != "2" {
		t.Errorf("reason %q metadata %v", r, md)
	}
	if d := detachedCount(t, c, "p1"); d.GetMine() != 2 || d.GetGateway() != 2 {
		t.Errorf("detached %v", d)
	}
	for _, p := range []string{"p2", "p2", "p3", "p3", "p4", "p4"} {
		if err := run(p); err != nil {
			t.Fatalf("run of %s: %v", p, err)
		}
	}
	err = run("p5") // the 9th of the gateway
	if code(err) != codes.ResourceExhausted {
		t.Fatalf("9th run of the gateway: %v", err)
	}
	if r, md := reason(t, err); r != ReasonTooManyDetachedRuns || md["cap"] != "gateway" || md["limit"] != "8" || md["count"] != "8" || md["person_limit"] != "2" || md["person_count"] != "0" {
		t.Errorf("reason %q metadata %v", r, md)
	}
	if !strings.Contains(err.Error(), "limit 8") {
		t.Errorf("message %q", err)
	}
	// A run that is not kept is not counted.
	ctx, cancel := context.WithCancel(asPerson(context.Background(), "p1"))
	defer cancel()
	if stream, err := c.Run(ctx, &agentv1.RunRequest{Prompt: "go"}); err != nil {
		t.Fatal(err)
	} else if _, err := stream.Recv(); err != nil {
		t.Errorf("a run without keep_running refused: %v", err)
	}
}

// keep_running with no run table is refused with its reason.
func TestKeepRunningNeedsRunTable(t *testing.T) {
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string { return nil }}
	srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
	stream, err := dial(t, srv).Run(context.Background(), &agentv1.RunRequest{Prompt: "go", KeepRunning: true})
	if err == nil {
		_, err = stream.Recv()
	}
	if code(err) != codes.FailedPrecondition {
		t.Fatalf("keep_running without a table: %v", err)
	}
	if r, _ := reason(t, err); r != ReasonKeepRunningNeedsRunTable {
		t.Errorf("reason %q", r)
	}
}

// A long answer is cut in its row with its length, kept whole in the run's row up to
// runs.max_answer_kib, marked when over it; kept_until is the end plus runs.keep.
func TestAnswerKeptWholeAndCutRows(t *testing.T) {
	long := strings.Repeat("word ", 4000) // 20000 bytes
	for _, tc := range []struct {
		max     int
		want    int
		wantCut bool
	}{{256 << 10, len(long), false}, {4 << 10, 4 << 10, true}, {0, 0, false}} {
		g, srv, st := newGated(t, long)
		g.release()
		srv.SetRuns(Runs{Store: st, Peer: "peer-a", MaxAnswer: tc.max, Keep: 48 * time.Hour})
		c := dial(t, srv)
		stream, err := c.Run(context.Background(), &agentv1.RunRequest{Prompt: "go"})
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := drain[*agentv1.RunResponse](stream)
		if err != nil {
			t.Fatal(err)
		}
		id := msgs[0].GetRunId()
		got, err := c.GetRun(context.Background(), &agentv1.GetRunRequest{Id: id})
		if err != nil {
			t.Fatal(err)
		}
		r := got.GetRun()
		if len(r.GetAnswer()) > tc.want || (tc.want == len(long) && r.GetAnswer() != long) || r.GetAnswerTruncated() != tc.wantCut {
			t.Errorf("max %d: answer %d bytes, cut %v", tc.max, len(r.GetAnswer()), r.GetAnswerTruncated())
		}
		if tc.max > 0 && r.GetAnswerBytes() != int64(len(long)) {
			t.Errorf("max %d: answer_bytes %d, want %d", tc.max, r.GetAnswerBytes(), len(long))
		}
		if want := r.GetEndedAt().AsTime().Add(48 * time.Hour); !r.GetKeptUntil().AsTime().Equal(want) {
			t.Errorf("kept_until %v, want %v", r.GetKeptUntil().AsTime(), want)
		}
		evs, err := c.ListRunEvents(context.Background(), &agentv1.ListRunEventsRequest{Id: id})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs.GetEvents() {
			if e.GetKind() != "answer" {
				continue
			}
			if !e.GetTruncated() || e.GetFullBytes() != int64(len(long)) || len(e.GetText()) > runs.MaxText {
				t.Errorf("answer row: truncated %v, full_bytes %d, %d bytes", e.GetTruncated(), e.GetFullBytes(), len(e.GetText()))
			}
		}
		// A live run carries its start plus the keep.
		list, err := c.ListRuns(context.Background(), &agentv1.ListRunsRequest{})
		if err != nil || len(list.GetRuns()) != 1 || list.GetRuns()[0].GetKeptUntil() == nil || list.GetRuns()[0].GetAnswer() != "" {
			t.Errorf("list %v %v", list, err)
		}
	}
}

// A dispatched run keeps its diff in the caller's table, and GetRun returns it; the
// peer's own row keeps none.
func TestDispatchKeepsDiff(t *testing.T) {
	ctx := context.Background()
	box := &fakeBox{diff: []byte("+x\n")}
	peer, peerSt := newPeer(t, peerSettings(), box)
	caller, callerSt := newCaller(t, peer, 0)
	caller.SetRuns(Runs{Store: callerSt, Peer: "peer-a", MaxDiff: 1 << 20, DiffBudget: 1 << 20})
	c := dial(t, caller)
	stream, err := c.Run(asPerson(ctx, "p-admin"), &agentv1.RunRequest{
		Name: Claude, Prompt: "fix it", On: "linux", RepoUrl: testRepo, Commit: testCommit,
	})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := drain[*agentv1.RunResponse](stream)
	if err != nil {
		t.Fatal(err)
	}
	id := msgs[0].GetRunId()
	got, err := c.GetRun(asPerson(ctx, "p-admin"), &agentv1.GetRunRequest{Id: id})
	if err != nil || string(got.GetRun().GetPatchDiff()) != "+x\n" || got.GetRun().GetPatchDiffDropped() {
		t.Fatalf("GetRun diff %q %v", got.GetRun().GetPatchDiff(), err)
	}
	list, err := c.ListRuns(asPerson(ctx, "p-admin"), &agentv1.ListRunsRequest{})
	if err != nil || len(list.GetRuns()) != 1 || len(list.GetRuns()[0].GetPatchDiff()) != 0 {
		t.Errorf("a list holds no diff: %v %v", list, err)
	}
	pr, err := peerSt.List(ctx, runs.Filter{})
	if err != nil || len(pr) != 1 {
		t.Fatalf("peer rows %v %v", pr, err)
	}
	if d, _, err := peerSt.Diff(ctx, pr[0].ID); err != nil || d != nil {
		t.Errorf("the peer's row kept a diff: %q %v", d, err)
	}
}

// startKept starts a kept run of person and returns its id once the first message came.
func startKept(t *testing.T, c agentv1.AgentServiceClient, person string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(asPerson(context.Background(), person))
	t.Cleanup(cancel)
	stream, err := c.Run(ctx, &agentv1.RunRequest{Prompt: "go", KeepRunning: true})
	if err != nil {
		return "", err
	}
	m, err := stream.Recv()
	return m.GetRunId(), err
}

func waitDetached(t *testing.T, c agentv1.AgentServiceClient, person string, want int) {
	t.Helper()
	for range 200 {
		if detachedCount(t, c, person).GetGateway() == int32(want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("detached runs %v, want %d", detachedCount(t, c, person), want)
}

// Closing the server stops the kept runs: the agent's request ends, the row is final, the
// place is given back, and a run asked for after that is refused.
func TestStopKeptEndsLiveRuns(t *testing.T) {
	_, srv, st := newGated(t, "never")
	c := dial(t, srv)
	var ids []string
	for _, p := range []string{"p1", "p2"} {
		id, err := startKept(t, c, p)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	began := time.Now()
	if left := srv.StopKept(); left != 0 {
		t.Fatalf("%d kept runs still going after the stop", left)
	}
	if d := time.Since(began); d > KeptStopWait {
		t.Errorf("the stop took %v, over its bound %v", d, KeptStopWait)
	}
	for _, id := range ids {
		r, err := st.Get(context.Background(), id)
		if err != nil || !r.State.Final() || r.EndedAt.IsZero() {
			t.Errorf("run %s after the stop: %+v %v", id, r, err)
		}
	}
	if d := detachedCount(t, c, "p1"); d.GetGateway() != 0 {
		t.Errorf("detached after the stop: %v", d)
	}
	_, err := startKept(t, c, "p1")
	if code(err) != codes.Unavailable {
		t.Fatalf("a kept run after the stop: %v", err)
	}
	if r, _ := reason(t, err); r != ReasonShuttingDown {
		t.Errorf("reason %q", r)
	}
}

// A kept run on a peer holds that peer's sandbox. Closing the caller stops the kept run, which
// ends its call to the peer, and the peer destroys the run's sandbox: the VM does not
// outlive the gateway that asked for it. The test reuses dispatch_test.go's fakeBox, which
// records Destroy.
func TestStopKeptDestroysThePeersSandbox(t *testing.T) {
	box := &fakeBox{}
	started := make(chan struct{})
	box.agent = func(ctx context.Context, _ func(sandbox.Event)) (int, error) {
		close(started)
		<-ctx.Done() // the agent runs until it is stopped
		return 1, ctx.Err()
	}
	peer, _ := newPeer(t, peerSettings(), box)
	caller, st := newCaller(t, peer, 0)
	c := dial(t, caller)

	ctx, cancel := context.WithCancel(asPerson(context.Background(), "p-admin"))
	t.Cleanup(cancel)
	stream, err := c.Run(ctx, &agentv1.RunRequest{
		Name: Claude, Prompt: "fix it", On: "linux", RepoUrl: testRepo, Commit: testCommit,
		KeepRunning: true, EgressHosts: []string{"proxy.golang.org"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := stream.Recv()
	if err != nil || m.GetRunId() == "" {
		t.Fatalf("first message %v %v", m, err)
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the agent never started in the peer's sandbox")
	}
	box.mu.Lock()
	if box.destroyed {
		t.Fatal("the sandbox was destroyed before the stop")
	}
	box.mu.Unlock()
	cancel() // the caller leaves; the run is kept, so the sandbox must stay up
	time.Sleep(100 * time.Millisecond)
	box.mu.Lock()
	gone := box.destroyed
	box.mu.Unlock()
	if gone {
		t.Fatal("a kept run lost its sandbox when its caller left")
	}

	if left := caller.StopKept(); left != 0 {
		t.Fatalf("%d kept runs still going after the stop", left)
	}
	// The peer ends its side after the caller's cancel reaches it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		box.mu.Lock()
		gone = box.destroyed
		box.mu.Unlock()
		if gone || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !gone {
		t.Error("the kept run's sandbox was not destroyed after StopKept")
	}
	if r, err := st.Get(context.Background(), m.GetRunId()); err != nil || !r.State.Final() {
		t.Errorf("the caller's row after the stop: %+v %v", r, err)
	}
}

// With one place left, of many concurrent admissions exactly one wins, under the person's
// cap and under the gateway's.
func TestAdmitOneSlotLeft(t *testing.T) {
	for _, tc := range []struct {
		name         string
		person, gate int
		prefill      []string
	}{
		{"person", 2, 8, []string{"p1"}},
		{"gateway", 2, 3, []string{"p1", "p2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d detached
			for _, p := range tc.prefill {
				if _, err := d.admit(p, tc.person, tc.gate, func() {}); err != nil {
					t.Fatal(err)
				}
			}
			var won, refused atomic.Int32
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range 32 {
				wg.Go(func() {
					<-start
					_, err := d.admit("p1", tc.person, tc.gate, func() {})
					if err == nil {
						won.Add(1)
					} else if code(err) == codes.ResourceExhausted {
						refused.Add(1)
					}
				})
			}
			close(start)
			wg.Wait()
			if won.Load() != 1 || refused.Load() != 31 {
				t.Errorf("won %d refused %d, want 1 and 31", won.Load(), refused.Load())
			}
			if _, all := d.count("p1"); all > tc.gate {
				t.Errorf("gateway count %d over its cap %d", all, tc.gate)
			}
		})
	}
}

// A kept run that fails gives its place back: the next one is admitted.
func TestSlotFreedAfterFailedKeptRun(t *testing.T) {
	g, srv, st := newGated(t, "")
	g.fail = true
	srv.reg.detachPerson, srv.reg.detachGateway = 1, 1
	c := dial(t, srv)
	id, err := startKept(t, c, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := startKept(t, c, "p1"); code(err) != codes.ResourceExhausted {
		t.Fatalf("second kept run with the slot taken: %v", err)
	}
	g.release()
	if r := waitFinal(t, st, id); r.State != runs.Failed || !strings.Contains(r.Error, "boom") {
		t.Fatalf("run ended %s: %q", r.State, r.Error)
	}
	waitDetached(t, c, "p1", 0)
	if _, err := startKept(t, c, "p1"); err != nil {
		t.Errorf("a kept run after the failed one ended: %v", err)
	}
}

// hung is an agent that ignores its context and never closes its channel.
type hung struct{ stopped atomic.Bool }

func (h *hung) Info() Info {
	return Info{Name: Ollama, Kind: KindChat, Auth: AuthNone, Model: "m1", Enabled: true, Timeout: time.Second}
}
func (h *hung) Check(context.Context) Status { return Status{Ready: true} }
func (h *hung) Run(ctx context.Context, _ Task) (<-chan Event, error) {
	go func() { <-ctx.Done(); h.stopped.Store(true) }()
	return make(chan Event), nil // never sends, never closes
}

// A backend that never closes its channel does not keep the place: the run's row ends at
// its time limit, failed, and the place and the context are given back.
func TestKeptRunEndsAtItsTimeLimit(t *testing.T) {
	_, srv, st := newGated(t, "x")
	h := &hung{}
	srv.reg.agents[Ollama] = h
	srv.lifeOf = 300 * time.Millisecond
	c := dial(t, srv)
	id, err := startKept(t, c, "p1")
	if err != nil {
		t.Fatal(err)
	}
	r := waitFinal(t, st, id)
	if r.State != runs.Failed || !strings.Contains(r.Error, "time limit") {
		t.Errorf("run ended %s: %q", r.State, r.Error)
	}
	waitDetached(t, c, "p1", 0)
	for range 100 {
		if h.stopped.Load() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the backend's context was not cancelled")
}

// The default life of a kept run is the agent's timeout plus the steps around the run.
func TestRunLifeFollowsTheAgentTimeout(t *testing.T) {
	_, srv, _ := newGated(t, "x")
	if got, want := srv.runLife(""), RunCredentialTTL(DefaultTimeout); got != want {
		t.Errorf("run life %v, want %v", got, want)
	}
}

// Another signed-in person gets NOT_FOUND on a kept run's GetRun, its events and its
// answer and diff; its starter reads both.
func TestKeptRunAnswerAndDiffAreThePersons(t *testing.T) {
	_, srv, st := newGated(t, "secret answer")
	srv.SetStanding(func(ctx context.Context) (string, bool, error) {
		return protocol.FromGateway(ctx, protocol.MDPerson), false, nil
	})
	ctx := context.Background()
	r, err := st.Create(ctx, runs.New{Agent: "claude", StartedBy: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAnswer(ctx, r.ID, "secret answer", 1<<10); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.KeepDiff(ctx, r.ID, []byte("+secret diff\n"), 1<<10, 1<<20); err != nil || !ok {
		t.Fatalf("diff kept %v %v", ok, err)
	}
	as := func(p string) context.Context {
		return metadata.NewIncomingContext(ctx, metadata.Pairs(protocol.MDPerson, p))
	}
	got, err := srv.GetRun(as("ann"), &agentv1.GetRunRequest{Id: r.ID})
	if err != nil || got.GetRun().GetAnswer() != "secret answer" || string(got.GetRun().GetPatchDiff()) != "+secret diff\n" {
		t.Fatalf("the starter reads %v %v", got, err)
	}
	resp, err := srv.GetRun(as("bob"), &agentv1.GetRunRequest{Id: r.ID})
	if code(err) != codes.NotFound || resp != nil {
		t.Fatalf("bob reads the run: %v %v", resp, err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("the refusal leaks: %v", err)
	}
	if _, err := srv.ListRunEvents(as("bob"), &agentv1.ListRunEventsRequest{Id: r.ID}); code(err) != codes.NotFound {
		t.Errorf("bob reads the events: %v", err)
	}
	list, err := srv.ListRuns(as("bob"), &agentv1.ListRunsRequest{})
	if err != nil || len(list.GetRuns()) != 0 {
		t.Errorf("bob lists %v %v", list.GetRuns(), err)
	}
}
