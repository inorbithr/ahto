// Package probe lets the ahto debugger set line probes in a running Go service without
// pausing it. A probe site is a line of the service's code with a check in front of it:
//
//	var total = agent.Site("/build/shop/internal/cart/total.go", 17)
//	...
//	if total.On() {
//		total.Hit(ctx, probe.Int("items", len(c.Items)), probe.Any("cart", c))
//	}
//
// The agent asks the gateway's OTLP receiver, every few seconds, which probes a person
// approved for this build (GET /v1/probes). A site with no approved probe costs one atomic
// load, and its arguments are not built. A hit sends one OTLP log record to the same
// receiver (POST /v1/logs) carrying the probe's id; a logpoint's body is its message with
// {name} filled in, a snapshot carries the variables as attributes. A record probe starts
// a recording: the sites its goroutine runs until the call returns are sent as numbered
// steps (see RecordSteps). Values are copied
// within limits (MaxDepth, MaxBytes, MaxString), names that look secret are redacted, and
// a probe stops after its hit limit or when the gateway no longer lists it. When the
// gateway does not answer, every site is off.
//
// This package is written by hand; unlike the rest of sdk/go it is not generated.
package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/proto"
)

const (
	// DefaultEndpoint is the gateway's OTLP/HTTP receiver.
	DefaultEndpoint = "http://127.0.0.1:4318"
	// DefaultPoll is how often the agent asks for the build's probes.
	DefaultPoll = 5 * time.Second

	queueSize = 256 // hits waiting to be sent; past it a hit is dropped
	batchSize = 64  // hits sent in one request at most
	batchWait = time.Second
	maxPoll   = 1 << 20 // bytes of a /v1/probes answer read at most
)

// Config says which build this is and where the gateway is.
type Config struct {
	// Service is the service.name the build reports. Required.
	Service string
	// Version is the service.version the build reports; probes are set per build.
	Version string
	// Endpoint is the OTLP/HTTP receiver, DefaultEndpoint when empty. The receiver takes
	// loopback hosts only.
	Endpoint string
	// Poll is how often to ask for probes, DefaultPoll when 0.
	Poll time.Duration
	// Client sends the requests; a client with a 5 second timeout when nil.
	Client *http.Client
	// Redact names more variables, fields and map keys to redact, beside the built-in
	// ones: names holding password, secret, token, api key, cookie, session, private,
	// credential and the like).
	Redact func(name string) bool
	// Logf, when set, is told when the gateway stops or starts answering, once a change.
	Logf func(format string, args ...any)
}

// Agent polls the gateway for this build's probes and sends their hits. Its methods are
// safe for concurrent use; a nil *Agent gives nil sites, which are always off.
type Agent struct {
	cfg      Config
	client   *http.Client
	pollURL  string
	logsURL  string
	resource *resourcepb.Resource

	mu    sync.Mutex
	sites []*Site
	live  []Probe
	last  string // the last poll or export error, "" when it worked

	q       chan *logspb.LogRecord
	flushc  chan flushReq
	stop    context.CancelFunc
	done    chan struct{}
	closed  sync.Once
	dropped atomic.Int64
	rec     atomic.Pointer[recording] // the call being recorded, nil when none
}

// Probe is a live probe as the gateway lists it for this build.
type Probe struct {
	ID         string    `json:"id"`
	File       string    `json:"file"`
	Line       int32     `json:"line"`
	Kind       string    `json:"kind"`
	Message    string    `json:"message,omitempty"`
	Hits       int32     `json:"hits"`
	MaxHits    int32     `json:"max_hits"`
	ExpireTime time.Time `json:"expire_time"`
}

type flushReq struct {
	ctx  context.Context
	done chan error
}

// Start checks cfg and starts polling and sending in the background until ctx ends or
// Close is called. Sites are off until the first poll answers.
func Start(ctx context.Context, cfg Config) (*Agent, error) {
	if strings.TrimSpace(cfg.Service) == "" {
		return nil, errors.New("probe: Config.Service is required")
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = DefaultEndpoint
	}
	u, err := url.Parse(strings.TrimRight(cfg.Endpoint, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("probe: Config.Endpoint %q is not an http(s) URL", cfg.Endpoint)
	}
	if cfg.Poll <= 0 {
		cfg.Poll = DefaultPoll
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	q := url.Values{"service": {cfg.Service}, "version": {cfg.Version}}
	attrs := []*commonpb.KeyValue{{Key: "service.name", Value: str(cfg.Service)}}
	if cfg.Version != "" {
		attrs = append(attrs, &commonpb.KeyValue{Key: "service.version", Value: str(cfg.Version)})
	}
	ctx, stop := context.WithCancel(ctx)
	a := &Agent{
		cfg: cfg, client: client, pollURL: u.String() + "/v1/probes?" + q.Encode(), logsURL: u.String() + "/v1/logs",
		resource: &resourcepb.Resource{Attributes: attrs},
		q:        make(chan *logspb.LogRecord, queueSize), flushc: make(chan flushReq), stop: stop, done: make(chan struct{}),
	}
	regMu.Lock()
	current = a
	for _, s := range registry {
		a.adopt(s)
	}
	regMu.Unlock()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.poll(ctx) }()
	go func() { defer wg.Done(); a.export(ctx) }()
	go func() { wg.Wait(); close(a.done) }()
	return a, nil
}

// Site is the probe site at file and line, where file is the path the runtime reports
// (runtime.Caller), the same the gateway maps to the repository by its suffix. Make sites
// once, at package level or start up, not on every call.
func (a *Agent) Site(file string, line int) *Site {
	if a == nil {
		return nil
	}
	s := &Site{file: file, line: int32(line)} //nolint:gosec // a line number fits
	s.a.Store(a)
	a.mu.Lock()
	a.sites = append(a.sites, s)
	s.arm(a.live)
	a.mu.Unlock()
	return s
}

var (
	regMu    sync.Mutex
	registry []*Site // sites made with SiteAt, which the next Start adopts
	current  *Agent  // the agent Start made last and Close has not stopped
)

// SiteAt is Site on the agent Start made last, for code the build rewriter placed sites
// in (src/debug/rewrite): it runs at package start up, before the service starts its
// agent. The site is off until an agent starts, and then follows it; a second Start
// takes the sites over.
func SiteAt(file string, line int) *Site {
	s := &Site{file: file, line: int32(line)} //nolint:gosec // a line number fits
	regMu.Lock()
	defer regMu.Unlock()
	registry = append(registry, s)
	if current != nil {
		current.adopt(s)
	}
	return s
}

// adopt makes s one of a's sites.
func (a *Agent) adopt(s *Site) {
	s.a.Store(a)
	a.mu.Lock()
	a.sites = append(a.sites, s)
	s.arm(a.live)
	a.mu.Unlock()
}

// Refresh asks the gateway for the build's probes now and arms the sites they name. On an
// error every site is off.
func (a *Agent) Refresh(ctx context.Context) error {
	live, err := a.fetch(ctx)
	a.apply(live)
	a.report("poll", err)
	return err
}

// Probes is the build's live probes as the last poll gave them.
func (a *Agent) Probes() []Probe {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Probe(nil), a.live...)
}

// Dropped is the hits not sent: the queue was full or the gateway did not take them.
func (a *Agent) Dropped() int64 { return a.dropped.Load() }

// Flush sends the hits waiting now.
func (a *Agent) Flush(ctx context.Context) error {
	r := flushReq{ctx: ctx, done: make(chan error, 1)}
	select {
	case a.flushc <- r:
	case <-a.done:
		return errors.New("probe: the agent is closed")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-r.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close sends the hits waiting, within ctx, and stops the agent. Every site is off after.
func (a *Agent) Close(ctx context.Context) error {
	var err error
	a.closed.Do(func() {
		err = a.Flush(ctx)
		a.stop()
		<-a.done
		a.apply(nil)
		regMu.Lock()
		if current == a {
			current = nil
		}
		regMu.Unlock()
	})
	return err
}

func (a *Agent) poll(ctx context.Context) {
	t := time.NewTicker(a.cfg.Poll)
	defer t.Stop()
	for {
		_ = a.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *Agent) fetch(ctx context.Context) ([]Probe, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.pollURL, nil)
	if err != nil {
		return nil, err
	}
	res, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return nil, fmt.Errorf("probe: GET /v1/probes: %s: %s", res.Status, strings.TrimSpace(string(b)))
	}
	var out struct {
		Probes []Probe `json:"probes"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxPoll)).Decode(&out); err != nil {
		return nil, fmt.Errorf("probe: GET /v1/probes: %w", err)
	}
	return out.Probes, nil
}

// apply arms each site with the probe that names it, and disarms the rest.
func (a *Agent) apply(live []Probe) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.live = live
	for _, s := range a.sites {
		s.arm(live)
	}
	if r := a.rec.Load(); r != nil && !slices.ContainsFunc(live, func(p Probe) bool { return p.ID == r.probe.id }) {
		a.rec.CompareAndSwap(r, nil) // the probe was removed or ended
	}
}

// report tells Logf when what failed changes.
func (a *Agent) report(what string, err error) {
	msg := ""
	if err != nil && !errors.Is(err, context.Canceled) {
		msg = what + ": " + err.Error()
	}
	a.mu.Lock()
	changed := msg != a.last && (msg != "" || strings.HasPrefix(a.last, what+": "))
	if changed {
		a.last = msg
	}
	a.mu.Unlock()
	if changed && a.cfg.Logf != nil {
		if msg == "" {
			a.cfg.Logf("probe: the gateway answers again")
		} else {
			a.cfg.Logf("probe: %s", msg)
		}
	}
}

func (a *Agent) export(ctx context.Context) {
	t := time.NewTicker(batchWait)
	defer t.Stop()
	var batch []*logspb.LogRecord
	send := func(ctx context.Context) error {
		if len(batch) == 0 {
			return nil
		}
		err := a.post(ctx, batch)
		if err != nil {
			a.dropped.Add(int64(len(batch)))
		}
		a.report("export", err)
		batch = batch[:0]
		return err
	}
	drain := func() {
		for {
			select {
			case r := <-a.q:
				batch = append(batch, r)
			default:
				return
			}
		}
	}
	for {
		select {
		case r := <-a.q:
			if batch = append(batch, r); len(batch) >= batchSize {
				_ = send(ctx)
			}
		case <-t.C:
			_ = send(ctx)
		case f := <-a.flushc:
			drain()
			f.done <- send(f.ctx)
		case <-ctx.Done():
			drain()
			a.dropped.Add(int64(len(batch)))
			return
		}
	}
}

func (a *Agent) post(ctx context.Context, recs []*logspb.LogRecord) error {
	b, err := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
		Resource: a.resource,
		ScopeLogs: []*logspb.ScopeLogs{{
			Scope: &commonpb.InstrumentationScope{Name: "ahto.probe"}, LogRecords: recs,
		}},
	}}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.logsURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	res, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("probe: POST /v1/logs: %s", res.Status)
	}
	return nil
}

// Site is one line of the service where a probe may be set. A nil *Site is always off.
type Site struct {
	a     atomic.Pointer[Agent] // nil until an agent starts, for a site made with SiteAt
	file  string
	line  int32
	armed atomic.Pointer[armed]
}

// armed is the probe set on a site and the hits it has left.
type armed struct {
	id, kind, message string
	expires           time.Time
	left              atomic.Int32
}

// hot counts the sites that have a probe set, over all agents. Zero means no site is
// on and no recording runs: a recording begins at a site with a probe, so it needs one
// of them to be set. It is the one load On makes when nothing is armed (issue 435). It
// may count a site whose hits are used up until the next poll disarms it, never the
// other way round.
var hot atomic.Int64

// On says whether a probe is set here, or a recording is running and this site may be
// one of its steps. With no probe set on any site it is one atomic load of a counter all
// sites share, small enough for the compiler to inline: put the Hit call, and the work
// of making its values, behind it.
func (s *Site) On() bool {
	if hot.Load() == 0 {
		return false
	}
	return s.on()
}

// on is On with a probe set somewhere.
func (s *Site) on() bool {
	if s == nil {
		return false
	}
	if p := s.armed.Load(); p != nil && p.left.Load() > 0 {
		return true
	}
	a := s.a.Load()
	if a == nil {
		return false
	}
	if r := a.rec.Load(); r != nil {
		if time.Now().Before(r.until) {
			return true
		}
		a.rec.CompareAndSwap(r, nil)
	}
	return false
}

// Hit records one hit of the probe set here, with the values in scope. It never blocks
// and never panics; a hit past the probe's limit, after it expired, or with a full queue
// is not sent.
func (s *Site) Hit(ctx context.Context, vars ...Var) {
	if s == nil {
		return
	}
	defer func() { _ = recover() }()
	a := s.a.Load()
	if a == nil {
		return
	}
	if r := a.rec.Load(); r != nil && a.follow(ctx, s, r, vars) {
		return
	}
	p := s.armed.Load()
	if p == nil {
		return
	}
	now := time.Now()
	if !p.expires.IsZero() && now.After(p.expires) {
		if s.armed.CompareAndSwap(p, nil) {
			hot.Add(-1)
		}
		return
	}
	if p.kind == "record" {
		a.begin(ctx, s, p, now, vars)
		return
	}
	if p.left.Add(-1) < 0 {
		return
	}
	rec := a.record(ctx, s, p, now, vars)
	rec.Attributes = append(rec.Attributes, at(userStack(), goid(), true)...)
	a.send(rec)
}

// send queues a record without blocking; with the queue full it is dropped.
func (a *Agent) send(rec *logspb.LogRecord) {
	select {
	case a.q <- rec:
	default:
		a.dropped.Add(1)
	}
}

// arm sets the live probe that names this site, keeping its hit count when it is the one
// already set, and clears it when none does. The caller holds a.mu.
func (s *Site) arm(live []Probe) {
	for _, p := range live {
		if p.Line != s.line || !matches(s.file, p.File) || (p.Kind != "snapshot" && p.Kind != "logpoint" && p.Kind != "record") {
			continue
		}
		if cur := s.armed.Load(); cur != nil && cur.id == p.ID {
			return
		}
		ar := &armed{id: p.ID, kind: p.Kind, message: p.Message, expires: p.ExpireTime}
		ar.left.Store(max(p.MaxHits-p.Hits, 0))
		hot.Add(1) // before the store, so a site that is on is always counted
		if s.armed.Swap(ar) != nil {
			hot.Add(-1)
		}
		return
	}
	if s.armed.Swap(nil) != nil {
		hot.Add(-1)
	}
}

// matches says whether the runtime path file is the repository path rel: equal, or ending
// in "/" + rel.
func matches(file, rel string) bool {
	file, rel = strings.ReplaceAll(file, `\`, "/"), strings.TrimPrefix(rel, "/")
	return rel != "" && (file == rel || strings.HasSuffix(file, "/"+rel))
}

func (a *Agent) record(ctx context.Context, s *Site, p *armed, now time.Time, vars []Var) *logspb.LogRecord {
	c := capture{left: MaxBytes, redact: a.cfg.Redact}
	attrs := []*commonpb.KeyValue{
		{Key: "ahto.probe.id", Value: str(p.id)},
		{Key: "ahto.probe.kind", Value: str(p.kind)},
		{Key: "code.file.path", Value: str(s.file)},
		{Key: "code.line.number", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: int64(s.line)}}},
	}
	body := "snapshot"
	if p.kind == "record" {
		body = "step"
	}
	if p.kind == "logpoint" {
		body = c.interpolate(p.message, vars)
	} else {
		for _, v := range vars {
			attrs = append(attrs, &commonpb.KeyValue{Key: "var." + valid(v.name), Value: c.value(v)})
		}
	}
	rec := &logspb.LogRecord{
		TimeUnixNano: uint64(now.UnixNano()), ObservedTimeUnixNano: uint64(now.UnixNano()), //nolint:gosec // after 1970
		SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_INFO, SeverityText: "INFO",
		Body: str(body), Attributes: attrs,
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		tid, sid := sc.TraceID(), sc.SpanID()
		rec.TraceId, rec.SpanId, rec.Flags = tid[:], sid[:], uint32(sc.TraceFlags())
	}
	return rec
}

func str(s string) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: valid(s)}}
}
