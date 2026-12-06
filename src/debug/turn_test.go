package debug

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/internal/racetest"
)

// pushTurn records one packet of kind in turn of session, changed by mod when it is not nil.
func pushTurn(ring *agenttap.Ring, kind agenttap.Kind, session string, turn uint64, mod func(*agenttap.Packet)) uint64 {
	return push(ring, kind, "claude", func(p *agenttap.Packet) {
		agenttap.SetField(&p.Session, session)
		p.Turn = turn
		if mod != nil {
			mod(p)
		}
	})
}

// finished makes p a finished finished of model-x: 900ms, first byte at 120ms, 1200 in, 80 out.
func finished(p *agenttap.Packet) {
	p.Time = time.Unix(1, 900e6)
	p.Status, p.InputTokens, p.OutputTokens, p.CacheReadTokens = 200, 1200, 80, 64
	p.Latency, p.TTFT = 900*time.Millisecond, 120*time.Millisecond
	agenttap.SetField(&p.Model, "model-x")
}

func attrsByKey(as []*debugv1.Attribute) map[string]string {
	m := map[string]string{}
	for _, a := range as {
		m[a.GetKey()] = a.GetValue()
	}
	return m
}

// TestGetAgentTurn: a turn gives its own exchange oldest first, however its packets
// interleave with another session's, and its span; one in flight has no span; a turn
// number that came round again gives its newest exchange; an unknown turn, turn 0 and
// a gateway without the tap are refused.
func TestGetAgentTurn(t *testing.T) {
	s, ring := newTapServer(t, 64)
	ctx := t.Context()
	rq := pushTurn(ring, agenttap.KindModelRequest, "a", 1, func(p *agenttap.Packet) {
		p.Dir = agenttap.DirOut
		agenttap.SetField(&p.Provider, "anthropic")
		agenttap.SetField(&p.Model, "model-x")
	})
	pushTurn(ring, agenttap.KindModelRequest, "b", 1, nil)
	tr := pushTurn(ring, agenttap.KindToolResult, "a", 1, func(p *agenttap.Packet) {
		agenttap.SetField(&p.Name, "Bash")
		agenttap.SetField(&p.CallID, "toolu_0")
		agenttap.SetField(&p.Error, "the tool failed")
	})
	rp := pushTurn(ring, agenttap.KindModelResponse, "a", 1, finished)
	pushTurn(ring, agenttap.KindModelResponse, "b", 1, nil)
	tc := pushTurn(ring, agenttap.KindToolCall, "a", 1, func(p *agenttap.Packet) { p.Time = time.Unix(1, 900e6); agenttap.SetField(&p.Name, "Read") })
	mc := pushTurn(ring, agenttap.KindMCPCall, "a", 1, func(p *agenttap.Packet) {
		p.Time = time.Unix(1, 900e6)
		agenttap.SetField(&p.Name, "source_search")
		agenttap.SetField(&p.Server, "ahto")
		agenttap.SetField(&p.CallID, "mcp_1")
	})
	sk := pushTurn(ring, agenttap.KindSkillLoad, "a", 1, func(p *agenttap.Packet) { p.Time = time.Unix(1, 900e6); agenttap.SetField(&p.Name, "pdf") })
	pushTurn(ring, agenttap.KindModelRequest, "a", 2, nil)

	got, err := s.GetAgentTurn(ctx, &debugv1.GetAgentTurnRequest{Session: "a", Turn: 1})
	if err != nil {
		t.Fatal(err)
	}
	if want := []uint64{rq, tr, rp, tc, mc, sk}; !slices.Equal(seqs(got.GetPackets()), want) {
		t.Fatalf("packets %v, want %v", seqs(got.GetPackets()), want)
	}
	sp := got.GetSpan()
	if sp.GetName() != "chat model-x" || sp.GetKind() != "client" || sp.GetService() != "claude" ||
		sp.GetDurationUs() != 900_000 || sp.GetError() || sp.GetSpanId() != spanID(rq) {
		t.Errorf("span %+v", sp)
	}
	a := attrsByKey(sp.GetAttributes())
	for k, v := range map[string]string{
		"gen_ai.operation.name": "chat", "gen_ai.request.model": "model-x", "gen_ai.response.model": "model-x",
		"gen_ai.conversation.id": "a", "gen_ai.usage.input_tokens": "1200", "gen_ai.usage.output_tokens": "80",
		"gen_ai.usage.cache_read.input_tokens": "64", "http.response.status_code": "200", "ahto.tap.route": "anthropic",
	} {
		if a[k] != v {
			t.Errorf("attribute %s = %q, want %q", k, a[k], v)
		}
	}
	if _, ok := a["error.type"]; ok {
		t.Error("error.type on a finished without an error")
	}
	ev := sp.GetEvents()
	names := make([]string, len(ev))
	for i, e := range ev {
		names[i] = e.GetName()
	}
	// The reply is the span itself, never one of its events. Events are in time order: the
	// result at the request's time, the first byte, then the calls at the reply's end.
	if want := []string{"tool_result", "first_byte", "tool_call", "mcp_call", "skill_load"}; !slices.Equal(names, want) {
		t.Fatalf("events %v, want %v", names, want)
	}
	for i := 1; i < len(ev); i++ {
		if ev[i].GetTime().AsTime().Before(ev[i-1].GetTime().AsTime()) {
			t.Errorf("event %d (%s) before event %d", i, names[i], i-1)
		}
	}
	if e := attrsByKey(ev[0].GetAttributes()); e["gen_ai.tool.name"] != "Bash" || e["error.type"] != "_OTHER" || e["gen_ai.tool.call.id"] != "toolu_0" {
		t.Errorf("tool result event %v", e)
	}
	if e := attrsByKey(ev[2].GetAttributes()); e["error.type"] != "" || e["gen_ai.tool.call.id"] != "" {
		t.Errorf("tool call event %v", e)
	}
	if e := attrsByKey(ev[4].GetAttributes()); e["gen_ai.tool.name"] != "Skill" || e["ahto.skill.name"] != "pdf" {
		t.Errorf("skill event %v", e)
	}
	if d := ev[1].GetTime().AsTime().Sub(time.Unix(1, 0)); d != 120*time.Millisecond {
		t.Errorf("first byte at %v", d)
	}
	if e := attrsByKey(ev[3].GetAttributes()); e["gen_ai.tool.name"] != "source_search" || e["ahto.mcp.server"] != "ahto" || e["gen_ai.tool.call.id"] != "mcp_1" {
		t.Errorf("mcp event %v", e)
	}

	// In flight: the request alone, no span.
	got, err = s.GetAgentTurn(ctx, &debugv1.GetAgentTurnRequest{Session: "a", Turn: 2})
	if err != nil || len(got.GetPackets()) != 1 || got.GetSpan() != nil {
		t.Errorf("in flight: %v %v", got, err)
	}

	// The counters cleared: turn 1 of a again is a new exchange, and wins.
	again := pushTurn(ring, agenttap.KindModelRequest, "a", 1, nil)
	pushTurn(ring, agenttap.KindModelResponse, "a", 1, func(p *agenttap.Packet) { agenttap.SetField(&p.Error, "overloaded") })
	got, err = s.GetAgentTurn(ctx, &debugv1.GetAgentTurnRequest{Session: "a", Turn: 1})
	if err != nil || len(got.GetPackets()) != 2 || got.GetPackets()[0].GetSeq() != again {
		t.Fatalf("repeated turn: %v %v", got, err)
	}
	if sp := got.GetSpan(); !sp.GetError() || sp.GetStatusMessage() != "overloaded" || attrsByKey(sp.GetAttributes())["error.type"] != "_OTHER" {
		t.Errorf("error span %+v", sp)
	}

	for _, c := range []struct {
		req  *debugv1.GetAgentTurnRequest
		code codes.Code
	}{
		{&debugv1.GetAgentTurnRequest{Session: "a", Turn: 9}, codes.NotFound},
		{&debugv1.GetAgentTurnRequest{Session: "c", Turn: 1}, codes.NotFound},
		{&debugv1.GetAgentTurnRequest{Session: "a"}, codes.InvalidArgument},
	} {
		if _, err := s.GetAgentTurn(ctx, c.req); status.Code(err) != c.code {
			t.Errorf("%v: %v, want %v", c.req, err, c.code)
		}
	}
	if _, err := NewServer(nil, nil, nil).GetAgentTurn(ctx, &debugv1.GetAgentTurnRequest{Turn: 1}); status.Code(err) != codes.FailedPrecondition ||
		!strings.Contains(err.Error(), "tap is off") {
		t.Errorf("tap off: %v", err)
	}
}

func TestSpanID(t *testing.T) {
	if got := spanID(0x1f); got != "000000000000001f" {
		t.Errorf("spanID = %s", got)
	}
}

// fullTurns fills a ring of trafficMaxPage with exchanges of four packets (request, finished,
// two tool calls) over eight sessions, and answers the session and turn of one in the
// middle of the ring.
func fullTurns(ring *agenttap.Ring) (string, uint64) {
	sessions := []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7"}
	for i := range trafficMaxPage / 4 {
		sess, turn := sessions[i%8], uint64(i/8+1) //nolint:gosec // i is small
		pushTurn(ring, agenttap.KindModelRequest, sess, turn, nil)
		pushTurn(ring, agenttap.KindModelResponse, sess, turn, finished)
		pushTurn(ring, agenttap.KindToolCall, sess, turn, func(p *agenttap.Packet) { agenttap.SetField(&p.Name, "Read") })
		pushTurn(ring, agenttap.KindToolCall, sess, turn, func(p *agenttap.Packet) { agenttap.SetField(&p.Name, "Edit") })
	}
	return "s3", uint64(trafficMaxPage / 4 / 8 / 2)
}

// TestGetAgentTurnAllocs holds a turn from the middle of a full ring to the blocks of
// its answer: the scan state is pooled and the messages come from a slab.
func TestGetAgentTurnAllocs(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	s, ring := newTapServer(t, trafficMaxPage)
	sess, turn := fullTurns(ring)
	req := &debugv1.GetAgentTurnRequest{Session: sess, Turn: turn}
	if _, err := s.GetAgentTurn(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if n := testing.AllocsPerRun(50, func() { _, _ = s.GetAgentTurn(t.Context(), req) }); n > 40 {
		t.Errorf("GetAgentTurn allocates %v blocks, want at most 40", n)
	}
}

// BenchmarkGetAgentTurn is a turn from the middle of a full default ring.
func BenchmarkGetAgentTurn(b *testing.B) {
	s, ring := newTapServer(b, trafficMaxPage)
	sess, turn := fullTurns(ring)
	req := &debugv1.GetAgentTurnRequest{Session: sess, Turn: turn}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.GetAgentTurn(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}
