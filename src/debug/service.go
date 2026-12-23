package debug

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/nodestats"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the backend name of the debug service in the gateway.
const Name = "debug"

// maxReport is the most text ReportCrash takes.
const maxReport = 1 << 20

// Server is the debug service (proto/ahto/debug/v1) over a Store.
type Server struct {
	debugv1.UnimplementedDebugServiceServer

	// st is the store, nil while it is not open. code is set before st, so a call that
	// loads st sees code.
	st   atomic.Pointer[Store]
	code *mapper
	src  Source
	// public is public mode (SetPublic); remote is protocol.allow_remote (AllowRemote).
	// Either refuses every call: what a service sent is the owner's own, and the
	// gateway has no sign-in.
	public, remote atomic.Bool
	// signIn is RequireSignIn: approving a probe needs a signed-in person.
	signIn atomic.Bool
	// open is SetOpenRepository.
	open atomic.Pointer[func(id string) bool]
	// stats is SetNodeStats.
	stats atomic.Pointer[nodestats.Collector]
	// calls is SetCalls: the gateway's MCP call log.
	calls atomic.Pointer[protocol.CallLog]
	// tap is SetTap: the agent tap whose traffic ListAgentTraffic and WatchAgentTraffic read.
	tap atomic.Pointer[agenttap.Tap]

	mu     sync.Mutex
	ingest string // the address the OTLP receiver listens on, "" when it is off
	audit  Audit  // SetAudit

	// opening guards down, reopen and tried: down says why there is no store, reopen
	// opens it again (Reopen) and tried is when it last did.
	opening sync.Mutex
	down    error
	reopen  func(context.Context) (*Store, error)
	tried   time.Time
}

// reopenEvery is how often a server with no store tries to open it again.
var reopenEvery = time.Second

// NewServer serves st, mapping code against src (nil maps nothing). With a nil st every
// call answers UNAVAILABLE with down: only `ahto serve` opens the store.
func NewServer(st *Store, down error, src Source) *Server {
	s := &Server{down: down, src: src}
	if st != nil {
		s.code = newMapper(src, st)
		s.st.Store(st)
	}
	return s
}

// Reopen lets a server whose store did not open open it later: a call made while there
// is no store runs open, at most once every reopenEvery, and serves the store it
// answers from then on. A file another process held heals once that process stops,
// without a restart.
func (s *Server) Reopen(open func(context.Context) (*Store, error)) {
	s.opening.Lock()
	s.reopen = open
	s.opening.Unlock()
}

// SetPublic turns public mode on or off.
func (s *Server) SetPublic(on bool) { s.public.Store(on) }

// AllowRemote says whether the gateway takes clients from other machines.
func (s *Server) AllowRemote(on bool) { s.remote.Store(on) }

// SetIngest records the address the OTLP receiver listens on ("" when it is off), for
// ListTargets.
func (s *Server) SetIngest(addr string) {
	s.mu.Lock()
	s.ingest = addr
	s.mu.Unlock()
}

// Local is the service for the gateway.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &debugv1.DebugService_ServiceDesc, Impl: s, Files: files}, nil
}

// store is the store to call, or why there is none. With no store it first tries to
// open it again (Reopen).
func (s *Server) store(ctx context.Context) (*Store, error) {
	switch {
	case s.public.Load():
		return nil, status.Error(codes.PermissionDenied, "the debugger reads what the owner's services sent; this gateway is public")
	case s.remote.Load() && !s.signIn.Load():
		return nil, status.Error(codes.PermissionDenied, "the debugger is off while the gateway accepts remote clients (protocol.allow_remote) and has no sign-in")
	}
	if st := s.st.Load(); st != nil {
		return st, nil
	}
	s.opening.Lock()
	defer s.opening.Unlock()
	if st := s.st.Load(); st != nil {
		return st, nil
	}
	if s.reopen != nil && time.Since(s.tried) >= reopenEvery {
		s.tried = time.Now()
		st, err := s.reopen(ctx)
		if err == nil {
			s.code = newMapper(s.src, st)
			s.st.Store(st)
			s.down = nil
			return st, nil
		}
		s.down = err
	}
	msg := "the debug store is not open: only `ahto serve` opens it"
	if s.down != nil {
		msg = "the debug store is not open, the next call tries again: " + s.down.Error()
	}
	return nil, status.Error(codes.Unavailable, msg)
}

// internal is a store error as a status.
func internal(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	return status.Error(codes.Internal, "debug store: "+err.Error())
}

func ts(us int64) *timestamppb.Timestamp {
	if us <= 0 {
		return nil
	}
	return timestamppb.New(time.UnixMicro(us))
}

func sinceUS(t *timestamppb.Timestamp) int64 {
	if t == nil {
		return 0
	}
	return t.AsTime().UnixMicro()
}

func attributes(kvs []kv) []*debugv1.Attribute {
	out := make([]*debugv1.Attribute, 0, len(kvs))
	for _, a := range kvs {
		out = append(out, &debugv1.Attribute{Key: a[0], Value: a[1]})
	}
	return out
}

// coder maps the code a request's rows name, one lake lookup per build.
type coder struct {
	s      *Server
	st     *Store
	builds map[[2]string]mapped
	// commits is what every build sent (Store.commits), nil until load; holders is the repositories
	// that have each of those.
	commits map[buildKey][]string
	holders map[string][]string
}

type mapped struct {
	b            buildRow
	repo, commit string
}

func (s *Server) coder(st *Store) *coder {
	return &coder{s: s, st: st, builds: map[[2]string]mapped{}}
}

func (c *coder) build(ctx context.Context, service, version string) mapped {
	k := [2]string{service, version}
	if m, ok := c.builds[k]; ok {
		return m
	}
	var m mapped
	if b, ok, err := c.st.build(ctx, service, version); err == nil && ok {
		m.b = b
		m.repo, m.commit = c.s.code.build(ctx, b)
	}
	c.builds[k] = m
	return m
}

// from is builtFrom of a service and version, for the built_from of a record. Only the gateway's
// filter reads it, so a call that is not filtered (protocol.Filtered) has none and asks for nothing.
// A record that names none is withheld, so a store or a lake that cannot say loses no secret.
//
// What is answered must have been read before the first call of from or visible: a record is stored
// after its commit, so then the commits are those of each record read (or see judged).
func (c *coder) from(ctx context.Context, service, version string) []string {
	if !protocol.Filtered(ctx) || c.load(ctx) != nil {
		return nil
	}
	return builtFrom(c.commits[buildKey{service, version}], c.holders)
}

// load reads the commits of the builds and asks the lake for all of them at once.
func (c *coder) load(ctx context.Context) error {
	if c.commits != nil {
		return nil
	}
	commits, err := c.st.commits(ctx)
	if err != nil {
		return err
	}
	var ask []string
	for _, cs := range commits {
		for _, id := range cs {
			if id != "" {
				ask = append(ask, id)
			}
		}
	}
	slices.Sort(ask)
	if ask = slices.Compact(ask); len(ask) > 0 && c.s.code != nil && c.s.code.src != nil {
		if c.holders, err = c.s.code.src.CommitHolders(ctx, ask); err != nil {
			return err
		}
	}
	c.commits = commits
	return nil
}

func (c *coder) ref(ctx context.Context, service, version, file string, line int32, function string) *debugv1.CodeRef {
	m := c.build(ctx, service, version)
	return c.s.code.ref(ctx, m.b, m.repo, m.commit, file, line, function)
}

func (c *coder) frames(ctx context.Context, service, version string, fs []frame) []*debugv1.Frame {
	out := make([]*debugv1.Frame, 0, len(fs))
	for _, f := range fs {
		out = append(out, &debugv1.Frame{Function: f.Function, File: f.File, Line: f.Line,
			Code: c.ref(ctx, service, version, f.File, f.Line, f.Function)})
	}
	return out
}

// SetOpenRepository sets what says whether a repository, by the lake's id, may be named to a
// caller whose answers the gateway filters (protocol.Filtered).
func (s *Server) SetOpenRepository(open func(id string) bool) { s.open.Store(&open) }

// visible is the builds whose records this caller may read: nil, for all of them, unless the
// gateway filters the call. It is the judgement the gateway makes of each record's built_from, made
// first, so that a page, its token and a query are over the records the caller gets.
func (c *coder) visible(ctx context.Context) (*buildSet, error) {
	if !protocol.Filtered(ctx) {
		return nil, nil
	}
	if err := c.load(ctx); err != nil {
		return nil, internal(err)
	}
	set := &buildSet{Services: []string{}, Versions: []string{}, in: map[buildKey]bool{}}
	for k, commits := range c.commits {
		if c.opens(commits, c.holders) {
			set.in[k] = true
			set.Services, set.Versions = append(set.Services, k.Service), append(set.Versions, k.Version)
		}
	}
	return set, nil
}

// opens says whether a caller the gateway filters may read what builds of these commits sent, by the
// repositories that hold them.
func (c *coder) opens(commits []string, holders map[string][]string) bool {
	open, from := c.s.open.Load(), builtFrom(commits, holders)
	return open != nil && len(from) > 0 && !slices.ContainsFunc(from, func(id string) bool { return !(*open)(id) })
}

// judged runs read, which reads the records of the builds in only from the store. A build that sends
// its first record under the service and version of another while read runs was not judged, so for a
// filtered call the commits are read again after it, and all of it is done again if they changed.
func (c *coder) judged(ctx context.Context, read func(only *buildSet) error) error {
	for range 3 {
		only, err := c.visible(ctx)
		if err != nil {
			return err
		}
		if err := read(only); err != nil {
			return internal(err)
		}
		if only == nil {
			return nil
		}
		now, err := c.st.commits(ctx)
		if err != nil {
			return internal(err)
		}
		if maps.EqualFunc(now, c.commits, slices.Equal) {
			return nil
		}
		c.commits = nil
	}
	return status.Error(codes.Unavailable, "new builds are being recorded: ask again")
}

// known refuses a filtered call that names a build whose records it may not read, with the answer for
// a build that is not there.
func (c *coder) known(ctx context.Context, service, version string) error {
	only, err := c.visible(ctx)
	if err == nil && !only.has(service, version) {
		err = status.Error(codes.NotFound, "the debug store has no such build: name a service and a version that sent something")
	}
	return err
}

func (s *Server) ListTargets(ctx context.Context, _ *debugv1.ListTargetsRequest) (*debugv1.ListTargetsResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	var (
		only   *buildSet
		builds []buildRow
		cs     map[string]*counts
		bc     map[buildKey]*counts
	)
	c := s.coder(st)
	if err := c.judged(ctx, func(o *buildSet) (err error) {
		only = o
		if builds, err = st.builds(ctx); err == nil {
			cs, bc, err = st.counts(ctx)
		}
		return err
	}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	resp := &debugv1.ListTargetsResponse{IngestOn: s.ingest != "", IngestAddress: s.ingest, RetentionDays: int32(st.RetentionDays())}
	s.mu.Unlock()
	at := map[string]*debugv1.Target{}
	for _, b := range builds { // newest first, so each target's first build is its last
		if !only.has(b.Service, b.Version) {
			continue
		}
		t := at[b.Service]
		if t == nil {
			t = &debugv1.Target{Service: b.Service, LastSeen: ts(b.LastUS)}
			if c := cs[b.Service]; c != nil && only == nil {
				t.Traces, t.Errors, t.Logs, t.Crashes = c.Traces, c.Errors, c.Logs, c.Crashes
			}
			at[b.Service] = t
			resp.Targets = append(resp.Targets, t)
		}
		repo, commit := s.code.build(ctx, b)
		nb := &debugv1.Build{Version: b.Version, Commit: commit, Repository: repo, Modified: b.Modified,
			BuiltFrom: c.from(ctx, b.Service, b.Version),
			FirstSeen: ts(b.FirstUS), LastSeen: ts(b.LastUS)}
		if c := bc[buildKey{b.Service, b.Version}]; c != nil {
			nb.Traces, nb.Errors, nb.Logs, nb.Crashes = c.Traces, c.Errors, c.Logs, c.Crashes
			if only != nil { // the service's counts are over every build
				t.Traces, t.Errors, t.Logs, t.Crashes = t.Traces+c.Traces, t.Errors+c.Errors, t.Logs+c.Logs, t.Crashes+c.Crashes
			}
		}
		t.Builds = append(t.Builds, nb)
	}
	return resp, nil
}

// summary names what the root span's build is from, and the build the error message
// came from, which can be another service of the trace.
func summary(ctx context.Context, c *coder, r traceRow) *debugv1.TraceSummary {
	sum := &debugv1.TraceSummary{TraceId: r.TraceID, Service: r.Service, Root: r.Root, Start: ts(r.StartUS),
		DurationUs: r.DurationUS, Spans: r.Spans, Error: r.Error, ErrorMessage: r.ErrorMessage, Version: r.Version,
		BuiltFrom: c.from(ctx, r.Service, r.Version)}
	if r.ErrorMessage != "" {
		sum.ErrorBuiltFrom = c.from(ctx, r.ErrorService, r.ErrorVersion)
	}
	return sum
}

func (s *Server) FindTraces(ctx context.Context, req *debugv1.FindTracesRequest) (*debugv1.FindTracesResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	n, offset, err := paging.Args(req, 50, 500)
	if err != nil {
		return nil, err
	}
	if req.GetMinDurationUs() < 0 {
		return nil, status.Error(codes.InvalidArgument, "min_duration_us is negative")
	}
	c := s.coder(st)
	var rows []traceRow
	var total int
	if err := c.judged(ctx, func(only *buildSet) (err error) {
		rows, total, err = st.findTraces(ctx, traceFilter{Only: only, Service: req.GetService(), ErrorsOnly: req.GetErrorsOnly(),
			MinDurationUS: req.GetMinDurationUs(), SinceUS: sinceUS(req.GetSince()), Query: req.GetQuery()}, offset, n)
		return err
	}); err != nil {
		return nil, err
	}
	resp := &debugv1.FindTracesResponse{NextPageToken: paging.Next(req, offset, n, total)}
	for _, r := range rows {
		resp.Traces = append(resp.Traces, summary(ctx, c, r))
	}
	return resp, nil
}

var traceIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// maxTraceLogs is how many log records GetTrace answers with.
const maxTraceLogs = 1000

func (s *Server) GetTrace(ctx context.Context, req *debugv1.GetTraceRequest) (*debugv1.GetTraceResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	id := strings.ToLower(req.GetTraceId())
	if !traceIDRe.MatchString(id) {
		return nil, status.Error(codes.InvalidArgument, "trace_id must be 32 hex digits")
	}
	c := s.coder(st)
	var rows []traceRow
	var spans []spanRow
	var logs []logRow
	found := false
	if err := c.judged(ctx, func(only *buildSet) (err error) {
		if rows, _, err = st.findTraces(ctx, traceFilter{TraceID: id, Only: only}, 0, 1); err != nil {
			return err
		}
		if spans, err = st.spans(ctx, id); err != nil {
			return err
		}
		if logs, _, err = st.logs(ctx, logFilter{TraceID: id, Oldest: true}, 0, maxTraceLogs); err != nil {
			return err
		}
		// One span or log of a withheld build withholds the trace, as the gateway does.
		found = len(rows) > 0 &&
			!slices.ContainsFunc(spans, func(r spanRow) bool { return !only.has(r.Service, r.Version) }) &&
			!slices.ContainsFunc(logs, func(r logRow) bool { return !only.has(r.Service, r.Version) })
		return nil
	}); err != nil {
		return nil, err
	}
	if !found {
		return nil, status.Errorf(codes.NotFound, "trace %s is not in the debug store (it keeps %d days)", id, st.RetentionDays())
	}
	resp := &debugv1.GetTraceResponse{Summary: summary(ctx, c, rows[0])}
	for _, r := range spans {
		sp := &debugv1.Span{SpanId: r.SpanID, ParentSpanId: r.Parent, Name: r.Name, Service: r.Service, Kind: r.Kind,
			Start: ts(r.StartUS), DurationUs: r.EndUS - r.StartUS, Error: r.Error, StatusMessage: r.StatusMessage,
			BuiltFrom:  c.from(ctx, r.Service, r.Version),
			Attributes: attributes(r.Attributes), Code: c.ref(ctx, r.Service, r.Version, r.CodeFile, r.CodeLine, r.CodeFunction)}
		for _, e := range r.Events {
			sp.Events = append(sp.Events, &debugv1.SpanEvent{Name: e.Name, Time: ts(e.TimeUS), Attributes: attributes(e.Attributes)})
		}
		resp.Spans = append(resp.Spans, sp)
	}
	for _, r := range logs {
		resp.Logs = append(resp.Logs, c.log(ctx, r))
	}
	return resp, nil
}

func (c *coder) log(ctx context.Context, r logRow) *debugv1.LogRecord {
	return &debugv1.LogRecord{Time: ts(r.TimeUS), Service: r.Service, Severity: r.Severity, Body: r.Body, TraceId: r.TraceID,
		SpanId: r.SpanID, Attributes: attributes(r.Attributes), Code: c.ref(ctx, r.Service, r.Version, r.CodeFile, r.CodeLine, r.CodeFunction),
		ProbeId: r.ProbeID, BuiltFrom: c.from(ctx, r.Service, r.Version)}
}

func (s *Server) ListLogs(ctx context.Context, req *debugv1.ListLogsRequest) (*debugv1.ListLogsResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	n, offset, err := paging.Args(req, 100, 1000)
	if err != nil {
		return nil, err
	}
	var minSev int32
	if v := req.GetMinSeverity(); v != "" {
		if minSev = severityNumber(v); minSev == 0 {
			return nil, status.Errorf(codes.InvalidArgument, "min_severity %q is not one of TRACE, DEBUG, INFO, WARN, ERROR, FATAL", v)
		}
	}
	f := logFilter{Service: req.GetService(), MinSeverity: minSev, TraceID: strings.ToLower(req.GetTraceId()),
		Query: req.GetQuery(), SinceUS: sinceUS(req.GetSince()), Oldest: req.GetTraceId() != "" || req.GetProbeId() != "",
		ProbeID: req.GetProbeId()}
	c := s.coder(st)
	var rows []logRow
	var total int
	if err := c.judged(ctx, func(only *buildSet) (err error) {
		f.Only = only
		rows, total, err = st.logs(ctx, f, offset, n)
		return err
	}); err != nil {
		return nil, err
	}
	resp := &debugv1.ListLogsResponse{NextPageToken: paging.Next(req, offset, n, total)}
	for _, r := range rows {
		resp.Logs = append(resp.Logs, c.log(ctx, r))
	}
	return resp, nil
}

func (s *Server) ReportCrash(ctx context.Context, req *debugv1.ReportCrashRequest) (*debugv1.ReportCrashResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	if len(req.GetText()) > maxReport {
		return nil, status.Errorf(codes.InvalidArgument, "text is over %d bytes", maxReport)
	}
	c := parseCrash(req.GetText())
	if len(c.Goroutines) == 0 && c.Panic == "" {
		return nil, status.Error(codes.InvalidArgument, `text has no "panic:" or "fatal error:" line and no "goroutine N [state]:" stack`)
	}
	b := build{Service: strings.TrimSpace(req.GetService()), Version: strings.TrimSpace(req.GetVersion())}
	if b.Service == "" {
		b.Service = "unknown_service"
	}
	b.Revisions, b.Commit = revisions(b.Version, ""), commitOf(b.Version, "")
	b.Modified = strings.HasSuffix(b.Version, "+dirty")
	r, err := st.addCrash(ctx, b, "report", "", req.GetText(), c)
	if err != nil {
		return nil, internal(err)
	}
	return &debugv1.ReportCrashResponse{Crash: s.crashSummary(ctx, s.coder(st), r, c)}, nil
}

func (s *Server) crashSummary(ctx context.Context, cd *coder, r crashRow, c crash) *debugv1.CrashSummary {
	sum := &debugv1.CrashSummary{Id: r.ID, Service: r.Service, Version: r.Version, Panic: r.Panic, Count: r.Count,
		FirstSeen: ts(r.FirstUS), LastSeen: ts(r.LastUS), Source: r.Source,
		BuiltFrom: cd.from(ctx, r.Service, r.Version)}
	if f, ok := c.top(); ok {
		sum.Top = cd.frames(ctx, r.Service, r.Version, []frame{f})[0]
	}
	return sum
}

func (s *Server) ListCrashes(ctx context.Context, req *debugv1.ListCrashesRequest) (*debugv1.ListCrashesResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	n, offset, err := paging.Args(req, 50, 500)
	if err != nil {
		return nil, err
	}
	cd := s.coder(st)
	var rows []crashRow
	var total int
	if err := cd.judged(ctx, func(only *buildSet) (err error) {
		rows, total, err = st.crashes(ctx, only, req.GetService(), sinceUS(req.GetSince()), offset, n)
		return err
	}); err != nil {
		return nil, err
	}
	resp := &debugv1.ListCrashesResponse{NextPageToken: paging.Next(req, offset, n, total)}
	for _, r := range rows {
		resp.Crashes = append(resp.Crashes, s.crashSummary(ctx, cd, r, parseCrash(r.Raw)))
	}
	return resp, nil
}

func (s *Server) GetCrash(ctx context.Context, req *debugv1.GetCrashRequest) (*debugv1.GetCrashResponse, error) {
	st, err := s.store(ctx)
	if err != nil {
		return nil, err
	}
	cd := s.coder(st)
	var r crashRow
	found := false
	if err := cd.judged(ctx, func(only *buildSet) (err error) {
		r, err = st.crash(ctx, req.GetId())
		if errors.Is(err, errNotFound) {
			found = false
			return nil
		}
		// The id says which crash it is, so a withheld one has the answer of one that is not there.
		found = err == nil && only.has(r.Service, r.Version)
		return err
	}); err != nil {
		return nil, err
	}
	if !found {
		return nil, status.Errorf(codes.NotFound, "crash %q is not in the debug store (it keeps %d days)", req.GetId(), st.RetentionDays())
	}
	c := parseCrash(r.Raw)
	resp := &debugv1.GetCrashResponse{Summary: s.crashSummary(ctx, cd, r, c), TraceId: r.TraceID, Raw: r.Raw}
	if len(c.Goroutines) > 0 {
		g := c.Goroutines[0]
		resp.Crashing = &debugv1.Goroutine{Id: g.ID, State: g.State, WaitMinutes: g.WaitMinutes,
			Frames: cd.frames(ctx, r.Service, r.Version, g.Frames), CreatedBy: g.CreatedBy}
	}
	for _, g := range c.groups() {
		resp.Groups = append(resp.Groups, &debugv1.GoroutineGroup{State: g.State, Count: int32(len(g.IDs)), Ids: slices.Clone(g.IDs),
			Frames: cd.frames(ctx, r.Service, r.Version, g.Frames)})
	}
	return resp, nil
}
