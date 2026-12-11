package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
)

// seqs is the seq of each message, for a failure message.
func seqs[T interface{ GetSeq() int64 }](msgs []T) []int64 {
	var out []int64
	for _, m := range msgs {
		out = append(out, m.GetSeq())
	}
	return out
}

// A run that outlived its caller is read again from the table: a watcher that comes after
// the caller left sees every row the first connection saw, with the same seq; one that
// passes the last seq it had gets only the later rows; a watcher attached to a live run
// follows it to its last row and the stream ends clean; a cut row says so.
func TestWatchRunReattach(t *testing.T) {
	long := strings.Repeat("word ", 4000) // 20000 bytes, cut to 8 KiB in the table
	g, srv, st := newGated(t, long)
	c := dial(t, srv)
	ctx := asPerson(context.Background(), "p1")

	rctx, leave := context.WithCancel(ctx)
	first, err := c.Run(rctx, &agentv1.RunRequest{Prompt: "go", KeepRunning: true})
	if err != nil {
		t.Fatal(err)
	}
	m, err := first.Recv() // the state event: the run's id
	if err != nil || m.GetRunId() == "" || m.GetSeq() != 0 {
		t.Fatalf("first message %v %v", m, err)
	}
	id := m.GetRunId()

	// A watcher attached while the run lives follows it to the end.
	live, err := c.WatchRun(ctx, &agentv1.WatchRunRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		msgs []*agentv1.WatchRunResponse
		err  error
	}
	followed := make(chan result, 1)
	go func() {
		msgs, err := drain[*agentv1.WatchRunResponse](live)
		followed <- result{msgs, err}
	}()

	// The first connection reads what the run does and keeps the rows it was sent.
	var saw []*agentv1.RunResponse
	g.release()
	for {
		m, err := first.Recv()
		if err != nil {
			break
		}
		if m.GetSeq() > 0 {
			saw = append(saw, m)
		}
	}
	leave()
	waitFinal(t, st, id)
	if len(saw) < 2 {
		t.Fatalf("the first connection saw %v", seqs(saw))
	}

	var got result
	select {
	case got = <-followed:
	case <-time.After(10 * time.Second):
		t.Fatal("the live watcher did not end with the run")
	}
	if got.err != nil {
		t.Fatalf("live watcher: %v", got.err)
	}
	last := got.msgs[len(got.msgs)-1]
	if last.GetEvent().GetKind() != "state" || last.GetEvent().GetState().GetState() != string(runs.Finished) {
		t.Errorf("the last row is %v, want the state row to finished", last)
	}

	// The reattach, after the caller left and the run ended: the same rows.
	again, err := c.WatchRun(ctx, &agentv1.WatchRunRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	all, err := drain[*agentv1.WatchRunResponse](again)
	if err != nil {
		t.Fatal(err)
	}
	bySeq := map[int64]*agentv1.WatchRunResponse{}
	for _, m := range all {
		bySeq[m.GetSeq()] = m
	}
	for _, s := range saw {
		w := bySeq[s.GetSeq()]
		if w == nil || w.GetEvent().GetKind() != s.GetEvent().GetKind() {
			t.Errorf("seq %d (%s) seen by the first connection is %v on the reattach", s.GetSeq(), s.GetEvent().GetKind(), w)
		}
	}
	if len(all) != len(got.msgs) {
		t.Errorf("a late watcher got %d rows, the live one %d", len(all), len(got.msgs))
	}
	for i, m := range all {
		if m.GetSeq() != int64(i+1) || m.GetRunId() != id {
			t.Fatalf("row %d has seq %d: %v", i, m.GetSeq(), seqs(all))
		}
	}

	// A cut row says so; the table's text is cut to 8 KiB.
	var cut bool
	for _, m := range all {
		if e := m.GetEvent(); e.GetKind() == "answer" || e.GetKind() == "text" {
			if e.GetTruncated() && e.GetFullBytes() == int64(len(long)) && len(e.GetText()) <= runs.MaxText {
				cut = true
			}
		}
	}
	if !cut {
		t.Errorf("no cut row is marked truncated with full_bytes %d", len(long))
	}

	// Last-seq resume: only the later rows, none repeated; past the last row, an empty end.
	from := all[2].GetSeq()
	rest, err := c.WatchRun(ctx, &agentv1.WatchRunRequest{Id: id, AfterSeq: from})
	if err != nil {
		t.Fatal(err)
	}
	later, err := drain[*agentv1.WatchRunResponse](rest)
	if err != nil || len(later) != len(all)-3 || later[0].GetSeq() != from+1 {
		t.Errorf("after %d: %v %v", from, seqs(later), err)
	}
	past, err := c.WatchRun(ctx, &agentv1.WatchRunRequest{Id: id, AfterSeq: all[len(all)-1].GetSeq() + 5})
	if err != nil {
		t.Fatal(err)
	}
	if none, err := drain[*agentv1.WatchRunResponse](past); err != nil || len(none) != 0 {
		t.Errorf("past the last row: %v %v", seqs(none), err)
	}
}

// WatchRun answers with the rights of GetRun, one reason for unknown, another person's and
// pruned, and a negative after_seq has its own; a person whose standing is taken back stops
// receiving rows at the next beat.
func TestWatchRunRights(t *testing.T) {
	g, srv, st := newGated(t, "x")
	var revoked atomic.Bool
	srv.SetStanding(func(ctx context.Context) (string, bool, error) {
		if revoked.Load() {
			return "", false, nil // signed in no more
		}
		return protocol.FromGateway(ctx, protocol.MDPerson), false, nil
	})
	oldBeat, oldPoll := watchBeat, watchPoll
	watchBeat, watchPoll = 50*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { watchBeat, watchPoll = oldBeat, oldPoll })
	c := dial(t, srv)
	ann := asPerson(context.Background(), "ann")

	stream, err := c.Run(ann, &agentv1.RunRequest{Prompt: "go", KeepRunning: true})
	if err != nil {
		t.Fatal(err)
	}
	m, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	id := m.GetRunId()

	watch := func(ctx context.Context, id string, after int64) error {
		s, err := c.WatchRun(ctx, &agentv1.WatchRunRequest{Id: id, AfterSeq: after})
		if err != nil {
			return err
		}
		_, err = s.Recv()
		return err
	}
	for name, err := range map[string]error{
		"another person": watch(asPerson(context.Background(), "bob"), id, 0),
		"unknown":        watch(ann, "no-such-run", 0),
	} {
		if code(err) != codes.NotFound {
			t.Errorf("%s: %v, want NotFound", name, err)
			continue
		}
		if r, _ := reason(t, err); r != ReasonRunNotFound {
			t.Errorf("%s: reason %q", name, r)
		}
	}
	err = watch(ann, id, -1)
	if r, _ := reason(t, err); code(err) != codes.InvalidArgument || r != ReasonAfterSeqNegative {
		t.Errorf("negative after_seq: %v", err)
	}

	s, err := c.WatchRun(ann, &agentv1.WatchRunRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(); err != nil {
		t.Fatalf("the starter reads: %v", err)
	}
	revoked.Store(true)
	var end error
	for range 100 {
		if _, end = s.Recv(); end != nil {
			break
		}
	}
	if code(end) != codes.PermissionDenied {
		t.Errorf("after the standing was taken back: %v, want PermissionDenied", end)
	}
	revoked.Store(false)
	g.release()
	waitFinal(t, st, id)
}

// The state name live lists every run that is not final, and only the caller's own.
func TestListRunsLive(t *testing.T) {
	g, srv, st := newGated(t, "x")
	srv.SetStanding(func(ctx context.Context) (string, bool, error) {
		return protocol.FromGateway(ctx, protocol.MDPerson), false, nil
	})
	c := dial(t, srv)
	ann, bob := asPerson(context.Background(), "ann"), asPerson(context.Background(), "bob")
	var ids []string
	for _, ctx := range []context.Context{ann, bob} {
		s, err := c.Run(ctx, &agentv1.RunRequest{Prompt: "go", KeepRunning: true})
		if err != nil {
			t.Fatal(err)
		}
		m, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.GetRunId())
	}
	list, err := c.ListRuns(ann, &agentv1.ListRunsRequest{States: []string{StateLive}})
	if err != nil || len(list.GetRuns()) != 1 || list.GetRuns()[0].GetId() != ids[0] {
		t.Fatalf("live for ann: %v %v", list.GetRuns(), err)
	}
	g.release()
	waitFinal(t, st, ids[0])
	waitFinal(t, st, ids[1])
	list, err = c.ListRuns(ann, &agentv1.ListRunsRequest{States: []string{StateLive}})
	if err != nil || len(list.GetRuns()) != 0 {
		t.Errorf("live after the end: %v %v", list.GetRuns(), err)
	}
	if _, err := c.ListRuns(ann, &agentv1.ListRunsRequest{States: []string{"nope"}}); code(err) != codes.InvalidArgument {
		t.Errorf("a bad state: %v", err)
	}
}
