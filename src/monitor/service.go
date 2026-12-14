package monitor

import (
	"context"
	"slices"
	"sync"
	"time"

	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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
		if err := it.normalize(o.Settings.AllowPrivate); err != nil {
			return nil, err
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
	return protocol.Local{Name: Name, Desc: &monitorv1.MonitorService_ServiceDesc, Impl: s, Files: files}, nil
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

var kindToProto = map[string]monitorv1.MonitorKind{KindHTTP: monitorv1.MonitorKind_MONITOR_KIND_HTTP, KindTCP: monitorv1.MonitorKind_MONITOR_KIND_TCP}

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
		out.Target = it.Target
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

// AddMonitor checks the monitor, saves it in the settings and starts it.
func (s *Service) AddMonitor(ctx context.Context, req *monitorv1.AddMonitorRequest) (*monitorv1.AddMonitorResponse, error) {
	if s.opts.Public {
		return nil, status.Error(codes.FailedPrecondition, "monitor: monitors are read only on a public gateway")
	}
	if s.opts.Store == nil {
		return nil, status.Error(codes.FailedPrecondition, "monitor: no saved settings file: monitors cannot be added here")
	}
	p := req.GetMonitor()
	it := Item{
		Name: p.GetName(), Target: p.GetTarget(), IntervalSecs: int(p.GetIntervalSecs()), TimeoutMS: int(p.GetTimeoutMs()),
		ExpectStatus: int(p.GetExpectStatus()), MaxMS: int(p.GetMaxMs()), FailAfter: int(p.GetFailAfter()),
		Private: p.GetPrivate(), Paused: p.GetPaused(), Tags: p.GetTags(),
	}
	switch p.GetKind() {
	case monitorv1.MonitorKind_MONITOR_KIND_HTTP:
		it.Kind = KindHTTP
	case monitorv1.MonitorKind_MONITOR_KIND_TCP:
		it.Kind = KindTCP
	}
	if err := it.normalize(s.opts.Settings.AllowPrivate); err != nil {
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
		return slices.DeleteFunc(saved, func(v any) bool { m, _ := v.(map[string]any); return m["id"] == id }), nil
	})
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
		out.Runs = append(out.Runs, &monitorv1.Run{
			At: timestamppb.New(time.Unix(int64(x.At), 0)), Ok: x.OK(), LatencyMs: uint32(x.LatencyMS),
			StatusClass: uint32(x.StatusClass()) * 100, ErrorClass: monitorv1.ErrorClass(x.ErrClass()),
		})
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
