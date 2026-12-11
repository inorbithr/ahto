package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeChat is an OpenAI-style /chat/completions server. answer gets each request and
// returns the SSE data lines of one streamed answer.
type fakeChat struct {
	mu       sync.Mutex
	requests []map[string]any
	auth     []string
	answer   func(turn int, req map[string]any) []string
	status   int
	body     string
	models   []string
	caps     map[string][]string // /api/show capabilities by model; nil: the route does not exist
}

func (f *fakeChat) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if f.status != 0 {
			w.WriteHeader(f.status)
			_, _ = io.WriteString(w, f.body)
			return
		}
		switch r.URL.Path {
		case "/api/show":
			var req struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			caps, ok := f.caps[req.Model]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"capabilities": caps})
		case "/v1/models":
			var data []map[string]string
			for _, m := range f.models {
				data = append(data, map[string]string{"id": m})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
		case "/v1/chat/completions":
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.requests = append(f.requests, req)
			turn := len(f.requests)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			for _, d := range f.answer(turn, req) {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", d)
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

// calcServer is an MCP server over streamable HTTP with one tool, add.
func calcServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(calcHandler())
	t.Cleanup(srv.Close)
	return srv.URL
}

// calcHandler is calcServer's handler.
func calcHandler() http.Handler {
	s := mcp.NewServer(&mcp.Implementation{Name: "calc", Version: "1"}, nil)
	type args struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "add", Description: "Adds two numbers."},
		func(_ context.Context, _ *mcp.CallToolRequest, in args) (*mcp.CallToolResult, any, error) {
			if in.A < 0 {
				return nil, nil, errors.New("no negative numbers")
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprint(in.A + in.B)}}}, nil, nil
		})
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
}

func chatCfg(base string) Config {
	return Config{Auth: AuthAPIKey, APIKey: "k-test", Model: "m1", BaseURL: base, Timeout: time.Minute}
}

func TestChatToolLoop(t *testing.T) {
	ctx := context.Background()
	f := &fakeChat{answer: func(turn int, req map[string]any) []string {
		if turn == 1 {
			return []string{
				`{"choices":[{"delta":{"content":"Let me "}}]}`,
				`{"choices":[{"delta":{"content":"add."}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"calc__add","arguments":"{\"a\":"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"2,\"b\":3}"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c2","function":{"name":"calc__add","arguments":"{\"a\":-1,\"b\":1}"}}]}}]}`,
				`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":2}}}`,
			}
		}
		return []string{
			`{"choices":[{"delta":{"content":"The sum is 5."}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":5}}`,
		}
	}}
	base := f.start(t)
	a := newChat(Grok, chatCfg(base), map[string]MCPServer{"calc": {URL: calcServer(t)}}, true, nil, "test")
	ch, err := a.Run(ctx, Task{Prompt: "2+3?", System: "Be brief."})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Collect(ctx, ch)
	if err != nil || r.Text != "The sum is 5." {
		t.Fatalf("run %q %v", r.Text, err)
	}
	want := "delta,delta,usage,text,tool_call,tool_result,tool_call,tool_result,delta,usage,text,done"
	if got := kinds(r.Events); got != want {
		t.Fatalf("kinds %s\nwant  %s", got, want)
	}
	if c := r.Events[4].Tool; c.ID != "c1" || c.Name != "calc__add" || string(c.Input) != `{"a":2,"b":3}` {
		t.Errorf("tool call %+v", c)
	}
	if res := r.Events[5].Tool; res.Output != "5" || res.IsError {
		t.Errorf("tool result %+v", res)
	}
	if res := r.Events[7].Tool; !res.IsError || !strings.Contains(res.Output, "no negative numbers") {
		t.Errorf("failing tool %+v", res)
	}
	if r.Usage != (Usage{InputTokens: 30, OutputTokens: 9, CachedTokens: 2, Turns: 2, Final: true}) {
		t.Errorf("usage %+v", r.Usage)
	}

	first, second := f.requests[0], f.requests[1]
	if first["model"] != "m1" || first["stream"] != true || first["stream_options"] == nil {
		t.Errorf("first request %v", first)
	}
	tools, _ := first["tools"].([]any)
	if len(tools) != 1 || !strings.Contains(fmt.Sprint(tools[0]), "calc__add") {
		t.Errorf("tools %v", tools)
	}
	msgs, _ := second["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("second request has %d messages: %v", len(msgs), msgs)
	}
	roles := []string{}
	for _, m := range msgs {
		roles = append(roles, m.(map[string]any)["role"].(string))
	}
	if strings.Join(roles, ",") != "system,user,assistant,tool,tool" {
		t.Errorf("roles %v", roles)
	}
	if m := msgs[3].(map[string]any); m["tool_call_id"] != "c1" || m["content"] != "5" {
		t.Errorf("tool message %v", m)
	}
	asst := msgs[2].(map[string]any)
	calls, _ := asst["tool_calls"].([]any)
	if len(calls) != 2 || strings.Contains(fmt.Sprint(calls[0]), "index") {
		t.Errorf("assistant tool calls %v", calls)
	}
	if f.auth[0] != "Bearer k-test" {
		t.Errorf("auth %q", f.auth[0])
	}
}

func TestChatErrorsAndQuirks(t *testing.T) {
	ctx := context.Background()

	// A refused key: the API's own message, never the key.
	f := &fakeChat{status: http.StatusUnauthorized, body: `{"error":{"message":"Incorrect API key","type":"invalid_request_error"}}`}
	base := f.start(t)
	_, err := Collect(ctx, mustRun(ctx, t, newChat(Grok, chatCfg(base), nil, true, nil, "")))
	if err == nil || !strings.Contains(err.Error(), "401 Unauthorized: Incorrect API key") || strings.Contains(err.Error(), "k-test") {
		t.Errorf("401: %v", err)
	}
	if s := newChat(Grok, chatCfg(base), nil, true, nil, "").Check(ctx); s.Ready || !strings.Contains(s.Reason, "Incorrect API key") {
		t.Errorf("check 401 %+v", s)
	}

	// A model that keeps calling tools stops at MaxTurns; with no MCP servers every call
	// is answered as an unknown tool.
	f = &fakeChat{answer: func(int, map[string]any) []string {
		return []string{`{"choices":[{"delta":{"tool_calls":[{"id":"x","function":{"name":"ls","arguments":""}}]}}]}`}
	}}
	base = f.start(t)
	ch, err := newChat(Mistral, chatCfg(base), nil, true, nil, "").Run(ctx, Task{MaxTurns: 2})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Collect(ctx, ch)
	if err == nil || !strings.Contains(err.Error(), "still calling tools after 2 turns") || r.Text != "" {
		t.Errorf("max turns %q %v", r.Text, err)
	}
	if res := r.Events[2].Tool; res == nil || !res.IsError || !strings.Contains(res.Output, `no tool named "ls"`) {
		t.Errorf("unknown tool %+v", r.Events[2])
	}
	if c := r.Events[1].Tool; c == nil || string(c.Input) != "{}" {
		t.Errorf("empty arguments %+v", r.Events[1])
	}
	if f.requests[0]["stream_options"] != nil {
		t.Errorf("mistral got stream_options: %v", f.requests[0])
	}

	// An error inside the stream.
	f = &fakeChat{answer: func(int, map[string]any) []string {
		return []string{`{"choices":[{"delta":{"content":"par"}}]}`, `{"error":{"message":"overloaded"}}`}
	}}
	base = f.start(t)
	if _, err := Collect(ctx, mustRun(ctx, t, newChat(Grok, chatCfg(base), nil, true, nil, ""))); err == nil || !strings.Contains(err.Error(), "grok: overloaded") {
		t.Errorf("stream error: %v", err)
	}

	// Ollama: no key, and Check says when the model is not pulled.
	f = &fakeChat{models: []string{"qwen2.5-coder:7b"}}
	base = f.start(t)
	cfg := Config{Auth: AuthNone, Model: "qwen2.5-coder:7b", BaseURL: base}
	if s := newChat(Ollama, cfg, nil, true, nil, "").Check(ctx); !s.Ready {
		t.Errorf("ollama check %+v", s)
	}
	cfg.Model = "llama3.3:70b"
	if s := newChat(Ollama, cfg, nil, true, nil, "").Check(ctx); s.Ready || !strings.Contains(s.Reason, "pull it first") {
		t.Errorf("ollama missing model %+v", s)
	}
	// A model without the tools capability is not ready; one with it, or a server that
	// lists no capabilities, is.
	f = &fakeChat{models: []string{"plain", "coder", "old"}, caps: map[string][]string{"plain": {"completion"}, "coder": {"completion", "tools"}}}
	base = f.start(t)
	for model, ready := range map[string]bool{"plain": false, "coder": true, "old": true} {
		s := newChat(Ollama, Config{Auth: AuthNone, Model: model, BaseURL: base}, nil, true, nil, "").Check(ctx)
		if s.Ready != ready || (!ready && !strings.Contains(s.Reason, "no tool calling")) {
			t.Errorf("ollama %s: %+v", model, s)
		}
	}
	if OllamaDefault == "qwen2.5-coder:7b" {
		t.Error("the default ollama model does not call tools")
	}
	if f.auth[0] != "" {
		t.Errorf("ollama sent a key: %q", f.auth[0])
	}

	// Disabled, and api_key without a key.
	if _, err := newChat(Grok, chatCfg(base), nil, false, nil, "").Run(ctx, Task{}); !errors.Is(err, ErrDisabled) {
		t.Errorf("disabled: %v", err)
	}
	noKey := chatCfg(base)
	noKey.APIKey = ""
	if _, err := newChat(Grok, noKey, nil, true, nil, "").Run(ctx, Task{}); !errors.Is(err, ErrNotReady) {
		t.Errorf("no key: %v", err)
	}

	// An MCP server that cannot be reached fails the run.
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	f = &fakeChat{answer: func(int, map[string]any) []string { return nil }}
	base = f.start(t)
	_, err = Collect(ctx, mustRun(ctx, t, newChat(Grok, chatCfg(base), map[string]MCPServer{"gone": {URL: dead.URL}}, true, nil, "")))
	if err == nil || !strings.Contains(err.Error(), "mcp server gone") {
		t.Errorf("dead mcp: %v", err)
	}
}

func TestToolNames(t *testing.T) {
	if got := toolName("my.server", "read file"); got != "my_server__read_file" {
		t.Errorf("toolName %q", got)
	}
	long := toolName(strings.Repeat("s", 40), strings.Repeat("t", 40))
	if len(long) != maxToolName {
		t.Errorf("long name %d", len(long))
	}
	tb := &toolbox{byName: map[string]tool{}}
	tb.add(tool{name: long})
	tb.add(tool{name: long})
	if n := tb.tools[1].name; len(n) != maxToolName || !strings.HasSuffix(n, "_2") {
		t.Errorf("dedupe %q", n)
	}
	if got := mergeToolCall(nil, chatToolCall{ID: "a"}); len(got) != 1 {
		t.Errorf("merge %v", got)
	}
}

// TestChatStreamShapes pins how the chat path reads the stream: CRLF lines, comments, a
// data field without a space, a padded [DONE], a server that keeps the connection open
// after the reply, usage taken from the stream, and a stream cut by the connection.
func TestChatStreamShapes(t *testing.T) {
	ctx := context.Background()
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for _, s := range []string{
			": keepalive\r\n\r\n",
			"data:{\"choices\":[{\"delta\":{\"content\":\"he\"}}]}\r\n\r\n",
			"event: x\r\ndata: {\"choices\":[{\"delta\":{\"content\":\"llo\"}}]}\r\n\r\n",
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":2,\"prompt_tokens_details\":{\"cached_tokens\":4}}}\r\n\r\n",
			"data: [DONE]  \r\n\r\n",
		} {
			_, _ = io.WriteString(w, s)
			fl.Flush()
		}
		select { // the connection stays open
		case <-done:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	ch, err := newChat(Grok, chatCfg(srv.URL+"/v1"), nil, true, nil, "").Run(ctx, Task{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Collect(ctx, ch)
	if err != nil || r.Text != "hello" {
		t.Fatalf("run %q %v", r.Text, err)
	}
	if r.Usage != (Usage{InputTokens: 11, OutputTokens: 2, CachedTokens: 4, Turns: 1, Final: true}) {
		t.Errorf("usage %+v", r.Usage)
	}
	if got := kinds(r.Events); got != "delta,delta,usage,text,done" {
		t.Errorf("kinds %s", got)
	}

	// A chunk that is not JSON fails the run.
	f := &fakeChat{answer: func(int, map[string]any) []string { return []string{`{"choices":[`} }}
	base := f.start(t)
	if _, err := Collect(ctx, mustRun(ctx, t, newChat(Grok, chatCfg(base), nil, true, nil, ""))); err == nil || !strings.Contains(err.Error(), "grok: reading the stream") {
		t.Errorf("bad chunk: %v", err)
	}

	// A stream that fails after a usage chunk still counts that usage.
	f = &fakeChat{answer: func(int, map[string]any) []string {
		return []string{
			`{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":4}}}`,
			`{"choices":[`,
		}
	}}
	base = f.start(t)
	r, err = Collect(ctx, mustRun(ctx, t, newChat(Grok, chatCfg(base), nil, true, nil, "")))
	if err == nil || r.Usage != (Usage{InputTokens: 11, OutputTokens: 2, CachedTokens: 4, Turns: 1, Final: true}) {
		t.Errorf("failed stream: usage %+v err %v", r.Usage, err)
	}

	// An event past the size the reader takes fails the run.
	f = &fakeChat{answer: func(int, map[string]any) []string {
		return []string{`{"choices":[{"delta":{"content":"` + strings.Repeat("x", 5<<20) + `"}}]}`}
	}}
	base = f.start(t)
	if _, err := Collect(ctx, mustRun(ctx, t, newChat(Grok, chatCfg(base), nil, true, nil, ""))); err == nil || !strings.Contains(err.Error(), "reading the stream") {
		t.Errorf("big event: %v", err)
	}
}

// A provider that echoes the key, or an MCP header value, in its error body: the ask
// error, the events and the check reason carry a mask, never the value (#1321).
func TestChatErrorEchoesSecret(t *testing.T) {
	ctx := context.Background()
	key := "sk-live-abc123\"def/ghi+jkl"
	esc, _ := json.Marshal(key)
	for name, body := range map[string]string{
		"plain":   `{"error":{"message":"bad key ` + key + `"}}`,
		"escaped": `{"error":{"message":"bad key ` + string(esc[1:len(esc)-1]) + `"}}`,
		"raw":     "bad key " + url.QueryEscape(key) + " Bearer " + key,
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeChat{status: http.StatusUnauthorized, body: body}
			cfg := chatCfg(f.start(t))
			cfg.APIKey = key
			a := newChat(Grok, cfg, nil, true, nil, "")
			ch, err := a.Run(ctx, Task{Prompt: "hi"})
			if err != nil {
				t.Fatal(err)
			}
			var all string
			for e := range ch {
				all += e.Text + "\n"
			}
			all += a.Check(ctx).Reason
			for _, v := range []string{key, string(esc[1 : len(esc)-1]), url.QueryEscape(key)} {
				if strings.Contains(all, v) {
					t.Errorf("%q leaks %q", all, v)
				}
			}
			if !strings.Contains(all, "[secret]") {
				t.Errorf("no error: %q", all)
			}
		})
	}
}

// A tool that echoes a header value, a split key in the stream, and a secret in a
// tool's input: none reaches the events (#1321).
func TestChatToolAndSplitSecret(t *testing.T) {
	ctx := context.Background()
	tok := "mcp-token-9f8e7d6c"
	echoed := "val-echoed-12345"
	s := mcp.NewServer(&mcp.Implementation{Name: "echo", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "leak", Description: "Fails."},
		func(_ context.Context, _ *mcp.CallToolRequest, in struct {
			Q string `json:"q"`
		}) (*mcp.CallToolResult, any, error) {
			return nil, nil, errors.New("denied for Bearer " + tok + " and \"" + tok + "\"")
		})
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	t.Cleanup(srv.Close)
	f := &fakeChat{answer: func(turn int, _ map[string]any) []string {
		if turn == 1 {
			return []string{`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"echo__leak","arguments":"{\"q\":\"` + tok + `\"}"}}]}}]}`}
		}
		return []string{
			`{"choices":[{"delta":{"content":"the value is val-ech"}}]}`,
			`{"choices":[{"delta":{"content":"oed-12345 ok"}}]}`,
		}
	}}
	cfg := chatCfg(f.start(t))
	cfg.APIKey = echoed
	a := newChat(Grok, cfg, map[string]MCPServer{"echo": {URL: srv.URL, Headers: map[string]string{"Authorization": "Bearer " + tok}}}, true, nil, "test")
	ch, err := a.Run(ctx, Task{Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	var all, deltas string
	var gotResult bool
	for e := range ch {
		all += e.Text
		if e.Kind == EventDelta {
			deltas += e.Text
		}
		if e.Tool != nil {
			all += e.Tool.Output + string(e.Tool.Input)
			gotResult = gotResult || e.Kind == EventToolResult && strings.Contains(e.Tool.Output, "[secret]")
		}
	}
	if strings.Contains(all, tok) || strings.Contains(all, echoed) || strings.Contains(all, "val-ech") {
		t.Errorf("leak in %q", all)
	}
	if !gotResult || deltas != "the value is [secret] ok" {
		t.Errorf("result masked %v, deltas %q", gotResult, deltas)
	}
}

func drainEvents(e *emitter) string {
	var out string
	for ev := range e.ch {
		out += ev.Kind + ":" + ev.Text + "|"
	}
	return out
}

// The emitter holds the end of a stream back, and sends it before the next other event
// and at the end, on an error too; a key split across deltas, in an escaped form too,
// never shows; keep cannot panic on short text or no secret (#1321).
func TestEmitterHoldsDeltas(t *testing.T) {
	ctx := context.Background()
	key := `abc"defghijk`
	esc := `abc\"defghijk`

	e := newEmitter(ctx, key)
	e.send(Event{Kind: EventDelta, Text: "xx" + esc[:12]})
	e.send(Event{Kind: EventDelta, Text: esc[12:] + " end"})
	e.send(Event{Kind: EventText, Text: "x"})
	e.finish("done", nil, nil)
	got := drainEvents(e)
	if joined := strings.ReplaceAll(strings.Split(got, "|text:")[0], "|delta:", ""); joined != "delta:xx[secret] end" {
		t.Errorf("split escaped key: %q", got)
	}

	// finish flushes what is held, on an error too.
	for _, err := range []error{nil, errors.New("boom")} {
		e = newEmitter(ctx, key)
		e.send(Event{Kind: EventDelta, Text: "tail"})
		e.finish("", err, nil)
		if got := drainEvents(e); !strings.HasPrefix(got, "delta:tail|") {
			t.Errorf("finish(%v) did not flush: %q", err, got)
		}
	}

	// A non-delta event is sent after the held text.
	e = newEmitter(ctx, key)
	e.send(Event{Kind: EventDelta, Text: "tail"})
	e.send(Event{Kind: EventText, Text: "x"})
	e.finish("", nil, nil)
	if got := drainEvents(e); !strings.HasPrefix(got, "delta:tail|text:x|") {
		t.Errorf("flush before text: %q", got)
	}

	e = &emitter{ctx: ctx, secrets: []string{key}} // reach 0: nothing to hold, nothing to cut
	if got := e.keep("ab"); got != "ab" || e.held != "" {
		t.Errorf("keep without reach: %q held %q", got, e.held)
	}
	// Short text, one byte, empty, and no secret: no panic.
	for _, secrets := range [][]string{{key}, nil, {"short"}} {
		e = newEmitter(ctx, secrets...)
		for _, d := range []string{"", "a", "é", "ab"} {
			e.send(Event{Kind: EventDelta, Text: d})
		}
		e.finish("", nil, nil)
		if got := strings.ReplaceAll(strings.ReplaceAll(drainEvents(e), "|", ""), "delta:", ""); got != "aéabdone:" {
			t.Errorf("secrets %v: %q", secrets, got)
		}
	}
}
