package debug

import (
	"strconv"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/internal/racetest"
)

// effSet is what every request of the fixture offered: a tool of the agent's own, one
// MCP tool, a whole MCP server and the skill loader.
var effSet = &agenttap.ToolSet{Bytes: 964, Tools: []agenttap.ToolDef{
	{Name: []byte("Read"), Bytes: 64},
	{Name: []byte("mcp__gh__issue"), Server: []byte("gh"), Bytes: 300},
	{Server: []byte("docs"), Bytes: 500},
	{Name: []byte("Skill"), Bytes: 100},
}}

func effReply(ring *agenttap.Ring, agent, session, model string, turn uint64, in, out int64) {
	push(ring, agenttap.KindModelResponse, agent, func(p *agenttap.Packet) {
		agenttap.SetField(&p.Session, session)
		agenttap.SetField(&p.Model, model)
		p.Turn, p.InputTokens, p.OutputTokens, p.Status, p.Tools = turn, in, out, 200, effSet
	})
}

func effCallOf(ring *agenttap.Ring, kind agenttap.Kind, agent, session, model string, turn uint64, name, server string) {
	push(ring, kind, agent, func(p *agenttap.Packet) {
		agenttap.SetField(&p.Session, session)
		agenttap.SetField(&p.Model, model)
		agenttap.SetField(&p.Name, name)
		agenttap.SetField(&p.Server, server)
		p.Turn = turn
	})
}

// effFixture: three exchanges of one claude session, then one of a codex session.
func effFixture(ring *agenttap.Ring) {
	effReply(ring, "claude", "s1", "m1", 1, 100, 10)
	effCallOf(ring, agenttap.KindToolCall, "claude", "s1", "m1", 1, "Read", "")
	effCallOf(ring, agenttap.KindMCPCall, "claude", "s1", "m1", 1, "mcp__gh__issue", "gh")
	effCallOf(ring, agenttap.KindMCPCall, "claude", "s1", "m1", 1, "mcp__docs__search", "docs")
	effReply(ring, "claude", "s1", "m1", 2, 200, 20)
	effCallOf(ring, agenttap.KindToolCall, "claude", "s1", "m1", 2, "Read", "")
	effReply(ring, "claude", "s1", "m2", 3, 50, 5)
	effReply(ring, "codex", "s2", "m1", 1, 900, 100)
	effCallOf(ring, agenttap.KindSkillLoad, "codex", "s2", "m1", 1, "Skill", "")
}

type effWant struct {
	name, server, kind                   string
	offered, called, unused, def, around int64
}

func effGot(t *testing.T, resp *debugv1.GetAgentEfficiencyResponse) []effWant {
	t.Helper()
	var got []effWant
	for _, r := range resp.GetTools() {
		got = append(got, effWant{r.GetName(), r.GetMcpServer(), r.GetKind(), r.GetOffered(), r.GetCalled(), r.GetOfferedUnused(), r.GetDefinitionBytes(), r.GetTokensAroundP50()})
	}
	return got
}

func TestGetAgentEfficiency(t *testing.T) {
	s, ring := newTapServer(t, 64)
	effFixture(ring)
	resp, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// Read: offered 4 times, called in exchanges 1 and 2; its calls had 110+220 and
	// 220+55 tokens around them, the median of two is the lower. The docs server counts
	// as used once, by its search tool, which has a row of its own it was never offered as.
	want := []effWant{
		{"Read", "", "tool_call", 4, 2, 2, 64, 275},
		{"Skill", "", "skill_load", 4, 1, 3, 100, 1000},
		{"mcp__gh__issue", "gh", "mcp_call", 4, 1, 3, 300, 330},
		{"", "docs", "mcp_call", 4, 0, 3, 500, 0},
		{"mcp__docs__search", "docs", "mcp_call", 0, 1, 0, 0, 330},
	}
	got := effGot(t, resp)
	if len(got) != len(want) {
		t.Fatalf("rows = %+v\nwant %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if b := resp.GetTools()[0].GetOfferedBytes(); b != 4*64 {
		t.Errorf("Read offered bytes = %d, want %d", b, 4*64)
	}
	if resp.GetFromSeq() != 1 || resp.GetToSeq() != 9 || resp.GetCutRequests() != 0 || resp.GetRowsCut() {
		t.Errorf("span %d..%d, cut %d, rows cut %v; want 1..9, 0, false", resp.GetFromSeq(), resp.GetToSeq(), resp.GetCutRequests(), resp.GetRowsCut())
	}
	if sum := resp.GetSummary(); sum.GetReplies() != 4 || sum.GetToolCalls() != 5 {
		t.Errorf("summary = %v, want 4 replies and 5 tool calls", sum)
	}
	ms := resp.GetModels()
	if len(ms) != 2 || ms[0].GetModel() != "m1" || ms[0].GetSummary().GetReplies() != 3 || ms[1].GetModel() != "m2" || ms[1].GetSummary().GetReplies() != 1 {
		t.Errorf("models = %v, want m1 with 3 replies, then m2 with 1", ms)
	}

	// The filter narrows every count: the claude session never loaded a skill.
	resp, err = s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{Session: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range effGot(t, resp) {
		if r.name == "Skill" && (r.offered != 3 || r.called != 0 || r.unused != 3) {
			t.Errorf("s1 Skill = %+v, want offered 3, called 0, unused 3", r)
		}
	}
	resp, err = s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if r := effGot(t, resp); len(r) != 4 || r[0].name != "Skill" || r[0].called != 1 || r[0].around != 1000 {
		t.Errorf("codex rows = %+v, want Skill first with one call", r)
	}
}

// TestGetAgentEfficiencyRoutes: a line per tap route, the most replies first; what an
// agent reported over OTLP, a hook or a transcript is a source and makes no route line;
// the route filter narrows every count.
func TestGetAgentEfficiencyRoutes(t *testing.T) {
	s, ring := newTapServer(t, 64)
	routed := func(route string, kind agenttap.Kind, agent string, mod func(*agenttap.Packet)) {
		push(ring, kind, agent, func(p *agenttap.Packet) {
			agenttap.SetField(&p.Provider, route)
			agenttap.SetField(&p.Session, "s1")
			if mod != nil {
				mod(p)
			}
		})
	}
	reply := func(route, agent string, turn uint64, in, out int64, status int) {
		routed(route, agenttap.KindModelResponse, agent, func(p *agenttap.Packet) {
			p.Turn, p.InputTokens, p.OutputTokens, p.Status = turn, in, out, status
		})
	}
	reply("anthropic", "claude", 1, 100, 10, 200)
	reply("anthropic", "claude", 2, 200, 20, 529)
	reply("codex", "codex", 1, 900, 100, 200)
	routed("codex", agenttap.KindToolCall, "codex", func(p *agenttap.Packet) { agenttap.SetField(&p.Name, "Read") })
	reply(agenttap.OTLPProvider, "claude", 3, 5000, 500, 200) // the agent's own report
	routed(agenttap.HooksRoute, agenttap.KindToolCall, "claude", func(p *agenttap.Packet) { agenttap.SetField(&p.Name, "Read") })
	routed(agenttap.TranscriptProvider, agenttap.KindModelResponse, "claude", func(p *agenttap.Packet) { p.InputTokens = 7000 })

	resp, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rs := resp.GetRoutes()
	if len(rs) != 2 || rs[0].GetRoute() != "anthropic" || rs[1].GetRoute() != "codex" {
		t.Fatalf("routes = %v, want anthropic then codex and no source", rs)
	}
	a, c := rs[0].GetSummary(), rs[1].GetSummary()
	if a.GetReplies() != 2 || a.GetErrors() != 1 || a.GetInputTokens() != 300 || a.GetOutputTokens() != 30 || a.GetToolCalls() != 0 {
		t.Errorf("anthropic = %v, want 2 replies, 1 error, 300 in, 30 out, no calls", a)
	}
	if c.GetReplies() != 1 || c.GetErrors() != 0 || c.GetInputTokens() != 900 || c.GetOutputTokens() != 100 || c.GetToolCalls() != 1 {
		t.Errorf("codex = %v, want 1 reply, 900 in, 100 out, 1 call", c)
	}

	resp, err = s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{Route: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if rs := resp.GetRoutes(); len(rs) != 1 || rs[0].GetRoute() != "codex" || resp.GetSummary().GetReplies() != 1 ||
		resp.GetFromSeq() != 3 || resp.GetToSeq() != 4 {
		t.Errorf("route codex: routes %v, summary %v, seq %d..%d; want codex alone over seq 3..4", rs, resp.GetSummary(), resp.GetFromSeq(), resp.GetToSeq())
	}
	resp, err = s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{Route: agenttap.OTLPProvider})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.GetRoutes()) != 0 || resp.GetSummary().GetReplies() != 0 {
		t.Errorf("route otlp: %v, want nothing: a source is no route", resp)
	}
}

// TestGetAgentEfficiencyReportedSkills: a skill load the agent reported over OTLP counts
// on the Skill row as loaded, never as called and not among the summary's tool calls, so
// a load the wire also showed as a Skill call counts once as a call.
func TestGetAgentEfficiencyReportedSkills(t *testing.T) {
	s, ring := newTapServer(t, 64)
	effReply(ring, "claude", "s1", "m1", 1, 100, 10)
	effCallOf(ring, agenttap.KindSkillLoad, "claude", "s1", "m1", 1, "pdf", "") // the wire's Skill call
	st := &Store{}
	for _, name := range []string{"pdf", "custom_skill"} { // the same load over OTLP, then a slash command's
		l := claudeRecord("claude_code.skill_activated", "skill.name", name)
		st.pushClaude(ring, claudeEvent(l), l)
	}
	resp, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var skill *debugv1.AgentToolEfficiency
	for _, r := range resp.GetTools() {
		if r.GetName() == agenttap.SkillTool {
			skill = r
		} else if r.GetLoaded() != 0 {
			t.Errorf("%s loaded %d, want 0: only the Skill row counts loads", r.GetName(), r.GetLoaded())
		}
	}
	if skill == nil || skill.GetCalled() != 1 || skill.GetLoaded() != 2 || skill.GetOfferedUnused() != 0 {
		t.Errorf("Skill row = %v, want called 1, loaded 2, unused 0", skill)
	}
	if n := resp.GetSummary().GetToolCalls(); n != 1 {
		t.Errorf("summary tool calls = %d, want 1", n)
	}
}

// TestGetAgentEfficiencyCodexReportedSkill: a skill load Codex reports in its log export
// counts on the Skill row as loaded 1 and called 0.
func TestGetAgentEfficiencyCodexReportedSkill(t *testing.T) {
	s, ring := newTapServer(t, 64)
	effReply(ring, "codex", "c-1", "m1", 1, 100, 10)
	(&Store{}).pushSkill(ring, codexSkillRecord("skill.name", "pdf"), "codex", "conversation.id")
	resp, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	var skill *debugv1.AgentToolEfficiency
	for _, r := range resp.GetTools() {
		if r.GetName() == agenttap.SkillTool {
			skill = r
		}
	}
	if skill == nil || skill.GetCalled() != 0 || skill.GetLoaded() != 1 {
		t.Errorf("Skill row = %v, want called 0, loaded 1", skill)
	}
}

// A request at the tap's tool limit may have offered more; a report past its row limit
// says so.
func TestGetAgentEfficiencyCut(t *testing.T) {
	s, ring := newTapServer(t, 2048)
	big := &agenttap.ToolSet{Tools: make([]agenttap.ToolDef, effTools)}
	for i := range big.Tools {
		big.Tools[i] = agenttap.ToolDef{Name: []byte("t" + strconv.Itoa(i)), Bytes: 1}
	}
	push(ring, agenttap.KindModelResponse, "claude", func(p *agenttap.Packet) { p.Turn, p.Tools = 1, big })
	for i := range effRows + 8 - effTools {
		push(ring, agenttap.KindToolCall, "claude", func(p *agenttap.Packet) {
			p.Turn = 1
			agenttap.SetField(&p.Name, "c"+strconv.Itoa(i))
			agenttap.SetField(&p.CallID, "c"+strconv.Itoa(i))
		})
	}
	effResultOf(ring, "", "c"+strconv.Itoa(effRows+7-effTools), 0, false) // its call's row was cut
	resp, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetCutRequests() != 1 || !resp.GetRowsCut() || len(resp.GetTools()) != effRows || resp.GetUnmatchedResults() != 0 {
		t.Errorf("cut %d, rows cut %v, %d rows, %d unmatched; want 1, true, %d, 0", resp.GetCutRequests(), resp.GetRowsCut(), len(resp.GetTools()), resp.GetUnmatchedResults(), effRows)
	}
}

func TestGetAgentEfficiencyOffAndGated(t *testing.T) {
	off := NewServer(nil, nil, nil)
	if _, err := off.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("no tap: %v, want FailedPrecondition", err)
	}
	for name, gate := range map[string]func(*Server){"public": func(s *Server) { s.SetPublic(true) }, "remote": func(s *Server) { s.AllowRemote(true) }} {
		s, ring := newTapServer(t, 16)
		effFixture(ring)
		gate(s)
		if _, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: %v, want PermissionDenied", name, err)
		}
	}
}

// effToolCall is a call of name with its call_id and arguments hash.
func effToolCall(ring *agenttap.Ring, kind agenttap.Kind, session string, turn uint64, name, server, id string, args uint64) {
	push(ring, kind, "claude", func(p *agenttap.Packet) {
		agenttap.SetField(&p.Session, session)
		agenttap.SetField(&p.Name, name)
		agenttap.SetField(&p.Server, server)
		agenttap.SetField(&p.CallID, id)
		p.Turn, p.ArgsHash = turn, args
	})
}

// effResultOf is a result for call_id id; session is empty for one pushed over OTLP.
func effResultOf(ring *agenttap.Ring, session, id string, lat time.Duration, failed bool) {
	push(ring, agenttap.KindToolResult, "claude", func(p *agenttap.Packet) {
		agenttap.SetField(&p.Session, session)
		agenttap.SetField(&p.CallID, id)
		p.Latency = lat
		if failed {
			agenttap.SetField(&p.Error, "x")
		}
	})
}

// Results join their calls by call_id, each counted once however many sources report
// it; a call made again with the same arguments within 3 turns is a retry, in the same
// turn too: two identical calls do the work twice.
func TestGetAgentEfficiencyResults(t *testing.T) {
	s, ring := newTapServer(t, 64)
	effReply(ring, "claude", "s1", "m1", 1, 100, 10)
	effToolCall(ring, agenttap.KindToolCall, "s1", 1, "Read", "", "c1", 7)
	effToolCall(ring, agenttap.KindToolCall, "s1", 2, "Read", "", "c2", 7)            // a retry of c1
	effToolCall(ring, agenttap.KindToolCall, "s1", 2, "Read", "", "c9", 7)            // c2 again in its own turn: a retry
	effToolCall(ring, agenttap.KindToolCall, "s1", 6, "Read", "", "c3", 7)            // 4 turns after c2: not a retry
	effToolCall(ring, agenttap.KindToolCall, "s1", 6, "Read", "", "c4", 9)            // other arguments
	effToolCall(ring, agenttap.KindToolCall, "s1", 7, "Read", "", "c7", 0)            // arguments unknown
	effToolCall(ring, agenttap.KindToolCall, "s1", 7, "Read", "", "c8", 0)            // arguments unknown: never a retry
	effToolCall(ring, agenttap.KindToolCall, "s2", 3, "Read", "", "c6", 7)            // another session
	effToolCall(ring, agenttap.KindMCPCall, "s1", 2, "mcp__gh__issue", "gh", "c5", 7) // another tool
	effResultOf(ring, "s1", "c1", 0, false)                                           // the wire
	effResultOf(ring, "", "c1", 40*time.Millisecond, false)                           // OTLP
	effResultOf(ring, "s1", "c1", 30*time.Millisecond, true)                          // a hook
	effResultOf(ring, "s1", "c2", 10*time.Millisecond, false)
	effResultOf(ring, "s1", "c3", 0, false)
	effResultOf(ring, "s1", "c5", 100*time.Millisecond, true)
	effResultOf(ring, "s1", "c6", 0, false) // c6 ran in s2
	effResultOf(ring, "s1", "zz", 0, false) // no such call
	effResultOf(ring, "s1", "", 0, false)   // no call_id
	resp, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	type res struct{ results, errors, p50, p95, p99, retries int64 }
	want := map[string]res{
		"Read":           {3, 1, 10000, 40000, 40000, 2},
		"mcp__gh__issue": {1, 1, 100000, 100000, 100000, 0},
		"Skill":          {},
	}
	for _, r := range resp.GetTools() {
		w, ok := want[r.GetName()]
		if !ok {
			continue
		}
		got := res{r.GetResults(), r.GetErrors(), r.GetLatencyP50Us(), r.GetLatencyP95Us(), r.GetLatencyP99Us(), r.GetRetries()}
		if got != w {
			t.Errorf("%s = %+v, want %+v", r.GetName(), got, w)
		}
		delete(want, r.GetName())
	}
	if len(want) != 0 {
		t.Errorf("rows missing: %v", want)
	}
	if u := resp.GetUnmatchedResults(); u != 3 {
		t.Errorf("unmatched = %d, want 3", u)
	}

	// The filter narrows results too: s2's call has no result in s2.
	resp, err = s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{Session: "s2"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resp.GetTools() {
		if r.GetName() == "Read" && (r.GetCalled() != 1 || r.GetResults() != 0 || r.GetRetries() != 0) {
			t.Errorf("s2 Read = called %d, results %d, retries %d; want 1, 0, 0", r.GetCalled(), r.GetResults(), r.GetRetries())
		}
	}
}

// effLoad fills ring with n packets of busy sessions: a reply, a call and its result per
// exchange, the call repeating its arguments now and then.
func effLoad(ring *agenttap.Ring, n int) {
	for i := range n / 3 {
		turn := uint64(i%64 + 1) //nolint:gosec // below 65
		session := "session-" + strconv.Itoa(i/64%8)
		id := "call-" + strconv.Itoa(i)
		effReply(ring, "claude", session, "model-"+strconv.Itoa(i%3), turn, 1200, 80)
		effToolCall(ring, agenttap.KindToolCall, session, turn, "Read", "", id, uint64(i%5+1)) //nolint:gosec // below 6
		effResultOf(ring, session, id, time.Duration(i%97+1)*time.Millisecond, i%11 == 0)
	}
}

// TestGetAgentEfficiencyAllocs holds a report to a few blocks however many packets it
// reads: the scan state is pooled and the rows come from one block each.
func TestGetAgentEfficiencyAllocs(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	allocs := func(n int) float64 {
		s, ring := newTapServer(t, n)
		effLoad(ring, n)
		req := &debugv1.GetAgentEfficiencyRequest{}
		return testing.AllocsPerRun(20, func() {
			if _, err := s.GetAgentEfficiency(t.Context(), req); err != nil {
				t.Fatal(err)
			}
		})
	}
	small, large := allocs(256), allocs(trafficMaxPage)
	if large > small || large > 32 {
		t.Errorf("a report allocates %v times over %d packets and %v over 256, want at most 32 and no more for more packets", large, trafficMaxPage, small)
	}
}

// BenchmarkGetAgentEfficiency is a report over a full ring of trafficMaxPage packets.
func BenchmarkGetAgentEfficiency(b *testing.B) {
	s, ring := newTapServer(b, trafficMaxPage)
	effLoad(ring, trafficMaxPage)
	req := &debugv1.GetAgentEfficiencyRequest{}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.GetAgentEfficiency(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}
