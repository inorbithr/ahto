package debug

import (
	"context"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/internal/paging"
)

// SetTap sets the agent tap whose traffic ListAgentTraffic and WatchAgentTraffic read.
// Nil, the default, means no tap runs.
func (s *Server) SetTap(t *agenttap.Tap) { s.tap.Store(t) }

const (
	trafficPage    = 200         // a list's page when it asks for none
	trafficMaxPage = 4096        // the most a list gives, the ring's default size
	trafficChunk   = 256         // packets read from the ring at a time
	summaryEvery   = time.Second // the most often a stream sends a summary
	summaryWindow  = 1024        // replies a stream's percentiles cover
	internMax      = 256         // longer values are not interned
	internCap      = 4096        // interned values kept before starting again
)

// ListAgentTraffic lists what the tap saw, newest first.
func (s *Server) ListAgentTraffic(_ context.Context, req *debugv1.ListAgentTrafficRequest) (*debugv1.ListAgentTrafficResponse, error) {
	if err := s.agentAllowed(); err != nil {
		return nil, err
	}
	t := s.tap.Load()
	if t == nil {
		return &debugv1.ListAgentTrafficResponse{}, nil
	}
	f, err := newTrafficFilter(req.GetFilter())
	if err != nil {
		return nil, err
	}
	size, err := paging.Size("page_size", req.GetPageSize(), trafficPage, trafficMaxPage)
	if err != nil {
		return nil, err
	}
	ring := t.Ring()
	last := ring.Last()
	resp := &debugv1.ListAgentTrafficResponse{NextSeq: last + 1, Routes: t.Routes(), Enabled: true, Addr: t.Addr()}
	if s.st.Load() != nil { // the store turns the agent's OTel events into packets
		s.mu.Lock()
		resp.OtlpAddress = s.ingest
		s.mu.Unlock()
	}
	hi := last
	if b := req.GetBeforeSeq(); b > 0 {
		hi = min(hi, b-1)
	}
	sc := scanPool.Get().(*trafficScan) //nolint:forcetypeassert // the pool holds only scans
	defer sc.put()
	var sl trafficSlab
	resp.Packets = make([]*debugv1.AgentPacket, 0, min(size, trafficChunk))
	var oldest uint64 // the oldest packet listed, once the page is full
	scanBack(ring, hi, sc, f.keep(), func(p *agenttap.Packet) bool {
		resp.ToolSets = sc.add(p, &sl, size-len(resp.Packets), &resp.Packets, resp.ToolSets)
		sc.stats.add(p)
		if len(resp.Packets) == size {
			oldest = p.Seq
			return false
		}
		return true
	})
	// A full page points back only when the ring still holds something older.
	if _, first, _ := ring.Since(1, nil); oldest > first {
		resp.OlderSeq = oldest
	}
	resp.Summary = new(debugv1.AgentTrafficSummary)
	sc.stats.summary(resp.Summary)
	return resp, nil
}

// scanBack visits the ring's packets from seq hi down, newest first, a chunk at a time,
// until visit says stop, the ring has nothing older, or the writer overtook the scan. With
// a keep, the ring copies only the packets keep passes, so visit sees only those, and a
// filtered list costs what it answers, not the whole ring.
func scanBack(ring *agenttap.Ring, hi uint64, sc *trafficScan, keep func(*agenttap.Packet) bool, visit func(p *agenttap.Packet) bool) {
	for hi >= 1 {
		lo := uint64(1)
		if hi > trafficChunk {
			lo = hi - trafficChunk + 1
		}
		var dropped uint64
		sc.buf, _, dropped = ring.SinceKept(lo, hi, sc.buf[:0], keep)
		for i := len(sc.buf) - 1; i >= 0; i-- {
			if p := &sc.buf[i]; p.Seq <= hi && !visit(p) {
				return
			}
		}
		if dropped > 0 || lo == 1 {
			return
		}
		hi = lo - 1
	}
}

// add converts p into a message from sl, appended to pkts, and gives sets with p's tool
// set appended when the scan had not met it; left is how many more the answer may take.
func (sc *trafficScan) add(p *agenttap.Packet, sl *trafficSlab, left int, pkts *[]*debugv1.AgentPacket, sets []*debugv1.AgentToolSet) []*debugv1.AgentToolSet {
	id, isNew := sc.conv.set(p.Tools)
	if isNew {
		sets = append(sets, sc.conv.toolSet(id, p.Tools))
	}
	m := sl.packet(len(p.Headers), left)
	sc.conv.packet(p, m, id)
	*pkts = append(*pkts, m)
	return sets
}

// trafficScan is what a list reads with: the chunk the ring copies into, whose buffers
// serve again, the converter and the sums. Lists share them through scanPool; the
// messages a list answers with are its own (trafficSlab), since gRPC sends them later.
type trafficScan struct {
	buf   []agenttap.Packet
	conv  *trafficConv
	stats *trafficStats
}

var scanPool = sync.Pool{New: func() any {
	return &trafficScan{buf: make([]agenttap.Packet, 0, trafficChunk), conv: newTrafficConv(), stats: newTrafficStats(trafficMaxPage)}
}}

// put returns sc to the pool, its tool-set numbers and sums started again.
func (sc *trafficScan) put() {
	clear(sc.conv.sets)
	sc.conv.next = 0
	sc.stats.reset()
	scanPool.Put(sc)
}

// trafficSlab hands out a list's messages from blocks, so a page costs a few
// allocations rather than several per packet.
type trafficSlab struct {
	pkts  []debugv1.AgentPacket
	times []timestamppb.Timestamp
	attrs []debugv1.Attribute
	ptrs  []*debugv1.Attribute
}

// packet is a fresh message with its time and room for headers; left is how many more
// the page may take, so a block is never much larger than the page. A header block
// guesses that the packets to come carry as many headers as this one.
func (sl *trafficSlab) packet(headers, left int) *debugv1.AgentPacket {
	n := min(left, trafficChunk)
	m := &take(&sl.pkts, 1, n)[0]
	m.Time = &take(&sl.times, 1, n)[0]
	if headers > 0 {
		hs, as := take(&sl.ptrs, headers, n*headers), take(&sl.attrs, headers, n*headers)
		for i := range hs {
			hs[i] = &as[i]
		}
		m.Headers = hs[:0] // trafficConv.headers fills the attributes it finds past len
	}
	return m
}

// take gives n zero elements from block, starting a new block of max(n, size) when it
// has too few left.
func take[T any](block *[]T, n, size int) []T {
	if cap(*block)-len(*block) < n {
		*block = make([]T, 0, max(n, size))
	}
	i := len(*block)
	*block = (*block)[:i+n]
	return (*block)[i : i+n : i+n]
}

// WatchAgentTraffic streams what the tap sees, oldest first, until the client leaves.
func (s *Server) WatchAgentTraffic(req *debugv1.WatchAgentTrafficRequest, stream grpc.ServerStreamingServer[debugv1.WatchAgentTrafficResponse]) error {
	if err := s.agentAllowed(); err != nil {
		return err
	}
	t := s.tap.Load()
	if t == nil {
		return status.Error(codes.FailedPrecondition, "the agent tap is off on this gateway")
	}
	f, err := newTrafficFilter(req.GetFilter())
	if err != nil {
		return err
	}
	ring := t.Ring()
	from := req.GetFromSeq()
	if from == 0 {
		from = ring.Last() + 1
	}
	return newTrafficWatch(stream, f).run(ring, from)
}

// trafficWatch is one stream: its messages are built once and refilled for every frame,
// which gRPC marshals inside Send, so a packet costs no allocation once warm.
type trafficWatch struct {
	stream  grpc.ServerStreamingServer[debugv1.WatchAgentTrafficResponse]
	f       trafficFilter
	conv    *trafficConv
	stats   *trafficStats
	resp    *debugv1.WatchAgentTrafficResponse
	pkt     *debugv1.WatchAgentTrafficResponse_Packet
	sum     *debugv1.WatchAgentTrafficResponse_Summary
	dropped uint64 // missed since the last frame sent
	dirty   bool   // a reply or tool call came since the last summary
	lastSum time.Time
}

func newTrafficWatch(stream grpc.ServerStreamingServer[debugv1.WatchAgentTrafficResponse], f trafficFilter) *trafficWatch {
	return &trafficWatch{
		stream: stream, f: f, conv: newTrafficConv(), stats: newTrafficStats(summaryWindow),
		resp: new(debugv1.WatchAgentTrafficResponse),
		pkt:  &debugv1.WatchAgentTrafficResponse_Packet{Packet: new(debugv1.AgentPacket)},
		sum:  &debugv1.WatchAgentTrafficResponse_Summary{Summary: new(debugv1.AgentTrafficSummary)},
	}
}

// run sends from from on, waking when the ring has more or a summary is due.
func (w *trafficWatch) run(ring *agenttap.Ring, from uint64) error {
	ctx := w.stream.Context()
	buf := make([]agenttap.Packet, 0, trafficChunk)
	timer := time.NewTimer(summaryEvery)
	timer.Stop()
	defer timer.Stop()
	for {
		c := ring.C() // before Since, so a push after it still wakes us
		var dropped uint64
		buf, from, dropped = ring.Since(from, buf[:0])
		w.dropped += dropped
		for i := range buf {
			if err := w.packet(&buf[i]); err != nil {
				return err
			}
		}
		if w.dropped > 0 { // missed packets, and nothing after them passed the filter
			w.resp.Frame = nil
			if err := w.send(); err != nil {
				return err
			}
		}
		now := time.Now()
		if w.dirty && now.Sub(w.lastSum) >= summaryEvery {
			if err := w.summary(now); err != nil {
				return err
			}
		}
		if len(buf) == cap(buf) {
			continue
		}
		var due <-chan time.Time
		if w.dirty {
			timer.Reset(summaryEvery - now.Sub(w.lastSum))
			due = timer.C
		}
		select {
		case <-c:
		case <-due:
		case <-ctx.Done():
			return nil
		}
	}
}

// packet sends p when it passes the filter, after its tool set when that is new.
func (w *trafficWatch) packet(p *agenttap.Packet) error {
	if !w.f.pass(p) {
		return nil
	}
	id, isNew := w.conv.set(p.Tools)
	if isNew {
		w.resp.Frame = &debugv1.WatchAgentTrafficResponse_ToolSet{ToolSet: w.conv.toolSet(id, p.Tools)}
		if err := w.send(); err != nil {
			return err
		}
	}
	w.conv.packet(p, w.pkt.Packet, id)
	w.resp.Frame = w.pkt
	if err := w.send(); err != nil {
		return err
	}
	if w.stats.add(p) {
		w.dirty = true
	}
	return nil
}

func (w *trafficWatch) summary(now time.Time) error {
	w.stats.summary(w.sum.Summary)
	w.resp.Frame = w.sum
	w.dirty, w.lastSum = false, now
	return w.send()
}

// send sends the frame in resp with what was missed before it.
func (w *trafficWatch) send() error {
	w.resp.Dropped = w.dropped
	if err := w.stream.Send(w.resp); err != nil {
		return err
	}
	w.dropped = 0
	return nil
}

// trafficFilter is an AgentTrafficFilter ready to match: every field set must match.
type trafficFilter struct {
	agent, session, name string
	route                string // the packet's provider; empty passes every route
	kinds                uint16 // bit k set: kind k passes; 0 passes every kind
}

func newTrafficFilter(f *debugv1.AgentTrafficFilter) (trafficFilter, error) {
	tf := trafficFilter{agent: f.GetAgent(), session: f.GetSession(), name: f.GetName()}
	for _, k := range f.GetKinds() {
		kind := agenttap.ParseKind(k)
		if kind == 0 {
			return tf, status.Errorf(codes.InvalidArgument, "unknown packet kind %q", k)
		}
		tf.kinds |= 1 << kind
	}
	return tf, nil
}

// keep is pass for the ring to run before it copies, nil when f passes every packet.
func (f *trafficFilter) keep() func(*agenttap.Packet) bool {
	if *f == (trafficFilter{}) {
		return nil
	}
	return f.pass
}

func (f *trafficFilter) pass(p *agenttap.Packet) bool {
	return (f.kinds == 0 || f.kinds&(1<<p.Kind) != 0) &&
		(f.agent == "" || string(p.Agent) == f.agent) &&
		(f.session == "" || string(p.Session) == f.session) &&
		(f.name == "" || string(p.Name) == f.name) &&
		(f.route == "" || p.OnRoute() && string(p.Provider) == f.route)
}

// trafficConv turns packets into messages. It interns short strings, which repeat from
// packet to packet (agents, models, header names), and numbers tool sets from 1 in the
// order it first meets them, never reusing a number.
type trafficConv struct {
	strs map[string]string
	sets map[*agenttap.ToolSet]int32
	next int32
}

func newTrafficConv() *trafficConv {
	return &trafficConv{strs: make(map[string]string), sets: make(map[*agenttap.ToolSet]int32)}
}

func (c *trafficConv) str(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if len(b) > internMax {
		return string(b)
	}
	if s, ok := c.strs[string(b)]; ok {
		return s
	}
	if len(c.strs) >= internCap {
		clear(c.strs)
	}
	s := string(b)
	c.strs[s] = s
	return s
}

// set is ts's number, and whether this is the first time it was asked; 0 for no tools.
func (c *trafficConv) set(ts *agenttap.ToolSet) (id int32, isNew bool) {
	if ts == nil {
		return 0, false
	}
	if id, ok := c.sets[ts]; ok {
		return id, false
	}
	if len(c.sets) >= internCap {
		clear(c.sets)
	}
	c.next++
	c.sets[ts] = c.next
	return c.next, true
}

func (c *trafficConv) toolSet(id int32, ts *agenttap.ToolSet) *debugv1.AgentToolSet {
	out := &debugv1.AgentToolSet{Id: id, Bytes: int64(ts.Bytes), Tools: make([]*debugv1.AgentTool, len(ts.Tools))}
	for i := range ts.Tools {
		t := &ts.Tools[i]
		out.Tools[i] = &debugv1.AgentTool{Name: c.str(t.Name), McpServer: c.str(t.Server), Bytes: int64(t.Bytes)}
	}
	return out
}

// packet fills out from p, reusing out's time and headers.
func (c *trafficConv) packet(p *agenttap.Packet, out *debugv1.AgentPacket, toolSet int32) {
	if out.Time == nil {
		out.Time = new(timestamppb.Timestamp)
	}
	out.Time.Seconds, out.Time.Nanos = p.Time.Unix(), int32(p.Time.Nanosecond()) //nolint:gosec // nanoseconds within a second fit an int32
	out.Seq, out.Kind, out.Dir = p.Seq, p.Kind.String(), p.Dir.String()
	out.Agent, out.Provider, out.Session, out.Turn = c.str(p.Agent), c.str(p.Provider), c.str(p.Session), p.Turn
	out.Model, out.Name, out.McpServer, out.Error = c.str(p.Model), c.str(p.Name), c.str(p.Server), c.str(p.Error)
	out.CallId = c.str(p.CallID)
	out.Status = int32(p.Status) //nolint:gosec // an HTTP status fits an int32
	out.InputTokens, out.OutputTokens = p.InputTokens, p.OutputTokens
	out.CacheReadTokens, out.CacheWriteTokens = p.CacheReadTokens, p.CacheWriteTokens
	out.LatencyUs, out.TtftUs, out.Bytes = p.Latency.Microseconds(), p.TTFT.Microseconds(), p.Bytes
	out.ToolSet, out.SystemBytes, out.MessageBytes = toolSet, p.SystemBytes, p.MessageBytes
	out.Headers = c.headers(out.Headers, p.Headers)
	out.Body, out.BodyCut = "", p.BodyCut
	if len(p.Body) > 0 {
		out.Body = string(p.Body)
	}
}

// headers fills dst from hs, reusing the attributes dst held before.
func (c *trafficConv) headers(dst []*debugv1.Attribute, hs []agenttap.Header) []*debugv1.Attribute {
	dst = dst[:0]
	for i := range hs {
		var a *debugv1.Attribute
		if n := len(dst); n < cap(dst) && dst[:n+1][n] != nil {
			dst = dst[:n+1]
			a = dst[n]
		} else {
			a = new(debugv1.Attribute)
			dst = append(dst, a)
		}
		a.Key, a.Value = c.str(hs[i].Name), c.str(hs[i].Value)
	}
	return dst
}

// window keeps the last cap(d) durations added.
type window struct {
	d []time.Duration
	n int
}

func (w *window) add(x time.Duration) {
	if len(w.d) < cap(w.d) {
		w.d = append(w.d, x)
	} else {
		w.d[w.n%cap(w.d)] = x
	}
	w.n++
}

// trafficStats sums the replies and tool calls it is given, and keeps the latest
// latencies and times to first token for their percentiles.
type trafficStats struct {
	replies, errors, in, out, cacheRead, cacheWrite, tools int64
	lat, ttft                                              window
	scratch                                                []time.Duration
}

func newTrafficStats(n int) *trafficStats {
	return &trafficStats{
		lat:     window{d: make([]time.Duration, 0, n)},
		ttft:    window{d: make([]time.Duration, 0, n)},
		scratch: make([]time.Duration, 0, n),
	}
}

// reset starts the sums again, keeping the buffers.
func (s *trafficStats) reset() {
	*s = trafficStats{lat: window{d: s.lat.d[:0]}, ttft: window{d: s.ttft.d[:0]}, scratch: s.scratch[:0]}
}

// add counts p and reports whether it changed the summary.
func (s *trafficStats) add(p *agenttap.Packet) bool {
	switch p.Kind {
	case agenttap.KindToolCall, agenttap.KindMCPCall, agenttap.KindSkillLoad:
		if p.Reported() {
			return false // the agent's own report of a skill load, maybe one counted already
		}
		s.tools++
	case agenttap.KindModelResponse:
		s.replies++
		if len(p.Error) > 0 || p.Status >= 400 {
			s.errors++
		}
		s.in += p.InputTokens
		s.out += p.OutputTokens
		s.cacheRead += p.CacheReadTokens
		s.cacheWrite += p.CacheWriteTokens
		if p.Latency > 0 {
			s.lat.add(p.Latency)
		}
		if p.TTFT > 0 {
			s.ttft.add(p.TTFT)
		}
	default:
		return false
	}
	return true
}

func (s *trafficStats) summary(out *debugv1.AgentTrafficSummary) {
	out.Replies, out.Errors, out.ToolCalls = s.replies, s.errors, s.tools
	out.InputTokens, out.OutputTokens = s.in, s.out
	out.CacheReadTokens, out.CacheWriteTokens = s.cacheRead, s.cacheWrite
	out.LatencyP50Us, out.LatencyP95Us, out.LatencyP99Us = s.percentiles(s.lat.d)
	out.TtftP50Us, out.TtftP95Us, out.TtftP99Us = s.percentiles(s.ttft.d)
}

// percentiles sorts a copy of d, so the window keeps its order.
func (s *trafficStats) percentiles(d []time.Duration) (p50, p95, p99 int64) {
	s.scratch = append(s.scratch[:0], d...)
	a, b, c := agenttap.Percentiles(s.scratch)
	return a.Microseconds(), b.Microseconds(), c.Microseconds()
}
