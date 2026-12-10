package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/runs"
)

// gated is a chat server whose answer waits for open: a run that lives until the test lets it end.
type gated struct {
	open chan struct{}
	once sync.Once
	body string
}

func (g *gated) release() { g.once.Do(func() { close(g.open) }) }

func newGated(t *testing.T, body string) (*gated, *Server, *runs.Store) {
	t.Helper()
	g := &gated{open: make(chan struct{}), body: body}
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		<-g.open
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
