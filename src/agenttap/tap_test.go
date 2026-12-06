package agenttap

import (
	"bytes"
	"context"
	"github.com/inorbithr/ahto/src/internal/racetest"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeProvider serves what a model provider would by path: a recorded stream for the
// three streaming formats, a whole JSON message under /json/, an error under /fail/, the
// request body's length under /echo, all only for the agent's own key.
func fakeProvider(t testing.TB) *httptest.Server {
	t.Helper()
	files := map[string][]byte{}
	for _, f := range []string{"anthropic.sse", "responses.sse", "chat.sse"} {
		b, err := os.ReadFile("testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		files[f] = b
	}
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "agent-key" && r.Header.Get("Authorization") != "Bearer agent-key" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == "/echo":
			_, _ = io.WriteString(w, strconv.Itoa(len(body)))
			return
		case strings.HasPrefix(r.URL.Path, "/fail/"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"boom"}}`)
			return
		case strings.HasPrefix(r.URL.Path, "/json/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-4-1","content":[`+
				`{"type":"text","text":"Hello"},{"type":"tool_use","id":"toolu_1","name":"Skill","input":{"skill":"pdf"}}],`+
				`"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":20}}`)
			return
		}
		var b []byte
		switch {
		case strings.HasSuffix(r.URL.Path, "/messages"):
			b = files["anthropic.sse"]
		case strings.HasSuffix(r.URL.Path, "/responses"):
			b = files["responses.sse"]
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			b = files["chat.sse"]
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		rc := http.NewResponseController(w)
		for _, c := range chunked(b, 97) {
			_, _ = w.Write(c)
			_ = rc.Flush()
		}
	}))
}

// newTap is a tap in front of the fake provider, served on a test listener.
func newTap(t testing.TB, up *httptest.Server, bodies bool) (*Tap, *httptest.Server) {
	t.Helper()
	tap, err := NewTap(t.Context(), NewRing(256), []Route{{"anthropic", up.URL}, {"openai", up.URL + "/v1"}, {"xai", up.URL}},
		Options{Bodies: bodies, Transport: up.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(tap)
	t.Cleanup(func() { srv.Close(); tap.Close() })
	return tap, srv
}

// call sends body to path through the tap with the agent's headers, and returns the
// status and the reply as the agent got it.
func call(t testing.TB, srv *httptest.Server, path, body string, h map[string]string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

// packets waits for want packets, then gives every packet in the ring: the tap records a
// reply once its last byte has gone to the agent, which can be after the agent has read it.
func packets(t testing.TB, tap *Tap, want int) []Packet {
	t.Helper()
	r := tap.Ring()
	deadline := time.After(5 * time.Second)
	for {
		c := r.C()
		if r.Last() >= uint64(want) {
			break
		}
		select {
		case <-c:
		case <-deadline:
			t.Fatalf("%d packets after 5s, want %d", r.Last(), want)
		}
	}
	out, _, _ := r.Since(0, make([]Packet, 0, 256))
	return out
}

func header(p *Packet, name string) (string, bool) {
	for _, h := range p.Headers {
		if strings.EqualFold(string(h.Name), name) {
			return string(h.Value), true
		}
	}
	return "", false
}

type packetView struct {
	Kind                           Kind
	Dir                            Dir
	Agent, Provider, Model         string
	Name, Server, Error, CallID    string
	Status                         int
	In, Out, CacheRead, CacheWrite int64
	Turn                           uint64
}

func pview(p *Packet) packetView {
	return packetView{p.Kind, p.Dir, string(p.Agent), string(p.Provider), string(p.Model),
		string(p.Name), string(p.Server), string(p.Error), string(p.CallID), p.Status,
		p.InputTokens, p.OutputTokens, p.CacheReadTokens, p.CacheWriteTokens, p.Turn}
}

// TestTapStreams sends each provider's stream through the tap: the agent gets every
// byte unchanged, and the tap records the request, the reply and each tool call.
func TestTapStreams(t *testing.T) {
	up := fakeProvider(t)
	defer up.Close()
	cases := []struct {
		path, ua, file string
		req            string
		want           []packetView
	}{
		{"/tap/anthropic/v1/messages", "claude-cli/2.1.0 (external, cli)", "anthropic.sse",
			`{"model":"claude-sonnet-4-5","stream":true,"messages":[]}`,
			[]packetView{
				{Kind: KindModelRequest, Dir: DirOut, Agent: "claude", Provider: "anthropic", Model: "claude-sonnet-4-5", Turn: 1},
				{Kind: KindModelResponse, Dir: DirIn, Agent: "claude", Provider: "anthropic", Model: "claude-sonnet-4-5",
					Status: 200, In: 12, Out: 89, CacheRead: 2000, CacheWrite: 100, Turn: 1},
				{Kind: KindMCPCall, Dir: DirIn, Agent: "claude", Provider: "anthropic", Model: "claude-sonnet-4-5",
					Name: "mcp__ahto__source_search", Server: "ahto", CallID: "toolu_01", Turn: 1},
			}},
		{"/tap/openai/responses", "codex_cli_rs/0.50.0", "responses.sse",
			`{"model":"gpt-5-codex","stream":true,"input":[]}`,
			[]packetView{
				{Kind: KindModelRequest, Dir: DirOut, Agent: "codex", Provider: "openai", Model: "gpt-5-codex", Turn: 1},
				{Kind: KindModelResponse, Dir: DirIn, Agent: "codex", Provider: "openai", Model: "gpt-5-codex",
					Status: 200, In: 5000, Out: 120, CacheRead: 4096, Turn: 1},
				{Kind: KindToolCall, Dir: DirIn, Agent: "codex", Provider: "openai", Model: "gpt-5-codex", Name: "shell", CallID: "call_A", Turn: 1},
				{Kind: KindMCPCall, Dir: DirIn, Agent: "codex", Provider: "openai", Model: "gpt-5-codex",
					Name: "source_search", Server: "ahto", CallID: "mcp_1", Turn: 1},
			}},
		{"/tap/xai/v1/chat/completions", "Grok-CLI/1.0", "chat.sse",
			`{"model":"grok-4","stream":true,"messages":[]}`,
			[]packetView{
				{Kind: KindModelRequest, Dir: DirOut, Agent: "grok", Provider: "xai", Model: "grok-4", Turn: 1},
				{Kind: KindModelResponse, Dir: DirIn, Agent: "grok", Provider: "xai", Model: "grok-4",
					Status: 200, In: 300, Out: 40, CacheRead: 128, Turn: 1},
				{Kind: KindToolCall, Dir: DirIn, Agent: "grok", Provider: "xai", Model: "grok-4", Name: "read_file", CallID: "call_1", Turn: 1},
			}},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			tap, srv := newTap(t, up, false)
			want, err := os.ReadFile("testdata/" + c.file)
			if err != nil {
				t.Fatal(err)
			}
			code, got := call(t, srv, c.path, c.req, map[string]string{"User-Agent": c.ua, "Authorization": "Bearer agent-key"})
			if code != http.StatusOK || !bytes.Equal(got, want) {
				t.Fatalf("agent got %d and %d bytes, want 200 and the stream's %d", code, len(got), len(want))
			}
			ps := packets(t, tap, len(c.want))
			if len(ps) != len(c.want) {
				t.Fatalf("%d packets, want %d: %+v", len(ps), len(c.want), ps)
			}
			for i := range ps {
				if g := pview(&ps[i]); g != c.want[i] {
					t.Errorf("packet %d:\n got %+v\nwant %+v", i, g, c.want[i])
				}
			}
			req, resp := &ps[0], &ps[1]
			if req.Bytes != int64(len(c.req)) || resp.Bytes != int64(len(want)) {
				t.Errorf("bytes: request %d reply %d, want %d and %d", req.Bytes, resp.Bytes, len(c.req), len(want))
			}
			if resp.TTFT <= 0 || resp.Latency < resp.TTFT {
				t.Errorf("ttft %v latency %v: want 0 < ttft <= latency", resp.TTFT, resp.Latency)
			}
			if len(req.Body) != 0 || len(resp.Body) != 0 {
				t.Error("bodies recorded while off")
			}
			if v, _ := header(req, "Authorization"); v != "Bearer [masked]" {
				t.Errorf("Authorization recorded as %q, want the scheme and the mask", v)
			}
			if v, _ := header(resp, "Content-Type"); v != "text/event-stream" {
				t.Errorf("reply Content-Type %q", v)
			}
			if string(req.Session) == "" || string(req.Session) != string(resp.Session) {
				t.Errorf("session %q then %q, want one session", req.Session, resp.Session)
			}
		})
	}
}

// TestTapReplies covers what is not a stream: a whole message, an upstream error, an
// upstream that is down, bodies kept and masked, the session and its turns.
func TestTapReplies(t *testing.T) {
	up := fakeProvider(t)
	defer up.Close()

	t.Run("whole message with a skill", func(t *testing.T) {
		tap, srv := newTap(t, up, true)
		req := `{"model":"claude-opus-4-1","messages":[{"role":"user","content":"hi"}],"api_key":"sk-in-body"}`
		h := map[string]string{"User-Agent": "claude-cli/2.1.0", "X-Api-Key": "agent-key", "X-Claude-Code-Session-Id": "s-1"}
		if code, _ := call(t, srv, "/tap/anthropic/json/v1/messages", req, h); code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
		if code, _ := call(t, srv, "/tap/anthropic/json/v1/messages", req, h); code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
		ps := packets(t, tap, 6)
		if len(ps) != 6 {
			t.Fatalf("%d packets, want 6", len(ps))
		}
		resp, skill := pview(&ps[1]), pview(&ps[2])
		if resp.In != 10 || resp.Out != 20 || resp.Model != "claude-opus-4-1" || ps[1].TTFT <= 0 {
			t.Errorf("reply %+v ttft %v", resp, ps[1].TTFT)
		}
		if skill.Kind != KindSkillLoad || skill.Name != "pdf" || skill.CallID != "toolu_1" {
			t.Errorf("tool packet %+v, want a skill load", skill)
		}
		for i, want := range []uint64{1, 1, 1, 2, 2, 2} {
			if ps[i].Turn != want || string(ps[i].Session) != "s-1" {
				t.Errorf("packet %d: session %q turn %d, want s-1 turn %d", i, ps[i].Session, ps[i].Turn, want)
			}
		}
		if v, _ := header(&ps[0], "X-Api-Key"); v != "[masked]" {
			t.Errorf("X-Api-Key recorded as %q", v)
		}
		if strings.Contains(string(ps[0].Body), "sk-in-body") || !strings.Contains(string(ps[0].Body), "claude-opus-4-1") {
			t.Errorf("request body %q: want it kept with the key masked", ps[0].Body)
		}
		if !strings.Contains(string(ps[1].Body), "Hello") {
			t.Errorf("reply body %q: want it kept", ps[1].Body)
		}
	})

	t.Run("upstream error", func(t *testing.T) {
		tap, srv := newTap(t, up, false)
		code, _ := call(t, srv, "/tap/anthropic/fail/v1/messages", `{"model":"m"}`, map[string]string{"X-Api-Key": "agent-key"})
		ps := packets(t, tap, 2)
		if code != http.StatusInternalServerError || len(ps) != 2 {
			t.Fatalf("status %d, %d packets", code, len(ps))
		}
		if ps[1].Status != 500 || string(ps[1].Error) != "boom" || string(ps[1].Agent) != "Go-http-client" {
			t.Errorf("reply %+v", pview(&ps[1]))
		}
	})

	t.Run("unknown agent key", func(t *testing.T) {
		tap, srv := newTap(t, up, false)
		code, _ := call(t, srv, "/tap/anthropic/v1/messages", `{}`, map[string]string{"User-Agent": "my-agent/1"})
		ps := packets(t, tap, 2)
		if code != http.StatusUnauthorized || len(ps) != 2 || ps[1].Status != 401 || string(ps[1].Error) != "Unauthorized" ||
			string(ps[1].Agent) != "my-agent" {
			t.Fatalf("status %d, packets %+v", code, ps)
		}
	})

	t.Run("upstream down", func(t *testing.T) {
		down := httptest.NewTLSServer(http.NotFoundHandler())
		tr := down.Client().Transport
		url := down.URL
		down.Close()
		tap, err := NewTap(t.Context(), NewRing(8), []Route{{"anthropic", url}}, Options{Transport: tr})
		if err != nil {
			t.Fatal(err)
		}
		defer tap.Close()
		srv := httptest.NewServer(tap)
		defer srv.Close()
		code, _ := call(t, srv, "/tap/anthropic/v1/messages", `{}`, nil)
		ps := packets(t, tap, 2)
		if code != http.StatusBadGateway || len(ps) != 2 || ps[1].Status != http.StatusBadGateway {
			t.Fatalf("status %d, packets %+v", code, ps)
		}
	})

	t.Run("refused paths", func(t *testing.T) {
		tap, srv := newTap(t, up, false)
		for path, want := range map[string]int{
			"/tap/nope/v1/messages":        http.StatusNotFound,
			"/tap/":                        http.StatusNotFound,
			"/other":                       http.StatusNotFound,
			"/tap/anthropic/v1/%2e%2e/x":   http.StatusForbidden,
			"/tap/anthropic/v1/./messages": http.StatusForbidden,
		} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.URL.Opaque = path // sent as is, not cleaned
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != want {
				t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
			}
		}
		if n := len(packets(t, tap, 2*2)); n != 2*2 { // the two refused by the route: request and reply
			t.Errorf("%d packets, want 4", n)
		}
	})

	t.Run("a body past the read limit goes whole", func(t *testing.T) {
		tap, srv := newTap(t, up, true)
		big := strings.Repeat("a", MaxRequest+12345)
		code, got := call(t, srv, "/tap/anthropic/echo", big, map[string]string{"X-Api-Key": "agent-key"})
		if code != http.StatusOK || string(got) != strconv.Itoa(len(big)) {
			t.Fatalf("upstream got %s bytes (status %d), want %d", got, code, len(big))
		}
		ps := packets(t, tap, 2)
		if ps[0].Bytes != MaxRequest || !ps[0].BodyCut || len(ps[0].Body) > MaxBody {
			t.Errorf("request packet: bytes %d cut %v body %d", ps[0].Bytes, ps[0].BodyCut, len(ps[0].Body))
		}
	})
}

func TestNewTapRefuses(t *testing.T) {
	for _, rs := range [][]Route{
		{{"", "https://x"}},
		{{"a/b", "https://x"}},
		{{"local", "https://x"}},
		{{"local/", "https://x"}},
		{{"local/a/b", "https://x"}},
		{{"local/..", "https://x"}},
		{{"..", "https://x"}},
		{{"a", "https://x"}, {"a", "https://x"}},
		{{"a", "http://x"}},
	} {
		if tap, err := NewTap(t.Context(), NewRing(8), rs, Options{}); err == nil {
			tap.Close()
			t.Errorf("%v: accepted", rs)
		}
	}
}

// TestTapLocalRoute: a model on this machine is reached at /tap/local/<name>/..., the
// two segments taken as its route; /tap/local alone, or another name, is not found.
func TestTapLocalRoute(t *testing.T) {
	up := fakeProvider(t)
	defer up.Close()
	tap, err := NewTap(t.Context(), NewRing(16), []Route{{"local/ollama", up.URL}}, Options{Transport: up.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(tap)
	defer func() { srv.Close(); tap.Close() }()
	req := `{"model":"claude-opus-4-1","messages":[{"role":"user","content":"hi"}]}`
	key := map[string]string{"Authorization": "Bearer agent-key"}
	if code, _ := call(t, srv, "/tap/local/ollama/json/v1/messages", req, key); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if ps := packets(t, tap, 2); string(ps[0].Provider) != "local/ollama" {
		t.Errorf("provider %q, want local/ollama", ps[0].Provider)
	}
	for _, path := range []string{"/tap/local", "/tap/local/", "/tap/local//ollama/v1/messages", "/tap/local/other/v1/messages", "/tap/ollama/v1/messages"} {
		if code, _ := call(t, srv, path, req, key); code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, code)
		}
	}
}

func TestRouteLen(t *testing.T) {
	for in, want := range map[string]int{"": 0, "anthropic": 9, "anthropic/v1": 9, "/x": 0, "local": 5, "local/": 5,
		"local/a": 7, "local/a/v1": 7, "local//a": 5, "localx/a": 6} {
		if got := routeLen(in); got != want {
			t.Errorf("routeLen(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestAgentOf(t *testing.T) {
	for ua, want := range map[string]string{
		"claude-cli/2.1.0 (external, cli)": "claude",
		"codex_cli_rs/0.50.0 (Mac OS)":     "codex",
		"codex-tui/1":                      "codex",
		"grok-cli/1":                       "grok",
		"GROK/1":                           "grok",
		"":                                 "unknown",
		"python-httpx/0.27":                "python-httpx",
		"curl 8":                           "curl",
		"agent":                            "agent",
	} {
		if got := agentOf(ua); got != want {
			t.Errorf("agentOf(%q) = %q, want %q", ua, got, want)
		}
	}
}

// TestTapZeroAlloc: once warm, what the tap adds to a request allocates nothing beyond
// what the proxy does on its own. The tap's share is measured as the difference.
func TestTapZeroAlloc(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	up := fakeProvider(t)
	defer up.Close()
	tap, _ := newTap(t, up, false)
	body := []byte(requestBody(20))
	serve := func(h http.Handler, path string) float64 {
		r := newBenchRequest(path, body)
		w := &discard{h: http.Header{}}
		// A round pushes k packets, so after 256 rounds every one of the ring's 256 slots
		// has held every kind of packet and grown its buffers to fit; twice that for margin.
		for range 2 * 256 {
			r.reset()
			w.reset()
			h.ServeHTTP(w, r.req)
		}
		return testing.AllocsPerRun(50, func() {
			r.reset()
			w.reset()
			h.ServeHTTP(w, r.req)
		})
	}
	bare := serve(tap.routes["anthropic"], "/v1/messages")
	tapped := serve(tap, "/tap/anthropic/v1/messages")
	if tapped > bare {
		t.Errorf("the tap adds %.0f allocations a request (%.0f bare, %.0f tapped)", tapped-bare, bare, tapped)
	}
}

// benchRequest is one request, reusable: reset rewinds its body and path.
type benchRequest struct {
	req  *http.Request
	path string
	body *bytes.Reader
	rc   io.ReadCloser // body, made once so a reset allocates nothing
	raw  []byte
}

func newBenchRequest(path string, body []byte) *benchRequest {
	b := &benchRequest{path: path, raw: body, body: bytes.NewReader(body)}
	b.rc = io.NopCloser(b.body)
	b.req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "http://x"+path, nil)
	b.req.Header.Set("X-Api-Key", "agent-key")
	b.req.Header.Set("User-Agent", "claude-cli/2.1.0")
	b.req.Header.Set("X-Claude-Code-Session-Id", "s-1")
	return b
}

func (b *benchRequest) reset() {
	b.body.Reset(b.raw)
	b.req.Body = b.rc
	b.req.ContentLength = int64(len(b.raw))
	b.req.URL.Path, b.req.URL.RawPath = b.path, ""
}

// discard is a ResponseWriter that keeps nothing but when the last byte came.
type discard struct {
	h    http.Header
	code int
	n    int
	last time.Time
}

func (d *discard) Header() http.Header { return d.h }
func (d *discard) WriteHeader(c int)   { d.code = c }
func (d *discard) Write(p []byte) (int, error) {
	d.n += len(p)
	d.last = time.Now()
	return len(p), nil
}
func (d *discard) Flush() {}
func (d *discard) reset() {
	clear(d.h)
	d.code, d.n, d.last = 0, 0, time.Time{}
}

// BenchmarkTap and BenchmarkPassthrough send the same streamed exchange to the same
// upstream, through the tap and through its bare route: the difference is the tap's cost.
// BenchmarkTapInline is the tap with its reader stopped, so every request is read after
// its reply. Each reports the 99th percentile of its request times, and of its tail: from
// the reply's last byte to the handler's return, which the agent waits out before the
// reply's end reaches it.
func BenchmarkTap(b *testing.B)         { benchExchange(b, "tap") }
func BenchmarkTapInline(b *testing.B)   { benchExchange(b, "inline") }
func BenchmarkPassthrough(b *testing.B) { benchExchange(b, "passthrough") }

func benchExchange(b *testing.B, mode string) {
	up := fakeProvider(b)
	defer up.Close()
	tap, _ := newTap(b, up, false)
	var h http.Handler = tap
	path := "/tap/anthropic/v1/messages"
	switch mode {
	case "passthrough":
		h, path = tap.routes["anthropic"], "/v1/messages"
	case "inline":
		tap.Close()
		<-tap.gone
	}
	body := []byte(requestBody(20))
	r := newBenchRequest(path, body)
	w := &discard{h: http.Header{}}
	ds, tails := make([]time.Duration, 0, b.N), make([]time.Duration, 0, b.N)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		r.reset()
		w.reset()
		start := time.Now()
		h.ServeHTTP(w, r.req)
		end := time.Now()
		ds, tails = append(ds, end.Sub(start)), append(tails, end.Sub(w.last))
		if w.code != http.StatusOK {
			b.Fatalf("status %d", w.code)
		}
	}
	_, _, p99 := Percentiles(ds)
	_, _, tail := Percentiles(tails)
	b.ReportMetric(float64(p99.Microseconds()), "p99-µs")
	b.ReportMetric(float64(tail.Microseconds()), "tail-p99-µs")
}

func TestBodyReaderGivesTheRest(t *testing.T) {
	for _, viaWriteTo := range []bool{true, false} {
		var rd bodyReader
		rd.Reset([]byte("read "))
		rd.rest = io.NopCloser(strings.NewReader("and the rest"))
		var out bytes.Buffer
		var err error
		if viaWriteTo {
			_, err = rd.WriteTo(&out)
		} else {
			_, err = io.Copy(&out, struct{ io.Reader }{&rd})
		}
		if err != nil || out.String() != "read and the rest" {
			t.Errorf("WriteTo %v: got %q, %v", viaWriteTo, out.String(), err)
		}
	}
}

func TestTapOfferedTools(t *testing.T) {
	up := fakeProvider(t)
	defer up.Close()
	tap, srv := newTap(t, up, false)
	h := map[string]string{"X-Api-Key": "agent-key", "X-Claude-Code-Session-Id": "s-1"}
	for _, body := range []string{requestBody(3), requestBody(3), requestBody(4)} {
		if code, _ := call(t, srv, "/tap/anthropic/json/v1/messages", body, h); code != http.StatusOK {
			t.Fatalf("status %d", code)
		}
	}
	// Each turn is the request, the result of the call before it, the reply and its call.
	ps := packets(t, tap, 12)
	if ps[1].Kind != KindToolResult || string(ps[1].Name) != "Read" || string(ps[1].CallID) != "toolu_39" || ps[1].Bytes == 0 {
		t.Fatalf("second packet %+v: want the tool result the request carries", pview(&ps[1]))
	}
	first, same, changed := &ps[2], &ps[6], &ps[10]
	for _, p := range []*Packet{first, same, changed} {
		if p.Kind != KindModelResponse || p.Tools == nil || p.SystemBytes == 0 || p.MessageBytes == 0 {
			t.Fatalf("reply %+v: want the offered tools and the context sizes", pview(p))
		}
	}
	if n := len(first.Tools.Tools); n != 3 || string(first.Tools.Tools[0].Name) != "mcp__ahto__tool_0" ||
		string(first.Tools.Tools[0].Server) != "ahto" || first.Tools.Tools[0].Bytes == 0 {
		t.Errorf("first turn offered %d tools, first %q on %q", n, first.Tools.Tools[0].Name, first.Tools.Tools[0].Server)
	}
	if same.Tools != first.Tools {
		t.Error("a turn offering the same tools does not share the first turn's set")
	}
	if changed.Tools == first.Tools || len(changed.Tools.Tools) != 4 {
		t.Errorf("a turn offering a fourth tool got %d tools, shared %v", len(changed.Tools.Tools), changed.Tools == first.Tools)
	}
	if ps[0].Tools != nil {
		t.Error("the request packet carries tools; only the reply should")
	}
}

// TestTapReadsWithoutReader: a request the reader cannot take, because its queue is full
// or it has stopped, is read on the reply's way out and still gives the offered tools.
func TestTapReadsWithoutReader(t *testing.T) {
	for name, stall := range map[string]func(*Tap){
		"queue full": func(tap *Tap) {
			// The reader takes a request whose done is already full and stays there until
			// cleanup; readQueue more fill its queue, whether or not it has taken that one yet.
			stuck := &exchange{done: make(chan struct{}, 1)}
			stuck.done <- struct{}{}
			tap.jobs <- stuck
			for range readQueue {
				tap.jobs <- &exchange{done: make(chan struct{}, 1)}
			}
			t.Cleanup(func() { <-stuck.done })
		},
		"reader stopped": func(tap *Tap) { tap.Close(); <-tap.gone },
	} {
		t.Run(name, func(t *testing.T) {
			up := fakeProvider(t)
			defer up.Close()
			tap, srv := newTap(t, up, false)
			stall(tap)
			h := map[string]string{"X-Api-Key": "agent-key", "X-Claude-Code-Session-Id": "s-1"}
			for range 2 {
				if code, _ := call(t, srv, "/tap/anthropic/json/v1/messages", requestBody(3), h); code != http.StatusOK {
					t.Fatalf("status %d", code)
				}
			}
			ps := packets(t, tap, 8)
			if p := &ps[2]; p.Tools == nil || len(p.Tools.Tools) != 3 || p.SystemBytes == 0 {
				t.Fatalf("reply %+v: want the 3 offered tools and the context sizes", pview(p))
			}
			if ps[6].Tools != ps[2].Tools {
				t.Error("the second turn does not share the first turn's set")
			}
		})
	}
}

func TestToolSets(t *testing.T) {
	s := newToolSets()
	var r Request
	if s.get(&r) != nil {
		t.Error("a request with no tools got a set")
	}
	read := func(n int) *ToolSet {
		if !r.Read([]byte(requestBody(n))) {
			t.Fatalf("request of %d tools not read", n)
		}
		return s.get(&r)
	}
	a := read(2)
	if read(2) != a {
		t.Error("the same tools gave a new set")
	}
	r.Tools[1].Bytes++ // same names, a changed definition
	if b := s.get(&r); b == a || b.Tools[1].Bytes != a.Tools[1].Bytes+1 {
		t.Error("a changed definition shared the old set")
	}
	for i := range maxToolSets {
		read(i + 3)
	}
	if len(s.sets) > maxToolSets {
		t.Errorf("%d sets kept, want at most %d", len(s.sets), maxToolSets)
	}
	if len(a.Tools) != 2 || string(a.Tools[0].Name) != "mcp__ahto__tool_0" {
		t.Errorf("a set changed after the table started again: %+v", a.Tools)
	}
}
