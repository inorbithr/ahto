package monitor

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// watchStream is a server stream whose sends land in a channel.
type watchStream struct {
	grpc.ServerStream
	ctx context.Context
	out chan *monitorv1.WatchMonitorsResponse
}

func (w *watchStream) Context() context.Context { return w.ctx }
func (w *watchStream) Send(m *monitorv1.WatchMonitorsResponse) error {
	w.out <- m
	return nil
}

// watching starts WatchMonitors in a goroutine; done gets its error.
func watching(t *testing.T, s *Service, ctx context.Context, id string, buf int) (*watchStream, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	st := &watchStream{ctx: ctx, out: make(chan *monitorv1.WatchMonitorsResponse, buf)}
	done := make(chan error, 1)
	go func() { done <- s.WatchMonitors(&monitorv1.WatchMonitorsRequest{Id: id}, st) }()
	return st, done
}

func (w *watchStream) next(t *testing.T) *monitorv1.WatchMonitorsResponse {
	t.Helper()
	select {
	case m := <-w.out:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no event within 5 s")
		return nil
	}
}

func (w *watchStream) none(t *testing.T) {
	t.Helper()
	select {
	case m := <-w.out:
		t.Fatalf("unexpected event %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

// ready waits until the stream's snapshot is out, so its watcher is registered.
func (w *watchStream) ready(t *testing.T) *monitorv1.MonitorSnapshot {
	t.Helper()
	snap := w.next(t).GetSnapshot()
	if snap == nil {
		t.Fatal("the first message is not a snapshot")
	}
	return snap
}

func addMon(t *testing.T, s *Service, name, target string) string {
	t.Helper()
	out, err := s.AddMonitor(asPerson("per_1"), &monitorv1.AddMonitorRequest{Monitor: spec(name, target)})
	if err != nil {
		t.Fatal(err)
	}
	return out.GetMonitor().GetId()
}

func TestWatchSnapshotThenScheduledAndRunOnceRuns(t *testing.T) {
	s, _, c := onceService(t)
	s.Start(t.Context())
	idA := addMon(t, s, "a", "https://a.example.com/")
	addMon(t, s, "b", "https://b.example.com/")
	// a has a run in its history before the watch: the snapshot carries it.
	step(s.Runner(), c, 2*time.Minute)
	st, _ := watching(t, s, t.Context(), "", 16)
	snap := st.ready(t)
	if len(snap.GetMonitors()) != 2 || snap.GetMonitors()[0].GetMonitor().GetId() != idA {
		t.Fatalf("snapshot %v", snap)
	}
	for _, m := range snap.GetMonitors() {
		if !m.GetLatestRun().GetOk() || m.GetMonitor().GetHealth() != monitorv1.Health_HEALTH_UP {
			t.Errorf("snapshot entry %v", m)
		}
	}
	st.none(t)
	// a scheduled run arrives, marked scheduled; health did not move.
	step(s.Runner(), c, time.Minute)
	got := map[string]monitorv1.RunSource{}
	for range 2 {
		r := st.next(t).GetRun()
		if r == nil || !r.GetRun().GetOk() {
			t.Fatalf("run event %v", r)
		}
		got[r.GetMonitor().GetName()] = r.GetSource()
	}
	if got["a"] != monitorv1.RunSource_RUN_SOURCE_SCHEDULED || got["b"] != monitorv1.RunSource_RUN_SOURCE_SCHEDULED {
		t.Errorf("sources %v", got)
	}
	st.none(t)
	// a run once arrives marked as such.
	if _, err := s.RunOnce(asPerson("per_1"), &monitorv1.RunOnceRequest{Id: "a"}); err != nil {
		t.Fatal(err)
	}
	r := st.next(t).GetRun()
	if r == nil || r.GetSource() != monitorv1.RunSource_RUN_SOURCE_RUN_ONCE || r.GetMonitor().GetName() != "a" {
		t.Fatalf("run once event %v", r)
	}
	// a test check is not sent.
	c.Add(RunGap)
	if _, err := s.TestMonitor(asPerson("per_1"), &monitorv1.TestMonitorRequest{Monitor: spec("t", "https://t.example.com/")}); err != nil {
		t.Fatal(err)
	}
	st.none(t)
}

func TestWatchAddChangeRemoveEvents(t *testing.T) {
	s, fp, c := onceService(t)
	s.Start(t.Context())
	st, _ := watching(t, s, t.Context(), "", 16)
	if n := len(st.ready(t).GetMonitors()); n != 0 {
		t.Fatalf("snapshot of nothing has %d monitors", n)
	}
	id := addMon(t, s, "a", "https://a.example.com/")
	if a := st.next(t).GetAdded(); a.GetId() != id || a.GetName() != "a" {
		t.Fatalf("added %v", a)
	}
	// up after the first pass: a run event, then a change (unknown -> up).
	step(s.Runner(), c, 2*time.Minute)
	if st.next(t).GetRun() == nil {
		t.Fatal("no run event")
	}
	if ch := st.next(t).GetChanged(); ch.GetId() != id || ch.GetHealth() != monitorv1.Health_HEALTH_UP {
		t.Fatalf("changed %v", ch)
	}
	// down after two misses: only the second moves health.
	fp.pass.Store(false)
	step(s.Runner(), c, time.Minute)
	if r := st.next(t).GetRun(); r == nil || r.GetRun().GetOk() {
		t.Fatalf("failed run %v", r)
	}
	st.none(t)
	step(s.Runner(), c, time.Minute)
	st.next(t)
	if ch := st.next(t).GetChanged(); ch.GetHealth() != monitorv1.Health_HEALTH_DOWN {
		t.Fatalf("changed %v", ch)
	}
	if _, err := s.RemoveMonitor(asPerson("per_1"), &monitorv1.RemoveMonitorRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if rm := st.next(t).GetRemoved(); rm != id {
		t.Fatalf("removed %q", rm)
	}
}

func TestWatchOneIDFiltersAndEndsOnRemoval(t *testing.T) {
	s, _, c := onceService(t)
	s.Start(t.Context())
	idA := addMon(t, s, "a", "https://a.example.com/")
	idB := addMon(t, s, "b", "https://b.example.com/")
	st, done := watching(t, s, t.Context(), "a", 16) // by name
	if snap := st.ready(t); len(snap.GetMonitors()) != 1 || snap.GetMonitors()[0].GetMonitor().GetId() != idA {
		t.Fatalf("snapshot %v", snap)
	}
	step(s.Runner(), c, 2*time.Minute)
	if r := st.next(t).GetRun(); r.GetMonitor().GetId() != idA {
		t.Fatalf("run of %v", r.GetMonitor())
	}
	if st.next(t).GetChanged() == nil { // unknown -> up
		t.Fatal("no change")
	}
	st.none(t) // b's run and change were not sent
	addMon(t, s, "c", "https://c.example.com/")
	if _, err := s.RemoveMonitor(asPerson("per_1"), &monitorv1.RemoveMonitorRequest{Id: idB}); err != nil {
		t.Fatal(err)
	}
	st.none(t)
	if _, err := s.RemoveMonitor(asPerson("per_1"), &monitorv1.RemoveMonitorRequest{Id: idA}); err != nil {
		t.Fatal(err)
	}
	if st.next(t).GetRemoved() != idA {
		t.Fatal("no removed event")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("end: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream of a removed monitor did not end")
	}
	// an unknown id is NOT_FOUND.
	_, done = watching(t, s, t.Context(), "nope", 1)
	if err := <-done; status.Code(err) != codes.NotFound {
		t.Errorf("unknown id: %v", err)
	}
}

func TestWatchSlowClientIsCutAndNeverBlocksTheScheduler(t *testing.T) {
	s, _, c := onceService(t)
	s.Start(t.Context())
	addMon(t, s, "a", "https://a.example.com/")
	// A stream that never reads past its snapshot: Send blocks on an unbuffered channel.
	st, done := watching(t, s, t.Context(), "", 0)
	<-st.out // the snapshot; the next Send blocks
	// More events than the queue holds, in the same time the scheduler is asked to do them.
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for range WatchQueue + 8 {
			step(s.Runner(), c, time.Minute)
		}
	}()
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("the scheduler waited for a slow watcher")
	}
	// Reading again lets the stream see it was cut: it ends with the stable code and reason.
	go func() {
		for range st.out {
		}
	}()
	err := <-done
	if status.Code(err) != codes.ResourceExhausted || protocol.Reason(err) != ReasonWatcherTooSlow {
		t.Fatalf("slow watcher ended with %v (reason %q)", err, protocol.Reason(err))
	}
	if n := len(*s.Runner().fan.list.Load()); n != 0 {
		t.Errorf("%d watchers left after the cut", n)
	}
}

func TestWatchHidesTargetsOnAPublicGatewayFromNonAdmins(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	set := Settings{Max: DefaultMax, Concurrency: DefaultWorkers, Dir: t.TempDir(), Items: []Item{newItem("a")}}
	set.Items[0].ID = "mon_1"
	s, err := New(t.Context(), Options{Settings: set, Dir: set.Dir, Prober: &fakeProber{}, Public: true, Base: time.Hour, Now: c.Now,
		Admin: func(ctx context.Context) bool { return protocol.FromGateway(ctx, protocol.MDPerson) == "admin" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for person, want := range map[string]bool{"guest": false, "admin": true} {
		st, _ := watching(t, s, asPerson(person), "", 4)
		m := st.ready(t).GetMonitors()[0].GetMonitor()
		if (m.GetTarget() != "") != want {
			t.Errorf("%s sees target %q", person, m.GetTarget())
		}
	}
}

func TestWatchMonitorsNeedsTheGrantOfListMonitors(t *testing.T) {
	ms := monitorv1.File_ahto_monitor_v1_monitor_proto.Services().ByName("MonitorService").Methods()
	need := func(name string) optionsv1.Need {
		n, _ := proto.GetExtension(ms.ByName(protoreflect.Name(name)).Options(), optionsv1.E_Needs).(optionsv1.Need)
		return n
	}
	if got, want := need("WatchMonitors"), need("ListMonitors"); got != want || want != optionsv1.Need_NEED_READ {
		t.Errorf("WatchMonitors needs %v, ListMonitors %v", got, want)
	}
	if !proto.GetExtension(ms.ByName("WatchMonitors").Options(), optionsv1.E_LongLived).(bool) {
		t.Error("WatchMonitors is not long_lived")
	}
}

// With no watcher the scheduler's record path allocates nothing more than before.
func TestRecordWithNoWatcherAllocatesNothing(t *testing.T) {
	r := NewRunner(RunnerOptions{Dir: t.TempDir(), Prober: nopProber{}, Base: time.Hour})
	r.Start(t.Context())
	t.Cleanup(r.Close)
	it := newItem("m")
	it.ID = "mon_x"
	if err := r.Add(it); err != nil {
		t.Fatal(err)
	}
	m, at, res := r.Monitors()[0], time.Now(), Result{OK: true, LatencyMS: 9, StatusClass: 2}
	if n := testing.AllocsPerRun(200, func() { r.record(m, res, at) }); n != 0 {
		t.Errorf("record with no watcher: %v allocs", n)
	}
}

// A run that finishes after the monitor was removed is not sent: nothing follows removed.
func TestWatchSendsNoRunAfterRemoval(t *testing.T) {
	r := NewRunner(RunnerOptions{Dir: t.TempDir(), Prober: nopProber{}, Base: time.Hour})
	r.Start(t.Context())
	t.Cleanup(r.Close)
	it := newItem("m")
	it.ID = "mon_x"
	if err := r.Add(it); err != nil {
		t.Fatal(err)
	}
	m := r.Monitors()[0]
	w, stop := r.watch("")
	defer stop()
	r.Remove("mon_x") // sets gone and emits removed
	r.keep(m, Result{OK: true, LatencyMS: 9, StatusClass: 2}, time.Now(), SourceScheduled)
	if e := <-w.ch; e.kind != evRemoved {
		t.Fatalf("first event %v", e.kind)
	}
	select {
	case e := <-w.ch:
		t.Fatalf("event %v after removed", e.kind)
	default:
	}
}
