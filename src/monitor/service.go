package monitor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/rs/zerolog/log"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/internal/ulid"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the service's name on the gateway.
const Name = "monitor"

// ItemsKey is the setting that holds the monitors.
const ItemsKey = "monitors.items"

// Store is where added monitors are saved: the settings service (src/settings), which
// edits only scalars and lists of scalars through UpdateSettings, so a list of monitors
// has its own edit (EditList) under the same rules.
type Store interface {
	Saved(ctx context.Context, key string) ([]any, error)
	EditList(ctx context.Context, key string, edit func(saved []any) ([]any, error)) error
}

// Options configure the service. Dir is required: the folder of the ring files.
type Options struct {
	Settings Settings
	Dir      string
	Prober   Prober // nil means the network
	Store    Store  // nil means no monitor can be added or removed
	// Public refuses every write and shows a target only to Admin.
	Public bool
	Admin  func(ctx context.Context) bool
	Now    func() time.Time
	// Base is the tick of the loop; 0 means 1 s.
	Base time.Duration
}

// Service implements monitorv1.MonitorServiceServer.
type Service struct {
	monitorv1.UnimplementedMonitorServiceServer
	opts  Options
	gate  limiter
	run   *Runner
	mu    sync.Mutex // one add or remove at a time
	smu   sync.RWMutex
	saved map[string]bool // ids the saved settings file holds, for Removable
}

// New returns the service with the monitors of the settings loaded. Nothing runs until
// Start, and with no monitor nothing runs after it either.
func New(ctx context.Context, o Options) (*Service, error) {
	if o.Prober == nil {
		o.Prober = NewNetProber()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	s := &Service{opts: o, saved: map[string]bool{}}
	s.run = NewRunner(RunnerOptions{Dir: o.Dir, Prober: o.Prober, Workers: o.Settings.Concurrency, Max: o.Settings.Max,
		AllowPrivate: o.Settings.AllowPrivate, Base: o.Base, Now: o.Now})
	if o.Store != nil {
		saved, err := o.Store.Saved(ctx, ItemsKey)
		if err != nil {
			return nil, err
		}
		items, err := fromMaps(saved)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			s.markSaved(it.ID, true)
		}
	}
	for _, it := range o.Settings.Items {
		if err := it.load(o.Settings.AllowPrivate); err != nil {
			return nil, err
		}
		if it.later() {
			log.Warn().Str("monitor", it.ID).Msg("monitor: saved by a later ahto: this one keeps it, paused")
		}
		if err := s.run.Add(it); err != nil {
			s.run.Close()
			return nil, err
		}
	}
	return s, nil
}

// Start starts the loop when there are monitors.
func (s *Service) Start(ctx context.Context) { s.run.Start(ctx) }

// Close stops the runs and closes the history files.
func (s *Service) Close() { s.run.Close() }

// Runner is the loop, for tests.
func (s *Service) Runner() *Runner { return s.run }

// Local is the service as the gateway serves it in this process.
func (s *Service) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &monitorv1.MonitorService_ServiceDesc, Impl: s, Files: files, NoTools: []string{"GetLastFailure"}}, nil
}

func fromMaps(in []any) ([]Item, error) {
	if len(in) == 0 {
		return nil, nil
	}
	b, err := yaml.Dump(in)
	if err != nil {
		return nil, err
	}
	var out []Item
	return out, yaml.Load(b, &out)
}

func toMap(it Item) (map[string]any, error) {
	b, err := yaml.Dump(it)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	return m, yaml.Load(b, &m)
}

var kindToProto = map[string]monitorv1.MonitorKind{KindHTTP: monitorv1.MonitorKind_MONITOR_KIND_HTTP, KindTCP: monitorv1.MonitorKind_MONITOR_KIND_TCP,
	KindGRPC: monitorv1.MonitorKind_MONITOR_KIND_GRPC}

func (s *Service) isSaved(id string) bool {
	s.smu.RLock()
	defer s.smu.RUnlock()
	return s.saved[id]
}

func (s *Service) markSaved(id string, on bool) {
	s.smu.Lock()
	defer s.smu.Unlock()
	if on {
		s.saved[id] = true
	} else {
		delete(s.saved, id)
	}
}

func (s *Service) showTarget(ctx context.Context) bool {
	return !s.opts.Public || (s.opts.Admin != nil && s.opts.Admin(ctx))
}

func (s *Service) view(m *mon, target bool) *monitorv1.Monitor {
	it := m.item
	h, last := m.state()
	out := &monitorv1.Monitor{
		Id: it.ID, Name: it.Name, Kind: kindToProto[it.Kind], IntervalSecs: uint32(it.IntervalSecs), TimeoutMs: uint32(it.TimeoutMS),
		ExpectStatus: uint32(it.ExpectStatus), MaxMs: uint32(it.MaxMS), FailAfter: uint32(it.FailAfter), Private: it.Private,
		Paused: it.Paused, Tags: it.Tags, Health: monitorv1.Health(h), Removable: s.isSaved(it.ID),
	}
	if target {
		out.Target, out.CreatedBy = it.Target, it.CreatedBy
	}
	if it.Paused {
		out.Health = monitorv1.Health_HEALTH_PAUSED
	} else {
		out.NextRunAt = timestamppb.New(m.Next())
	}
	if last != 0 {
		out.LastRunAt = timestamppb.New(time.Unix(0, last))
	}
	return out
}

func (s *Service) one(id string) (*mon, error) {
	if m := s.run.Find(id); m != nil {
		return m, nil
	}
	return nil, status.Error(codes.NotFound, "monitor: no such monitor")
}

// ListMonitors lists the monitors in the order they were added.
func (s *Service) ListMonitors(ctx context.Context, req *monitorv1.ListMonitorsRequest) (*monitorv1.ListMonitorsResponse, error) {
	size, offset, err := paging.Args(req, 100, 1000)
	if err != nil {
		return nil, err
	}
	all := s.run.Monitors()
	out := &monitorv1.ListMonitorsResponse{TotalSize: int32(len(all)), NextPageToken: paging.Next(req, offset, size, len(all))}
	t := s.showTarget(ctx)
	for _, m := range paging.Slice(all, offset, size) {
		out.Monitors = append(out.Monitors, s.view(m, t))
	}
	return out, nil
}

// GetMonitor gets one monitor by id or name.
func (s *Service) GetMonitor(ctx context.Context, req *monitorv1.GetMonitorRequest) (*monitorv1.GetMonitorResponse, error) {
	m, err := s.one(req.GetId())
	if err != nil {
		return nil, err
	}
	return &monitorv1.GetMonitorResponse{Monitor: s.view(m, s.showTarget(ctx))}, nil
}

// spec is the monitor a caller described, validated and with its defaults: the one
// validation of AddMonitor and TestMonitor. CreatedBy is the person the gateway authorized.
func (s *Service) spec(ctx context.Context, p *monitorv1.Monitor) (Item, error) {
	it := Item{
		Name: p.GetName(), Target: p.GetTarget(), IntervalSecs: int(p.GetIntervalSecs()), TimeoutMS: int(p.GetTimeoutMs()),
		ExpectStatus: int(p.GetExpectStatus()), MaxMS: int(p.GetMaxMs()), FailAfter: int(p.GetFailAfter()),
		Private: p.GetPrivate(), Paused: p.GetPaused(), Tags: p.GetTags(), CreatedBy: protocol.FromGateway(ctx, protocol.MDPerson),
	}
	switch p.GetKind() {
	case monitorv1.MonitorKind_MONITOR_KIND_HTTP:
		it.Kind = KindHTTP
	case monitorv1.MonitorKind_MONITOR_KIND_TCP:
		it.Kind = KindTCP
	case monitorv1.MonitorKind_MONITOR_KIND_GRPC:
		it.Kind = KindGRPC
	}
	// Not a rule of normalize: a TCP monitor saved before with such a host still loads.
	if strings.ContainsFunc(it.Target, unicode.IsControl) {
		return it, invalid("the target holds a control character")
	}
	return it, it.normalize(s.opts.Settings.AllowPrivate)
}

// AddMonitor checks the monitor, saves it in the settings and starts it.
func (s *Service) AddMonitor(ctx context.Context, req *monitorv1.AddMonitorRequest) (*monitorv1.AddMonitorResponse, error) {
	if s.opts.Public {
		return nil, status.Error(codes.FailedPrecondition, "monitor: monitors are read only on a public gateway")
	}
	if s.opts.Store == nil {
		return nil, status.Error(codes.FailedPrecondition, "monitor: no saved settings file: monitors cannot be added here")
	}
	it, err := s.spec(ctx, req.GetMonitor())
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.run.Monitors()) >= s.opts.Settings.Max {
		return nil, status.Errorf(codes.FailedPrecondition, "monitor: monitors.max is %d and that many are set", s.opts.Settings.Max)
	}
	if s.run.Find(it.Name) != nil {
		return nil, status.Error(codes.AlreadyExists, "monitor: a monitor has that name")
	}
	it.ID = "mon_" + ulid.New(s.opts.Now())
	row, err := toMap(it)
	if err != nil {
		return nil, status.Error(codes.Internal, "monitor: cannot write the monitor")
	}
	if err := s.opts.Store.EditList(ctx, ItemsKey, func(saved []any) ([]any, error) { return append(saved, row), nil }); err != nil {
		return nil, err
	}
	if err := s.run.Add(it); err != nil {
		_ = s.drop(ctx, it.ID)
		return nil, status.Error(codes.Internal, "monitor: cannot start the monitor")
	}
	s.markSaved(it.ID, true)
	m, _ := s.one(it.ID)
	return &monitorv1.AddMonitorResponse{Monitor: s.view(m, true)}, nil
}

// drop takes the saved monitor id out of the settings.
func (s *Service) drop(ctx context.Context, id string) error {
	return s.opts.Store.EditList(ctx, ItemsKey, func(saved []any) ([]any, error) {
		return slices.DeleteFunc(saved, hasID(id)), nil
	})
}

// hasID says whether a saved monitor has the id.
func hasID(id string) func(any) bool {
	return func(v any) bool { m, _ := v.(map[string]any); return m["id"] == id }
}

// changeable are the fields UpdateMonitor changes.
var changeable = []string{"name", "target", "interval_secs", "timeout_ms", "expect_status", "max_ms", "fail_after", "private", "paused", "tags"}

// UpdateMonitor changes the named fields of a monitor, saves it and runs it as it is now.
func (s *Service) UpdateMonitor(ctx context.Context, req *monitorv1.UpdateMonitorRequest) (*monitorv1.UpdateMonitorResponse, error) {
	if s.opts.Public {
		return nil, status.Error(codes.FailedPrecondition, "monitor: monitors are read only on a public gateway")
	}
	if s.opts.Store == nil {
		return nil, status.Error(codes.FailedPrecondition, "monitor: no saved settings file: monitors cannot be changed here")
	}
	paths := req.GetUpdateMask().GetPaths()
	if len(paths) == 0 {
		return nil, invalid("update_mask names no field; name the fields to change, such as paused")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.one(req.GetId())
	if err != nil {
		return nil, err
	}
	old := m.item
	if !s.isSaved(old.ID) {
		return nil, status.Error(codes.FailedPrecondition, "monitor: a config file defines this monitor: change it there")
	}
	if old.later() {
		return nil, errLater
	}
	want, set := s.view(m, true), req.GetMonitor().ProtoReflect()
	for _, p := range paths {
		if !slices.Contains(changeable, p) {
			return nil, invalid("update_mask names a field that cannot be changed; these can: %s", strings.Join(changeable, ", "))
		}
		if f := want.ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(p)); set.Has(f) {
			want.ProtoReflect().Set(f, set.Get(f))
		} else {
			want.ProtoReflect().Clear(f)
		}
	}
	it, err := s.spec(ctx, want)
	if err != nil {
		return nil, err
	}
	it.ID, it.CreatedBy = old.ID, old.CreatedBy
	if x := s.run.Find(it.Name); x != nil && x != m {
		return nil, status.Error(codes.AlreadyExists, "monitor: a monitor has that name")
	}
	row, err := toMap(it)
	if err != nil {
		return nil, status.Error(codes.Internal, "monitor: cannot write the monitor")
	}
	if err := s.opts.Store.EditList(ctx, ItemsKey, func(saved []any) ([]any, error) {
		i := slices.IndexFunc(saved, hasID(it.ID))
		if i < 0 {
			return nil, status.Error(codes.NotFound, "monitor: the saved settings no longer hold this monitor")
		}
		saved = slices.Clone(saved)
		saved[i] = row
		return saved, nil
	}); err != nil {
		return nil, err
	}
	s.run.Replace(it)
	if m, err = s.one(it.ID); err != nil {
		return nil, err
	}
	return &monitorv1.UpdateMonitorResponse{Monitor: s.view(m, true)}, nil
}

// RemoveMonitor stops a monitor, takes it out of the settings and deletes its history.
func (s *Service) RemoveMonitor(ctx context.Context, req *monitorv1.RemoveMonitorRequest) (*monitorv1.RemoveMonitorResponse, error) {
	if s.opts.Public {
		return nil, status.Error(codes.FailedPrecondition, "monitor: monitors are read only on a public gateway")
	}
	if s.opts.Store == nil {
		return nil, status.Error(codes.FailedPrecondition, "monitor: no saved settings file: monitors cannot be removed here")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.one(req.GetId())
	if err != nil {
		return nil, err
	}
	id := m.item.ID
	if !s.isSaved(id) {
		return nil, status.Error(codes.FailedPrecondition, "monitor: a config file defines this monitor: remove it there")
	}
	if err := s.drop(ctx, id); err != nil {
		return nil, err
	}
	s.run.Remove(id)
	s.markSaved(id, false)
	return &monitorv1.RemoveMonitorResponse{}, nil
}

// errLater refuses to check or change a monitor this ahto cannot read whole.
var errLater = status.Error(codes.FailedPrecondition, "monitor: a later ahto saved this monitor: update ahto to check or change it")

// RunGap is the least time between two out-of-schedule checks of one destination (host and
// port), asked for through RunOnce and TestMonitor.
const RunGap = 5 * time.Second

// readOnly refuses a call that makes the gateway reach out on a public gateway, as AddMonitor does.
func (s *Service) readOnly() error {
	if s.opts.Public {
		return status.Error(codes.FailedPrecondition, "monitor: monitors are read only on a public gateway")
	}
	return nil
}

func runOf(r Result, at time.Time) *monitorv1.Run {
	return &monitorv1.Run{At: timestamppb.New(at), Ok: r.OK, LatencyMs: uint32(r.LatencyMS), StatusClass: uint32(r.StatusClass) * 100,
		ErrorClass: monitorv1.ErrorClass(r.Class)}
}

// eventRun is the run of an evRun event, at its exact time.
func eventRun(e event) *monitorv1.Run {
	r := sampleRun(e.run)
	r.At = timestamppb.New(e.at)
	return r
}

// sampleRun is a run the ring keeps, as ListRuns and the watch snapshot show it.
func sampleRun(x Sample) *monitorv1.Run {
	return &monitorv1.Run{
		At: timestamppb.New(time.Unix(int64(x.At), 0)), Ok: x.OK(), LatencyMs: uint32(x.LatencyMS),
		StatusClass: uint32(x.StatusClass()) * 100, ErrorClass: monitorv1.ErrorClass(x.ErrClass()),
	}
}

func (d *Detail) proto() *monitorv1.Parts {
	if d == nil {
		return nil
	}
	p := d.Parts
	return &monitorv1.Parts{DnsMs: uint32(p.DNS), ConnectMs: uint32(p.Connect), TlsMs: uint32(p.TLS), WaitMs: uint32(p.Wait), ReceiveMs: uint32(p.Receive)}
}

// GetLastFailure answers the last failed check of one monitor, with what the server said.
func (s *Service) GetLastFailure(_ context.Context, req *monitorv1.GetLastFailureRequest) (*monitorv1.GetLastFailureResponse, error) {
	if err := s.readOnly(); err != nil {
		return nil, err
	}
	m, err := s.one(req.GetId())
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	f := m.failed
	m.mu.Unlock()
	if f.at.IsZero() {
		return &monitorv1.GetLastFailureResponse{}, nil
	}
	out := &monitorv1.LastFailure{At: timestamppb.New(f.at), ErrorClass: monitorv1.ErrorClass(f.res.Class), LatencyMs: uint32(f.res.LatencyMS), Parts: f.res.Detail.proto()}
	if d := f.res.Detail; d != nil {
		out.HttpStatus, out.GrpcStatus, out.Text = uint32(d.HTTPStatus), d.GRPCStatus, d.Text
	}
	return &monitorv1.GetLastFailureResponse{Failure: out}, nil
}

// RunOnce checks one monitor now and keeps the result in its history.
func (s *Service) RunOnce(ctx context.Context, req *monitorv1.RunOnceRequest) (*monitorv1.RunOnceResponse, error) {
	if err := s.readOnly(); err != nil {
		return nil, err
	}
	m, err := s.one(req.GetId())
	if err != nil {
		return nil, err
	}
	if m.item.later() {
		return nil, errLater
	}
	tk, err := s.take(&m.item)
	if err != nil {
		return nil, err
	}
	res, at, err := s.run.Once(ctx, m)
	switch {
	case errors.Is(err, ErrBusy):
		s.gate.undo(tk) // nothing reached the target: the slot is not used up
		return nil, status.Error(codes.Aborted, err.Error())
	case ctx.Err() != nil:
		return nil, status.FromContextError(ctx.Err()).Err()
	case err != nil:
		if s.run.Find(m.item.ID) != nil {
			return nil, status.Error(codes.Aborted, "monitor: the monitor was changed during the run")
		}
		return nil, status.Error(codes.NotFound, "monitor: the monitor was removed during the run")
	}
	out := &monitorv1.RunOnceResponse{Run: runOf(res, at), Monitor: s.view(m, s.showTarget(ctx))}
	if req.GetParts() {
		out.Parts = res.Detail.proto()
	}
	return out, nil
}

// take lets one out-of-schedule check of it through: one per destination every RunGap and
// at most RunBurst across all of them. RunOnce and TestMonitor share it, so neither
// dodges the other.
func (s *Service) take(it *Item) (ticket, error) {
	d, err := it.dest()
	if err != nil {
		return ticket{}, status.Error(codes.Internal, "monitor: cannot read the target")
	}
	tk, ok := s.gate.allow(d, s.opts.Now())
	if !ok {
		return ticket{}, status.Errorf(codes.ResourceExhausted, "monitor: a destination is checked out of schedule once every %d seconds, and %d checks at most every %d seconds",
			int(RunGap/time.Second), RunBurst, int(RunGap/time.Second))
	}
	return tk, nil
}

// TestMonitor validates an unsaved monitor as AddMonitor does and checks it once.
func (s *Service) TestMonitor(ctx context.Context, req *monitorv1.TestMonitorRequest) (*monitorv1.TestMonitorResponse, error) {
	if err := s.readOnly(); err != nil {
		return nil, err
	}
	it, err := s.spec(ctx, req.GetMonitor())
	if err != nil {
		return nil, err
	}
	if _, err := s.take(&it); err != nil {
		return nil, err
	}
	res := s.run.Test(ctx, &it)
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	out := &monitorv1.TestMonitorResponse{Run: runOf(res, s.opts.Now())}
	if req.GetParts() {
		out.Parts = res.Detail.proto()
	}
	return out, nil
}

// RunBurst is how many out-of-schedule checks the gateway starts in one RunGap, whatever
// their targets.
const RunBurst = 10

// limiter lets a destination through once every RunGap and RunBurst in all per RunGap.
// It holds only the entries of the last RunGap.
type limiter struct {
	mu   sync.Mutex
	last map[string]time.Time
	all  []time.Time
}

// ticket names a slot taken, to give it back.
type ticket struct {
	key string
	at  time.Time
}

func (l *limiter) allow(key string, now time.Time) (ticket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, t := range l.last {
		if now.Sub(t) >= RunGap {
			delete(l.last, k)
		}
	}
	l.all = slices.DeleteFunc(l.all, func(t time.Time) bool { return now.Sub(t) >= RunGap })
	if _, hit := l.last[key]; hit || len(l.all) >= RunBurst {
		return ticket{}, false
	}
	if l.last == nil {
		l.last = map[string]time.Time{}
	}
	l.last[key] = now
	l.all = append(l.all, now)
	return ticket{key, now}, true
}

// undo gives back a slot whose check never reached the target.
func (l *limiter) undo(tk ticket) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[tk.key]; ok && t.Equal(tk.at) {
		delete(l.last, tk.key)
	}
	if i := slices.IndexFunc(l.all, tk.at.Equal); i >= 0 {
		l.all = slices.Delete(l.all, i, i+1)
	}
}

// ListRuns lists the runs of a monitor, newest first.
func (s *Service) ListRuns(_ context.Context, req *monitorv1.ListRunsRequest) (*monitorv1.ListRunsResponse, error) {
	m, err := s.one(req.GetId())
	if err != nil {
		return nil, err
	}
	size, offset, err := paging.Args(req, 100, 1000)
	if err != nil {
		return nil, err
	}
	ss, err := m.ring.Samples(nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "monitor: cannot read the history")
	}
	slices.Reverse(ss)
	out := &monitorv1.ListRunsResponse{TotalSize: int32(len(ss)), NextPageToken: paging.Next(req, offset, size, len(ss))}
	for _, x := range paging.Slice(ss, offset, size) {
		out.Runs = append(out.Runs, sampleRun(x))
	}
	return out, nil
}

// GetSeries buckets the runs of the last window.
func (s *Service) GetSeries(_ context.Context, req *monitorv1.GetSeriesRequest) (*monitorv1.GetSeriesResponse, error) {
	m, err := s.one(req.GetId())
	if err != nil {
		return nil, err
	}
	window, n := int(req.GetWindowSecs()), int(req.GetBuckets())
	if window == 0 {
		window = 86400
	}
	if n == 0 {
		n = 96
	}
	if window < 60 || window > int(Retention/time.Second) || n < 1 || n > 500 {
		return nil, status.Error(codes.InvalidArgument, "monitor: window_secs is 60 to 1209600 and buckets 1 to 500")
	}
	ss, err := m.ring.Samples(nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "monitor: cannot read the history")
	}
	bs, width := series(ss, s.opts.Now(), window, n)
	out := &monitorv1.GetSeriesResponse{BucketSecs: uint32(width)}
	for _, b := range bs {
		pbk := &monitorv1.Bucket{Start: timestamppb.New(b.Start), Runs: b.Runs, Passes: b.Passes, P50Ms: b.P50, P95Ms: b.P95}
		if len(b.FailuresClass) > 0 {
			pbk.Failures = map[string]uint32{}
			for c, k := range b.FailuresClass {
				pbk.Failures[monitorv1.ErrorClass(c).String()] = k
			}
		}
		out.Buckets = append(out.Buckets, pbk)
	}
	return out, nil
}

// GetSummary is the uptime over 24 hours, 7 days and 14 days.
func (s *Service) GetSummary(ctx context.Context, req *monitorv1.GetSummaryRequest) (*monitorv1.GetSummaryResponse, error) {
	m, err := s.one(req.GetId())
	if err != nil {
		return nil, err
	}
	ss, err := m.ring.Samples(nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "monitor: cannot read the history")
	}
	out := &monitorv1.GetSummaryResponse{Monitor: s.view(m, s.showTarget(ctx))}
	for _, w := range windows(ss, s.opts.Now(), []time.Duration{24 * time.Hour, 7 * 24 * time.Hour, Retention}) {
		pw := &monitorv1.Window{Seconds: w.Seconds, Runs: w.Runs, Passes: w.Passes, P50Ms: w.P50, P95Ms: w.P95}
		if w.Runs > 0 {
			pw.Uptime = float64(w.Passes) / float64(w.Runs)
		}
		out.Windows = append(out.Windows, pw)
	}
	for i := len(ss) - 1; i >= 0; i-- {
		if !ss[i].OK() {
			out.LastFailureAt = timestamppb.New(time.Unix(int64(ss[i].At), 0))
			break
		}
	}
	return out, nil
}

// ReasonWatcherTooSlow is the reason of the RESOURCE_EXHAUSTED that cuts a watcher whose
// queue of WatchQueue events filled.
const ReasonWatcherTooSlow = "watcher_too_slow"

// WatchMonitors sends a snapshot of the monitors (or the one in id), then each run, add,
// health change and removal as the runner records it. It never makes the runner wait.
func (s *Service) WatchMonitors(req *monitorv1.WatchMonitorsRequest, stream grpc.ServerStreamingServer[monitorv1.WatchMonitorsResponse]) error {
	ctx := stream.Context()
	var id string
	if req.GetId() != "" {
		m, err := s.one(req.GetId())
		if err != nil {
			return err
		}
		id = m.item.ID
	}
	// Registered before the snapshot is read: a run in between is in both, none is lost.
	w, stop := s.run.watch(id)
	defer stop()
	target := s.showTarget(ctx)
	snap := &monitorv1.MonitorSnapshot{}
	for _, m := range s.run.Monitors() {
		if id != "" && m.item.ID != id {
			continue
		}
		st := &monitorv1.MonitorState{Monitor: s.view(m, target)}
		if x, ok := m.ring.Latest(); ok {
			st.LatestRun = sampleRun(x)
		}
		snap.Monitors = append(snap.Monitors, st)
	}
	if id != "" && len(snap.Monitors) == 0 {
		return status.Error(codes.NotFound, "monitor: the monitor was removed")
	}
	if err := stream.Send(&monitorv1.WatchMonitorsResponse{Event: &monitorv1.WatchMonitorsResponse_Snapshot{Snapshot: snap}}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.cut:
			return protocol.ReasonStatus(codes.ResourceExhausted, ReasonWatcherTooSlow,
				fmt.Sprintf("monitor: the watcher fell %d events behind and was cut; watch again for a new snapshot", WatchQueue), nil)
		case e := <-w.ch:
			if err := stream.Send(s.eventMsg(e, target)); err != nil {
				return err
			}
			if id != "" && e.kind == evRemoved {
				return nil
			}
		}
	}
}

func (s *Service) eventMsg(e event, target bool) *monitorv1.WatchMonitorsResponse {
	out := &monitorv1.WatchMonitorsResponse{}
	switch e.kind {
	case evRun:
		src := monitorv1.RunSource_RUN_SOURCE_SCHEDULED
		if e.src == SourceRunOnce {
			src = monitorv1.RunSource_RUN_SOURCE_RUN_ONCE
		}
		out.Event = &monitorv1.WatchMonitorsResponse_Run{Run: &monitorv1.MonitorRun{Monitor: s.view(e.m, target), Run: eventRun(e), Source: src}}
	case evAdded:
		out.Event = &monitorv1.WatchMonitorsResponse_Added{Added: s.view(e.m, target)}
	case evChanged:
		out.Event = &monitorv1.WatchMonitorsResponse_Changed{Changed: s.view(e.m, target)}
	case evRemoved:
		out.Event = &monitorv1.WatchMonitorsResponse_Removed{Removed: e.m.item.ID}
	}
	return out
}
