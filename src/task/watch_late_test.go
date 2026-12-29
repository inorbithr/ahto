package task

import (
	"errors"
	"slices"
	"testing"
	"time"

	"context"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// TestWatchTasksResumeSendsLateOps: an op of another node can arrive after the last op a client
// saw and still carry an older hlc. A client that stayed connected gets it; so must one that
// resumes, once, and with it nothing that reached this node before the cursor.
func TestWatchTasksResumeSendsLateOps(t *testing.T) {
	t.Parallel()
	here, far := openStore(t), openStore(t)
	add(t, here, "", "before")
	late := add(t, far, "", "late")
	time.Sleep(5 * time.Millisecond)
	add(t, here, "", "seen")
	log, err := here.Export(t.Context(), &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	cursor := ""
	for _, o := range log.GetExport().GetOps() {
		cursor = max(cursor, o.GetHlc())
	}
	ex, err := far.Export(t.Context(), &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if ex.GetExport().GetOps()[0].GetHlc() >= cursor {
		t.Fatal("the other node's op is not older than the cursor")
	}
	if _, err := here.Import(t.Context(), &taskv1.ImportRequest{Export: ex.GetExport()}); err != nil {
		t.Fatal(err)
	}
	after := add(t, here, "", "after")

	resume := func(from string, n int) []string {
		t.Helper()
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		seen, done := make(chan string, 64), make(chan error, 1)
		go func() {
			done <- here.Watch(ctx, &taskv1.WatchTasksRequest{AfterHlc: from}, func(m *taskv1.WatchTasksResponse) error { seen <- m.GetOp().GetTaskId(); return nil })
		}()
		var got []string
		for len(got) < n {
			select {
			case id := <-seen:
				got = append(got, id)
			case err := <-done:
				t.Fatalf("watch ended: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatalf("after %s: got %v, want %d ops", from, got, n)
			}
		}
		select {
		case id := <-seen:
			t.Errorf("after %s: one op more than %d: %s", from, n, id)
		case <-time.After(200 * time.Millisecond):
		}
		stop()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		return got
	}
	if got, want := resume(cursor, 2), []string{late.GetId(), after.GetId()}; !slices.Equal(got, want) {
		t.Errorf("resume sent %v, want the late op and the one after it, %v", got, want)
	}
	// A cursor this node does not hold compares by hlc alone, as before.
	if got, want := resume(cursor+"~", 1), []string{after.GetId()}; !slices.Equal(got, want) {
		t.Errorf("resume from an unknown cursor sent %v, want %v", got, want)
	}
}

// BenchmarkWatchResume is a resume one op behind the newest of 100,000: the cursor's lookup and
// the replay.
func BenchmarkWatchResume(b *testing.B) {
	st := openStore(b)
	if _, err := st.db.ExecContext(b.Context(), `INSERT INTO task_ops (op_id, peer_id, seq, hlc, task_id, kind, body, sig)
		SELECT 'x' || i, 'p', i, printf('%020d', i), 't' || i, 'task.update', '{}', ''::BLOB FROM range(100000) r(i)`); err != nil {
		b.Fatal(err)
	}
	stop := errors.New("stop")
	b.ReportAllocs()
	for b.Loop() {
		if err := st.follow(b.Context(), follow{after: "00000000000000099998", where: taskOps}, func(*op) error { return stop }); !errors.Is(err, stop) {
			b.Fatal(err)
		}
	}
}
