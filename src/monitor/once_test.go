package monitor

import (
	"context"
	"strconv"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// onceService is a service with a fake prober and a clock the test moves.
func onceService(t *testing.T) (*Service, *fakeProber, *clock) {
	t.Helper()
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	fp := &fakeProber{}
	fp.pass.Store(true)
	set := Settings{Max: DefaultMax, Concurrency: DefaultWorkers, Dir: t.TempDir()}
	s, err := New(t.Context(), Options{Settings: set, Dir: set.Dir, Prober: fp, Store: &memStore{}, Base: time.Hour, Now: c.Now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, fp, c
}

func asPerson(p string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(protocol.MDPerson, p))
}

func spec(name, target string) *monitorv1.Monitor {
	return &monitorv1.Monitor{Name: name, Kind: monitorv1.MonitorKind_MONITOR_KIND_HTTP, Target: target, IntervalSecs: 60}
}

func TestRunOnceRecordsARunAndIsRateLimited(t *testing.T) {
	s, fp, c := onceService(t)
	ctx := asPerson("per_1")
	if _, err := s.AddMonitor(ctx, &monitorv1.AddMonitorRequest{Monitor: spec("a", "https://example.com/")}); err != nil {
		t.Fatal(err)
	}
	out, err := s.RunOnce(ctx, &monitorv1.RunOnceRequest{Id: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.GetRun().GetOk() || out.GetRun().GetLatencyMs() != 12 || out.GetRun().GetStatusClass() != 200 || out.GetMonitor().GetHealth() != monitorv1.Health_HEALTH_UP {
		t.Errorf("run %+v monitor health %v", out.GetRun(), out.GetMonitor().GetHealth())
	}
	runs, _ := s.ListRuns(ctx, &monitorv1.ListRunsRequest{Id: "a"})
	if len(runs.GetRuns()) != 1 || !runs.GetRuns()[0].GetOk() {
		t.Fatalf("history after run once: %+v", runs.GetRuns())
	}
	if _, err := s.RunOnce(ctx, &monitorv1.RunOnceRequest{Id: "a"}); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("a second run at once: %v", err)
	}
	if n := fp.calls.Load(); n != 1 {
		t.Errorf("the refused run reached the target: %d probes", n)
	}
	c.Add(RunGap)
	fp.pass.Store(false)
	if out, err = s.RunOnce(ctx, &monitorv1.RunOnceRequest{Id: "a"}); err != nil || out.GetRun().GetOk() || out.GetRun().GetErrorClass() != monitorv1.ErrorClass_ERROR_CLASS_STATUS {
		t.Errorf("after the gap: %+v, %v", out, err)
	}
	if _, err := s.RunOnce(ctx, &monitorv1.RunOnceRequest{Id: "nope"}); status.Code(err) != codes.NotFound {
		t.Errorf("unknown monitor: %v", err)
	}
}

func TestRunOnceLeavesTheScheduleAndRefusesWhileBusy(t *testing.T) {
	s, _, c := onceService(t)
	if _, err := s.AddMonitor(context.Background(), &monitorv1.AddMonitorRequest{Monitor: spec("a", "https://example.com/")}); err != nil {
		t.Fatal(err)
	}
	m := s.run.Find("a")
	due := m.nextDue.Load()
	if _, err := s.RunOnce(context.Background(), &monitorv1.RunOnceRequest{Id: "a"}); err != nil {
		t.Fatal(err)
	}
	if m.nextDue.Load() != due {
		t.Error("run once moved the next scheduled run")
	}
	c.Add(RunGap)
	m.busy.Store(true)
	if _, err := s.RunOnce(context.Background(), &monitorv1.RunOnceRequest{Id: "a"}); status.Code(err) != codes.Aborted {
		t.Errorf("while a check runs: %v", err)
	}
	// A busy run did not use up the slot.
	m.busy.Store(false)
	if _, err := s.RunOnce(context.Background(), &monitorv1.RunOnceRequest{Id: "a"}); err != nil {
		t.Errorf("after a busy refusal: %v", err)
	}
}

func TestTestMonitorValidatesAndSavesNothing(t *testing.T) {
	s, fp, c := onceService(t)
	st := s.opts.Store.(*memStore)
	out, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: spec("draft", "https://example.com/")})
	if err != nil || !out.GetRun().GetOk() {
		t.Fatalf("test: %+v, %v", out, err)
	}
	if len(st.items) != 0 || len(s.run.Monitors()) != 0 {
		t.Errorf("a test saved something: %d saved, %d running", len(st.items), len(s.run.Monitors()))
	}
	if _, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: spec("draft", "https://example.com/")}); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("a repeat test of one target: %v", err)
	}
	// The same refusals as AddMonitor, before any probe.
	bad := []*monitorv1.Monitor{
		{Name: "x", Kind: monitorv1.MonitorKind_MONITOR_KIND_HTTP, Target: "https://example.com/", IntervalSecs: 5},
		spec("x", "https://u:p@example.com/"),
		spec("", "https://example.com/"),
	}
	for _, m := range bad {
		c.Add(RunGap)
		_, terr := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: m})
		_, aerr := s.AddMonitor(context.Background(), &monitorv1.AddMonitorRequest{Monitor: m})
		if terr == nil || status.Code(terr) != status.Code(aerr) || terr.Error() != aerr.Error() {
			t.Errorf("test says %v, add says %v", terr, aerr)
		}
	}
	if n := fp.calls.Load(); n != 1 {
		t.Errorf("an invalid spec reached the prober: %d probes", n)
	}
}

// A forbidden target is refused by the one rule the scheduler uses (Item.normalize, and the
// dial guard of the prober): a loopback or private address needs private on the spec and
// monitors.allow_private, for a test as for an add.
func TestTestMonitorRefusesForbiddenTargetsLikeTheScheduler(t *testing.T) {
	s, _, c := onceService(t)
	for _, target := range []string{"http://127.0.0.1:9/", "http://localhost/", "http://10.0.0.5/", "http://169.254.169.254/latest", "http://[::1]/"} {
		c.Add(RunGap)
		_, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: spec("x", target)})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", target, err)
		}
	}
	p := spec("x", "http://127.0.0.1:9/")
	p.Private = true
	if _, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: p}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("private with allow_private off: %v", err)
	}
}

func TestPublicGatewayRefusesRunOnceAndTest(t *testing.T) {
	s, _, _ := onceService(t)
	if _, err := s.AddMonitor(context.Background(), &monitorv1.AddMonitorRequest{Monitor: spec("a", "https://example.com/")}); err != nil {
		t.Fatal(err)
	}
	s.opts.Public = true
	if _, err := s.RunOnce(context.Background(), &monitorv1.RunOnceRequest{Id: "a"}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("run once: %v", err)
	}
	if _, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: spec("b", "https://example.com/")}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("test: %v", err)
	}
}

func TestRunOnceAndTestNeedTheGrantOfAddMonitor(t *testing.T) {
	ms := monitorv1.File_ahto_monitor_v1_monitor_proto.Services().ByName("MonitorService").Methods()
	need := func(name string) optionsv1.Need {
		o := ms.ByName(protoreflect.Name(name)).Options()
		n, _ := proto.GetExtension(o, optionsv1.E_Needs).(optionsv1.Need)
		return n
	}
	want := need("AddMonitor")
	if want != optionsv1.Need_NEED_ADMIN {
		t.Fatalf("AddMonitor needs %v", want)
	}
	for _, name := range []string{"RunOnce", "TestMonitor"} {
		if got := need(name); got != want {
			t.Errorf("%s needs %v, AddMonitor needs %v", name, got, want)
		}
	}
}

func TestCreatedByIsSetKeptAndShownToWhoMaySeeTargets(t *testing.T) {
	st := &memStore{}
	s := newService(t, st, Settings{})
	out, err := s.AddMonitor(asPerson("per_7"), &monitorv1.AddMonitorRequest{Monitor: &monitorv1.Monitor{
		Name: "a", Kind: monitorv1.MonitorKind_MONITOR_KIND_HTTP, Target: "https://example.com/", IntervalSecs: 60, CreatedBy: "per_forged"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.GetMonitor().GetCreatedBy() != "per_7" {
		t.Errorf("add says created_by %q", out.GetMonitor().GetCreatedBy())
	}
	if got, _ := s.GetMonitor(context.Background(), &monitorv1.GetMonitorRequest{Id: "a"}); got.GetMonitor().GetCreatedBy() != "per_7" {
		t.Errorf("get says %q", got.GetMonitor().GetCreatedBy())
	}
	// Kept in the saved settings and after a restart.
	s2, err := New(t.Context(), Options{Settings: Settings{Max: DefaultMax, Concurrency: DefaultWorkers, Dir: s.opts.Dir,
		Items: mustItems(t, st)}, Dir: s.opts.Dir, Prober: &fakeProber{}, Store: st, Base: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if l, _ := s2.ListMonitors(context.Background(), &monitorv1.ListMonitorsRequest{}); len(l.GetMonitors()) != 1 || l.GetMonitors()[0].GetCreatedBy() != "per_7" {
		t.Errorf("after a restart: %+v", l.GetMonitors())
	}
	s.opts.Public = true
	if l, _ := s.ListMonitors(context.Background(), &monitorv1.ListMonitorsRequest{}); l.GetMonitors()[0].GetCreatedBy() != "" {
		t.Error("a public list shows created_by to a caller who may not read targets")
	}
}

func mustItems(t *testing.T, st *memStore) []Item {
	t.Helper()
	items, err := fromMaps(st.items)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestOneSlotPerDestinationForBothRpcs(t *testing.T) {
	s, fp, c := onceService(t)
	if _, err := s.AddMonitor(context.Background(), &monitorv1.AddMonitorRequest{Monitor: spec("a", "https://example.com/health")}); err != nil {
		t.Fatal(err)
	}
	test := func(target string) error {
		_, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: spec("t", target)})
		return err
	}
	// Path, case, a trailing dot and the scheme's default port are one destination.
	if err := test("https://example.com/a"); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"https://example.com/b", "https://EXAMPLE.com/", "https://example.com:443/x", "https://example.com./"} {
		if err := test(v); status.Code(err) != codes.ResourceExhausted {
			t.Errorf("%s: %v", v, err)
		}
	}
	// Another port is another destination.
	if err := test("https://example.com:8443/"); err != nil {
		t.Errorf("another port: %v", err)
	}
	// A dry run of a saved monitor's target shares the slot of RunOnce.
	if _, err := s.RunOnce(context.Background(), &monitorv1.RunOnceRequest{Id: "a"}); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("run once after a test of its destination: %v", err)
	}
	c.Add(RunGap)
	if _, err := s.RunOnce(context.Background(), &monitorv1.RunOnceRequest{Id: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := test("https://example.com/other"); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("a dry run after run once: %v", err)
	}
	if n := fp.calls.Load(); n != 3 {
		t.Errorf("%d probes, want 3", n)
	}
}

func TestGlobalCapOnOutOfScheduleChecks(t *testing.T) {
	s, _, c := onceService(t)
	for i := range RunBurst {
		if _, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: spec("t", "https://h"+strconv.Itoa(i)+".example.com/")}); err != nil {
			t.Fatalf("check %d: %v", i, err)
		}
	}
	if _, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: spec("t", "https://other.example.com/")}); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("the 11th: %v", err)
	}
	c.Add(RunGap)
	if _, err := s.TestMonitor(context.Background(), &monitorv1.TestMonitorRequest{Monitor: spec("t", "https://other.example.com/")}); err != nil {
		t.Errorf("after the window: %v", err)
	}
}

func TestRunOnceOfAMonitorThatGoesMeanwhile(t *testing.T) {
	h := &heldProber{in: make(chan struct{}), out: make(chan struct{})}
	s, err := New(t.Context(), Options{Settings: Settings{Max: 4, Concurrency: 1}, Dir: t.TempDir(), Prober: h, Store: &memStore{}, Base: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for name, tc := range map[string]struct {
		do   func(id string) error
		want codes.Code
	}{
		"removed": {func(id string) error {
			_, err := s.RemoveMonitor(t.Context(), &monitorv1.RemoveMonitorRequest{Id: id})
			return err
		}, codes.NotFound},
		"changed": {func(id string) error {
			_, err := change(s, id, &monitorv1.Monitor{MaxMs: 9}, "max_ms")
			return err
		}, codes.Aborted},
	} {
		id := addMon(t, s, name, "https://"+name+".example.com/")
		done := make(chan error, 1)
		go func() {
			_, err := s.RunOnce(context.Background(), &monitorv1.RunOnceRequest{Id: id})
			done <- err
		}()
		<-h.in
		if err := tc.do(id); err != nil {
			t.Fatal(name, err)
		}
		h.out <- struct{}{}
		if err := <-done; status.Code(err) != tc.want {
			t.Errorf("a monitor %s during the run: %v", name, err)
		}
	}
}
