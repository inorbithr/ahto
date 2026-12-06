package debug

import (
	"bytes"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/internal/racetest"
)

func intv(n int64) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: n}}
}

func dblv(f float64) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: f}}
}

// claudeRecord is a Claude Code log event named name with attrs as key, value pairs, a
// string or an *AnyValue each, and the identity attributes every event carries.
func claudeRecord(name string, attrs ...any) *logspb.LogRecord {
	l := &logspb.LogRecord{TimeUnixNano: 1764493200000000000, EventName: name, Attributes: []*commonpb.KeyValue{
		{Key: "user.email", Value: str("identity-marker")},
		{Key: "user.account_uuid", Value: str("identity-marker")},
		{Key: "organization.id", Value: str("identity-marker")},
		{Key: "session.id", Value: str("s-1")},
	}}
	for i := 0; i+1 < len(attrs); i += 2 {
		v, ok := attrs[i+1].(*commonpb.AnyValue)
		if !ok {
			v = str(attrs[i+1].(string)) //nolint:forcetypeassert // test input
		}
		l.Attributes = append(l.Attributes, &commonpb.KeyValue{Key: attrs[i].(string), Value: v}) //nolint:forcetypeassert // test input
	}
	return l
}

// TestClaudeEvent: the event name comes from the record's event_name or its event.name
// attribute, with or without Claude Code's prefix; only hooks, MCP connections and tool
// results count.
func TestClaudeEvent(t *testing.T) {
	attr := func(n string) *logspb.LogRecord {
		return &logspb.LogRecord{Attributes: []*commonpb.KeyValue{{Key: "event.name", Value: str(n)}}}
	}
	for _, c := range []struct {
		l    *logspb.LogRecord
		want agenttap.Kind
	}{
		{&logspb.LogRecord{EventName: "claude_code.hook_execution_complete"}, agenttap.KindHook},
		{&logspb.LogRecord{EventName: "hook_execution_complete"}, agenttap.KindHook},
		{attr("claude_code.mcp_server_connection"), agenttap.KindMCPConnect},
		{attr("mcp_server_connection"), agenttap.KindMCPConnect},
		{&logspb.LogRecord{EventName: "claude_code.tool_result"}, agenttap.KindToolResult},
		{attr("tool_result"), agenttap.KindToolResult},
		{&logspb.LogRecord{EventName: "claude_code.tool_decision"}, 0},
		{&logspb.LogRecord{EventName: "claude_code."}, 0},
		{&logspb.LogRecord{}, 0},
	} {
		if got := claudeEvent(c.l); got != c.want {
			t.Errorf("%v: %v, want %v", c.l, got, c.want)
		}
	}
}

// TestPushClaude: a hook run's outcome and an MCP connection's status become the packet's
// name, server, error and latency; the identity attributes reach no field.
func TestPushClaude(t *testing.T) {
	hook := "claude_code.hook_execution_complete"
	mcp := "claude_code.mcp_server_connection"
	for _, c := range []struct {
		name                string
		l                   *logspb.LogRecord
		kind                agenttap.Kind
		pname, server, perr string
		latency             time.Duration
	}{
		{"hook ok", claudeRecord(hook, "hook_event", "PreToolUse", "hook_name", "lint", "num_hooks", intv(2), "num_success", intv(2), "total_duration_ms", intv(40)),
			agenttap.KindHook, "lint", "", "", 40 * time.Millisecond},
		{"hook event only", claudeRecord(hook, "hook_event", "Stop", "num_hooks", "1", "num_success", "1", "total_duration_ms", "250"),
			agenttap.KindHook, "Stop", "", "", 250 * time.Millisecond},
		{"hook failed", claudeRecord(hook, "hook_event", "Stop", "num_hooks", dblv(2), "num_success", dblv(1), "num_non_blocking_error", dblv(1)),
			agenttap.KindHook, "Stop", "", "error", 0},
		{"hook cancelled", claudeRecord(hook, "hook_event", "Stop", "num_hooks", intv(1), "num_cancelled", intv(1)),
			agenttap.KindHook, "Stop", "", "cancelled", 0},
		{"hook blocked", claudeRecord(hook, "hook_event", "PreToolUse", "num_hooks", intv(1), "num_success", intv(1), "num_blocking", intv(1)),
			agenttap.KindHook, "PreToolUse", "", "blocked", 0},
		{"hook missing success", claudeRecord(hook, "hook_event", "Stop", "num_hooks", intv(3), "num_success", intv(2)),
			agenttap.KindHook, "Stop", "", "error", 0},
		{"mcp connected", claudeRecord(mcp, "status", "connected", "duration_ms", intv(120), "is_plugin", "true", "plugin.name", "docs"),
			agenttap.KindMCPConnect, "connected", "docs", "", 120 * time.Millisecond},
		{"hook negative duration", claudeRecord(hook, "hook_event", "Stop", "num_hooks", intv(1), "num_success", intv(1), "total_duration_ms", intv(-5)),
			agenttap.KindHook, "Stop", "", "", 0},
		{"mcp huge duration", claudeRecord(mcp, "status", "connected", "server_name", "lake", "duration_ms", intv(1<<62)),
			agenttap.KindMCPConnect, "connected", "lake", "", time.Duration(1<<63 - 1).Truncate(time.Millisecond)},
		{"mcp failed", claudeRecord(mcp, "status", "failed"),
			agenttap.KindMCPConnect, "failed", "", "failed", 0},
		{"mcp error code", claudeRecord(mcp, "status", "failed", "error_code", "ETIMEDOUT", "server_name", "lake"),
			agenttap.KindMCPConnect, "failed", "lake", "ETIMEDOUT", 0},
	} {
		ring := agenttap.NewRing(4)
		(&Store{}).pushClaude(ring, c.kind, c.l)
		got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 4))
		if len(got) != 1 {
			t.Fatalf("%s: %d packets", c.name, len(got))
		}
		p := got[0]
		if p.Kind != c.kind || p.Dir != agenttap.DirOut || string(p.Agent) != "claude" || string(p.Provider) != "otlp" ||
			string(p.Session) != "s-1" || !p.Time.Equal(time.Unix(0, 1764493200000000000)) {
			t.Errorf("%s: kind %v dir %v agent %q provider %q session %q time %v", c.name, p.Kind, p.Dir, p.Agent, p.Provider, p.Session, p.Time)
		}
		if string(p.Name) != c.pname || string(p.Server) != c.server || string(p.Error) != c.perr || p.Latency != c.latency {
			t.Errorf("%s: name %q server %q error %q latency %v; want %q %q %q %v", c.name, p.Name, p.Server, p.Error, p.Latency, c.pname, c.server, c.perr, c.latency)
		}
		for _, f := range [][]byte{p.Agent, p.Provider, p.Session, p.Model, p.Name, p.Server, p.Error, p.Body} {
			if strings.Contains(string(f), "identity-marker") {
				t.Errorf("%s: identity attribute in a packet field: %q", c.name, f)
			}
		}
	}

	// No record time: the observed time, else the store's clock.
	ring := agenttap.NewRing(4)
	now := time.Unix(1764493300, 0)
	st := &Store{now: func() time.Time { return now }}
	st.pushClaude(ring, agenttap.KindHook, &logspb.LogRecord{ObservedTimeUnixNano: 1764493200500000000})
	st.pushClaude(ring, agenttap.KindHook, &logspb.LogRecord{})
	got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 4))
	if len(got) != 2 || !got[0].Time.Equal(time.Unix(0, 1764493200500000000)) || !got[1].Time.Equal(now) {
		t.Errorf("times %v", got)
	}
}

// claudeTool is a claude_code.tool_result event for tool_use_id toolu_1 with attrs, plus
// the attributes that carry the tool's input and error text, which are never read.
func claudeTool(attrs ...any) *logspb.LogRecord {
	return claudeRecord("claude_code.tool_result", append([]any{
		"tool_use_id", "toolu_1", "error", "content-marker", "tool_input", "content-marker",
		"tool_parameters", "content-marker", "decision_type", "accept",
	}, attrs...)...)
}

// TestPushClaudeToolResult: Claude Code's tool result becomes a tool result packet with
// its tool_use_id as the call id, the tool, its MCP server, how long it ran, the size of
// what it returned and whether it failed; its input, error text and identity reach no field.
func TestPushClaudeToolResult(t *testing.T) {
	for _, c := range []struct {
		name                string
		l                   *logspb.LogRecord
		pname, server, perr string
		latency             time.Duration
		bytes               int64
	}{
		{"ok", claudeTool("tool_name", "Read", "success", "true", "duration_ms", intv(40), "tool_result_size_bytes", intv(900)),
			"Read", "", "", 40 * time.Millisecond, 900},
		{"failed string", claudeTool("tool_name", "Bash", "success", "false", "duration_ms", "12", "tool_result_size_bytes", "31"),
			"Bash", "", agenttap.ToolFailed, 12 * time.Millisecond, 31},
		{"failed bool", claudeTool("tool_name", "Bash", "success", boolv(false)),
			"Bash", "", agenttap.ToolFailed, 0, 0},
		{"ok bool", claudeTool("tool_name", "Bash", "success", boolv(true)),
			"Bash", "", "", 0, 0},
		{"mcp", claudeTool("tool_name", "mcp__github__get_issue", "success", "true", "mcp_server_scope", "user", "duration_ms", dblv(250.6)),
			"mcp__github__get_issue", "github", "", 250 * time.Millisecond, 0},
		{"mcp prefix only", claudeTool("tool_name", "mcp__github", "success", "true"),
			"mcp__github", "", "", 0, 0},
	} {
		ring := agenttap.NewRing(4)
		(&Store{}).pushClaude(ring, claudeEvent(c.l), c.l)
		got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 4))
		if len(got) != 1 {
			t.Fatalf("%s: %d packets", c.name, len(got))
		}
		p := got[0]
		if p.Kind != agenttap.KindToolResult || p.Dir != agenttap.DirOut || string(p.Agent) != "claude" ||
			string(p.Provider) != "otlp" || string(p.Session) != "s-1" || string(p.CallID) != "toolu_1" {
			t.Errorf("%s: kind %v dir %v agent %q provider %q session %q call %q", c.name, p.Kind, p.Dir, p.Agent, p.Provider, p.Session, p.CallID)
		}
		if string(p.Name) != c.pname || string(p.Server) != c.server || string(p.Error) != c.perr || p.Latency != c.latency || p.Bytes != c.bytes {
			t.Errorf("%s: name %q server %q error %q latency %v bytes %d; want %q %q %q %v %d",
				c.name, p.Name, p.Server, p.Error, p.Latency, p.Bytes, c.pname, c.server, c.perr, c.latency, c.bytes)
		}
		for _, f := range [][]byte{p.Agent, p.Provider, p.Session, p.Model, p.Name, p.Server, p.Error, p.CallID, p.Body} {
			if strings.Contains(string(f), "identity-marker") || strings.Contains(string(f), "content-marker") {
				t.Errorf("%s: identity or content in a packet field: %q", c.name, f)
			}
		}
		if p.ArgsHash != 0 {
			t.Errorf("%s: args hash %x from an event that carries no arguments", c.name, p.ArgsHash)
		}
	}
}

// TestPushClaudeToolResultZeroAlloc: once the pool is warm a tool result event costs no
// allocation.
func TestPushClaudeToolResultZeroAlloc(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	ring := agenttap.NewRing(64)
	l := claudeTool("tool_name", "mcp__github__get_issue", "success", "true", "duration_ms", intv(12), "tool_result_size_bytes", intv(900))
	st := &Store{}
	for range 256 {
		st.pushClaude(ring, agenttap.KindToolResult, l)
	}
	if n := testing.AllocsPerRun(100, func() { st.pushClaude(ring, claudeEvent(l), l) }); n != 0 {
		t.Errorf("%.0f allocations an event", n)
	}
}

// TestPushClaudeSkillActivated: a claude_code.skill_activated event is a skill load the
// agent reported, with the skill's name only when Claude Code sent a real one, and costs
// no allocation once the pool is warm.
func TestPushClaudeSkillActivated(t *testing.T) {
	for _, c := range []struct{ skill, want string }{
		{"pdf", "pdf"},
		{"plugin:review", "plugin:review"},
		{"custom_skill", ""}, // the placeholder for a user's or a plugin's skill
		{"rm -rf /", ""},     // not a name
		{"", ""},
	} {
		l := claudeRecord("claude_code.skill_activated", "skill.name", c.skill)
		ring := agenttap.NewRing(4)
		(&Store{}).pushClaude(ring, claudeEvent(l), l)
		got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 4))
		if len(got) != 1 {
			t.Fatalf("%q: %d packets", c.skill, len(got))
		}
		p := got[0]
		if p.Kind != agenttap.KindSkillLoad || !p.Reported() || string(p.Agent) != "claude" || string(p.Session) != "s-1" ||
			string(p.Name) != c.want || len(p.CallID) != 0 || p.Turn != 0 {
			t.Errorf("%q: kind %v reported %v agent %q session %q name %q call %q turn %d; want name %q",
				c.skill, p.Kind, p.Reported(), p.Agent, p.Session, p.Name, p.CallID, p.Turn, c.want)
		}
		for _, f := range [][]byte{p.Agent, p.Provider, p.Session, p.Model, p.Name, p.Server, p.Error, p.CallID, p.Body} {
			if strings.Contains(string(f), "identity-marker") {
				t.Errorf("%q: identity in a packet field: %q", c.skill, f)
			}
		}
	}
	if racetest.Enabled {
		return // the race detector allocates
	}
	ring, st := agenttap.NewRing(64), &Store{}
	l := claudeRecord("claude_code.skill_activated", "skill.name", "pdf")
	for range 256 {
		st.pushClaude(ring, agenttap.KindSkillLoad, l)
	}
	if n := testing.AllocsPerRun(100, func() { st.pushClaude(ring, claudeEvent(l), l) }); n != 0 {
		t.Errorf("%.0f allocations an event", n)
	}
}

func TestIntValue(t *testing.T) {
	for _, c := range []struct {
		v    *commonpb.AnyValue
		want int64
	}{
		{intv(7), 7},
		{dblv(12.9), 12},
		{dblv(-1), 0},
		{dblv(1e30), 0},
		{str("1234"), 1234},
		{str("12a"), 0},
		{str("-3"), 0},
		{str("99999999999999999999"), 0},
		{&commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: true}}, 0},
		{nil, 0},
	} {
		if got := intValue(c.v); got != c.want {
			t.Errorf("%v: %d, want %d", c.v, got, c.want)
		}
	}
}

// claudeExport is an OTLP log export from service with a hook run, an MCP connection, a
// tool result and an API request event.
func claudeExport(t *testing.T, service string) []byte {
	t.Helper()
	b, err := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: str(service)}}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
			claudeRecord("claude_code.hook_execution_complete", "hook_event", "Stop", "num_hooks", intv(1), "num_success", intv(1)),
			claudeRecord("claude_code.mcp_server_connection", "status", "connected"),
			claudeTool("tool_name", "Read", "success", "true", "duration_ms", intv(40)),
			claudeRecord("claude_code.api_request", "model", "x"),
		}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestClaudeEventsDivert: on the loopback receiver with the tap on, Claude Code's hook, MCP
// connection and tool result events become packets and its other events stay log rows. The remote
// intake, another service and the tap off keep every event as a row.
func TestClaudeEventsDivert(t *testing.T) {
	st := openStore(t)
	ring := agenttap.NewRing(16)
	st.SetTap(ring)
	loop := httptest.NewServer(st.Handler())
	t.Cleanup(loop.Close)
	const token = "s3cret-token-0123456"
	remote := httptest.NewServer(st.IngestHandler(token, nil))
	t.Cleanup(remote.Close)
	s := NewServer(st, nil, nil)
	rows := func(service string) int {
		t.Helper()
		resp, err := s.ListLogs(t.Context(), &debugv1.ListLogsRequest{Service: service})
		if err != nil {
			t.Fatal(err)
		}
		return len(resp.GetLogs())
	}
	send := func(url, service string, h ...string) {
		t.Helper()
		if code, body := post(t, url+"/v1/logs", "application/x-protobuf", claudeExport(t, service), false, h...); code != http.StatusOK {
			t.Fatalf("%s: %d %s", service, code, body)
		}
	}

	send(loop.URL, "claude-code")
	got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 16))
	if len(got) != 3 || got[0].Kind != agenttap.KindHook || got[1].Kind != agenttap.KindMCPConnect ||
		got[2].Kind != agenttap.KindToolResult || string(got[2].CallID) != "toolu_1" {
		t.Fatalf("loopback: %d packets %v", len(got), got)
	}
	if n := rows("claude-code"); n != 1 {
		t.Errorf("loopback: %d rows, want the API request only", n)
	}

	send(remote.URL, "claude-code-desktop", "Host", "ahto.example:4318", "Authorization", "Bearer "+token)
	send(loop.URL, "shop")
	st.SetTap(nil)
	send(loop.URL, "claude-code-desktop")
	if last := ring.Last(); last != 3 {
		t.Errorf("%d packets, want only the loopback claude export's 3", last)
	}
	if n := rows("claude-code-desktop"); n != 8 {
		t.Errorf("remote and tap off: %d rows, want 8", n)
	}
	if n := rows("shop"); n != 4 {
		t.Errorf("another service: %d rows, want 4", n)
	}
}

// TestListAgentTrafficOTLP: the traffic list names the OTLP receiver only while the store
// is open, since the store is what turns the agent's events into packets.
func TestListAgentTrafficOTLP(t *testing.T) {
	for _, withStore := range []bool{false, true} {
		var st *Store
		if withStore {
			st = openStore(t)
		}
		tap, err := agenttap.NewTap(t.Context(), agenttap.NewRing(8), nil, agenttap.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tap.Close)
		s := NewServer(st, nil, nil)
		s.SetTap(tap)
		s.SetIngest("127.0.0.1:4318")
		want := ""
		if withStore {
			want = "127.0.0.1:4318"
		}
		if got := list(t, s, &debugv1.ListAgentTrafficRequest{}).GetOtlpAddress(); got != want {
			t.Errorf("store %v: otlp_address %q, want %q", withStore, got, want)
		}
	}
}

// BenchmarkPushClaude: a hook event to a packet, the whole OTLP-to-ring step; 0
// allocations.
func BenchmarkPushClaude(b *testing.B) {
	ring := agenttap.NewRing(4096)
	l := claudeRecord("claude_code.hook_execution_complete", "hook_event", "PreToolUse", "hook_name", "lint",
		"num_hooks", intv(2), "num_success", intv(2), "total_duration_ms", intv(40))
	st := &Store{}
	b.ReportAllocs()
	for b.Loop() {
		if k := claudeEvent(l); k != 0 {
			st.pushClaude(ring, k, l)
		}
	}
}

// BenchmarkPushClaudeToolResult: an MCP tool's result event to a packet, the whole
// OTLP-to-ring step; 0 allocations.
func BenchmarkPushClaudeToolResult(b *testing.B) {
	ring := agenttap.NewRing(4096)
	l := claudeTool("tool_name", "mcp__github__get_issue", "success", "true", "duration_ms", intv(12), "tool_result_size_bytes", intv(900))
	st := &Store{}
	b.ReportAllocs()
	for b.Loop() {
		if k := claudeEvent(l); k != 0 {
			st.pushClaude(ring, k, l)
		}
	}
}

// codexEvent is a codex.tool_result span event with attrs as key, value pairs, a string
// or an *AnyValue each, and the identity, arguments and output attributes Codex sends.
func codexEvent(attrs ...any) *tracepb.Span_Event {
	e := &tracepb.Span_Event{TimeUnixNano: 1764493200000000000, Name: "codex.tool_result", Attributes: []*commonpb.KeyValue{
		{Key: "user.email", Value: str("identity-marker")},
		{Key: "user.account_id", Value: str("identity-marker")},
		{Key: "auth_mode", Value: str("identity-marker")},
		{Key: "arguments", Value: str("content-marker")},
		{Key: "output", Value: str("content-marker")},
		{Key: "conversation.id", Value: str("c-1")},
		{Key: "model", Value: str("gpt-5-codex")},
		{Key: "call_id", Value: str("call_1")},
	}}
	for i := 0; i+1 < len(attrs); i += 2 {
		v, ok := attrs[i+1].(*commonpb.AnyValue)
		if !ok {
			v = str(attrs[i+1].(string)) //nolint:forcetypeassert // test input
		}
		e.Attributes = append(e.Attributes, &commonpb.KeyValue{Key: attrs[i].(string), Value: v}) //nolint:forcetypeassert // test input
	}
	return e
}

func boolv(b bool) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: b}}
}

// TestCodexToolResult: the event is named by its span event name, a log record's event
// name, or its event.name attribute.
func TestCodexToolResult(t *testing.T) {
	for _, c := range []struct {
		e    *tracepb.Span_Event
		want bool
	}{
		{&tracepb.Span_Event{Name: "codex.tool_result"}, true},
		{&tracepb.Span_Event{Name: "x", Attributes: []*commonpb.KeyValue{{Key: "event.name", Value: str("codex.tool_result")}}}, true},
		{&tracepb.Span_Event{Name: "codex.tool_decision"}, false},
		{&tracepb.Span_Event{Name: "x", Attributes: []*commonpb.KeyValue{{Key: "event.name", Value: str("codex.api_request")}}}, false},
		{&tracepb.Span_Event{}, false},
	} {
		if got := codexToolResult(c.e.GetName(), c.e.GetAttributes()); got != c.want {
			t.Errorf("%v: %v, want %v", c.e, got, c.want)
		}
	}
	// A log record names the event by its EventName or its event.name.
	for _, c := range []struct {
		l    *logspb.LogRecord
		want bool
	}{
		{&logspb.LogRecord{EventName: "codex.tool_result"}, true},
		{&logspb.LogRecord{Attributes: []*commonpb.KeyValue{{Key: "event.name", Value: str("codex.tool_result")}}}, true},
		{&logspb.LogRecord{EventName: "codex.user_prompt"}, false},
		{&logspb.LogRecord{Attributes: []*commonpb.KeyValue{{Key: "event.name", Value: str("codex.sse_event")}}}, false},
		{&logspb.LogRecord{}, false},
	} {
		if got := codexToolResult(c.l.GetEventName(), c.l.GetAttributes()); got != c.want {
			t.Errorf("%v: %v, want %v", c.l, got, c.want)
		}
	}
}

// TestPushCodex: a tool result event becomes a tool result packet with the tool, its MCP
// server, its call id, how long it ran, the size of its output and whether it failed. What
// the tool was given and returned, and who ran it, never reach a field.
func TestPushCodex(t *testing.T) {
	for _, c := range []struct {
		name                string
		e                   *tracepb.Span_Event
		pname, server, perr string
		bytes               int64
		latency             time.Duration
	}{
		{"builtin", codexEvent("tool_name", "shell", "duration_ms", intv(42), "success", "true", "output_length", intv(1200)),
			"shell", "", "", 1200, 42 * time.Millisecond},
		{"functions namespace", codexEvent("tool_name", "apply_patch", "tool_namespace", "functions", "success", boolv(true)),
			"apply_patch", "", "", 0, 0},
		{"mcp origin, functions namespace: no server", codexEvent("tool_name", "x", "tool_namespace", "functions", "tool_origin", "mcp"),
			"x", "", "", 0, 0},
		{"mcp origin, no namespace: no server", codexEvent("tool_name", "x", "mcp_tool", boolv(true)),
			"x", "", "", 0, 0},
		{"mcp namespace", codexEvent("tool_name", "get_issue", "tool_namespace", "mcp__github__", "mcp_tool", boolv(true), "output_length", "88"),
			"mcp__github__get_issue", "github", "", 88, 0},
		{"mcp origin", codexEvent("tool_name", "search", "tool_namespace", "docs", "tool_origin", "mcp"),
			"mcp__docs__search", "docs", "", 0, 0},
		{"mcp origin, prefixed namespace", codexEvent("tool_name", "search", "tool_namespace", "mcp__docs", "tool_origin", "mcp"),
			"mcp__docs__search", "docs", "", 0, 0},
		{"other namespace", codexEvent("tool_name", "open", "tool_namespace", "browser"),
			"browser__open", "", "", 0, 0},
		{"other namespace ending in the separator", codexEvent("tool_name", "open", "tool_namespace", "browser__"),
			"browser__open", "", "", 0, 0},
		{"mcp origin, a server named mcp", codexEvent("tool_name", "x", "tool_namespace", "mcp", "tool_origin", "mcp"),
			"mcp__mcp__x", "mcp", "", 0, 0},
		{"mcp origin, the prefix alone", codexEvent("tool_name", "x", "tool_namespace", "mcp__", "mcp_tool", boolv(true)),
			"x", "", "", 0, 0},
		{"mcp origin, a server with the separator in it", codexEvent("tool_name", "x", "tool_namespace", "mcp__a__b__", "tool_origin", "mcp"),
			"mcp__a__b__x", "a__b", "", 0, 0},
		{"mcp origin, no tool name", codexEvent("tool_namespace", "docs", "tool_origin", "mcp"),
			"mcp__docs__", "docs", "", 0, 0},
		{"failed", codexEvent("tool_name", "shell", "success", "false", "duration_ms", dblv(7)),
			"shell", "", agenttap.ToolFailed, 0, 7 * time.Millisecond},
		{"failed bool", codexEvent("tool_name", "shell", "success", boolv(false)),
			"shell", "", agenttap.ToolFailed, 0, 0},
		{"negative duration", codexEvent("tool_name", "shell", "duration_ms", intv(-5)),
			"shell", "", "", 0, 0},
	} {
		ring := agenttap.NewRing(4)
		(&Store{}).pushCodex(ring, c.e.GetAttributes(), c.e.GetTimeUnixNano())
		got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 4))
		if len(got) != 1 {
			t.Fatalf("%s: %d packets", c.name, len(got))
		}
		p := got[0]
		if p.Kind != agenttap.KindToolResult || p.Dir != agenttap.DirOut || string(p.Agent) != "codex" || string(p.Provider) != "otlp" ||
			string(p.Session) != "c-1" || string(p.Model) != "gpt-5-codex" || string(p.CallID) != "call_1" ||
			!p.Time.Equal(time.Unix(0, 1764493200000000000)) {
			t.Errorf("%s: kind %v dir %v agent %q provider %q session %q model %q call %q time %v",
				c.name, p.Kind, p.Dir, p.Agent, p.Provider, p.Session, p.Model, p.CallID, p.Time)
		}
		if string(p.Name) != c.pname || string(p.Server) != c.server || string(p.Error) != c.perr || p.Bytes != c.bytes || p.Latency != c.latency {
			t.Errorf("%s: name %q server %q error %q bytes %d latency %v; want %q %q %q %d %v",
				c.name, p.Name, p.Server, p.Error, p.Bytes, p.Latency, c.pname, c.server, c.perr, c.bytes, c.latency)
		}
		for _, f := range [][]byte{p.Agent, p.Provider, p.Session, p.Model, p.Name, p.Server, p.Error, p.CallID, p.Body} {
			if strings.Contains(string(f), "identity-marker") || strings.Contains(string(f), "content-marker") {
				t.Errorf("%s: identity or content in a packet field: %q", c.name, f)
			}
		}
		if len(p.Headers) != 0 || len(p.Body) != 0 {
			t.Errorf("%s: headers %d, body %d bytes", c.name, len(p.Headers), len(p.Body))
		}
	}
}

// codexExport is an OTLP trace export from service with one span carrying a tool result
// event and a tool decision event, under trace id id.
func codexExport(t *testing.T, service string, id byte) []byte {
	t.Helper()
	b, err := proto.Marshal(&tracepb.TracesData{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: str(service)}}},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{{
			TraceId: []byte{id, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}, SpanId: []byte{id, 1, 2, 3, 4, 5, 6, 7},
			Name: "handle_responses", StartTimeUnixNano: 1764493200000000000, EndTimeUnixNano: 1764493201000000000,
			Events: []*tracepb.Span_Event{
				codexEvent("tool_name", "shell"),
				{Name: "codex.tool_decision", TimeUnixNano: 1764493200000000000},
			},
		}}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestCodexEventsDivert: on the loopback receiver with the tap on, Codex's tool result
// events become packets and leave their span, which keeps its other events. The remote
// intake, another service and the tap off keep every event on the span.
func TestCodexEventsDivert(t *testing.T) {
	st := openStore(t)
	ring := agenttap.NewRing(16)
	st.SetTap(ring)
	loop := httptest.NewServer(st.Handler())
	t.Cleanup(loop.Close)
	const token = "s3cret-token-0123456"
	remote := httptest.NewServer(st.IngestHandler(token, nil))
	t.Cleanup(remote.Close)
	s := NewServer(st, nil, nil)
	events := func(id byte) int {
		t.Helper()
		tr, err := s.GetTrace(t.Context(), &debugv1.GetTraceRequest{TraceId: hex.EncodeToString([]byte{id, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15})})
		if err != nil || len(tr.GetSpans()) != 1 {
			t.Fatalf("trace %d: %v %v", id, tr, err)
		}
		return len(tr.GetSpans()[0].GetEvents())
	}
	send := func(url, service string, id byte, h ...string) {
		t.Helper()
		if code, body := post(t, url+"/v1/traces", "application/x-protobuf", codexExport(t, service, id), false, h...); code != http.StatusOK {
			t.Fatalf("%s: %d %s", service, code, body)
		}
	}

	send(loop.URL, "codex_cli_rs", 1)
	got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 16))
	if len(got) != 1 || got[0].Kind != agenttap.KindToolResult || string(got[0].Agent) != "codex" {
		t.Fatalf("loopback: %d packets %v", len(got), got)
	}
	if n := events(1); n != 1 {
		t.Errorf("loopback: %d span events, want the tool decision only", n)
	}

	send(remote.URL, "codex_cli_rs", 2, "Host", "ahto.example:4318", "Authorization", "Bearer "+token)
	send(loop.URL, "shop", 3)
	st.SetTap(nil)
	send(loop.URL, "codex_cli_rs", 4)
	if last := ring.Last(); last != 1 {
		t.Errorf("%d packets, want only the loopback codex export's 1", last)
	}
	for _, id := range []byte{2, 3, 4} {
		if n := events(id); n != 2 {
			t.Errorf("trace %d: %d span events, want 2", id, n)
		}
	}
}

// codexSkillRecord is Codex's codex.skill_invocation log record with attrs as key, value
// strings, and the identity attributes the real event carries.
func codexSkillRecord(attrs ...string) *logspb.LogRecord {
	l := &logspb.LogRecord{TimeUnixNano: 1764493200000000000, EventName: "codex.skill_invocation", Attributes: []*commonpb.KeyValue{
		{Key: "user.id", Value: str("identity-marker")},
		{Key: "user.account_id", Value: str("identity-marker")},
		{Key: "auth_mode", Value: str("identity-marker")},
		{Key: "model", Value: str("identity-marker")},
		{Key: "skill.scope", Value: str("user")},
		{Key: "skill.invocation_type", Value: str("explicit")},
		{Key: "conversation.id", Value: str("c-1")},
	}}
	for i := 0; i+1 < len(attrs); i += 2 {
		l.Attributes = append(l.Attributes, &commonpb.KeyValue{Key: attrs[i], Value: str(attrs[i+1])})
	}
	return l
}

// TestPushCodexSkill: a codex.skill_invocation record, named by its EventName or its
// event.name attribute, becomes a reported skill load in its conversation, named by
// skill.name when that is a real name; no identity field reaches a packet; no allocations.
func TestPushCodexSkill(t *testing.T) {
	byAttr := func(name string) *logspb.LogRecord {
		l := codexSkillRecord("skill.name", name, "event.name", "codex.skill_invocation")
		l.EventName = ""
		return l
	}
	for _, c := range []struct {
		name string
		l    *logspb.LogRecord
		want string
	}{
		{"real", codexSkillRecord("skill.name", "pdf"), "pdf"},
		{"plugin", codexSkillRecord("skill.name", "plugin:review"), "plugin:review"},
		{"bad", codexSkillRecord("skill.name", "rm -rf /"), ""},
		{"empty", codexSkillRecord("skill.name", ""), ""},
		{"absent", codexSkillRecord(), ""},
		{"event.name attribute", byAttr("pdf"), "pdf"},
	} {
		if !codexSkillInvocation(c.l) {
			t.Errorf("%s: not recognised", c.name)
		}
		ring := agenttap.NewRing(4)
		(&Store{}).pushSkill(ring, c.l, "codex", "conversation.id")
		got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 4))
		if len(got) != 1 {
			t.Fatalf("%s: %d packets", c.name, len(got))
		}
		p := got[0]
		if p.Kind != agenttap.KindSkillLoad || !p.Reported() || string(p.Agent) != "codex" || string(p.Provider) != agenttap.OTLPProvider ||
			string(p.Session) != "c-1" || string(p.Name) != c.want || len(p.Model) != 0 || len(p.CallID) != 0 || p.Turn != 0 {
			t.Errorf("%s: kind %v reported %v agent %q provider %q session %q name %q model %q; want name %q",
				c.name, p.Kind, p.Reported(), p.Agent, p.Provider, p.Session, p.Name, p.Model, c.want)
		}
		for _, f := range [][]byte{p.Agent, p.Provider, p.Session, p.Model, p.Name, p.Server, p.Error, p.CallID, p.Body} {
			if strings.Contains(string(f), "identity-marker") {
				t.Errorf("%s: identity in a packet field: %q", c.name, f)
			}
		}
	}
	if racetest.Enabled {
		return // the race detector allocates
	}
	ring, st := agenttap.NewRing(64), &Store{}
	l := codexSkillRecord("skill.name", "pdf")
	for range 256 {
		st.pushSkill(ring, l, "codex", "conversation.id")
	}
	if n := testing.AllocsPerRun(100, func() {
		if codexSkillInvocation(l) {
			st.pushSkill(ring, l, "codex", "conversation.id")
		}
	}); n != 0 {
		t.Errorf("%.0f allocations an event", n)
	}
}

// codexLogExport is an OTLP log export from service with a skill invocation, a tool result
// record, an API request record and a user prompt record, each with identity or content.
func codexLogExport(t *testing.T, service string) []byte {
	t.Helper()
	e := codexEvent("tool_name", "shell", "output_length", intv(64))
	b, err := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: str(service)}}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
			codexSkillRecord("skill.name", "pdf"),
			{EventName: "codex.tool_result", ObservedTimeUnixNano: 1764493200500000000, Attributes: e.GetAttributes(),
				Body: str("content-marker")},
			{EventName: "codex.api_request", TimeUnixNano: 1764493200000000000, Attributes: []*commonpb.KeyValue{{Key: "user.email", Value: str("identity-marker")}}},
			{EventName: "codex.user_prompt", TimeUnixNano: 1764493200000000000, Body: str("content-marker")},
		}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestCodexLogsDivert: on the loopback receiver with the tap on, Codex's skill invocation
// record becomes a skill load packet; its tool result record (the trace counts it) and
// every other record are dropped, no packet and no stored row. The remote intake, another
// service and the tap off keep every record as a row.
func TestCodexLogsDivert(t *testing.T) {
	st := openStore(t)
	ring := agenttap.NewRing(16)
	st.SetTap(ring)
	loop := httptest.NewServer(st.Handler())
	t.Cleanup(loop.Close)
	const token = "s3cret-token-0123456"
	remote := httptest.NewServer(st.IngestHandler(token, nil))
	t.Cleanup(remote.Close)
	s := NewServer(st, nil, nil)
	rows := func(service string) []*debugv1.LogRecord {
		t.Helper()
		resp, err := s.ListLogs(t.Context(), &debugv1.ListLogsRequest{Service: service})
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetLogs()
	}
	send := func(url, service string, h ...string) {
		t.Helper()
		if code, body := post(t, url+"/v1/logs", "application/x-protobuf", codexLogExport(t, service), false, h...); code != http.StatusOK {
			t.Fatalf("%s: %d %s", service, code, body)
		}
	}

	send(loop.URL, "codex_cli_rs")
	got, _, _ := ring.Since(0, make([]agenttap.Packet, 0, 16))
	if len(got) != 1 {
		t.Fatalf("loopback: %d packets %v, want the skill load only", len(got), got)
	}
	p := &got[0]
	if p.Kind != agenttap.KindSkillLoad || string(p.Agent) != "codex" || string(p.Provider) != "otlp" || string(p.Name) != "pdf" ||
		string(p.Session) != "c-1" || !p.Time.Equal(time.Unix(0, 1764493200000000000)) {
		t.Errorf("packet %v agent %q provider %q name %q session %q time %v", p.Kind, p.Agent, p.Provider, p.Name, p.Session, p.Time)
	}
	for _, f := range [][]byte{p.Agent, p.Provider, p.Session, p.Model, p.Name, p.Server, p.Error, p.CallID, p.Body} {
		if bytes.Contains(f, []byte("marker")) {
			t.Errorf("content or identity reached a packet: %q", f)
		}
	}
	if r := rows("codex_cli_rs"); len(r) != 0 {
		t.Errorf("loopback: rows %v, want none stored", r)
	}

	send(remote.URL, "codex_cli_rs-remote", "Host", "ahto.example:4318", "Authorization", "Bearer "+token)
	send(loop.URL, "shop")
	st.SetTap(nil)
	send(loop.URL, "codex_cli_rs-remote")
	if last := ring.Last(); last != 1 {
		t.Errorf("%d packets, want only the loopback codex export's 1", last)
	}
	if n := len(rows("codex_cli_rs-remote")); n != 8 {
		t.Errorf("remote and tap off: %d rows, want 8", n)
	}
	if n := len(rows("shop")); n != 4 {
		t.Errorf("another service: %d rows, want 4", n)
	}
}

// TestPushCodexZeroAlloc: once the pool is warm, a tool result event to a packet allocates
// nothing.
func TestPushCodexZeroAlloc(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	ring := agenttap.NewRing(64)
	e := codexEvent("tool_name", "get_issue", "tool_namespace", "mcp__github__", "mcp_tool", boolv(true), "duration_ms", intv(12), "output_length", intv(900))
	st := &Store{}
	for range 256 {
		st.pushCodex(ring, e.GetAttributes(), e.GetTimeUnixNano())
	}
	if n := testing.AllocsPerRun(100, func() { st.pushCodex(ring, e.GetAttributes(), e.GetTimeUnixNano()) }); n != 0 {
		t.Errorf("%.0f allocations an event", n)
	}
}

// BenchmarkPushCodex: an MCP tool's result event to a packet, the whole OTLP-to-ring
// step; 0 allocations.
func BenchmarkPushCodex(b *testing.B) {
	ring := agenttap.NewRing(4096)
	e := codexEvent("tool_name", "get_issue", "tool_namespace", "mcp__github__", "mcp_tool", boolv(true), "duration_ms", intv(12), "output_length", intv(900))
	st := &Store{}
	b.ReportAllocs()
	for b.Loop() {
		if codexToolResult(e.GetName(), e.GetAttributes()) {
			st.pushCodex(ring, e.GetAttributes(), e.GetTimeUnixNano())
		}
	}
}

// BenchmarkPushCodexSkill: a skill invocation record to a packet, the whole OTLP-to-ring
// step; 0 allocations.
func BenchmarkPushCodexSkill(b *testing.B) {
	ring := agenttap.NewRing(4096)
	l := codexSkillRecord("skill.name", "pdf")
	st := &Store{}
	b.ReportAllocs()
	for b.Loop() {
		if codexSkillInvocation(l) {
			st.pushSkill(ring, l, "codex", "conversation.id")
		}
	}
}
