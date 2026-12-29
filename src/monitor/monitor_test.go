package monitor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/settings"
)

// fakeProber answers from a script: pass reports whether the next check passes.
type fakeProber struct {
	pass  atomic.Bool
	calls atomic.Int64
}

func (f *fakeProber) Probe(context.Context, *Item, bool) Result {
	f.calls.Add(1)
	if f.pass.Load() {
		return Result{OK: true, LatencyMS: 12, StatusClass: 2}
	}
	return Result{LatencyMS: 5, Class: ClassStatus, StatusClass: 5}
}

// clock is a clock the test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newItem(name string) Item {
	return Item{ID: "mon_" + name, Name: name, Kind: KindHTTP, Target: "https://example.com/healthz", IntervalSecs: 30, FailAfter: 2, TimeoutMS: 1000}
}

// started returns a runner whose loop never ticks on its own (a 1 h base): the test calls
// scan with a clock it moves.
func started(t *testing.T, p Prober, c *clock) *Runner {
	t.Helper()
	r := NewRunner(RunnerOptions{Dir: t.TempDir(), Prober: p, Base: time.Hour, Now: c.Now})
	r.Start(t.Context())
	t.Cleanup(r.Close)
	return r
}

func step(r *Runner, c *clock, d time.Duration) {
	c.Add(d)
	r.scan(c.Now().UnixNano())
	r.Drain()
}

func TestDownAfterFailAfterMissesAndUpAfterOnePass(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	p := &fakeProber{}
	p.pass.Store(true)
	r := started(t, p, c)
	if err := r.Add(newItem("demo")); err != nil {
		t.Fatal(err)
	}
	m := r.Find("demo")
	health := func() Health { h, _ := m.state(); return h }
	if health() != Unknown {
		t.Fatalf("before any run: %v, want unknown", health())
	}
	step(r, c, 31*time.Second) // first run is due within one interval
	if health() != Up {
		t.Fatalf("after one pass: %v, want up", health())
	}
	p.pass.Store(false)
	step(r, c, 30*time.Second)
	if health() != Up {
		t.Fatalf("after 1 miss with fail_after 2: %v, want up", health())
	}
	step(r, c, 30*time.Second) // the second miss, one interval later: down
	if health() != Down {
		t.Fatalf("after 2 misses: %v, want down", health())
	}
	p.pass.Store(true)
	step(r, c, 30*time.Second)
	if health() != Up {
		t.Fatalf("after one pass again: %v, want up", health())
	}
	if n := p.calls.Load(); n != 4 {
		t.Errorf("%d checks for 4 intervals, want 4", n)
	}
	// A monitor that is not due is not run again.
	step(r, c, time.Second)
	if n := p.calls.Load(); n != 4 {
		t.Errorf("%d checks, a scan before the interval ran one", n)
	}
}

func TestHealthSurvivesRestart(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	p := &fakeProber{}
	dir := t.TempDir()
	r := NewRunner(RunnerOptions{Dir: dir, Prober: p, Base: time.Hour, Now: c.Now})
	r.Start(t.Context())
	if err := r.Add(newItem("demo")); err != nil {
		t.Fatal(err)
	}
	step(r, c, 31*time.Second)
	step(r, c, 30*time.Second)
	r.Close()
	r2 := NewRunner(RunnerOptions{Dir: dir, Prober: p, Base: time.Hour, Now: c.Now})
	defer r2.Close()
	if err := r2.Add(newItem("demo")); err != nil {
		t.Fatal(err)
	}
	if h, _ := r2.Find("demo").state(); h != Down {
		t.Errorf("after a restart: %v, want down", h)
	}
}

func TestNothingStartsWithNoMonitor(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "monitors")
	r := NewRunner(RunnerOptions{Dir: dir, Prober: &fakeProber{}})
	r.Start(t.Context())
	r.Close()
	if _, err := os.Stat(dir); err == nil {
		t.Error("a runner with no monitor made its folder")
	}
}

func TestRingWrapsAtRetentionAndSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.ring")
	capacity := uint32(Retention/time.Second) / 3600 // one sample an hour: 336 for 14 days
	if capacity != 336 {
		t.Fatalf("capacity %d for 14 days at 1 h, want 336", capacity)
	}
	r, err := OpenRing(path, capacity, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 400 {
		if err := r.Record(Sample{At: uint32(1000 + i), LatencyMS: uint16(i), Flags: 1}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(r *Ring) {
		t.Helper()
		ss, err := r.Samples(nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(ss) != 336 || ss[0].At != 1064 || ss[335].At != 1399 {
			t.Fatalf("%d samples from %d to %d, want 336 from 1064 to 1399", len(ss), ss[0].At, ss[len(ss)-1].At)
		}
	}
	check(r)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = OpenRing(path, capacity, 1)
	if err != nil {
		t.Fatal(err)
	}
	check(r)
	if err := r.Record(Sample{At: 1400, Flags: 1}); err != nil {
		t.Fatal(err)
	}
	if ss, _ := r.Samples(nil); len(ss) != 336 || ss[335].At != 1400 || ss[0].At != 1065 {
		t.Errorf("after a restart the next sample did not take the oldest slot")
	}
	_ = r.Close()
}

func TestRingRecoversSamplesAfterACrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.ring")
	r, err := OpenRing(path, 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 150 { // the header was written at 64 and 128; 22 samples are past it
		_ = r.Record(Sample{At: uint32(500 + i), Flags: 1})
	}
	_ = r.f.Close() // a crash: no Close, so no final header write
	r, err = OpenRing(path, 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	ss, _ := r.Samples(nil)
	if len(ss) != 100 || ss[99].At != 649 {
		t.Errorf("recovered %d samples ending at %d, want 100 ending at 649", len(ss), ss[len(ss)-1].At)
	}
}

// A longer or shorter interval keeps the history: the file grows, and never shrinks.
func TestRingGrowsAndKeepsItsSamples(t *testing.T) {
	for _, n := range []int{0, 7, 10, 25} { // empty, not full, full, gone round
		path := filepath.Join(t.TempDir(), "m.ring")
		r, err := OpenRing(path, 10, 1)
		if err != nil {
			t.Fatal(err)
		}
		for i := range n {
			_ = r.Record(Sample{At: uint32(100 + i), Flags: 1})
		}
		keep := min(n, 10)
		check := func(what string, r *Ring, more int) {
			t.Helper()
			ss, err := r.Samples(nil)
			if err != nil || len(ss) != keep+more {
				t.Fatalf("%d samples, %s: %d kept, want %d (%v)", n, what, len(ss), keep+more, err)
			}
			for i, x := range ss {
				if want := uint32(100 + n - keep + i); x.At != want {
					t.Fatalf("%d samples, %s: sample %d is from %d, want %d", n, what, i, x.At, want)
				}
			}
		}
		if err := r.Grow(20); err != nil {
			t.Fatal(err)
		}
		check("grown while open", r, 0)
		_ = r.Record(Sample{At: uint32(100 + n), Flags: 1})
		check("grown and written", r, 1)
		_ = r.Close()
		for _, room := range []uint32{20, 40, 5, 0} {
			if room == 0 { // and a reset leaves nothing, also after a restart
				room, keep = 5, -1
				if r, err = OpenRing(path, room, 1); err == nil {
					err = errors.Join(r.Reset(1), r.Close())
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if r, err = OpenRing(path, room, 1); err != nil {
				t.Fatal(err)
			}
			check("opened again", r, 1)
			_ = r.Close()
		}
	}
	path := filepath.Join(t.TempDir(), "other.ring")
	r, err := OpenRing(path, 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Record(Sample{At: 1})
	_ = r.Close()
	if r, err = OpenRing(path, 10, 2); err != nil || r.Count() != 0 {
		t.Fatalf("another target begins with %d samples, %v", r.Count(), err)
	}
	_ = r.Close()
	path = filepath.Join(t.TempDir(), "bad.ring")
	if err := os.WriteFile(path, make([]byte, 500), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err = OpenRing(path, 20, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if r.Count() != 0 {
		t.Errorf("a file with no header holds %d samples", r.Count())
	}
}

// A file that cannot grow, such as on a full disk, is used as it is: the gateway starts.
func TestRingThatCannotGrowIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.ring")
	r, err := OpenRing(path, 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		_ = r.Record(Sample{At: uint32(100 + i), Flags: 1})
	}
	_ = r.Close()
	if err := os.MkdirAll(filepath.Join(path+newSuffix, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if r, err = OpenRing(path, 20, 1); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := r.Record(Sample{At: 112, Flags: 1}); err != nil {
		t.Fatal(err)
	}
	if ss, err := r.Samples(nil); err != nil || len(ss) != 10 || ss[0].At != 103 || ss[9].At != 112 {
		t.Errorf("%v %v", ss, err)
	}
	if err := r.Grow(20); err == nil {
		t.Error("it grew")
	}
}

// memStore keeps the saved list in memory.
type memStore struct {
	mu    sync.Mutex
	items []any
}

func (s *memStore) Saved(context.Context, string) ([]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]any(nil), s.items...), nil
}

func (s *memStore) EditList(_ context.Context, _ string, edit func([]any) ([]any, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := edit(append([]any(nil), s.items...))
	if err == nil {
		s.items = next
	}
	return err
}

func newService(t *testing.T, st Store, set Settings) *Service {
	t.Helper()
	set.Dir = t.TempDir()
	if set.Max == 0 {
		set.Max, set.Concurrency = DefaultMax, DefaultWorkers
	}
	s, err := New(t.Context(), Options{Settings: set, Dir: set.Dir, Prober: &fakeProber{}, Store: st, Base: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func add(s *Service, name, target string, every uint32, private bool) error {
	_, err := s.AddMonitor(context.Background(), &monitorv1.AddMonitorRequest{Monitor: &monitorv1.Monitor{
		Name: name, Kind: monitorv1.MonitorKind_MONITOR_KIND_HTTP, Target: target, IntervalSecs: every, Private: private}})
	return err
}

func TestCapAndIntervalFloorThroughTheAPI(t *testing.T) {
	s := newService(t, &memStore{}, Settings{})
	if err := add(s, "fast", "https://example.com/", 29, false); status.Code(err) != codes.InvalidArgument {
		t.Errorf("interval 29: %v, want InvalidArgument", err)
	}
	if err := add(s, "ok30", "https://example.com/", 30, false); err != nil {
		t.Errorf("interval 30: %v", err)
	}
	for i := 1; i < 64; i++ {
		if err := add(s, "m"+strconv.Itoa(i), "https://example.com/"+strconv.Itoa(i), 60, false); err != nil {
			t.Fatalf("monitor %d: %v", i+1, err)
		}
	}
	err := add(s, "one-too-many", "https://example.com/x", 60, false)
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("the 65th monitor: %v, want FailedPrecondition", err)
	}
	if n := len(s.Runner().Monitors()); n != 64 {
		t.Errorf("%d monitors, want 64", n)
	}
}

func TestPrivateAddressRefusedUnlessBothSwitches(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	target := srv.URL // http://127.0.0.1:port
	for _, c := range []struct {
		name          string
		allow, flag   bool
		wantCode      codes.Code
		wantRunResult uint8
	}{
		{"default", false, false, codes.InvalidArgument, ClassBlocked},
		{"flag without setting", false, true, codes.FailedPrecondition, ClassBlocked},
		{"setting without flag", true, false, codes.InvalidArgument, ClassBlocked},
		{"both", true, true, codes.OK, ClassNone},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newService(t, &memStore{}, Settings{AllowPrivate: c.allow})
			if got := status.Code(add(s, "local", target, 60, c.flag)); got != c.wantCode {
				t.Fatalf("add: %v, want %v", got, c.wantCode)
			}
			// The dial refuses too, whatever the definition said: a name that points inside.
			it := Item{Kind: KindHTTP, Target: target, TimeoutMS: 2000, ExpectStatus: 0}
			res := NewNetProber().Probe(context.Background(), &it, c.allow && c.flag)
			if res.Class != c.wantRunResult || res.OK != (c.wantRunResult == ClassNone) {
				t.Errorf("probe: ok=%v class=%d, want class %d", res.OK, res.Class, c.wantRunResult)
			}
		})
	}
}

func TestProbeClassesAndTargetRules(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad" {
			w.WriteHeader(503)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	p := NewNetProber()
	ok := p.Probe(t.Context(), &Item{Kind: KindHTTP, Target: srv.URL + "/ok", TimeoutMS: 2000}, true)
	bad := p.Probe(t.Context(), &Item{Kind: KindHTTP, Target: srv.URL + "/bad", TimeoutMS: 2000}, true)
	tcp := p.Probe(t.Context(), &Item{Kind: KindTCP, Target: u.Host, TimeoutMS: 2000}, true)
	if !ok.OK || ok.StatusClass != 2 || bad.OK || bad.Class != ClassStatus || bad.StatusClass != 5 || !tcp.OK {
		t.Errorf("ok=%+v bad=%+v tcp=%+v", ok, bad, tcp)
	}
	srv.Close()
	if r := p.Probe(t.Context(), &Item{Kind: KindTCP, Target: u.Host, TimeoutMS: 2000}, true); r.OK || r.Class != ClassRefused {
		t.Errorf("a closed port: %+v, want refused", r)
	}
	for _, target := range []string{"https://user:pw@example.com/", "https://example.com/?token=abc", "https://example.com/#x", "ftp://example.com/", "https:///x"} {
		it := Item{Name: "x", Kind: KindHTTP, Target: target, IntervalSecs: 60}
		err := it.normalize(false)
		if status.Code(err) != codes.InvalidArgument || (len(target) > 12 && strings.Contains(err.Error(), target[8:])) {
			t.Errorf("%q: %v", target, err)
		}
	}
}

// A real settings service saves the monitors, a restart reads them back, and removing
// deletes the monitor and its history file.
func TestMonitorsPersistThroughTheSettingsFile(t *testing.T) {
	dir := t.TempDir()
	saved := filepath.Join(dir, "settings.yaml")
	history := filepath.Join(dir, "monitors")
	trace := func(ctx context.Context, candidate []byte) ([]config.Traced, error) {
		layer := config.Optional(saved)
		if candidate != nil {
			layer = config.TextSource(saved, candidate)
		}
		_, tr, err := config.Trace[testFile](ctx, config.Test, layer)
		return tr, err
	}
	open := func() (*Service, Settings) {
		cfg, err := config.Load[testFile](t.Context(), config.Test, config.Optional(saved))
		if err != nil {
			t.Fatal(err)
		}
		running, err := trace(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		set, err := settings.New(settings.Options{Trace: trace, Running: running, SavedFile: saved, EnvPrefix: "AHTO_"})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Monitors.Dir = history
		s, err := New(t.Context(), Options{Settings: cfg.Monitors, Dir: history, Prober: &fakeProber{}, Store: set, Base: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		return s, cfg.Monitors
	}
	s, _ := open()
	if err := add(s, "first name", "https://demo.example.com/healthz", 60, false); err != nil {
		t.Fatal(err)
	}
	id := s.Runner().Monitors()[0].item.ID
	s.Close()

	s, _ = open()
	if _, err := change(s, id, &monitorv1.Monitor{Name: "demo", IntervalSecs: 90, Paused: true}, "name", "interval_secs", "paused"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, cfg := open() // a restart
	if len(cfg.Items) != 1 || cfg.Items[0].ID != id || cfg.Items[0].Name != "demo" || cfg.Items[0].IntervalSecs != 90 || !cfg.Items[0].Paused {
		t.Fatalf("the settings hold %+v after a restart", cfg.Items)
	}
	got, err := s.GetMonitor(t.Context(), &monitorv1.GetMonitorRequest{Id: "demo"})
	if err != nil || !got.GetMonitor().GetRemovable() || got.GetMonitor().GetTarget() == "" {
		t.Fatalf("after a restart: %v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(history, id+".ring")); err != nil {
		t.Errorf("no history file: %v", err)
	}
	if _, err := s.RemoveMonitor(t.Context(), &monitorv1.RemoveMonitorRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(history, id+".ring")); !os.IsNotExist(err) {
		t.Errorf("the history file stays after a remove: %v", err)
	}
	s.Close()
	if s, cfg = open(); len(cfg.Items) != 0 || len(s.Runner().Monitors()) != 0 {
		t.Errorf("a removed monitor came back: %+v", cfg.Items)
	}
	s.Close()
}

type testFile struct {
	config.Config `yaml:",inline"`
	Monitors      Settings `yaml:"monitors"`
}

func (t *testFile) SetDefaults(env config.Environment) {
	t.Config.SetDefaults(env)
	t.Monitors.SetDefaults()
}

func TestPublicGatewayRefusesWritesAndHidesTargets(t *testing.T) {
	st := &memStore{}
	s := newService(t, st, Settings{})
	if err := add(s, "demo", "https://example.com/secret-path", 60, false); err != nil {
		t.Fatal(err)
	}
	s.opts.Public = true
	if err := add(s, "x", "https://example.com/", 60, false); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("a public add: %v", err)
	}
	if _, err := change(s, "demo", &monitorv1.Monitor{Paused: true}, "paused"); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("a public change: %v", err)
	}
	out, _ := s.ListMonitors(t.Context(), &monitorv1.ListMonitorsRequest{})
	if len(out.GetMonitors()) != 1 || out.GetMonitors()[0].GetTarget() != "" {
		t.Errorf("a public list shows %+v", out.GetMonitors())
	}
}

// A monitor of the kind a later ahto runs must not stop this one from starting: it is
// kept in the file, listed as paused, never checked, and can be removed.
func TestAMonitorOfALaterKindIsKeptAndNotChecked(t *testing.T) {
	const target = "grpcs://example.com:443/shop.v1.Cart"
	row := map[string]any{"id": "mon_later", "name": "cart", "kind": "grpc", "target": target, "interval_secs": 60}
	st := &memStore{items: []any{row}}
	items, err := fromMaps(st.items)
	if err != nil {
		t.Fatal(err)
	}
	set := Settings{Max: DefaultMax, Concurrency: DefaultWorkers, Dir: t.TempDir(), Items: items}
	if err := set.Validate(); err != nil {
		t.Fatalf("the settings are refused: %v", err)
	}
	s := newService(t, st, set)
	out, err := s.GetMonitor(t.Context(), &monitorv1.GetMonitorRequest{Id: "cart"})
	if m := out.GetMonitor(); err != nil || m.GetHealth() != monitorv1.Health_HEALTH_PAUSED || m.GetTarget() != target || m.GetNextRunAt() != nil || !m.GetRemovable() {
		t.Fatalf("it is listed as %+v, %v", m, err)
	}
	if _, err := s.RunOnce(t.Context(), &monitorv1.RunOnceRequest{Id: "cart"}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("run once: %v", err)
	}
	if err := add(s, "demo", "https://example.com/", 60, false); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st.items[0], any(row)) || len(st.items) != 2 {
		t.Errorf("adding another changed the saved one: %v", st.items)
	}
	s.run.scan(time.Now().Add(time.Hour).UnixNano())
	if m := s.Runner().Find("cart"); m.busy.Load() || !s.Runner().Find("demo").busy.Load() {
		t.Error("the scan took the later kind, or not the other one")
	}
	if _, err := s.RemoveMonitor(t.Context(), &monitorv1.RemoveMonitorRequest{Id: "cart"}); err != nil || len(st.items) != 1 {
		t.Errorf("remove: %v, %d saved", err, len(st.items))
	}

	// A misspelt kind still stops the start, and so does any other bad field of this one.
	for _, change := range []func(*Item){
		func(it *Item) { it.Kind = "htpp" }, func(it *Item) { it.Kind = "" }, func(it *Item) { it.IntervalSecs = 1 },
	} {
		bad := set
		bad.Items = append([]Item(nil), items...)
		change(&bad.Items[0])
		if bad.Validate() == nil {
			t.Errorf("accepted: %+v", bad.Items[0])
		}
	}
}

func TestSeriesAndSummaryFromTheRing(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	s := newService(t, &memStore{}, Settings{})
	s.opts.Now = c.Now
	if err := add(s, "demo", "https://example.com/", 60, false); err != nil {
		t.Fatal(err)
	}
	m := s.Runner().Monitors()[0]
	for i := range 10 { // 10 runs a minute apart, the last 2 failed
		at := c.Now().Add(-time.Duration(10-i) * time.Minute)
		sm := Sample{At: uint32(at.Unix()), LatencyMS: uint16(10 + i), Class: 2 << 4, Flags: 1}
		if i >= 8 {
			sm = Sample{At: uint32(at.Unix()), LatencyMS: 5, Class: ClassStatus | 5<<4}
		}
		_ = m.ring.Record(sm)
	}
	sum, err := s.GetSummary(t.Context(), &monitorv1.GetSummaryRequest{Id: "demo"})
	if err != nil || len(sum.GetWindows()) != 3 || sum.GetWindows()[0].GetRuns() != 10 || sum.GetWindows()[0].GetUptime() != 0.8 || sum.GetLastFailureAt() == nil {
		t.Fatalf("summary %v %v", sum, err)
	}
	ser, err := s.GetSeries(t.Context(), &monitorv1.GetSeriesRequest{Id: "demo", WindowSecs: 3600, Buckets: 60})
	if err != nil {
		t.Fatal(err)
	}
	var runs, fails uint32
	for _, b := range ser.GetBuckets() {
		runs += b.GetRuns()
		fails += b.GetFailures()["ERROR_CLASS_STATUS"]
	}
	if len(ser.GetBuckets()) != 60 || runs != 10 || fails != 2 {
		t.Errorf("%d buckets, %d runs, %d status failures", len(ser.GetBuckets()), runs, fails)
	}
	if _, err := s.GetSeries(t.Context(), &monitorv1.GetSeriesRequest{Id: "demo", Buckets: 501}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("501 buckets: %v", err)
	}
	runsOut, _ := s.ListRuns(t.Context(), &monitorv1.ListRunsRequest{Id: "demo", PageSize: 3})
	if len(runsOut.GetRuns()) != 3 || runsOut.GetRuns()[0].GetOk() || runsOut.GetNextPageToken() == "" || runsOut.GetTotalSize() != 10 {
		t.Errorf("runs %v", runsOut)
	}
}

// A soak: 64 monitors, many rounds with the workers busy, then Close. The goroutines come
// back to where they were and the heap does not grow with the rounds.
func TestSoakReturnsGoroutinesAndHeapToBaseline(t *testing.T) {
	runtime.GC()
	before := runtime.NumGoroutine()
	var h0 runtime.MemStats
	runtime.ReadMemStats(&h0)
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	p := &fakeProber{}
	p.pass.Store(true)
	r := NewRunner(RunnerOptions{Dir: t.TempDir(), Prober: p, Base: time.Hour, Now: c.Now})
	r.Start(t.Context())
	for i := range 64 {
		it := newItem("m" + strconv.Itoa(i))
		it.ID = "mon_" + strconv.Itoa(i)
		if err := r.Add(it); err != nil {
			t.Fatal(err)
		}
	}
	if n := runtime.NumGoroutine() - before; n != 1+DefaultWorkers {
		t.Errorf("%d goroutines for 64 monitors, want the loop and %d workers", n, DefaultWorkers)
	}
	mid := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	for i := range 400 {
		step(r, c, 31*time.Second)
		if i == 100 {
			h0.HeapAlloc = mid()
		}
	}
	r.Close()
	if n := p.calls.Load(); n < 64*390 {
		t.Errorf("%d checks in 400 rounds of 64 monitors", n)
	}
	h1 := mid()
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines after Close, %d before", after, before)
	}
	if h1 > h0.HeapAlloc+1<<20 {
		t.Errorf("heap grew from %d to %d bytes over 300 more rounds", h0.HeapAlloc, h1)
	}
}

func TestValidateRefusesUnsafeIDs(t *testing.T) {
	for id, ok := range map[string]bool{"../x": false, "a/b": false, "": false, strings.Repeat("a", 65): false, "mon_01ABC": true, "demo-site": true} {
		it := newItem("x")
		it.ID = id
		s := Settings{Max: 10, Concurrency: 1, Dir: t.TempDir(), Items: []Item{it}}
		if err := s.Validate(); (err == nil) != ok {
			t.Errorf("id %q: accepted=%v want %v (%v)", id, err == nil, ok, err)
		}
	}
}

func TestGuardTable(t *testing.T) {
	for addr, want := range map[string]bool{
		"169.254.169.254:80": false, "127.0.0.1:80": false, "[::1]:80": false, "[::ffff:127.0.0.1]:80": false,
		"[fd00::1]:80": false, "[fe80::1]:80": false, "10.0.0.1:80": false, "192.168.1.1:80": false,
		"8.8.8.8:80": true, "[2001:4860:4860::8888]:80": true,
	} {
		if got := guard("tcp", addr, nil) == nil; got != want {
			t.Errorf("guard(%s) allowed=%v want %v", addr, got, want)
		}
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "http://127.0.0.1:1/secret", http.StatusFound)
	}))
	defer srv.Close()
	it := &Item{Kind: KindHTTP, Target: srv.URL, TimeoutMS: 2000}
	res := NewNetProber().Probe(context.Background(), it, true)
	if res.StatusClass != 3 || hits.Load() != 1 {
		t.Fatalf("status class %d, hits %d: want 3 and 1", res.StatusClass, hits.Load())
	}
}

// A check made in the second the series is read in is in its last bucket, one before the window in none.
func TestSeriesHasTheCheckJustMade(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	at := func(age int64) Sample { return Sample{At: uint32(now.Unix() - age)} }
	bs, width := series([]Sample{at(60), at(59), at(1), at(0)}, now, 60, 6)
	if len(bs) != 6 || width != 10 || bs[0].Runs != 1 || bs[5].Runs != 2 {
		t.Errorf("%d buckets of %d s: %+v, want the check of 59 s ago in the first and the last two in the last", len(bs), width, bs)
	}
}
