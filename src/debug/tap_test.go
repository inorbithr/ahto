package debug

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/internal/jsonmask"
	"github.com/inorbithr/ahto/src/internal/racetest"
)

// trafficStream is a WatchAgentTraffic stream that hands each frame to send.
type trafficStream struct {
	grpc.ServerStream
	ctx  context.Context
	send func(*debugv1.WatchAgentTrafficResponse) error
}

func (f *trafficStream) Context() context.Context { return f.ctx }

func (f *trafficStream) Send(m *debugv1.WatchAgentTrafficResponse) error { return f.send(m) }

// newTapServer is a debug server reading a tap over a ring of n packets.
func newTapServer(t testing.TB, n int) (*Server, *agenttap.Ring) {
	t.Helper()
	ring := agenttap.NewRing(n)
	tap, err := agenttap.NewTap(t.Context(), ring, nil, agenttap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tap.Close)
	s := NewServer(nil, nil, nil)
	s.SetTap(tap)
	return s, ring
}

// push records one packet of kind from agent, changed by mod when it is not nil.
func push(ring *agenttap.Ring, kind agenttap.Kind, agent string, mod func(*agenttap.Packet)) uint64 {
	p := &agenttap.Packet{Time: time.Unix(1, 0), Kind: kind, Dir: agenttap.DirIn}
	agenttap.SetField(&p.Agent, agent)
	if mod != nil {
		mod(p)
	}
	return ring.Push(p)
}

func pushN(ring *agenttap.Ring, n int) {
	for range n {
		push(ring, agenttap.KindModelRequest, "claude", nil)
	}
}

func seqs(ps []*debugv1.AgentPacket) []uint64 {
	out := make([]uint64, len(ps))
	for i, p := range ps {
		out[i] = p.GetSeq()
	}
	return out
}

func list(t *testing.T, s *Server, req *debugv1.ListAgentTrafficRequest) *debugv1.ListAgentTrafficResponse {
	t.Helper()
	resp, err := s.ListAgentTraffic(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// watch runs WatchAgentTraffic until stop, which returns what it returned.
func watch(t *testing.T, s *Server, req *debugv1.WatchAgentTrafficRequest) (frames <-chan *debugv1.WatchAgentTrafficResponse, stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ch := make(chan *debugv1.WatchAgentTrafficResponse, 64)
	errc := make(chan error, 1)
	stream := &trafficStream{ctx: ctx, send: func(m *debugv1.WatchAgentTrafficResponse) error {
		select {
		case ch <- proto.CloneOf(m):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	go func() { errc <- s.WatchAgentTraffic(req, stream) }()
	return ch, func() error {
		cancel()
		// The client leaving ends the stream cleanly, whether run saw it waiting or in Send.
		if err := <-errc; !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	}
}

func next(t *testing.T, ch <-chan *debugv1.WatchAgentTrafficResponse) *debugv1.WatchAgentTrafficResponse {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no frame within 5s")
		return nil
	}
}

func TestAgentTrafficOffAndGated(t *testing.T) {
	ctx := t.Context()
	off := NewServer(nil, nil, nil)
	resp, err := off.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{})
	if err != nil || resp.GetEnabled() || len(resp.GetPackets()) != 0 {
		t.Fatalf("no tap: list = %v, %v; want empty and not enabled", resp, err)
	}
	stream := &trafficStream{ctx: ctx, send: func(*debugv1.WatchAgentTrafficResponse) error { return nil }}
	if err := off.WatchAgentTraffic(&debugv1.WatchAgentTrafficRequest{}, stream); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("no tap: watch = %v, want FailedPrecondition", err)
	}

	for name, gate := range map[string]func(*Server){"public": func(s *Server) { s.SetPublic(true) }, "remote": func(s *Server) { s.AllowRemote(true) }} {
		s, ring := newTapServer(t, 8)
		pushN(ring, 2)
		gate(s)
		if _, err := s.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: list = %v, want PermissionDenied", name, err)
		}
		if err := s.WatchAgentTraffic(&debugv1.WatchAgentTrafficRequest{FromSeq: 1}, stream); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: watch = %v, want PermissionDenied", name, err)
		}
	}

	s, _ := newTapServer(t, 8)
	if _, err := s.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{PageSize: -1}); status.Code(err) != codes.InvalidArgument || status.Convert(err).Message() != "page_size -1 is not 0 or more" {
		t.Errorf("negative page: %v, want the shared InvalidArgument", err)
	}
	bad := &debugv1.AgentTrafficFilter{Kinds: []string{"nope"}}
	if _, err := s.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{Filter: bad}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("bad kind: list = %v, want InvalidArgument", err)
	}
	if err := s.WatchAgentTraffic(&debugv1.WatchAgentTrafficRequest{Filter: bad}, stream); status.Code(err) != codes.InvalidArgument {
		t.Errorf("bad kind: watch = %v, want InvalidArgument", err)
	}

	// The list says where the tap listens once it does.
	tap, err := agenttap.NewTap(ctx, agenttap.NewRing(8), nil, agenttap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer tap.Close()
	s.SetTap(tap)
	if resp, err := s.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{}); err != nil || resp.GetAddr() != "" {
		t.Errorf("before Listen: addr %q, %v; want none", resp.GetAddr(), err)
	}
	addr, err := tap.Listen(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := s.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{}); err != nil || resp.GetAddr() != addr {
		t.Errorf("after Listen: addr %q, %v; want %q", resp.GetAddr(), err, addr)
	}
}

// A list asking for no size gets trafficPage, one asking for too much gets trafficMaxPage.
func TestListAgentTrafficPageSize(t *testing.T) {
	s, ring := newTapServer(t, trafficMaxPage+10)
	pushN(ring, trafficMaxPage+10)
	for _, tc := range []struct {
		size int32
		want int
	}{{0, trafficPage}, {3, 3}, {trafficMaxPage + 5, trafficMaxPage}, {1 << 30, trafficMaxPage}} {
		if got := len(list(t, s, &debugv1.ListAgentTrafficRequest{PageSize: tc.size}).GetPackets()); got != tc.want {
			t.Errorf("page_size %d: %d packets, want %d", tc.size, got, tc.want)
		}
	}
}

func TestListAgentTrafficPages(t *testing.T) {
	s, ring := newTapServer(t, 16)
	pushN(ring, 10)
	for _, tc := range []struct {
		before      uint64
		want        []uint64
		older, next uint64
	}{
		{0, []uint64{10, 9, 8, 7}, 7, 11},
		{7, []uint64{6, 5, 4, 3}, 3, 11},
		{3, []uint64{2, 1}, 0, 11},
	} {
		resp := list(t, s, &debugv1.ListAgentTrafficRequest{PageSize: 4, BeforeSeq: tc.before})
		if got := seqs(resp.GetPackets()); !slices.Equal(got, tc.want) || resp.GetOlderSeq() != tc.older || resp.GetNextSeq() != tc.next || !resp.GetEnabled() {
			t.Errorf("before %d: seqs %v older %d next %d enabled %v; want %v older %d next %d", tc.before, got, resp.GetOlderSeq(), resp.GetNextSeq(), resp.GetEnabled(), tc.want, tc.older, tc.next)
		}
	}

	// A ring that has wrapped points back only to what it still holds.
	s, ring = newTapServer(t, 4)
	pushN(ring, 10)
	if resp := list(t, s, &debugv1.ListAgentTrafficRequest{PageSize: 4}); !slices.Equal(seqs(resp.GetPackets()), []uint64{10, 9, 8, 7}) || resp.GetOlderSeq() != 0 {
		t.Errorf("wrapped, page 4: %v older %d; want [10 9 8 7] older 0", seqs(resp.GetPackets()), resp.GetOlderSeq())
	}
	if resp := list(t, s, &debugv1.ListAgentTrafficRequest{PageSize: 2}); !slices.Equal(seqs(resp.GetPackets()), []uint64{10, 9}) || resp.GetOlderSeq() != 9 {
		t.Errorf("wrapped, page 2: %v older %d; want [10 9] older 9", seqs(resp.GetPackets()), resp.GetOlderSeq())
	}
}

func TestListAgentTrafficFilterAcrossChunks(t *testing.T) {
	const n = 600 // more than two chunks, so the scan reads back past the first
	s, ring := newTapServer(t, n)
	for i := 1; i <= n; i++ {
		if i == 1 || i == n {
			push(ring, agenttap.KindToolCall, "codex", nil)
			continue
		}
		push(ring, agenttap.KindModelRequest, "claude", nil)
	}
	for _, tc := range []struct {
		name  string
		req   *debugv1.ListAgentTrafficRequest
		want  []uint64
		older uint64
	}{
		{"agent", &debugv1.ListAgentTrafficRequest{Filter: &debugv1.AgentTrafficFilter{Agent: "codex"}}, []uint64{600, 1}, 0},
		{"kind", &debugv1.ListAgentTrafficRequest{Filter: &debugv1.AgentTrafficFilter{Kinds: []string{"tool_call"}}}, []uint64{600, 1}, 0},
		{"kind page", &debugv1.ListAgentTrafficRequest{PageSize: 3, Filter: &debugv1.AgentTrafficFilter{Kinds: []string{"model_request"}}}, []uint64{599, 598, 597}, 597},
		{"before", &debugv1.ListAgentTrafficRequest{BeforeSeq: 600, Filter: &debugv1.AgentTrafficFilter{Agent: "codex"}}, []uint64{1}, 0},
	} {
		resp := list(t, s, tc.req)
		if got := seqs(resp.GetPackets()); !slices.Equal(got, tc.want) || resp.GetOlderSeq() != tc.older {
			t.Errorf("%s: %v older %d; want %v older %d", tc.name, got, resp.GetOlderSeq(), tc.want, tc.older)
		}
	}
}

func TestListAgentTrafficToolSetsAndFields(t *testing.T) {
	s, ring := newTapServer(t, 16)
	ts1 := &agenttap.ToolSet{Bytes: 300, Tools: []agenttap.ToolDef{{Name: []byte("Read"), Bytes: 100}, {Name: []byte("search"), Server: []byte("ahto"), Bytes: 200}}}
	ts2 := &agenttap.ToolSet{Bytes: 50, Tools: []agenttap.ToolDef{{Name: []byte("Bash"), Bytes: 50}}}
	for _, ts := range []*agenttap.ToolSet{ts1, ts2, ts1} {
		push(ring, agenttap.KindModelResponse, "claude", func(p *agenttap.Packet) { p.Tools = ts })
	}
	push(ring, agenttap.KindModelResponse, "claude", func(p *agenttap.Packet) {
		p.Time = time.Unix(7, 5000)
		p.Dir = agenttap.DirOut
		agenttap.SetField(&p.Model, "m-1")
		agenttap.SetField(&p.Session, "s-1")
		agenttap.SetField(&p.CallID, "toolu_1")
		p.Turn, p.Status, p.Latency, p.TTFT = 3, 200, 1500*time.Microsecond, 250*time.Microsecond
		p.AddHeader("Authorization", "Bearer sk-secret-value")
		p.AddHeader("Content-Type", "application/json")
	})

	resp := list(t, s, &debugv1.ListAgentTrafficRequest{})
	got := make([]int32, 0, 4)
	for _, p := range resp.GetPackets() {
		got = append(got, p.GetToolSet())
	}
	if !slices.Equal(got, []int32{0, 1, 2, 1}) {
		t.Fatalf("tool set ids newest first = %v, want [0 1 2 1]", got)
	}
	sets := resp.GetToolSets()
	if len(sets) != 2 || sets[0].GetId() != 1 || sets[1].GetId() != 2 {
		t.Fatalf("tool sets = %v, want ids 1 and 2", sets)
	}
	if one := sets[0]; one.GetBytes() != 300 || len(one.GetTools()) != 2 || one.GetTools()[1].GetName() != "search" || one.GetTools()[1].GetMcpServer() != "ahto" || one.GetTools()[1].GetBytes() != 200 {
		t.Errorf("tool set 1 = %v, want ts1 (the newest packet's set comes first)", one)
	}
	if two := sets[1]; two.GetBytes() != 50 || two.GetTools()[0].GetName() != "Bash" {
		t.Errorf("tool set 2 = %v, want ts2", two)
	}

	p := resp.GetPackets()[0]
	if p.GetKind() != "model_response" || p.GetDir() != "out" || p.GetAgent() != "claude" || p.GetModel() != "m-1" || p.GetSession() != "s-1" || p.GetCallId() != "toolu_1" ||
		p.GetTurn() != 3 || p.GetStatus() != 200 || p.GetLatencyUs() != 1500 || p.GetTtftUs() != 250 || !p.GetTime().AsTime().Equal(time.Unix(7, 5000)) {
		t.Errorf("packet fields = %v", p)
	}
	hs := p.GetHeaders()
	if len(hs) != 2 || hs[0].GetKey() != "Authorization" || hs[0].GetValue() != "Bearer "+jsonmask.Masked || hs[1].GetValue() != "application/json" {
		t.Errorf("headers = %v, want the scheme kept and the secret masked", hs)
	}
	if strings.Contains(prototext.Format(resp), "sk-secret") {
		t.Error("the secret reached the response")
	}
}

func TestListAgentTrafficSummary(t *testing.T) {
	s, ring := newTapServer(t, 32)
	lat := []time.Duration{40 * time.Millisecond, 10 * time.Millisecond, 30 * time.Millisecond, 20 * time.Millisecond}
	for i, d := range lat {
		push(ring, agenttap.KindModelResponse, "claude", func(p *agenttap.Packet) {
			p.Latency, p.TTFT, p.InputTokens, p.OutputTokens, p.Status = d, d/10, 100, 10, 200
			switch i {
			case 1:
				p.Status = 500
			case 2:
				agenttap.SetField(&p.Error, "overloaded")
			}
		})
	}
	push(ring, agenttap.KindToolCall, "claude", nil)
	push(ring, agenttap.KindToolCall, "claude", nil)
	push(ring, agenttap.KindMCPCall, "claude", nil)
	push(ring, agenttap.KindModelRequest, "claude", nil)

	sum := list(t, s, &debugv1.ListAgentTrafficRequest{}).GetSummary()
	p50, p95, p99 := agenttap.Percentiles(slices.Clone(lat))
	if sum.GetReplies() != 4 || sum.GetErrors() != 2 || sum.GetToolCalls() != 3 || sum.GetInputTokens() != 400 || sum.GetOutputTokens() != 40 ||
		sum.GetLatencyP50Us() != p50.Microseconds() || sum.GetLatencyP95Us() != p95.Microseconds() || sum.GetLatencyP99Us() != p99.Microseconds() ||
		sum.GetTtftP99Us() != (p99/10).Microseconds() {
		t.Errorf("summary = %v; want 4 replies, 2 errors, 3 tool calls, latency %v/%v/%v", sum, p50, p95, p99)
	}
}

func TestWatchAgentTraffic(t *testing.T) {
	s, ring := newTapServer(t, 16)
	pushN(ring, 3)
	frames, stop := watch(t, s, &debugv1.WatchAgentTrafficRequest{FromSeq: 2})
	for _, want := range []uint64{2, 3} {
		if m := next(t, frames); m.GetPacket().GetSeq() != want || m.GetDropped() != 0 {
			t.Fatalf("frame = %v, want packet %d", m, want)
		}
	}

	// A reply with tools: its set once, then the packet, then a summary at once.
	ts := &agenttap.ToolSet{Bytes: 10, Tools: []agenttap.ToolDef{{Name: []byte("Read"), Bytes: 10}}}
	reply := func(p *agenttap.Packet) { p.Tools, p.Latency = ts, time.Millisecond }
	push(ring, agenttap.KindModelResponse, "claude", reply)
	if m := next(t, frames); m.GetToolSet().GetId() != 1 || m.GetToolSet().GetTools()[0].GetName() != "Read" {
		t.Fatalf("frame = %v, want tool set 1", m)
	}
	if m := next(t, frames); m.GetPacket().GetSeq() != 4 || m.GetPacket().GetToolSet() != 1 {
		t.Fatalf("frame = %v, want packet 4 with tool set 1", m)
	}
	if m := next(t, frames); m.GetSummary().GetReplies() != 1 || m.GetSummary().GetLatencyP50Us() != 1000 {
		t.Fatalf("frame = %v, want a summary of one reply", m)
	}

	// The same set again: no set frame, and the summary waits for its second.
	start := time.Now()
	push(ring, agenttap.KindModelResponse, "claude", reply)
	if m := next(t, frames); m.GetPacket().GetSeq() != 5 || m.GetPacket().GetToolSet() != 1 {
		t.Fatalf("frame = %v, want packet 5 with tool set 1", m)
	}
	if m := next(t, frames); m.GetSummary().GetReplies() != 2 {
		t.Fatalf("frame = %v, want a summary of two replies", m)
	}
	if d := time.Since(start); d < summaryEvery/2 {
		t.Errorf("second summary after %v, want about %v", d, summaryEvery)
	}
	if err := stop(); err != nil {
		t.Fatalf("stop = %v, want nil", err)
	}
}

func TestWatchAgentTrafficDropped(t *testing.T) {
	s, ring := newTapServer(t, 4)
	pushN(ring, 10) // the ring holds 7..10

	frames, stop := watch(t, s, &debugv1.WatchAgentTrafficRequest{FromSeq: 1})
	if m := next(t, frames); m.GetPacket().GetSeq() != 7 || m.GetDropped() != 6 {
		t.Fatalf("first frame = %v, want packet 7 with 6 dropped", m)
	}
	if m := next(t, frames); m.GetPacket().GetSeq() != 8 || m.GetDropped() != 0 {
		t.Fatalf("second frame = %v, want packet 8 with none dropped", m)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	// Nothing passes: the loss is still told, in a frame of its own.
	frames, stop = watch(t, s, &debugv1.WatchAgentTrafficRequest{FromSeq: 1, Filter: &debugv1.AgentTrafficFilter{Name: "none"}})
	if m := next(t, frames); m.GetFrame() != nil || m.GetDropped() != 6 {
		t.Fatalf("frame = %v, want only 6 dropped", m)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestWatchAgentTrafficFromNowAndSendError(t *testing.T) {
	s, ring := newTapServer(t, 16)
	pushN(ring, 3)
	frames, stop := watch(t, s, &debugv1.WatchAgentTrafficRequest{})
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var m *debugv1.WatchAgentTrafficResponse
	for m == nil {
		select {
		case m = <-frames:
		case <-tick.C:
			pushN(ring, 1)
		case <-time.After(5 * time.Second):
			t.Fatal("no frame from now on")
		}
	}
	if m.GetPacket().GetSeq() <= 3 {
		t.Errorf("from now: first frame %v, want a packet after 3", m)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	boom := errors.New("boom")
	stream := &trafficStream{ctx: t.Context(), send: func(*debugv1.WatchAgentTrafficResponse) error { return boom }}
	if err := s.WatchAgentTraffic(&debugv1.WatchAgentTrafficRequest{FromSeq: 1}, stream); !errors.Is(err, boom) {
		t.Errorf("send error: %v, want boom", err)
	}
}

// replyPacket is a reply as the tap records one: headers, tokens and a tool set.
// benchTools is shared by every replyPacket, as a tap shares one tool set across the
// turns that offered the same tools.
var benchTools = &agenttap.ToolSet{Bytes: 64, Tools: []agenttap.ToolDef{{Name: []byte("Read"), Bytes: 64}}}

func replyPacket(seq uint64) *agenttap.Packet {
	p := &agenttap.Packet{Seq: seq, Time: time.Unix(1, 0), Kind: agenttap.KindModelResponse, Dir: agenttap.DirIn,
		Status: 200, InputTokens: 1200, OutputTokens: 80, Latency: 900 * time.Millisecond, TTFT: 120 * time.Millisecond,
		Tools: benchTools}
	agenttap.SetField(&p.Agent, "claude")
	agenttap.SetField(&p.Provider, "claude")
	agenttap.SetField(&p.Session, "0b8e5c1a-session")
	agenttap.SetField(&p.Model, "model-x")
	p.AddHeader("Authorization", "Bearer x")
	p.AddHeader("Content-Type", "application/json")
	return p
}

func TestWatchAgentTrafficPacketNoAllocs(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	w := newTrafficWatch(&trafficStream{ctx: t.Context(), send: func(*debugv1.WatchAgentTrafficResponse) error { return nil }}, trafficFilter{})
	p := replyPacket(1)
	if err := w.packet(p); err != nil { // warm: the tool set's frame and the interned strings
		t.Fatal(err)
	}
	if n := testing.AllocsPerRun(100, func() {
		p.Seq++
		_ = w.packet(p)
	}); n != 0 {
		t.Errorf("a packet frame allocates %v times, want 0", n)
	}
	if n := testing.AllocsPerRun(100, func() { _ = w.summary(time.Now()) }); n != 0 {
		t.Errorf("a summary frame allocates %v times, want 0", n)
	}
}

// BenchmarkWatchAgentTrafficPacket is one packet from the ring to wire bytes, as gRPC
// would marshal it inside Send.
func BenchmarkWatchAgentTrafficPacket(b *testing.B) {
	buf := make([]byte, 0, 1024)
	w := newTrafficWatch(&trafficStream{ctx: b.Context(), send: func(m *debugv1.WatchAgentTrafficResponse) error {
		var err error
		buf, err = proto.MarshalOptions{}.MarshalAppend(buf[:0], m)
		return err
	}}, trafficFilter{})
	p := replyPacket(1)
	b.ReportAllocs()
	for b.Loop() {
		p.Seq++
		if err := w.packet(p); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkListAgentTraffic is the default page from a full default ring.
// TestListAgentTrafficAllocs holds a page's allocations to a few blocks, however many
// packets it holds: the scan state is pooled and the messages come from slabs.
func TestListAgentTrafficAllocs(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	s, ring := newTapServer(t, trafficMaxPage)
	for i := range trafficMaxPage {
		ring.Push(replyPacket(uint64(i))) //nolint:gosec // i is below trafficMaxPage
	}
	req := &debugv1.ListAgentTrafficRequest{}
	n := testing.AllocsPerRun(20, func() {
		if _, err := s.ListAgentTraffic(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	})
	if n > 32 {
		t.Errorf("a page of %d allocates %v times, want at most 32", trafficPage, n)
	}
}

func BenchmarkListAgentTraffic(b *testing.B) {
	s, ring := newTapServer(b, trafficMaxPage)
	for i := range trafficMaxPage {
		ring.Push(replyPacket(uint64(i))) //nolint:gosec // i is below trafficMaxPage
	}
	req := &debugv1.ListAgentTrafficRequest{}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.ListAgentTraffic(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkListAgentTrafficFiltered lists one session's packets from a full ring of 100
// sessions, the way `ahto agent tap --session` and the CLI's run summary ask: the answer is
// 1% of the ring.
func BenchmarkListAgentTrafficFiltered(b *testing.B) {
	s, ring := newTapServer(b, trafficMaxPage)
	for i := range trafficMaxPage {
		p := replyPacket(uint64(i)) //nolint:gosec // i is below trafficMaxPage
		agenttap.SetField(&p.Session, fmt.Sprintf("session-%02d", i%100))
		ring.Push(p)
	}
	req := &debugv1.ListAgentTrafficRequest{Filter: &debugv1.AgentTrafficFilter{Session: "session-07"}}
	b.ReportAllocs()
	for b.Loop() {
		out, err := s.ListAgentTraffic(b.Context(), req)
		if err != nil {
			b.Fatal(err)
		}
		if len(out.GetPackets()) != 41 {
			b.Fatalf("listed %d packets, want 41", len(out.GetPackets()))
		}
	}
}

// mixedRing is a ring of 64 that has wrapped (200 packets pushed), with agents, sessions,
// kinds, names and providers mixed so every filter keeps some packets and drops others.
func mixedRing(t *testing.T) (*Server, *agenttap.Ring) {
	t.Helper()
	s, ring := newTapServer(t, 64)
	for i := range 200 {
		push(ring, agenttap.Kind(1+i%8), []string{"claude", "codex"}[i%2], func(p *agenttap.Packet) {
			agenttap.SetField(&p.Session, fmt.Sprintf("s%d", i%5))
			agenttap.SetField(&p.Name, []string{"Read", "Bash", ""}[i%3])
			agenttap.SetField(&p.Provider, []string{"anthropic", "openai", agenttap.OTLPProvider, ""}[i%4])
			p.Status = 200
		})
	}
	return s, ring
}

// TestFilteredListIsCopyThenFilter holds a filtered list, which the ring now filters before
// it copies, to the old way: copy the whole ring, then filter newest first. Every filter
// kind, on a ring that wrapped, at a small and a full page, from the newest and from a
// before_seq: the same packets, older_seq and next_seq.
func TestFilteredListIsCopyThenFilter(t *testing.T) {
	s, ring := mixedRing(t)
	all, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 64))
	filters := []*debugv1.AgentTrafficFilter{
		{Session: "s2"},
		{Agent: "codex"},
		{Kinds: []string{"tool_call", "model_response"}},
		{Name: "Bash"},
		{Agent: "claude", Session: "s3", Name: "Read"},
		{Session: "none"},
		{},
	}
	for _, flt := range filters {
		tf, err := newTrafficFilter(flt)
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []int32{3, trafficMaxPage} {
			for _, before := range []uint64{0, 180, 150, 137} {
				var want []uint64
				var older uint64
				for i := len(all) - 1; i >= 0; i-- {
					p := &all[i]
					if before > 0 && p.Seq >= before || !tf.pass(p) {
						continue
					}
					want = append(want, p.Seq)
					if len(want) == int(size) {
						if p.Seq > all[0].Seq {
							older = p.Seq
						}
						break
					}
				}
				resp := list(t, s, &debugv1.ListAgentTrafficRequest{Filter: flt, PageSize: size, BeforeSeq: before})
				if got := seqs(resp.GetPackets()); !slices.Equal(got, want) || resp.GetOlderSeq() != older || resp.GetNextSeq() != 201 {
					t.Errorf("%v size %d before %d: %v older %d next %d; want %v older %d next 201",
						flt, size, before, got, resp.GetOlderSeq(), resp.GetNextSeq(), want, older)
				}
			}
		}
	}
}

// TestFilteredEfficiencyIsCopyThenFilter holds the efficiency report, which the ring now
// filters before it copies, to the report over a ring that holds only the packets the filter
// passes, for the route, agent and session filters on a ring that wrapped. Only the Seqs
// differ, since the second ring numbers its packets from 1, so they are checked on their own.
func TestFilteredEfficiencyIsCopyThenFilter(t *testing.T) {
	s, ring := mixedRing(t)
	all, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 64))
	for _, req := range []*debugv1.GetAgentEfficiencyRequest{
		{Route: "anthropic"},
		{Route: agenttap.OTLPProvider},
		{Agent: "codex"},
		{Session: "s1"},
		{Agent: "claude", Session: "s4", Route: "openai"},
	} {
		tf := trafficFilter{agent: req.GetAgent(), session: req.GetSession(), route: req.GetRoute()}
		only, onlyRing := newTapServer(t, 64)
		var from, to uint64
		for i := range all {
			if p := &all[i]; tf.pass(p) {
				onlyRing.Push(p)
				if from == 0 {
					from = p.Seq
				}
				to = p.Seq
			}
		}
		got, err := s.GetAgentEfficiency(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		want, err := only.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if got.GetFromSeq() != from || got.GetToSeq() != to {
			t.Errorf("%v: seqs %d..%d, want %d..%d", req, got.GetFromSeq(), got.GetToSeq(), from, to)
		}
		got.FromSeq, got.ToSeq, want.FromSeq, want.ToSeq = 0, 0, 0, 0
		if !proto.Equal(got, want) {
			t.Errorf("%v: the report differs from the one over only its packets:\n got %v\nwant %v", req, got, want)
		}
	}
}

// TestTrafficFilterPass holds each clause of trafficFilter.pass on its own, a match and a
// miss per field, since the equivalence tests above use pass as their oracle. The packet is a
// Bash tool call by claude in session s1 on the anthropic route.
func TestTrafficFilterPass(t *testing.T) {
	pkt := func(provider string) *agenttap.Packet {
		p := &agenttap.Packet{Kind: agenttap.KindToolCall}
		agenttap.SetField(&p.Agent, "claude")
		agenttap.SetField(&p.Session, "s1")
		agenttap.SetField(&p.Name, "Bash")
		agenttap.SetField(&p.Provider, provider)
		return p
	}
	onRoute, otlp := pkt("anthropic"), pkt(agenttap.OTLPProvider)
	for _, tc := range []struct {
		name string
		f    trafficFilter
		p    *agenttap.Packet
		want bool
	}{
		{"none", trafficFilter{}, onRoute, true},
		{"session match", trafficFilter{session: "s1"}, onRoute, true},
		{"session miss", trafficFilter{session: "s2"}, onRoute, false},
		{"agent match", trafficFilter{agent: "claude"}, onRoute, true},
		{"agent miss", trafficFilter{agent: "codex"}, onRoute, false},
		{"kind match", trafficFilter{kinds: 1<<agenttap.KindToolCall | 1<<agenttap.KindHook}, onRoute, true},
		{"kind miss", trafficFilter{kinds: 1 << agenttap.KindModelRequest}, onRoute, false},
		{"name match", trafficFilter{name: "Bash"}, onRoute, true},
		{"name miss", trafficFilter{name: "Read"}, onRoute, false},
		{"route match", trafficFilter{route: "anthropic"}, onRoute, true},
		{"route miss", trafficFilter{route: "openai"}, onRoute, false},
		{"route off the routes", trafficFilter{route: agenttap.OTLPProvider}, otlp, false},
	} {
		if got := tc.f.pass(tc.p); got != tc.want {
			t.Errorf("%s: pass = %v, want %v", tc.name, got, tc.want)
		}
	}
}
