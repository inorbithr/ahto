package agenttap

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// backfillMarker is in every prompt, reply, tool input, tool output and error text of the
// fixtures: none of it may reach a packet, a post or a log.
const backfillMarker = "content-marker-4a"

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// backfill reads a fixture and gives every packet as a copy, and the stats.
func backfill(t testing.TB, claude bool, session string, data []byte) ([]Packet, BackfillStats) {
	t.Helper()
	var out []Packet
	b := NewBackfill(claude, session, func(p *Packet) {
		var c Packet
		p.copyTo(&c)
		out = append(out, c)
	})
	if err := b.Read(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	return out, b.Stats()
}

type bfWant struct {
	kind        Kind
	turn        uint64
	name        string
	server      string
	id          string
	bytes       int64
	failed      bool
	in, out, cr int64
	cw          int64
}

func checkBackfill(t *testing.T, got []Packet, want []bfWant, agent string) {
	t.Helper()
	if len(got) != len(want) {
		for _, p := range got {
			t.Logf("%v turn %d %s %s %s", p.Kind, p.Turn, p.Name, p.Server, p.CallID)
		}
		t.Fatalf("%d packets, want %d", len(got), len(want))
	}
	for i, p := range got {
		w := want[i]
		if p.Kind != w.kind || p.Turn != w.turn || string(p.Name) != w.name || string(p.Server) != w.server || string(p.CallID) != w.id ||
			p.Bytes != w.bytes || (len(p.Error) > 0) != w.failed || p.InputTokens != w.in || p.OutputTokens != w.out ||
			p.CacheReadTokens != w.cr || p.CacheWriteTokens != w.cw {
			t.Errorf("packet %d = %v turn %d name %q server %q id %q bytes %d err %q tokens %d/%d/%d/%d\n want %+v",
				i, p.Kind, p.Turn, p.Name, p.Server, p.CallID, p.Bytes, p.Error, p.InputTokens, p.OutputTokens, p.CacheReadTokens, p.CacheWriteTokens, w)
		}
		if string(p.Provider) != TranscriptProvider || string(p.Agent) != agent || p.Time.IsZero() {
			t.Errorf("packet %d provider %q agent %q time %v", i, p.Provider, p.Agent, p.Time)
		}
		if p.Kind != KindModelResponse && p.Kind != KindToolResult && p.ArgsHash == 0 {
			t.Errorf("packet %d (%v %s) has no ArgsHash", i, p.Kind, p.Name)
		}
		checkNoMarker(t, &p)
	}
}

func checkNoMarker(t testing.TB, p *Packet) {
	t.Helper()
	for _, f := range [][]byte{p.Agent, p.Provider, p.Session, p.Model, p.Name, p.Server, p.CallID, p.Error, p.Body} {
		if bytes.Contains(f, []byte(backfillMarker)) {
			t.Errorf("a %v packet holds the marker: %q", p.Kind, f)
		}
	}
	if string(p.AppendWire(nil)) != "" && strings.Contains(string(p.AppendWire(nil)), backfillMarker) {
		t.Errorf("a %v packet's wire line holds the marker", p.Kind)
	}
}

func TestBackfillClaude(t *testing.T) {
	got, st := backfill(t, true, "s-claude", fixture(t, "transcript-claude.jsonl"))
	// "ok" bytes: a tool_result's content is counted as it is written (JSON text).
	want := []bfWant{
		{kind: KindModelResponse, turn: 1, in: 10, out: 20, cr: 100, cw: 5},
		{kind: KindToolCall, turn: 1, name: "Bash", id: "toolu_1", bytes: int64(len(`{"command":"` + backfillMarker + `"}`))},
		{kind: KindMCPCall, turn: 1, name: "mcp__docs__search", server: "docs", id: "toolu_2", bytes: int64(len(`{"q":"` + backfillMarker + `"}`))},
		{kind: KindToolResult, turn: 1, name: "Bash", id: "toolu_1", failed: true, bytes: int64(len(`"` + backfillMarker + ` output ` + backfillMarker + `"`))},
		{kind: KindToolResult, turn: 1, name: "mcp__docs__search", server: "docs", id: "toolu_2", bytes: int64(len(`[{"type":"text","text":"` + backfillMarker + `"}]`))},
		{kind: KindModelResponse, turn: 2, in: 30, out: 5},
		{kind: KindToolCall, turn: 2, name: "Bash", id: "toolu_3", bytes: int64(len(`{"command":"` + backfillMarker + `"}`))},
		{kind: KindToolResult, turn: 2, name: "Bash", id: "toolu_3", bytes: int64(len(`"ok ` + backfillMarker + `"`))},
		{kind: KindModelResponse, turn: 3, in: 40, out: 6},
		{kind: KindSkillLoad, turn: 3, name: "pdf", id: "toolu_4", bytes: int64(len(`{"skill":"pdf","args":"` + backfillMarker + `"}`))},
		{kind: KindToolResult, turn: 3, name: "Skill", id: "toolu_4", bytes: int64(len(`"Launching skill ` + backfillMarker + `"`))},
		{kind: KindModelResponse, turn: 4, in: 50, out: 7},
	}
	checkBackfill(t, got, want, "claude")
	if string(got[0].Model) != "claude-x" || string(got[0].Session) != "s-claude" {
		t.Errorf("model %q session %q", got[0].Model, got[0].Session)
	}
	if got[1].ArgsHash != got[6].ArgsHash {
		t.Errorf("the same arguments hash %x and %x", got[1].ArgsHash, got[6].ArgsHash)
	}
	if st.Lines != 13 || st.Skipped != 1 || st.Packets != len(want) {
		t.Errorf("stats %+v, want 13 lines, 1 skipped, %d packets", st, len(want))
	}
}

func TestBackfillCodex(t *testing.T) {
	got, st := backfill(t, false, "", fixture(t, "transcript-codex.jsonl"))
	args := int64(len(`{"command": ["bash", "-lc", "` + backfillMarker + `"]}`))
	want := []bfWant{
		{kind: KindModelResponse, turn: 1, in: 100, out: 20, cr: 60},
		{kind: KindToolCall, turn: 1, name: "shell", id: "call_1", bytes: args},
		{kind: KindMCPCall, turn: 1, name: "mcp__docs__search", server: "docs", id: "call_2", bytes: int64(len(`{"q": "` + backfillMarker + `"}`))},
		{kind: KindToolResult, turn: 1, name: "shell", id: "call_1", bytes: int64(len(`"` + backfillMarker + ` output ` + backfillMarker + `"`))},
		{kind: KindToolResult, turn: 1, name: "shell", id: "call_1", failed: true},
		{kind: KindToolResult, turn: 1, name: "mcp__docs__search", server: "docs", id: "call_2", bytes: int64(len(`"` + backfillMarker + `"`))},
		{kind: KindModelResponse, turn: 2, in: 150, out: 30, cr: 100},
		{kind: KindToolCall, turn: 2, name: "shell", id: "call_3", bytes: args},
		{kind: KindToolResult, turn: 2, name: "shell", id: "call_3", bytes: int64(len(`"` + backfillMarker + `"`))},
		{kind: KindModelResponse, turn: 3, in: 180, out: 20, cr: 120},
	}
	// The repeated token_count of total 300 is not a reply; the call before it belongs to
	// the reply that token_count ends (its calls come first in a rollout).
	checkBackfill(t, got, want, "codex")
	if string(got[0].Model) != "gpt-x" || string(got[0].Session) != "codex-sess-1" {
		t.Errorf("model %q session %q", got[0].Model, got[0].Session)
	}
	if got[1].ArgsHash == 0 || got[1].ArgsHash != got[7].ArgsHash {
		t.Errorf("the same arguments hash %x and %x", got[1].ArgsHash, got[7].ArgsHash)
	}
	if st.Skipped != 1 || st.Packets != len(want) {
		t.Errorf("stats %+v", st)
	}
}

// TestBackfillOversizedLine: a line past MaxTranscriptLine is skipped and counted, and
// the lines after it are read.
func TestBackfillOversizedLine(t *testing.T) {
	data := fixture(t, "transcript-claude.jsonl")
	big := `{"type":"assistant","message":{"id":"msg_big","content":[{"type":"text","text":"` + strings.Repeat("x", MaxTranscriptLine+10) + `"}]}}` + "\n"
	clean, base := backfill(t, true, "s", data)
	got, st := backfill(t, true, "s", append([]byte(big), data...))
	if len(got) != len(clean) || st.Skipped != base.Skipped+1 {
		t.Errorf("%d packets, %d skipped; want %d and %d", len(got), st.Skipped, len(clean), base.Skipped+1)
	}
	got, st = backfill(t, true, "s", append(append([]byte(nil), data...), big[:len(big)-1]...)) // the last, unterminated
	if len(got) != len(clean) || st.Skipped != base.Skipped+1 {
		t.Errorf("unterminated: %d packets, %d skipped", len(got), st.Skipped)
	}
}

func TestBackfillScanAllocs(t *testing.T) {
	for _, c := range []struct {
		name   string
		claude bool
		file   string
		max    float64
	}{{"claude", true, "transcript-claude.jsonl", 0}, {"codex", false, "transcript-codex.jsonl", 0}} {
		lines := bytes.Split(fixture(t, c.file), []byte("\n"))
		n := 0
		b := NewBackfill(c.claude, "s", func(*Packet) { n++ })
		for _, l := range lines { // warm the buffers
			b.Line(l)
		}
		b.Flush()
		if got := testing.AllocsPerRun(20, func() {
			for _, l := range lines {
				b.Line(l)
			}
			b.Flush()
		}); got > c.max {
			t.Errorf("%s: a pass over %d lines allocated %v times, want %v", c.name, len(lines), got, c.max)
		}
	}
}

func BenchmarkTranscriptLine(b *testing.B) {
	for _, c := range []struct {
		name   string
		claude bool
		file   string
		line   int
	}{{"claude/tool_use", true, "transcript-claude.jsonl", 2}, {"claude/result", true, "transcript-claude.jsonl", 4},
		{"codex/function_call", false, "transcript-codex.jsonl", 4}, {"codex/token_count", false, "transcript-codex.jsonl", 6}} {
		line := bytes.Split(fixture(b, c.file), []byte("\n"))[c.line]
		b.Run(c.name, func(b *testing.B) {
			bf := NewBackfill(c.claude, "s", func(*Packet) {})
			b.SetBytes(int64(len(line)))
			b.ReportAllocs()
			for b.Loop() {
				bf.Line(line)
				bf.Flush()
			}
		})
	}
}

// postTranscript posts body to the tap's transcript route.
func postTranscript(t testing.TB, tap *Tap, path string, body []byte, h map[string]string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "http://x/tap/"+TranscriptProvider+path, bytes.NewReader(body))
	for k, v := range h {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	tap.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// wirePost is the packets of both fixtures as a backfill posts them.
func wirePost(t testing.TB) []byte {
	var post []byte
	for _, f := range []struct {
		claude bool
		file   string
	}{{true, "transcript-claude.jsonl"}, {false, "transcript-codex.jsonl"}} {
		p, _ := backfill(t, f.claude, "s-"+f.file[11:16], fixture(t, f.file))
		for i := range p {
			post = p[i].AppendWire(post)
		}
	}
	return post
}

func TestTranscriptPost(t *testing.T) {
	var logs bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&logs).Level(zerolog.TraceLevel)
	t.Cleanup(func() { log.Logger = old })

	tap := hookTap(t)
	post := wirePost(t)
	n := bytes.Count(post, []byte("\n"))
	code, reply := postTranscript(t, tap, "/packets", append(post, "not json\n{\"agent\":\"claude\"}\n"...), nil)
	if code != http.StatusOK || reply != `{"packets":`+itoa(n)+`,"skipped":2}`+"\n" {
		t.Fatalf("post = %d %q, want 200 with %d packets and 2 skipped", code, reply, n)
	}
	got, _, _ := tap.Ring().Since(0, make([]Packet, 256))
	if len(got) != n {
		t.Fatalf("ring holds %d packets, want %d", len(got), n)
	}
	for i := range got {
		p := &got[i]
		if string(p.Provider) != TranscriptProvider || p.Time.IsZero() {
			t.Fatalf("packet %d provider %q time %v", i, p.Provider, p.Time)
		}
		checkNoMarker(t, p)
	}
	if strings.Contains(string(post), backfillMarker) || strings.Contains(logs.String(), backfillMarker) {
		t.Errorf("the marker is in the post or the log: %q", logs.String())
	}
	// A result's error is the fixed text, never the agent's.
	for i := range got {
		if len(got[i].Error) > 0 && string(got[i].Error) != ToolFailed {
			t.Errorf("error %q", got[i].Error)
		}
	}
}

func itoa(n int) string { return strings.TrimSpace(strings.Repeat(" ", 0) + string(appendInt(nil, n))) }

func appendInt(b []byte, n int) []byte {
	if n >= 10 {
		b = appendInt(b, n/10)
	}
	return append(b, byte('0'+n%10))
}

func TestTranscriptPostRefusals(t *testing.T) {
	tap := hookTap(t)
	line := []byte(`{"agent":"claude","session":"s","turn":1,"kind":"tool_call","name":"Bash","call_id":"c"}` + "\n")
	for _, c := range []struct {
		name, path string
		method     string
		body       []byte
		h          map[string]string
		want       int
		packets    string
	}{
		{"ok", "/packets", "POST", line, nil, 200, `{"packets":1,"skipped":0}`},
		{"wrong path", "/other", "POST", line, nil, 404, ""},
		{"get", "/packets", "GET", nil, nil, 405, ""},
		{"from a page", "/packets", "POST", line, map[string]string{"Origin": "http://x"}, 403, ""},
		{"too large", "/packets", "POST", bytes.Repeat([]byte("x"), MaxHook+1), nil, 413, ""},
		{"a kind a backfill never makes", "/packets", "POST", []byte(`{"agent":"claude","session":"s","kind":"model_request"}` + "\n"), nil, 200, `{"packets":0,"skipped":1}`},
		{"a skill that is not a name", "/packets", "POST", []byte(`{"agent":"claude","session":"s","kind":"skill_load","name":"a b"}` + "\n"), nil, 200, `{"packets":0,"skipped":1}`},
		{"another agent", "/packets", "POST", []byte(`{"agent":"evil","session":"s","kind":"tool_call"}` + "\n"), nil, 200, `{"packets":0,"skipped":1}`},
		{"a wire line too long", "/packets", "POST", append(append([]byte(`{"agent":"claude","session":"`), bytes.Repeat([]byte("s"), maxWireLine)...), `","kind":"tool_call"}`+"\n"...), nil, 200, `{"packets":0,"skipped":1}`},
	} {
		req := httptest.NewRequestWithContext(context.Background(), c.method, "http://x/tap/transcript"+c.path, bytes.NewReader(c.body))
		for k, v := range c.h {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		tap.ServeHTTP(w, req)
		if w.Code != c.want || (c.packets != "" && strings.TrimSpace(w.Body.String()) != c.packets) {
			t.Errorf("%s: %d %q, want %d %s", c.name, w.Code, w.Body, c.want, c.packets)
		}
	}
	// A body past the limit with no length is refused too, not read whole.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "http://x/tap/transcript/packets", strings.NewReader(strings.Repeat("x", MaxHook+1)))
	req.ContentLength = -1
	w := httptest.NewRecorder()
	tap.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an unsized body past the limit = %d, want 413", w.Code)
	}
}

// TestTranscriptRouteReserved: "transcript" is no route a person may configure.
func TestTranscriptRouteReserved(t *testing.T) {
	if _, err := NewTap(t.Context(), NewRing(8), []Route{{Name: TranscriptProvider, Upstream: "https://x"}}, Options{}); err == nil {
		t.Fatal("a route named transcript was accepted")
	}
}
