package monitor

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
)

func change(s *Service, id string, m *monitorv1.Monitor, fields ...string) (*monitorv1.Monitor, error) {
	out, err := s.UpdateMonitor(asPerson("per_2"), &monitorv1.UpdateMonitorRequest{Id: id, Monitor: m, UpdateMask: &fieldmaskpb.FieldMask{Paths: fields}})
	return out.GetMonitor(), err
}

// A change keeps the id, who added the monitor, its place and its history, and only what decides
// the verdict makes the health unknown.
func TestUpdateMonitor(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	p := &fakeProber{}
	p.pass.Store(true)
	st := &memStore{}
	s, err := New(t.Context(), Options{Settings: Settings{Max: 8, Concurrency: 1}, Dir: t.TempDir(), Prober: p, Store: st, Base: time.Hour, Now: c.Now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.Start(t.Context())
	id := addMon(t, s, "one", "https://example.com/healthz")
	addMon(t, s, "two", "https://example.org/healthz")
	run := func() { t.Helper(); step(s.run, c, 60*time.Second) }
	run()
	first := func() *monitorv1.Monitor {
		t.Helper()
		out, err := s.ListMonitors(t.Context(), &monitorv1.ListMonitorsRequest{})
		if err != nil || len(out.GetMonitors()) != 2 {
			t.Fatal(out, err)
		}
		return out.GetMonitors()[0]
	}
	runs := func() int32 {
		t.Helper()
		out, err := s.ListRuns(t.Context(), &monitorv1.ListRunsRequest{Id: id})
		if err != nil {
			t.Fatal(err)
		}
		return out.GetTotalSize()
	}
	before := first()
	if before.GetHealth() != monitorv1.Health_HEALTH_UP || runs() != 1 {
		t.Fatalf("before: %v, %d runs", before, runs())
	}

	got, err := change(s, "one", &monitorv1.Monitor{Name: "uno", Tags: map[string]string{"env": "test"}, Target: "https://not-named.example.com/"}, "name", "tags")
	if err != nil {
		t.Fatal(err)
	}
	if got.GetName() != "uno" || got.GetTags()["env"] != "test" || got.GetTarget() != before.GetTarget() || got.GetId() != id ||
		got.GetCreatedBy() != "per_1" || got.GetHealth() != monitorv1.Health_HEALTH_UP || !got.GetNextRunAt().AsTime().Equal(before.GetNextRunAt().AsTime()) {
		t.Errorf("a name and a tag: %v\nbefore %v", got, before)
	}
	if first().GetName() != "uno" {
		t.Error("the changed monitor lost its place")
	}

	// Pause: no check; go on: the next one within an interval.
	if got, err = change(s, id, &monitorv1.Monitor{Paused: true}, "paused"); err != nil || got.GetHealth() != monitorv1.Health_HEALTH_PAUSED {
		t.Fatal(got, err)
	}
	run()
	if runs() != 1 {
		t.Errorf("%d runs, a paused monitor was checked", runs())
	}
	if got, err = change(s, id, nil, "paused"); err != nil || got.GetHealth() != monitorv1.Health_HEALTH_UP {
		t.Fatal(got, err)
	}
	if wait := got.GetNextRunAt().AsTime().Sub(c.Now()); wait < 0 || wait > time.Minute {
		t.Errorf("the next check comes in %v", wait)
	}
	run()
	if runs() != 2 {
		t.Errorf("%d runs after going on, want 2", runs())
	}
	if got, err = change(s, id, &monitorv1.Monitor{MaxMs: 900}, "max_ms"); err != nil || got.GetHealth() != monitorv1.Health_HEALTH_UNKNOWN || got.GetLastRunAt() == nil || runs() != 2 {
		t.Errorf("another limit: %v %v, %d runs", got, err, runs())
	}

	// Another interval keeps the history, a shorter one and a longer one.
	for _, every := range []uint32{30, 3600} {
		if got, err = change(s, id, &monitorv1.Monitor{IntervalSecs: every}, "interval_secs"); err != nil || got.GetIntervalSecs() != every || runs() != 2 {
			t.Errorf("every %d s: %v %v, %d runs", every, got, err, runs())
		}
	}

	// Another target: what was known is about the old one, and so is the history.
	if got, err = change(s, id, &monitorv1.Monitor{Target: "https://example.net/", IntervalSecs: 60}, "target", "interval_secs"); err != nil ||
		got.GetHealth() != monitorv1.Health_HEALTH_UNKNOWN || got.GetTarget() != "https://example.net/" || got.GetLastRunAt() != nil || runs() != 0 {
		t.Error(got, err)
	}
	p.pass.Store(false)
	if _, err = s.RunOnce(t.Context(), &monitorv1.RunOnceRequest{Id: id}); err != nil || first().GetHealth() != monitorv1.Health_HEALTH_UNKNOWN {
		t.Errorf("one miss of two after the change: %v %v", first(), err)
	}
	p.pass.Store(true)
	run()
	if got = first(); got.GetHealth() != monitorv1.Health_HEALTH_UP || runs() != 2 {
		t.Errorf("after the next check: %v, %d runs", got, runs())
	}

	saved := len(st.items)
	for _, tc := range []struct {
		what   string
		id     string
		m      *monitorv1.Monitor
		fields []string
		want   codes.Code
	}{
		{"no field", id, &monitorv1.Monitor{Name: "x"}, nil, codes.InvalidArgument},
		{"the kind", id, &monitorv1.Monitor{Kind: monitorv1.MonitorKind_MONITOR_KIND_TCP}, []string{"kind"}, codes.InvalidArgument},
		{"the id", id, &monitorv1.Monitor{Id: "mon_x"}, []string{"id"}, codes.InvalidArgument},
		{"who added it", id, &monitorv1.Monitor{CreatedBy: "per_9"}, []string{"created_by"}, codes.InvalidArgument},
		{"an unknown field", id, nil, []string{"nonsense"}, codes.InvalidArgument},
		{"one good, one bad field", id, &monitorv1.Monitor{Name: "x"}, []string{"name", "health"}, codes.InvalidArgument},
		{"a short interval", id, &monitorv1.Monitor{IntervalSecs: 5}, []string{"interval_secs"}, codes.InvalidArgument},
		{"an unset interval", id, nil, []string{"interval_secs"}, codes.InvalidArgument},
		{"a private address", id, &monitorv1.Monitor{Target: "http://127.0.0.1/"}, []string{"target"}, codes.InvalidArgument},
		{"private while it is off", id, &monitorv1.Monitor{Private: true}, []string{"private"}, codes.FailedPrecondition},
		{"a name in use", id, &monitorv1.Monitor{Name: "two"}, []string{"name"}, codes.AlreadyExists},
		{"no such monitor", "three", &monitorv1.Monitor{Paused: true}, []string{"paused"}, codes.NotFound},
	} {
		if _, err := change(s, tc.id, tc.m, tc.fields...); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %s", tc.what, err, tc.want)
		}
	}
	if after := first(); after.String() != got.String() || len(st.items) != saved {
		t.Errorf("a refused change changed something: %v\nbefore %v", after, got)
	}

	// The gateway cannot save: nothing changes.
	st.items = nil
	if _, err := change(s, id, &monitorv1.Monitor{Paused: true}, "paused"); status.Code(err) != codes.NotFound || first().GetPaused() {
		t.Errorf("a monitor the file no longer holds: %v, paused %v", err, first().GetPaused())
	}
}

// A form that sends every field changes only what is different, and after a restart the health
// still does not come from the checks before a change.
func TestUpdateMonitorComparesAndIsRemembered(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	p, st, dir := &fakeProber{}, &memStore{}, t.TempDir()
	open := func() *Service {
		t.Helper()
		items, err := fromMaps(st.items)
		if err != nil {
			t.Fatal(err)
		}
		s, err := New(t.Context(), Options{Settings: Settings{Max: 8, Concurrency: 1, Items: items}, Dir: dir, Prober: p, Store: st, Base: time.Hour, Now: c.Now})
		if err != nil {
			t.Fatal(err)
		}
		s.Start(t.Context())
		return s
	}
	s := open()
	id := addMon(t, s, "one", "https://example.com/healthz")
	down := func() *monitorv1.Monitor {
		t.Helper()
		for range 3 {
			step(s.run, c, time.Minute)
		}
		out, err := s.GetMonitor(t.Context(), &monitorv1.GetMonitorRequest{Id: id})
		if err != nil || out.GetMonitor().GetHealth() != monitorv1.Health_HEALTH_DOWN {
			t.Fatal(out, err)
		}
		return out.GetMonitor()
	}
	m := down()
	next := m.GetNextRunAt().AsTime()
	m.Name = "uno"
	got, err := change(s, id, m, changeable...)
	if err != nil || got.GetName() != "uno" || got.GetHealth() != monitorv1.Health_HEALTH_DOWN || !got.GetNextRunAt().AsTime().Equal(next) {
		t.Errorf("every field named, only the name new: %v %v, next check was due %v", got, err, next)
	}
	for what, set := range map[string]func(*monitorv1.Monitor) string{
		"another limit":  func(m *monitorv1.Monitor) string { m.MaxMs = m.GetMaxMs() + 100; return "max_ms" },
		"another target": func(m *monitorv1.Monitor) string { m.Target += "x"; return "target" },
	} {
		m = down()
		if _, err := change(s, id, m, set(m)); err != nil {
			t.Fatal(what, err)
		}
		s.Close()
		s = open()
		if out, err := s.GetMonitor(t.Context(), &monitorv1.GetMonitorRequest{Id: id}); err != nil || out.GetMonitor().GetHealth() != monitorv1.Health_HEALTH_UNKNOWN {
			t.Errorf("%s, after a restart: %v %v", what, out, err)
		}
	}
	down()
	s.Close()
	s = open()
	defer s.Close()
	if out, _ := s.GetMonitor(t.Context(), &monitorv1.GetMonitorRequest{Id: id}); out.GetMonitor().GetHealth() != monitorv1.Health_HEALTH_DOWN {
		t.Errorf("a restart with no change before it: %v", out)
	}
}

func TestUpdateMonitorOfAConfigFile(t *testing.T) {
	s := newService(t, &memStore{}, Settings{Max: 4, Concurrency: 1, Items: []Item{newItem("fixed")}})
	if _, err := change(s, "fixed", &monitorv1.Monitor{Paused: true}, "paused"); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("a monitor of a config file: %v", err)
	}
}

func TestUpdateMonitorIsWatched(t *testing.T) {
	s := newService(t, &memStore{}, Settings{})
	id := addMon(t, s, "one", "https://example.com/")
	st, _ := watching(t, s, t.Context(), id, 4)
	st.ready(t)
	if _, err := change(s, id, &monitorv1.Monitor{Paused: true}, "paused"); err != nil {
		t.Fatal(err)
	}
	if m := st.next(t).GetChanged(); m.GetId() != id || !m.GetPaused() {
		t.Errorf("the watcher got %v", m)
	}
}

// heldProber answers when it is let go.
type heldProber struct{ in, out chan struct{} }

func (h *heldProber) Probe(context.Context, *Item, bool) Result {
	h.in <- struct{}{}
	<-h.out
	return Result{Class: ClassStatus}
}

// A check of the old target that ends after the change says nothing about the new one.
func TestACheckDuringAnUpdateIsNotKept(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	h := &heldProber{in: make(chan struct{}), out: make(chan struct{})}
	r := started(t, h, c)
	it := newItem("one")
	it.FailAfter = 1
	if err := r.Add(it); err != nil {
		t.Fatal(err)
	}
	c.Add(time.Minute)
	r.scan(c.Now().UnixNano())
	<-h.in
	once := make(chan error, 1)
	it.Target = "https://example.net/"
	if !r.Replace(it) {
		t.Fatal("no such monitor")
	}
	go func() { _, _, err := r.Once(t.Context(), r.Find("one")); once <- err }()
	<-h.in
	it.Name = "uno"
	r.Replace(it)
	close(h.out)
	r.Drain()
	if err := <-once; !errors.Is(err, ErrGone) {
		t.Errorf("a run once during a change: %v", err)
	}
	m := r.Find("uno")
	if health, last := m.state(); health != Unknown || last != 0 || m.ring.Count() != 0 {
		t.Errorf("health %d, last run %d, %d samples: the old check was kept", health, last, m.ring.Count())
	}
	if r.Replace(newItem("other")) {
		t.Error("a monitor that is not there was replaced")
	}
}
