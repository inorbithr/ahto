package agenttap

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/internal/racetest"
)

// postHook posts body to path on tap as Claude Code would, with h set on the request.
func postHook(t testing.TB, tap *Tap, method, path, body string, h map[string]string) int {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, "http://x"+path, strings.NewReader(body))
	for k, v := range h {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	tap.ServeHTTP(w, req)
	if w.Code == http.StatusNoContent && w.Body.Len() != 0 {
		t.Errorf("a 204 with a body: %q", w.Body)
	}
	return w.Code
}

// hookTap is a tap with the usual routes; a hook needs none of them.
func hookTap(t testing.TB) *Tap {
	t.Helper()
	up := fakeProvider(t)
	t.Cleanup(up.Close)
	tap, _ := newTap(t, up, false)
	return tap
}

const hookMarker = "HOOK-CONTENT-MARKER"

func hookBody(event, tool, extra string) string {
	return `{"session_id":"s-1","transcript_path":"x","cwd":"x","hook_event_name":"` + event +
		`","tool_name":"` + tool + `","tool_input":{"command":"` + hookMarker + `"},"tool_use_id":"toolu_1"` + extra + `}`
}

func TestHook(t *testing.T) {
	cases := []struct {
		name, body          string
		pkt                 bool
		tool, server, error string
		id                  string
		bytes               int64
		latency             time.Duration
	}{
		{name: "a run", body: hookBody(hookDone, "Bash", `,"tool_response":{"stdout":"`+hookMarker+`"},"duration_ms":42`),
			pkt: true, id: "toolu_1", tool: "Bash", bytes: int64(len(`{"stdout":"` + hookMarker + `"}`)), latency: 42 * time.Millisecond},
		{name: "a failure", body: hookBody(hookFailed, "Bash", `,"error":"`+hookMarker+`","duration_ms":7`),
			pkt: true, id: "toolu_1", tool: "Bash", error: ToolFailed, latency: 7 * time.Millisecond},
		{name: "MCP server from the hook", body: hookBody(hookDone, "mcp__docs__search", `,"mcp_server":{"name":"plugin:docs","source":"plugin"},"tool_response":"ok"`),
			pkt: true, id: "toolu_1", tool: "mcp__docs__search", server: "plugin:docs", bytes: 4},
		{name: "MCP server from the name", body: hookBody(hookDone, "mcp__github__get_issue", `,"tool_response":[]`),
			pkt: true, id: "toolu_1", tool: "mcp__github__get_issue", server: "github", bytes: 2},
		{name: "a skill", body: hookBody(hookDone, "Skill", `,"tool_response":"loaded"`),
			pkt: true, id: "toolu_1", tool: "Skill", bytes: 8},
		{name: "a negative duration", body: hookBody(hookDone, "Read", `,"duration_ms":-5`), pkt: true, id: "toolu_1", tool: "Read"},
		{name: "another event", body: hookBody("PreToolUse", "Bash", "")},
		{name: "no event", body: `{"session_id":"s-1","tool_name":"Bash"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tap := hookTap(t)
			if code := postHook(t, tap, http.MethodPost, "/tap/hooks/claude", c.body, nil); code != http.StatusNoContent {
				t.Fatalf("status %d, want 204", code)
			}
			if !c.pkt {
				if n := tap.Ring().Last(); n != 0 {
					t.Fatalf("%d packets, want none", n)
				}
				return
			}
			out := packets(t, tap, 1)
			if len(out) != 1 {
				t.Fatalf("%d packets, want 1", len(out))
			}
			p := &out[0]
			if p.Kind != KindToolResult || p.Dir != DirOut || string(p.Agent) != "claude" || string(p.Provider) != HooksRoute ||
				string(p.Session) != "s-1" || p.Time.IsZero() {
				t.Errorf("packet %v %v agent %q provider %q session %q time %v", p.Kind, p.Dir, p.Agent, p.Provider, p.Session, p.Time)
			}
			if string(p.CallID) != c.id {
				t.Errorf("call id %q, want %q", p.CallID, c.id)
			}
			if string(p.Name) != c.tool || string(p.Server) != c.server || string(p.Error) != c.error || p.Bytes != c.bytes || p.Latency != c.latency {
				t.Errorf("name %q server %q error %q bytes %d latency %v, want %q %q %q %d %v",
					p.Name, p.Server, p.Error, p.Bytes, p.Latency, c.tool, c.server, c.error, c.bytes, c.latency)
			}
			for _, f := range [][]byte{p.Agent, p.Provider, p.Session, p.Model, p.Name, p.Server, p.Error, p.CallID, p.Body} {
				if bytes.Contains(f, []byte(hookMarker)) {
					t.Errorf("what the tool was given or returned reached a packet: %q", f)
				}
			}
			if len(p.Headers) != 0 || len(p.Body) != 0 {
				t.Errorf("headers %d, body %d bytes: a hook keeps neither", len(p.Headers), len(p.Body))
			}
		})
	}
}

func TestHookRefused(t *testing.T) {
	body := hookBody(hookDone, "Bash", "")
	cases := []struct {
		name, method, path, body string
		h                        map[string]string
		code                     int
	}{
		{"another agent", http.MethodPost, "/tap/hooks/codex", body, nil, http.StatusNotFound},
		{"the bare route", http.MethodPost, "/tap/hooks", body, nil, http.StatusNotFound},
		{"a path below", http.MethodPost, "/tap/hooks/claude/x", body, nil, http.StatusNotFound},
		{"a GET", http.MethodGet, "/tap/hooks/claude", "", nil, http.StatusMethodNotAllowed},
		{"from a page", http.MethodPost, "/tap/hooks/claude", body, map[string]string{"Origin": "x"}, http.StatusForbidden},
		{"too large", http.MethodPost, "/tap/hooks/claude", strings.Repeat(" ", MaxHook+1), nil, http.StatusRequestEntityTooLarge},
		{"not an object", http.MethodPost, "/tap/hooks/claude", `["x"]`, nil, http.StatusBadRequest},
		{"not JSON", http.MethodPost, "/tap/hooks/claude", `{"session_id":`, nil, http.StatusBadRequest},
		{"cut short", http.MethodPost, "/tap/hooks/claude", `{"hook_event_name":"PostToolUse","tool_name":"Bash"`, nil, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tap := hookTap(t)
			if code := postHook(t, tap, c.method, c.path, c.body, c.h); code != c.code {
				t.Errorf("status %d, want %d", code, c.code)
			}
			if n := tap.Ring().Last(); n != 0 {
				t.Errorf("%d packets, want none", n)
			}
		})
	}
	t.Run("too large without a length", func(t *testing.T) {
		tap := hookTap(t)
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "http://x/tap/hooks/claude",
			strings.NewReader(strings.Repeat(" ", MaxHook+1)))
		req.ContentLength = -1
		w := httptest.NewRecorder()
		tap.ServeHTTP(w, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("status %d, want 413", w.Code)
		}
	})
	t.Run("a route named hooks or otlp", func(t *testing.T) {
		for _, name := range []string{HooksRoute, OTLPProvider} {
			if _, err := NewTap(t.Context(), NewRing(8), []Route{{name, "x"}}, Options{}); err == nil {
				t.Errorf("a route took the reserved name %q", name)
			}
		}
	})
}

// TestHookTurn: a hook's result belongs to the turn whose reply asked for the tool, the
// session's last.
func TestHookTurn(t *testing.T) {
	up := fakeProvider(t)
	t.Cleanup(up.Close)
	tap, srv := newTap(t, up, false)
	h := map[string]string{"X-Api-Key": "agent-key", "User-Agent": "claude-cli/2.1.0", "X-Claude-Code-Session-Id": "s-1"}
	for range 2 {
		if code, _ := call(t, srv, "/tap/anthropic/v1/messages", requestBody(20), h); code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
	}
	before := packets(t, tap, 1)
	var last uint64
	for i := range before {
		last = max(last, before[i].Turn)
	}
	if last != 2 {
		t.Fatalf("last turn %d, want 2", last)
	}
	n := tap.Ring().Last()
	if code := postHook(t, tap, http.MethodPost, "/tap/hooks/claude", hookBody(hookDone, "Bash", ""), nil); code != http.StatusNoContent {
		t.Fatalf("status %d", code)
	}
	if code := postHook(t, tap, http.MethodPost, "/tap/hooks/claude", strings.Replace(hookBody(hookDone, "Bash", ""), "s-1", "s-new", 1), nil); code != http.StatusNoContent {
		t.Fatalf("status %d", code)
	}
	out := packets(t, tap, int(n)+2)
	if p := out[len(out)-2]; p.Turn != 2 {
		t.Errorf("hook turn %d, want 2", p.Turn)
	}
	if p := out[len(out)-1]; p.Turn != 0 || string(p.Session) != "s-new" {
		t.Errorf("a session with no exchange: turn %d session %q, want 0 s-new", p.Turn, p.Session)
	}
}

// TestHookZeroAlloc: once warm, recording a hook allocates nothing.
func TestHookZeroAlloc(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	tap := hookTap(t)
	r := newBenchRequest("/tap/hooks/claude", []byte(hookBody(hookDone, "mcp__github__get_issue", `,"tool_response":{"body":"x"},"duration_ms":12`)))
	w := &discard{h: http.Header{}}
	for range 2 * 256 {
		r.reset()
		w.reset()
		tap.ServeHTTP(w, r.req)
	}
	if n := testing.AllocsPerRun(100, func() {
		r.reset()
		w.reset()
		tap.ServeHTTP(w, r.req)
	}); n != 0 {
		t.Errorf("%.0f allocations a hook", n)
	}
	if w.code != http.StatusNoContent {
		t.Errorf("status %d", w.code)
	}
}

// BenchmarkHook records one PostToolUse hook of an MCP tool.
func BenchmarkHook(b *testing.B) {
	tap := hookTap(b)
	body := []byte(hookBody(hookDone, "mcp__github__get_issue", `,"mcp_server":{"name":"github","source":"user"},"tool_response":{"body":"`+
		strings.Repeat("x", 2048)+`"},"duration_ms":12`))
	r := newBenchRequest("/tap/hooks/claude", body)
	w := &discard{h: http.Header{}}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		r.reset()
		w.reset()
		tap.ServeHTTP(w, r.req)
		if w.code != http.StatusNoContent {
			b.Fatalf("status %d", w.code)
		}
	}
}
