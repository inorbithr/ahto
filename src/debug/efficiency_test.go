package debug

import (
	"strconv"
	"testing"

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
		})
	}
	resp, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetCutRequests() != 1 || !resp.GetRowsCut() || len(resp.GetTools()) != effRows {
		t.Errorf("cut %d, rows cut %v, %d rows; want 1, true, %d", resp.GetCutRequests(), resp.GetRowsCut(), len(resp.GetTools()), effRows)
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

// effLoad fills ring with n packets of busy sessions: a reply, then a call, per exchange.
func effLoad(ring *agenttap.Ring, n int) {
	for i := range n / 2 {
		turn := uint64(i%64 + 1) //nolint:gosec // below 65
		session := "session-" + strconv.Itoa(i/64%8)
		effReply(ring, "claude", session, "model-"+strconv.Itoa(i%3), turn, 1200, 80)
		effCallOf(ring, agenttap.KindToolCall, "claude", session, "model-x", turn, "Read", "")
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
