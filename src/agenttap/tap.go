package agenttap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/internal/loopback"
)

// MaxRequest is the most of a request body the tap reads. A longer body still goes
// upstream whole; the tap only reads less of it.
const MaxRequest = 4 << 20

// maxSessions bounds the turn counters the tap keeps; past it they start again.
const maxSessions = 4096

// DefaultListen is where `ahto serve` opens the tap: beside the OTLP receiver
// (debug.DefaultListen), on loopback only.
const DefaultListen = "127.0.0.1:4319"

// Local is the route prefix of a model on this machine: /tap/local/<name>/...
const Local = "local"

// Route is one upstream the tap forwards to: requests to /tap/<Name>/<path> go to
// Upstream with <path> joined on, with the agent's own credentials. A Name is one path
// segment, or Local, "/" and one segment for a model on this machine.
type Route struct {
	Name     string // a path segment: "anthropic", "openai", "codex", "xai"
	Upstream string // https, or http on a loopback host
}

// Options are how a Tap records.
type Options struct {
	// Bodies keeps each request's body, and a reply's when it was not streamed, masked
	// and cut to MaxBody. Off, a packet holds no prompt or output text.
	Bodies bool
	// Transport sends the requests upstream; nil means one of each route's own.
	Transport http.RoundTripper
}

// Tap is the agent tap's handler: a fixed set of routes to model providers, each
// request and reply read on the side as it passes, and what they said pushed to a Ring
// as packets. The agent gets the upstream's bytes as they come; the tap reads after it
// has passed each chunk on, so reading never holds the stream.
type Tap struct {
	ring   *Ring
	routes map[string]*egress.Passthrough
	bodies bool
	pool   sync.Pool // *exchange
	hooks  sync.Pool // *hook

	sets *toolSets

	// The reader: one goroutine that reads whole requests while their model thinks, so
	// the reply never waits for it. jobs is its queue; quit stops it; gone is closed once
	// it has stopped.
	jobs chan *exchange
	quit chan struct{}
	gone chan struct{}
	once sync.Once

	mu    sync.Mutex
	turns map[string]*uint64 // the last turn number per session

	addr atomic.Pointer[string] // where Listen listens
}

// NewTap builds the routes. Close it when no request is left.
func NewTap(ctx context.Context, ring *Ring, routes []Route, o Options) (*Tap, error) {
	t := &Tap{ring: ring, routes: make(map[string]*egress.Passthrough, len(routes)), bodies: o.Bodies, sets: newToolSets(), turns: map[string]*uint64{},
		jobs: make(chan *exchange, readQueue), quit: make(chan struct{}), gone: make(chan struct{})}
	t.pool.New = func() any { return &exchange{done: make(chan struct{}, 1)} }
	t.hooks.New = func() any { return new(hook) }
	go t.reader(ctx)
	for _, r := range routes {
		if r.Name == "" || r.Name == Local || r.Name == HooksRoute || r.Name == OTLPProvider || r.Name == TranscriptProvider || routeLen(r.Name) != len(r.Name) || strings.Contains(r.Name, ".") ||
			t.routes[r.Name] != nil {
			t.Close()
			return nil, fmt.Errorf("agenttap: route name %q is empty, repeated, reserved or not one path segment", r.Name)
		}
		p, err := egress.NewPassthrough(ctx, r.Upstream, o.Transport)
		if err != nil {
			t.Close()
			return nil, err
		}
		t.routes[r.Name] = p
	}
	return t, nil
}

// Listen serves the tap on addr, which must be a loopback address, until ctx ends, and
// answers the address it listens on. The tap forwards the agents' own credentials, so
// it has no sign-in and never leaves this machine.
func (t *Tap) Listen(ctx context.Context, addr string) (string, error) {
	bound, err := loopback.Serve(ctx, "tap-listen", addr, t, 0)
	if err == nil {
		t.addr.Store(&bound)
	}
	return bound, err
}

// Addr is the host:port Listen listens on; "" before Listen.
func (t *Tap) Addr() string {
	if a := t.addr.Load(); a != nil {
		return *a
	}
	return ""
}

// Close drops the routes' idle upstream connections and stops the reader; a request
// still in flight reads its own body. It is safe to call more than once.
func (t *Tap) Close() {
	t.once.Do(func() { close(t.quit) })
	for _, p := range t.routes {
		p.Close()
	}
}

// readQueue is how many requests may wait for the reader. A request that finds it full
// is read after its reply has passed, as the reader would have, only later.
const readQueue = 64

// reader reads queued requests until Close or ctx ends.
func (t *Tap) reader(ctx context.Context) {
	defer close(t.gone)
	for {
		select {
		case x := <-t.jobs:
			t.read(x)
			x.done <- struct{}{}
		case <-t.quit:
			return
		case <-ctx.Done():
			return
		}
	}
}

// read reads x's whole request: the tools it offered, interned, and its context sizes.
func (t *Tap) read(x *exchange) {
	x.req.Read(x.body)
	x.tools = t.sets.get(&x.req)
}

// settle returns once x's request has been read: by the reader if x is queued, else here.
// After it the reader holds no reference to x.
func (t *Tap) settle(x *exchange) {
	if !x.queued {
		t.read(x)
		return
	}
	x.queued = false
	select {
	case <-x.done:
		return
	case <-t.gone:
	}
	// The reader has stopped: it read x before it stopped, or never took it.
	select {
	case <-x.done:
	default:
		t.read(x)
	}
}

// Ring is where the tap records.
func (t *Tap) Ring() *Ring { return t.ring }

// Routes is the names of the routes the tap serves, sorted.
func (t *Tap) Routes() []string { return slices.Sorted(maps.Keys(t.routes)) }

// ServeHTTP forwards /tap/<route>/<path> to the route's upstream and records the
// exchange, and records the hooks posted to /tap/hooks/claude. Any other path is 404.
func (t *Tap) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	rest, ok := strings.CutPrefix(req.URL.Path, "/tap/")
	name := rest[:routeLen(rest)]
	switch {
	case ok && name == HooksRoute:
		t.serveHook(w, req, rest[len(name):])
		return
	case ok && name == TranscriptProvider:
		t.serveTranscript(w, req, rest[len(name):])
		return
	}
	p := t.routes[name]
	if !ok || p == nil {
		http.NotFound(w, req)
		return
	}
	// The path after the route name, its "/" kept: substrings, so nothing is copied.
	if req.URL.Path = rest[len(name):]; req.URL.Path == "" {
		req.URL.Path = "/"
	}
	if raw := strings.TrimPrefix(req.URL.RawPath, "/tap/"); req.URL.RawPath != "" {
		req.URL.RawPath = raw[routeLen(raw):]
	}

	x := t.pool.Get().(*exchange)
	defer t.put(x)
	x.start(t, name, req)
	if err := x.readRequest(req); err != nil {
		http.Error(w, "agenttap: request body unreadable", http.StatusBadRequest)
		return
	}
	t.request(x, req)
	x.w = recorder{ResponseWriter: w, x: x}
	p.ServeHTTP(&x.w, req)
	t.response(x)
}

// exchange is one request and its reply as the tap reads them. It is pooled, so its
// buffers serve the next exchange.
type exchange struct {
	begin   time.Time
	format  Format
	route   string
	session []byte
	agent   string
	turn    uint64

	body  []byte        // the request body, up to MaxRequest
	mem   bytes.Reader  // body, when it was read whole
	whole io.ReadCloser // io.NopCloser(&mem), made once per exchange
	rd    bodyReader    // body, then whatever was left unread, for a longer one
	model []byte        // the model the request asked for

	req    Request       // the whole request, read by the reader while the model thinks
	tools  *ToolSet      // req's tools, interned
	queued bool          // handed to the reader and not yet settled
	done   chan struct{} // the reader's signal that it has read req; made once

	w     recorder
	sse   bool
	reply []byte // a reply that was not streamed, up to MaxRequest
	sent  int64  // reply bytes passed on to the agent
	dec   Decoder
	ttft  time.Duration

	pkt Packet
}

func (x *exchange) start(t *Tap, route string, req *http.Request) {
	x.begin, x.route, x.ttft, x.sse, x.sent = time.Now(), route, 0, false, 0
	x.format = formatOf(req.URL.Path)
	x.agent = agentOf(req.Header.Get("User-Agent"))
	x.session = sessionOf(x.session[:0], req)
	x.turn = t.nextTurn(x.session)
	x.reply = x.reply[:0]
	x.dec.Reset(x.format)
}

// readRequest reads the body up to MaxRequest and sets req.Body to give the proxy all of
// it: what was read, then the rest.
func (x *exchange) readRequest(req *http.Request) error {
	x.body = x.body[:0]
	if req.Body == nil || req.Body == http.NoBody {
		return nil
	}
	if n := req.ContentLength; n > 0 {
		x.body = slices.Grow(x.body, int(min(n, MaxRequest)))
	}
	for len(x.body) < MaxRequest {
		if len(x.body) == cap(x.body) {
			x.body = slices.Grow(x.body, min(max(cap(x.body), 4<<10), MaxRequest-len(x.body)))
		}
		n, err := req.Body.Read(x.body[len(x.body):min(cap(x.body), MaxRequest)])
		x.body = x.body[:len(x.body)+n]
		if errors.Is(err, io.EOF) || int64(len(x.body)) == req.ContentLength {
			// Read whole: the transport knows an in-memory body behind io.NopCloser and
			// sends it with its headers in one write, as it would the agent's own.
			x.mem.Reset(x.body)
			if x.whole == nil {
				x.whole = io.NopCloser(&x.mem)
			}
			req.Body = x.whole
			return nil
		}
		if err != nil {
			return err
		}
	}
	x.rd.Reset(x.body)
	x.rd.rest = req.Body
	req.Body = &x.rd
	return nil
}

// bodyReader gives the bytes the tap read, then the body's unread rest.
type bodyReader struct {
	bytes.Reader
	rest io.ReadCloser
}

func (b *bodyReader) Read(p []byte) (int, error) {
	if b.Len() > 0 {
		return b.Reader.Read(p)
	}
	return b.rest.Read(p)
}

// WriteTo writes the bytes the tap read, then the rest. Without it the embedded Reader's
// WriteTo would end at the bytes the tap read.
func (b *bodyReader) WriteTo(w io.Writer) (int64, error) {
	n, err := b.Reader.WriteTo(w)
	if err != nil {
		return n, err
	}
	m, err := io.Copy(w, b.rest)
	return n + m, err
}

func (b *bodyReader) Close() error { return b.rest.Close() }

// recorder passes the reply on to the agent, then reads what passed.
type recorder struct {
	http.ResponseWriter
	x      *exchange
	status int
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 && code >= http.StatusOK { // a 1xx is not the reply's status
		r.status = code
		r.x.sse = strings.HasPrefix(r.Header().Get("Content-Type"), "text/event-stream")
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
	now := time.Now()
	n, err := r.ResponseWriter.Write(p)
	x := r.x
	x.sent += int64(n)
	if x.sse {
		had := x.dec.Content
		_, _ = x.dec.Write(p[:n])
		if !had && x.dec.Content {
			x.ttft = now.Sub(x.begin)
		}
	} else {
		if x.ttft == 0 && n > 0 {
			x.ttft = now.Sub(x.begin)
		}
		x.reply = append(x.reply, p[:min(n, MaxRequest-len(x.reply))]...)
	}
	return n, err
}

// Unwrap lets http.ResponseController flush the stream through the recorder.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// request records the model request.
func (t *Tap) request(x *exchange, req *http.Request) {
	p := x.packet(KindModelRequest, DirOut)
	p.Time = x.begin
	p.Bytes = int64(len(x.body))
	// Only the model: the whole request (tools, messages) is read off the agent's path.
	x.model = x.model[:0]
	if x.format != 0 {
		set(&x.model, member(x.body, "model"))
	}
	SetField(&p.Model, x.model)
	addHeaders(p, req.Header)
	if t.bodies && len(x.body) > 0 {
		p.SetBody(x.body)
	}
	t.ring.Push(p)
	if x.format != 0 {
		// The reader only reads x.body, as the proxy does; nothing writes it until settle.
		select {
		case t.jobs <- x:
			x.queued = true
		default:
		}
	}
}

// response records the tool results the request sent, the reply, then a packet per tool
// call the reply made.
func (t *Tap) response(x *exchange) {
	end := time.Now()
	if x.format != 0 {
		// The whole request, read by now as a rule. A body cut at MaxRequest still gives
		// what came before the cut.
		t.settle(x)
		t.results(x)
	}
	if x.sse {
		x.dec.Close()
	} else if x.format != 0 && len(x.reply) > 0 {
		x.dec.Body(x.reply)
	}
	d := &x.dec
	p := x.packet(KindModelResponse, DirIn)
	p.Time, p.Latency, p.TTFT = end, end.Sub(x.begin), x.ttft
	p.Status = x.w.status
	p.InputTokens, p.OutputTokens = d.InputTokens, d.OutputTokens
	p.CacheReadTokens, p.CacheWriteTokens = d.CacheReadTokens, d.CacheWriteTokens
	p.Bytes = x.sent
	model := d.Model
	if len(model) == 0 {
		model = x.model
	}
	SetField(&p.Model, model)
	switch {
	case len(d.Error) > 0:
		SetField(&p.Error, d.Error)
	case p.Status >= http.StatusBadRequest:
		SetField(&p.Error, http.StatusText(p.Status))
	}
	if x.format != 0 {
		p.Tools = x.tools
		p.SystemBytes, p.MessageBytes = int64(x.req.SystemBytes), int64(x.req.MessageBytes)
	}
	addHeaders(p, x.w.Header())
	if t.bodies && !x.sse && len(x.reply) > 0 {
		p.SetBody(x.reply)
	}
	t.ring.Push(p)

	for i := range d.Tools {
		tc := &d.Tools[i]
		p := x.packet(KindToolCall, DirIn)
		p.Time = end
		SetField(&p.Model, model)
		p.setCall(tc)
		t.ring.Push(p)
	}
}

// setCall sets p to the packet of the call tc: its kind, the skill's name for a skill
// load, the server, the call id, the size of the arguments and their hash.
func (p *Packet) setCall(tc *ToolCall) {
	p.Kind = CallKind(tc.Name, tc.Server)
	name := tc.Name
	if p.Kind == KindSkillLoad && len(tc.Skill) > 0 {
		name = tc.Skill
	}
	SetField(&p.Name, name)
	SetField(&p.Server, tc.Server)
	SetField(&p.CallID, tc.ID)
	p.Bytes = tc.ArgBytes
	p.ArgsHash = tc.args.Sum()
}

// ToolFailed is the error of a tool result the agent marked failed; what the tool
// returned is never kept.
const ToolFailed = "the tool failed"

// results records a packet per tool result the request sent back. They answer the
// model's last calls, so each result is recorded once though every request repeats the
// history.
func (t *Tap) results(x *exchange) {
	for i := range x.req.Results {
		r := &x.req.Results[i]
		p := x.packet(KindToolResult, DirOut)
		p.Time = x.begin
		SetField(&p.Model, x.model)
		SetField(&p.Name, r.Name)
		SetField(&p.Server, r.Server)
		SetField(&p.CallID, r.ID)
		p.Bytes = int64(r.Bytes)
		if r.Error {
			SetField(&p.Error, ToolFailed)
		}
		t.ring.Push(p)
	}
}

// put returns x to the pool holding no reference to the request and no large buffer.
func (t *Tap) put(x *exchange) {
	if x.queued { // the proxy panicked before response
		t.settle(x)
	}
	x.tools = nil
	x.w = recorder{}
	x.rd = bodyReader{}
	x.mem.Reset(nil)
	x.body, x.reply = keep(x.body), keep(x.reply)
	t.pool.Put(x)
}

// packet readies the exchange's packet for the next record, with what every packet of
// the exchange shares.
func (x *exchange) packet(k Kind, d Dir) *Packet {
	p := &x.pkt
	p.Reset()
	p.Kind, p.Dir, p.Turn = k, d, x.turn
	SetField(&p.Agent, x.agent)
	SetField(&p.Provider, x.route)
	SetField(&p.Session, x.session)
	return p
}

// addHeaders keeps h on p, secret values masked, sorted by name.
func addHeaders(p *Packet, h http.Header) {
	for k, vs := range h {
		for _, v := range vs {
			p.AddHeader(k, v)
		}
	}
	slices.SortStableFunc(p.Headers, func(a, b Header) int { return bytes.Compare(a.Name, b.Name) })
}

// nextTurn numbers the session's next exchange, from 1.
func (t *Tap) nextTurn(session []byte) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := t.turns[string(session)]; n != nil { // a lookup by string(bytes) copies nothing
		*n++
		return *n
	}
	if len(t.turns) >= maxSessions {
		clear(t.turns)
	}
	n := new(uint64)
	*n = 1
	t.turns[string(session)] = n
	return 1
}

// lastTurn is the session's last turn number, 0 before its first exchange.
func (t *Tap) lastTurn(session []byte) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := t.turns[string(session)]; n != nil {
		return *n
	}
	return 0
}

// routeLen is the length of the route name that starts path (after "/tap/"): its first
// segment, or its first two when the first is Local. A name with an empty segment is
// cut short, so it matches no route.
func routeLen(path string) int {
	n := strings.IndexByte(path, '/')
	if n < 0 {
		return len(path)
	}
	if n == 0 || path[:n] != Local {
		return n
	}
	rest := path[n+1:]
	m := strings.IndexByte(rest, '/')
	if m < 0 {
		m = len(rest)
	}
	if m == 0 {
		return n
	}
	return n + 1 + m
}

// formatOf is the wire format a provider path speaks, or 0.
func formatOf(path string) Format {
	switch {
	case strings.HasSuffix(path, "/messages"):
		return FormatAnthropic
	case strings.HasSuffix(path, "/responses"):
		return FormatResponses
	case strings.HasSuffix(path, "/chat/completions"):
		return FormatChat
	}
	return 0
}

// agentOf names the agent from its User-Agent: the known command-line agents by name,
// any other client by its product token.
func agentOf(ua string) string {
	switch {
	case strings.HasPrefix(ua, "claude-cli"):
		return "claude"
	case strings.HasPrefix(ua, "codex"): // codex_cli_rs, codex-tui
		return "codex"
	case len(ua) >= 4 && strings.EqualFold(ua[:4], "grok"):
		return "grok"
	case ua == "":
		return "unknown"
	}
	if i := strings.IndexAny(ua, "/ "); i > 0 {
		return ua[:i]
	}
	return ua
}

// sessionHeaders carry an agent's own session id, the first found wins.
var sessionHeaders = [...]string{"X-Claude-Code-Session-Id", "Session_id", "Session-Id", "X-Session-Id", "Conversation_id", "Conversation-Id"}

// sessionOf appends the agent's session id to dst, or its connection's address when it
// sends none. It is read before the headers are masked: a session id looks secret.
func sessionOf(dst []byte, req *http.Request) []byte {
	for _, k := range sessionHeaders {
		if vs := req.Header[k]; len(vs) > 0 && vs[0] != "" {
			return appendCut(dst, vs[0], maxField)
		}
	}
	return appendCut(dst, req.RemoteAddr, maxField)
}
