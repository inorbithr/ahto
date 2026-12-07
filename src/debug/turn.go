package debug

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
)

// turnMax is the most packets one exchange gives: its request, its reply and the calls
// the reply asked for.
const turnMax = 256

// GetAgentTurn gives one exchange of an agent's session, oldest first, with its span.
func (s *Server) GetAgentTurn(_ context.Context, req *debugv1.GetAgentTurnRequest) (*debugv1.GetAgentTurnResponse, error) {
	if err := s.agentAllowed(); err != nil {
		return nil, err
	}
	turn := req.GetTurn()
	if turn == 0 {
		return nil, status.Error(codes.InvalidArgument, "turn counts from 1")
	}
	t := s.tap.Load()
	if t == nil {
		return nil, status.Error(codes.FailedPrecondition, "the agent tap is off on this gateway")
	}
	ring := t.Ring()
	sc := scanPool.Get().(*trafficScan) //nolint:forcetypeassert // the pool holds only scans
	defer sc.put()
	var sl trafficSlab
	resp := new(debugv1.GetAgentTurnResponse)
	session := req.GetSession()
	// Newest first, so a turn number that came round again gives its newest exchange: the
	// scan stops at the request that opened it.
	// A tool result with no turn (one pushed over OTLP, or a hook result posted before its
	// session had a turn) is remembered here, and joins the turn below when it is of this
	// session or names none, and its call id is one the turn's reply asked for.
	var pushed uint64
	scanBack(ring, ring.Last(), sc, nil, func(p *agenttap.Packet) bool {
		if pushed == 0 && unturned(p, session) {
			pushed = p.Seq
		}
		if p.Turn != turn || string(p.Session) != session {
			return true
		}
		resp.ToolSets = sc.add(p, &sl, turnMax-len(resp.Packets), &resp.Packets, resp.ToolSets)
		return p.Kind != agenttap.KindModelRequest && len(resp.Packets) < turnMax
	})
	if len(resp.Packets) == 0 {
		return nil, status.Errorf(codes.NotFound, "the agent tap keeps no turn %d of that session", turn)
	}
	if pushed != 0 {
		pushedResults(ring, sc, &sl, resp, session, pushed)
	}
	slices.SortFunc(resp.Packets, func(a, b *debugv1.AgentPacket) int { return cmp.Compare(a.GetSeq(), b.GetSeq()) })
	resp.Span = turnSpan(resp.Packets)
	return resp, nil
}

// unturned reports whether p is a tool result with no turn and a call id that may join
// a turn of session: one of that session, or one that names no session.
func unturned(p *agenttap.Packet, session string) bool {
	return p.Turn == 0 && p.Kind == agenttap.KindToolResult && len(p.CallID) > 0 &&
		(len(p.Session) == 0 || string(p.Session) == session)
}

// pushedResults adds to resp the tool results with no turn (see unturned) whose call id
// is one of the calls the turn's reply asked for. Codex reports each tool run that way
// over OTLP, with its duration and whether it failed. A result comes after the reply, mostly within the
// exporter's batch delay, so the scan reads forward from the reply and stops once each
// call has its result, at hi (the newest pushed result) or when the answer is full.
func pushedResults(ring *agenttap.Ring, sc *trafficScan, sl *trafficSlab, resp *debugv1.GetAgentTurnResponse, session string, hi uint64) {
	var buf [maxPushedCalls]string
	ids := buf[:0]
	var reply uint64
	for _, p := range resp.Packets {
		switch p.GetKind() {
		case agenttap.KindModelResponse.String():
			reply = p.GetSeq()
		case agenttap.KindToolCall.String(), agenttap.KindMCPCall.String(), agenttap.KindSkillLoad.String():
			if id := p.GetCallId(); id != "" && len(ids) < maxPushedCalls {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 || reply == 0 || hi <= reply {
		return
	}
	var found uint64
	all := uint64(1)<<len(ids) - 1
	for from := reply + 1; from <= hi && found != all; {
		var next uint64
		sc.buf, next, _ = ring.Since(from, sc.buf[:0])
		if len(sc.buf) == 0 {
			return
		}
		for i := range sc.buf {
			p := &sc.buf[i]
			if p.Seq > hi || found == all || len(resp.Packets) >= turnMax {
				return
			}
			if !unturned(p, session) {
				continue
			}
			for j, id := range ids {
				if bit := uint64(1) << j; found&bit == 0 && string(p.CallID) == id {
					found |= bit
					resp.ToolSets = sc.add(p, sl, turnMax-len(resp.Packets), &resp.Packets, resp.ToolSets)
					break
				}
			}
		}
		from = next
	}
}

// maxPushedCalls is how many of a reply's calls pushedResults looks for, one bit each.
const maxPushedCalls = 63

// turnSpan is the exchange as an OpenTelemetry GenAI client span (semantic conventions
// for generative AI, development status): from the request leaving to the reply's last
// byte, with an event for the first byte, for each tool result the request sent back and
// for each call the reply asked for. Nil until both the request and its reply are there.
func turnSpan(pkts []*debugv1.AgentPacket) *debugv1.Span {
	resp := agenttap.KindModelResponse.String()
	at := slices.IndexFunc(pkts, func(p *debugv1.AgentPacket) bool { return p.GetKind() == resp })
	if at < 1 || pkts[0].GetKind() != agenttap.KindModelRequest.String() {
		return nil
	}
	rq, rp := pkts[0], pkts[at]
	start := rq.GetTime().AsTime()
	model := rp.GetModel()
	if model == "" {
		model = rq.GetModel()
	}
	sp := &debugv1.Span{
		SpanId: spanID(rq.GetSeq()), Name: "chat " + model, Service: rq.GetAgent(), Kind: "client",
		Start: rq.GetTime(), DurationUs: rp.GetLatencyUs(), Error: rp.GetError() != "", StatusMessage: rp.GetError(),
	}
	attr := func(k, v string) {
		if v != "" {
			sp.Attributes = append(sp.Attributes, &debugv1.Attribute{Key: k, Value: v})
		}
	}
	num := func(k string, v int64) {
		if v > 0 {
			attr(k, strconv.FormatInt(v, 10))
		}
	}
	attr("gen_ai.operation.name", "chat")
	attr("gen_ai.provider.name", providerName(rq.GetProvider()))
	attr("gen_ai.request.model", rq.GetModel())
	attr("gen_ai.response.model", rp.GetModel())
	attr("gen_ai.conversation.id", rq.GetSession())
	num("gen_ai.usage.input_tokens", rp.GetInputTokens())
	num("gen_ai.usage.output_tokens", rp.GetOutputTokens())
	num("gen_ai.usage.cache_read.input_tokens", rp.GetCacheReadTokens())
	num("gen_ai.usage.cache_write.input_tokens", rp.GetCacheWriteTokens())
	num("http.response.status_code", int64(rp.GetStatus()))
	attr("ahto.tap.route", rq.GetProvider())
	if rp.GetError() != "" {
		attr("error.type", "_OTHER")
	}
	if ttft := rp.GetTtftUs(); ttft > 0 {
		sp.Events = append(sp.Events, &debugv1.SpanEvent{Name: "first_byte", Time: timestamppb.New(start.Add(time.Duration(ttft) * time.Microsecond))})
	}
	for i, p := range pkts[1:] {
		if i+1 == at {
			continue
		}
		ev := &debugv1.SpanEvent{Name: p.GetKind(), Time: p.GetTime()}
		switch n := p.GetName(); {
		case n == "":
		case p.GetKind() == agenttap.KindSkillLoad.String():
			ev.Attributes = append(ev.Attributes, &debugv1.Attribute{Key: "gen_ai.tool.name", Value: agenttap.SkillTool},
				&debugv1.Attribute{Key: "ahto.skill.name", Value: n})
		default:
			ev.Attributes = append(ev.Attributes, &debugv1.Attribute{Key: "gen_ai.tool.name", Value: n})
		}
		if id := p.GetCallId(); id != "" {
			ev.Attributes = append(ev.Attributes, &debugv1.Attribute{Key: "gen_ai.tool.call.id", Value: id})
		}
		if m := p.GetMcpServer(); m != "" {
			ev.Attributes = append(ev.Attributes, &debugv1.Attribute{Key: "ahto.mcp.server", Value: m})
		}
		if p.GetKind() == agenttap.KindToolResult.String() && p.GetError() != "" {
			ev.Attributes = append(ev.Attributes, &debugv1.Attribute{Key: "error.type", Value: "_OTHER"})
		}
		sp.Events = append(sp.Events, ev)
	}
	// A tool result carries its request's time, before the reply's first byte, and a call
	// its reply's end: events go out in time order, the packets' order where times tie.
	slices.SortStableFunc(sp.Events, func(a, b *debugv1.SpanEvent) int {
		if c := cmp.Compare(a.GetTime().GetSeconds(), b.GetTime().GetSeconds()); c != 0 {
			return c
		}
		return cmp.Compare(a.GetTime().GetNanos(), b.GetTime().GetNanos())
	})
	return sp
}

// providerName is the GenAI provider a built-in tap route reaches, in the semantic
// conventions' well-known values; a route to a model on this machine has none.
func providerName(route string) string {
	switch route {
	case "anthropic":
		return "anthropic"
	case "openai", "codex":
		return "openai"
	case "xai":
		return "x_ai"
	}
	return ""
}

// spanID is seq as the 16 hex digits of an OTLP span id.
func spanID(seq uint64) string {
	const digits = "0123456789abcdef"
	var b [16]byte
	for i := 15; i >= 0; i-- {
		b[i] = digits[seq&0xf]
		seq >>= 4
	}
	return string(b[:])
}
