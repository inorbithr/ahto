package task

import (
	"context"
	encjson "encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// watcher runs WatchArtifacts on f's store and collects what it sends.
type watcher struct {
	ops  chan *ArtifactOp
	done chan error
	stop context.CancelFunc
}

func (f *artFix) watch(project, artifact, after string, kinds []string, private bool, hold <-chan struct{}) *watcher {
	f.t.Helper()
	ctx, stop := context.WithCancel(f.t.Context())
	w := &watcher{ops: make(chan *ArtifactOp, 256), done: make(chan error, 1), stop: stop}
	f.t.Cleanup(stop)
	started := make(chan struct{})
	go func() {
		w.done <- f.st.WatchArtifacts(ctx, project, artifact, after, kinds, private, func(o *ArtifactOp) error {
			if hold != nil {
				<-hold
			}
			w.ops <- o
			return nil
		})
	}()
	// follow reads its rowid cursor before it returns to waiting; give it that moment.
	go close(started)
	<-started
	time.Sleep(100 * time.Millisecond)
	return w
}

func (w *watcher) next(t testing.TB) *ArtifactOp {
	t.Helper()
	select {
	case o := <-w.ops:
		return o
	case err := <-w.done:
		t.Fatalf("watch ended: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no op within 5s")
	}
	return nil
}

func (w *watcher) none(t testing.TB) {
	t.Helper()
	select {
	case o := <-w.ops:
		t.Fatalf("unexpected op %s %s", o.Kind, o.ID)
	case <-time.After(300 * time.Millisecond):
	}
}

// A live op arrives once, in order, and the watcher sees nothing of the task ops.
func TestWatchArtifactsLive(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	w := f.watch("", "", "", nil, true, nil)
	id := f.create("picture", false)
	v := f.version(id, &ArtifactBody{Picture: encjson.RawMessage(testPicture)})
	add(t, f.st, f.project, "a task")
	for _, want := range []struct{ kind, id string }{{kindCreate, id}, {kindVersion, v}} {
		if o := w.next(t); o.Kind != want.kind || o.ArtifactID != id {
			t.Fatalf("got %s of %s, want %s", o.Kind, o.ArtifactID, want.kind)
		}
	}
	w.none(t)
}

// Resume after a cursor: the ops after it come first, then the live ones, with no gap and no
// duplicate, including an op written between the cursor read and the live loop.
func TestWatchArtifactsResume(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	id := f.create("picture", false)
	var hlcs []string
	for range 4 {
		hlcs = append(hlcs, f.write(id, kindRetitle, &ArtifactBody{Title: "x" + time.Now().String()}).HLC)
	}
	w := f.watch("", id, hlcs[1], nil, true, nil)
	live := f.write(id, kindRetitle, &ArtifactBody{Title: "live"})
	var got []string
	for range 3 {
		got = append(got, w.next(t).HLC)
	}
	want := []string{hlcs[2], hlcs[3], live.HLC}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	w.none(t)
}

// A cursor that would replay more than the log keeps for a watch is refused cursor_too_old.
func TestWatchArtifactsOldCursor(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	f.st.watchReplay = 3
	id := f.create("picture", false)
	var hlcs []string
	for range 5 {
		hlcs = append(hlcs, f.write(id, kindRetitle, &ArtifactBody{Title: "t"}).HLC)
	}
	w := f.watch("", "", "0", nil, true, nil)
	select {
	case err := <-w.done:
		refusedWith(t, err, "cursor_too_old")
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("code %v", status.Code(err))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not refused")
	}
	// A recent cursor still resumes.
	w = f.watch("", "", hlcs[2], nil, true, nil)
	w.next(t)
	w.next(t)
}

// A private artifact's ops (the node-local chain) go only to a caller allowed to see them; the
// op that made the artifact private is on the network chain and goes to every reader.
func TestWatchArtifactsPrivate(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{Network: "studio"})
	reader := f.watch("", "", "", nil, false, nil)
	owner := f.watch("", "", "", nil, true, nil)
	pub := f.create("picture", false)
	priv := f.create("picture", true)
	f.version(priv, &ArtifactBody{Picture: encjson.RawMessage(testPicture)})
	f.write(pub, kindPrivate, &ArtifactBody{Private: ptr(true)}) // last shared op of pub
	f.write(pub, kindRetitle, &ArtifactBody{Title: "now local"})
	if o := reader.next(t); o.ArtifactID != pub || o.Kind != kindCreate {
		t.Fatalf("reader got %s %s", o.Kind, o.ArtifactID)
	}
	if o := reader.next(t); o.Kind != kindPrivate {
		t.Fatalf("reader got %s", o.Kind)
	}
	reader.none(t)
	var n int
	for range 5 {
		owner.next(t)
		n++
	}
	owner.none(t)
	// Replay filters the same way.
	r2 := f.watch("", "", "0", nil, false, nil)
	r2.next(t)
	r2.next(t)
	r2.none(t)
}

// project, artifact and kinds narrow the stream.
func TestWatchArtifactsFilters(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	other := add(t, f.st, "", "other project").GetId()
	a := f.create("picture", false)
	o, err := f.st.WriteArtifactOp(t.Context(), "", kindCreate, &ArtifactBody{Project: other, Title: "o", Kind: "picture"})
	if err != nil {
		t.Fatal(err)
	}
	b := o.ArtifactID
	byProject := f.watch(other, "", "0", nil, true, nil)
	byArtifact := f.watch("", a, "0", nil, true, nil)
	byKind := f.watch("", "", "0", []string{kindVersion}, true, nil)
	f.version(a, &ArtifactBody{Picture: encjson.RawMessage(testPicture)})
	f.version(b, &ArtifactBody{Picture: encjson.RawMessage(testPicture)})
	if o := byProject.next(t); o.ArtifactID != b || o.Kind != kindCreate {
		t.Fatalf("project: %s %s", o.Kind, o.ArtifactID)
	}
	if o := byProject.next(t); o.ArtifactID != b || o.Kind != kindVersion {
		t.Fatalf("project: %s", o.Kind)
	}
	byProject.none(t)
	byArtifact.next(t)
	byArtifact.next(t)
	byArtifact.none(t)
	byKind.next(t)
	byKind.next(t)
	byKind.none(t)
	err = f.st.WatchArtifacts(t.Context(), "", "nope", "", nil, true, nil)
	if status.Code(err) != codes.NotFound {
		t.Fatalf("unknown artifact: %v", err)
	}
	err = f.st.WatchArtifacts(t.Context(), "nope", "", "", nil, true, nil)
	if status.Code(err) != codes.NotFound {
		t.Fatalf("unknown project: %v", err)
	}
}

// A slow client does not hold the writers, and is cut watch_lagged once it is further behind
// than the bound; what it missed is read again from its last hlc.
func TestWatchArtifactsSlowClientCut(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	f.st.watchLag = 5
	id := f.create("picture", false)
	hold := make(chan struct{})
	w := f.watch("", "", "", nil, true, hold) // blocks in its first send
	f.write(id, kindRetitle, &ArtifactBody{Title: "first"})
	start := time.Now()
	var last string
	for range 20 {
		last = f.write(id, kindRetitle, &ArtifactBody{Title: "more"}).HLC
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("writers waited %v behind a stalled watcher", d)
	}
	close(hold)
	select {
	case err := <-w.done:
		refusedWith(t, err, "watch_lagged")
		if status.Code(err) != codes.ResourceExhausted {
			t.Fatalf("code %v", status.Code(err))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slow client not cut")
	}
	// Resuming from the last hlc it saw: nothing is lost.
	r := f.watch("", "", last, nil, true, nil)
	r.none(t)
}

// WatchTasks no longer carries artifact ops, private or not.
func TestWatchTasksSkipsArtifactOps(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	seen := make(chan *taskv1.Op, 16)
	go func() {
		err := f.st.Watch(f.t.Context(), &taskv1.WatchTasksRequest{}, func(m *taskv1.WatchTasksResponse) error { seen <- m.GetOp(); return nil })
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	time.Sleep(100 * time.Millisecond)
	id := f.create("picture", true)
	f.version(id, &ArtifactBody{Picture: encjson.RawMessage(testPicture)})
	add(t, f.st, f.project, "task")
	select {
	case <-seen:
	case <-time.After(5 * time.Second):
		t.Fatal("no task op")
	}
	select {
	case o := <-seen:
		t.Fatalf("second op %v: an artifact op leaked", o)
	case <-time.After(300 * time.Millisecond):
	}
}

// BenchmarkWriteWithWatchers is the cost of one artifact write with 0 and with 10 watchers
// draining: the writer pays one Notify; each watcher's read is its own goroutine's.
func BenchmarkWriteWithWatchers(b *testing.B) {
	for _, n := range []int{0, 10} {
		b.Run(map[int]string{0: "0", 10: "10"}[n], func(b *testing.B) {
			f := newArtFix(b, Options{})
			id := f.create("picture", false)
			var seen sync.WaitGroup
			for range n {
				seen.Add(1)
				go func() {
					defer seen.Done()
					_ = f.st.WatchArtifacts(f.t.Context(), "", id, "", nil, true, func(*ArtifactOp) error { return nil })
				}()
			}
			time.Sleep(100 * time.Millisecond)
			body := &ArtifactBody{Title: "t"}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				f.write(id, kindRetitle, body)
			}
		})
	}
}

// A narrow watcher's cursor moves over the rows its filter skips, so each wake reads only the
// rows written since the last one, not every skipped row again.
func TestFollowCursorMovesOverSkippedRows(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	var cur atomic.Int64
	cur.Store(-2)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		_ = f.st.follow(ctx, follow{where: "kind LIKE 'artifact.%'", moved: cur.Store}, func(*op) error { return nil })
	}()
	time.Sleep(100 * time.Millisecond)
	for i := range 50 {
		add(t, f.st, f.project, fmt.Sprintf("task %d", i))
	}
	var max int64
	if err := f.st.db.QueryRowContext(ctx, `SELECT max(rowid) FROM task_ops`).Scan(&max); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for cur.Load() != max {
		if time.Now().After(deadline) {
			t.Fatalf("cursor %d, newest row %d: it did not move over rows that match nothing", cur.Load(), max)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Resume semantics hold: a matching op after the skipped rows still arrives once.
	w := f.watch("", "", "", nil, true, nil)
	id := f.create("picture", false)
	if o := w.next(t); o.ArtifactID != id {
		t.Fatalf("got %s", o.ArtifactID)
	}
	w.none(t)
}
