package agenttap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/inorbithr/ahto/src/internal/racetest"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// toolView and turnView are a Turn in strings, so a test compares it whole.
type toolView struct {
	Index            int
	ID, Name, Server string
	ArgBytes         int64
}

type turnView struct {
	Model, StopReason, Error       string
	In, Out, CacheRead, CacheWrite int64
	Tools                          []toolView
	Content                        bool
	Text, Thinking                 int64
	Bytes, Events, Dropped         int64
	Done                           bool
}

func view(t *Turn) turnView {
	v := turnView{
		Model: string(t.Model), StopReason: string(t.StopReason), Error: string(t.Error),
		In: t.InputTokens, Out: t.OutputTokens, CacheRead: t.CacheReadTokens, CacheWrite: t.CacheWriteTokens,
		Content: t.Content, Text: t.TextBytes, Thinking: t.ThinkingBytes,
		Bytes: t.Bytes, Events: t.Events, Dropped: t.Dropped, Done: t.Done,
	}
	for _, tc := range t.Tools {
		v.Tools = append(v.Tools, toolView{tc.Index, string(tc.ID), string(tc.Name), string(tc.Server), tc.ArgBytes})
	}
	return v
}

func feed(d *Decoder, p []byte) {
	if n, err := d.Write(p); n != len(p) || err != nil {
		panic(fmt.Sprintf("Write took %d of %d: %v", n, len(p), err))
	}
}

// decode resets d for format f, writes the chunks and closes the stream.
func decode(d *Decoder, f Format, chunks ...[]byte) turnView {
	d.Reset(f)
	for _, c := range chunks {
		feed(d, c)
	}
	d.Close()
	return view(&d.Turn)
}

// chunked cuts b into pieces of n bytes.
func chunked(b []byte, n int) [][]byte {
	var out [][]byte
	for len(b) > n {
		out = append(out, b[:n])
		b = b[n:]
	}
	return append(out, b)
}

// endings are the three line endings a server-sent event stream may use.
var endings = []struct {
	name string
	conv func([]byte) []byte
}{
	{"lf", func(b []byte) []byte { return b }},
	{"crlf", func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n")) }},
	{"cr", func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\n"), []byte("\r")) }},
}

var streams = []struct {
	file   string
	format Format
	want   turnView
}{
	{"anthropic.sse", FormatAnthropic, turnView{
		Model: "claude-sonnet-4-5", StopReason: "tool_use",
		In: 12, Out: 89, CacheRead: 2000, CacheWrite: 100,
		Tools:   []toolView{{2, "toolu_01", "mcp__ahto__source_search", "ahto", 20}},
		Content: true, Text: 20, Thinking: 17, Events: 15, Done: true,
	}},
	{"responses.sse", FormatResponses, turnView{
		Model: "gpt-5-codex", StopReason: "completed",
		In: 5000, Out: 120, CacheRead: 4096,
		Tools:   []toolView{{1, "call_A", "shell", "", 12}, {2, "mcp_1", "source_search", "ahto", 9}},
		Content: true, Text: 5, Thinking: 8, Events: 12, Done: true,
	}},
	{"chat.sse", FormatChat, turnView{
		Model: "grok-4", StopReason: "tool_calls",
		In: 300, Out: 40, CacheRead: 128,
		Tools:   []toolView{{0, "call_1", "read_file", "", 15}},
		Content: true, Text: 7, Thinking: 5, Events: 8, Done: true,
	}},
}

// TestStreams decodes each recorded stream in every line ending, whole, cut at every
// byte and one byte at a time; every way must read the same turn.
func TestStreams(t *testing.T) {
	d := NewDecoder(0)
	for _, s := range streams {
		raw, err := os.ReadFile("testdata/" + s.file)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range endings {
			b := e.conv(raw)
			want := s.want
			want.Bytes = int64(len(b))
			if got := decode(d, s.format, b); !reflect.DeepEqual(got, want) {
				t.Fatalf("%s %s whole:\n got %+v\nwant %+v", s.file, e.name, got, want)
			}
			for k := 0; k <= len(b); k++ {
				if got := decode(d, s.format, b[:k], b[k:]); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s %s cut at %d:\n got %+v\nwant %+v", s.file, e.name, k, got, want)
				}
			}
			if got := decode(d, s.format, chunked(b, 1)...); !reflect.DeepEqual(got, want) {
				t.Fatalf("%s %s bytewise:\n got %+v\nwant %+v", s.file, e.name, got, want)
			}
		}
	}
}

func TestBody(t *testing.T) {
	cases := []struct {
		name   string
		format Format
		body   string
		ok     bool
		want   turnView
	}{
		{"anthropic message", FormatAnthropic,
			`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-4-1","content":[` +
				`{"type":"thinking","thinking":"abc","signature":"s"},{"type":"text","text":"Hello"},` +
				`{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"a"}},` +
				`{"type":"mcp_tool_use","id":"mcptoolu_1","name":"search","server_name":"ahto","input":{}}],` +
				`"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}`,
			true, turnView{
				Model: "claude-opus-4-1", StopReason: "tool_use", In: 10, Out: 20, CacheRead: 3, CacheWrite: 4,
				Tools:   []toolView{{2, "toolu_1", "Read", "", 17}, {3, "mcptoolu_1", "search", "ahto", 2}},
				Content: true, Text: 5, Thinking: 3, Done: true,
			}},
		{"responses incomplete", FormatResponses,
			`{"id":"resp_1","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},` +
				`"model":"gpt-5","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"abc"}]},` +
				`{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"Hi"},{"type":"refusal","refusal":"Sorry"}]},` +
				`{"type":"web_search_call","id":"ws_1","status":"completed"}],` +
				`"usage":{"input_tokens":50,"input_tokens_details":{"cached_tokens":10},"output_tokens":7}}`,
			true, turnView{
				Model: "gpt-5", StopReason: "max_output_tokens", In: 50, Out: 7, CacheRead: 10,
				Tools:   []toolView{{2, "ws_1", "web_search_call", "", 0}},
				Content: true, Text: 7, Thinking: 3, Done: true,
			}},
		{"chat completion", FormatChat,
			`{"id":"c","object":"chat.completion","model":"gpt-4o","choices":[` +
				`{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_9","type":"function","function":{"name":"mcp__fs__read","arguments":"{\"p\":1}"}}]},"finish_reason":"tool_calls"},` +
				`{"index":1,"message":{"content":"ignored"},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":3}}`,
			true, turnView{
				Model: "gpt-4o", StopReason: "tool_calls", In: 9, Out: 3,
				Tools:   []toolView{{0, "call_9", "mcp__fs__read", "fs", 7}},
				Content: true, Done: true,
			}},
		{"anthropic error", FormatAnthropic,
			`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
			true, turnView{Error: "Overloaded", Done: true}},
		{"not json", FormatChat, `nope`, false, turnView{Dropped: 1}},
		{"cut short", FormatAnthropic, `{"model":"x","content":[`, false, turnView{Model: "x", Dropped: 1}},
	}
	d := NewDecoder(0)
	for _, c := range cases {
		d.Reset(c.format)
		ok := d.Body([]byte(c.body))
		want := c.want
		want.Bytes = int64(len(c.body))
		if got := view(&d.Turn); ok != c.ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: ok %v, want %v\n got %+v\nwant %+v", c.name, ok, c.ok, got, want)
		}
	}
}

// TestStreamCases covers errors, odd fields and limits, each whole and bytewise.
func TestStreamCases(t *testing.T) {
	var msg strings.Builder
	msg.WriteString("x")
	for i := range 600 {
		if i%2 == 0 {
			msg.WriteString("é")
		} else {
			msg.WriteString(`\u00e9`)
		}
	}
	var many strings.Builder
	many.WriteString(`data: {"choices":[{"index":0,"delta":{"tool_calls":[`)
	for i := range 300 {
		if i > 0 {
			many.WriteString(",")
		}
		fmt.Fprintf(&many, `{"index":%d,"id":"c%d","function":{"name":"f","arguments":"ab"}}`, i, i)
	}
	many.WriteString("]}}]}\n\n")
	var kept []toolView
	for i := range maxTools {
		kept = append(kept, toolView{i, fmt.Sprintf("c%d", i), "f", "", 2})
	}

	cases := []struct {
		name   string
		format Format
		stream string
		want   turnView
	}{
		{"anthropic overloaded", FormatAnthropic,
			"event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n",
			turnView{Error: "Overloaded", Events: 1}},
		{"responses error", FormatResponses,
			"data: {\"type\":\"error\",\"code\":\"rate_limit\",\"message\":\"Slow down\",\"param\":null}\n\n",
			turnView{Error: "Slow down", Events: 1}},
		{"responses failed", FormatResponses,
			"data: {\"type\":\"response.failed\",\"response\":{\"id\":\"r\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"Boom\"},\"model\":\"gpt-5\"}}\n\n",
			turnView{Model: "gpt-5", StopReason: "failed", Error: "Boom", Events: 1, Done: true}},
		{"chat error message", FormatChat, "data: {\"error\":{\"message\":\"Bad key\",\"type\":\"invalid_request_error\"}}\n\n",
			turnView{Error: "Bad key", Events: 1}},
		{"chat error code", FormatChat, "data: {\"error\":{\"code\":\"quota\"}}\n\n", turnView{Error: "quota", Events: 1}},
		{"chat error string", FormatChat, "data: {\"error\":\"plain words\"}\n\n", turnView{Error: "plain words", Events: 1}},
		{"chat error number", FormatChat, "data: {\"error\":{\"code\":429}}\n\n", turnView{Events: 1}},
		{"bad json", FormatChat, "data: {nope\n\n", turnView{Events: 1, Dropped: 1}},
		{"error cut", FormatChat, "data: {\"error\":{\"message\":\"" + msg.String() + "\"}}\n\n",
			turnView{Error: "x" + strings.Repeat("é", 511), Events: 1}},
		{"data joined", FormatChat, "data: {\"choices\":[{\"index\":0,\ndata: \"delta\":{\"content\":\"ab\"}}]}\n\n",
			turnView{Content: true, Text: 2, Events: 1}},
		{"ignored fields", FormatChat, "event: ping\nid: 3\nretry: 5\ndataX: 1\n: note\n\ndata\n\ndata:[DONE]\n\n",
			turnView{Events: 2, Dropped: 1, Done: true}},
		{"padded done", FormatChat, "data: [DONE] \n\n", turnView{Events: 1, Done: true}},
		{"no blank line", FormatChat, `data: {"choices":[{"index":0,"delta":{"content":"abc"}}]}`,
			turnView{Content: true, Text: 3, Events: 1}},
		{"too many tools", FormatChat, many.String(),
			turnView{Tools: kept, Content: true, Events: 1}},
		{"done padded", FormatChat, "data: [DONE] \n\ndata:\t[DONE]\n\n",
			turnView{Events: 2, Done: true}},
	}
	d := NewDecoder(0)
	for _, c := range cases {
		want := c.want
		want.Bytes = int64(len(c.stream))
		b := []byte(c.stream)
		if got := decode(d, c.format, b); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, want)
		}
		if got := decode(d, c.format, chunked(b, 1)...); !reflect.DeepEqual(got, want) {
			t.Errorf("%s bytewise:\n got %+v\nwant %+v", c.name, got, want)
		}
	}
	if !utf8.Valid([]byte(cases[8].want.Error)) || len(cases[8].want.Error) != maxError-1 {
		t.Fatal("the cut error is not 1023 bytes of UTF-8")
	}
}

const good = "data: {\"model\":\"m\",\"choices\":[]}\n\n"

func TestMaxEvent(t *testing.T) {
	long := "data: " + strings.Repeat("a", MaxEvent+1) + "\n\n"
	comment := ": " + strings.Repeat("a", MaxEvent+1) + "\ndata: {\"model\":\"m\"}\n\n"
	half := "data: " + strings.Repeat("a", 3<<20) + "\n"
	cases := []struct {
		name   string
		stream string
		want   turnView
	}{
		{"long data line", long + good, turnView{Model: "m", Events: 1, Dropped: 1}},
		{"long comment", comment, turnView{Model: "m", Events: 1}},
		{"lines past MaxEvent", half + half + "\n" + good, turnView{Model: "m", Events: 1, Dropped: 1}},
		{"long line at close", "data: " + strings.Repeat("a", MaxEvent+1), turnView{Dropped: 1}},
	}
	d := NewDecoder(0)
	for _, c := range cases {
		b := []byte(c.stream)
		want := c.want
		want.Bytes = int64(len(b))
		whole := decode(d, FormatChat, b)
		if !reflect.DeepEqual(whole, want) {
			t.Errorf("%s whole:\n got %+v\nwant %+v", c.name, whole, want)
		}
		if got := decode(d, FormatChat, chunked(b, 64<<10)...); !reflect.DeepEqual(got, whole) {
			t.Errorf("%s chunked:\n got %+v\nwant %+v", c.name, got, whole)
		}
		if got := decode(d, FormatChat, b[:7], b[7:]); !reflect.DeepEqual(got, whole) {
			t.Errorf("%s cut in the field:\n got %+v\nwant %+v", c.name, got, whole)
		}
	}
}

func TestReset(t *testing.T) {
	chat, err := os.ReadFile("testdata/chat.sse")
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.ReadFile("testdata/anthropic.sse")
	if err != nil {
		t.Fatal(err)
	}
	d := NewDecoder(FormatAnthropic)
	decode(d, FormatAnthropic, other)
	if got, want := decode(d, FormatChat, chat), decode(NewDecoder(0), FormatChat, chat); !reflect.DeepEqual(got, want) {
		t.Fatalf("a reused decoder differs from a new one:\n got %+v\nwant %+v", got, want)
	}

	big := []byte("data: \"" + strings.Repeat("a", 300<<10) + "\"\n\n")
	decode(d, FormatChat, chunked(big, 1<<10)...)
	d.Reset(FormatChat)
	if cap(d.part) != 0 || cap(d.data) != 0 {
		t.Fatalf("Reset kept buffers past keepCap: part %d, data %d", cap(d.part), cap(d.data))
	}
}

// TestCRThenEmptyWrite: an empty write between the '\r' and the '\n' of one line ending
// must not turn the '\n' into a blank line.
func TestCRThenEmptyWrite(t *testing.T) {
	d := NewDecoder(FormatChat)
	feed(d, []byte("data: [DONE]\r"))
	feed(d, nil)
	feed(d, []byte("\n"))
	if d.Events != 0 {
		t.Fatalf("the CRLF's '\\n' ended the event: %d events", d.Events)
	}
	feed(d, []byte("\n"))
	if d.Events != 1 || !d.Done {
		t.Fatalf("the blank line did not end the event: %+v", view(&d.Turn))
	}
}

type defView struct {
	Name, Server string
	Bytes        int
}

type requestView struct {
	Model                                          string
	Stream                                         bool
	Tools                                          []defView
	ToolBytes, SystemBytes, MessageBytes, Messages int
	Results                                        []resultView
}

type resultView struct {
	ID, Name, Server string
	Bytes            int
	Error            bool
}

func viewRequest(r *Request) requestView {
	v := requestView{Model: string(r.Model), Stream: r.Stream, ToolBytes: r.ToolBytes,
		SystemBytes: r.SystemBytes, MessageBytes: r.MessageBytes, Messages: r.Messages}
	for _, d := range r.Tools {
		v.Tools = append(v.Tools, defView{string(d.Name), string(d.Server), d.Bytes})
	}
	for _, x := range r.Results {
		v.Results = append(v.Results, resultView{string(x.ID), string(x.Name), string(x.Server), x.Bytes, x.Error})
	}
	return v
}

func TestRequestRead(t *testing.T) {
	type c struct {
		name string
		body string
		ok   bool
		want requestView
	}
	var cases []c

	{
		sys := `"You are."`
		t1 := `{"name":"Read","description":"r","input_schema":{"type":"object"}}`
		t2 := `{"name":"mcp__ahto__source_search","input_schema":{}}`
		srv := `{"type":"url","url":"x","name":"gh"}`
		m1 := `{"role":"user","content":"hi"}`
		m2 := `{"role":"assistant","content":[{"type":"text","text":"yo"}]}`
		cases = append(cases, c{"anthropic",
			`{"model":"claude-sonnet-4-5","max_tokens":10,"stream":true,"system":` + sys + `,"tools":[` + t1 + `, ` + t2 +
				`],"mcp_servers":[` + srv + `],"messages":[` + m1 + `, ` + m2 + `]}`,
			true, requestView{
				Model: "claude-sonnet-4-5", Stream: true,
				Tools:     []defView{{"Read", "", len(t1)}, {"mcp__ahto__source_search", "ahto", len(t2)}, {"", "gh", len(srv)}},
				ToolBytes: len(t1) + len(t2) + len(srv), SystemBytes: len(sys),
				MessageBytes: len(m1) + len(m2), Messages: 2,
			}})
	}
	{
		instr := `"Be brief."`
		t1 := `{"type":"function","name":"shell","parameters":{}}`
		t2 := `{"type":"mcp","server_label":"ahto","server_url":"x"}`
		t3 := `{"type":"web_search"}`
		dev := `{"role":"developer","content":"rules"}`
		u := `{"role":"user","content":"go"}`
		out := `{"type":"function_call_output","call_id":"c","output":"ok"}`
		cases = append(cases, c{"responses",
			`{"model":"gpt-5-codex","instructions":` + instr + `,"tools":[` + t1 + `,` + t2 + `,` + t3 +
				`],"input":[` + dev + `,` + u + `,` + out + `],"stream":false}`,
			true, requestView{
				Model:     "gpt-5-codex",
				Tools:     []defView{{"shell", "", len(t1)}, {"", "ahto", len(t2)}, {"web_search", "", len(t3)}},
				ToolBytes: len(t1) + len(t2) + len(t3), SystemBytes: len(instr) + len(dev),
				MessageBytes: len(u) + len(out), Messages: 2,
				Results: []resultView{{ID: "c", Bytes: len(`"ok"`)}},
			}})
	}
	{
		s := `{"role":"system","content":"sys"}`
		u := `{"role":"user","content":"q"}`
		t1 := `{"type":"function","function":{"name":"read_file","parameters":{}}}`
		cases = append(cases, c{"chat",
			`{"model":"grok-4","messages":[` + s + `,` + u + `],"tools":[` + t1 + `],"stream":true}`,
			true, requestView{
				Model: "grok-4", Stream: true, Tools: []defView{{"read_file", "", len(t1)}},
				ToolBytes: len(t1), SystemBytes: len(s), MessageBytes: len(u), Messages: 1,
			}})
	}
	{
		var b strings.Builder
		var want []defView
		total := 0
		b.WriteString(`{"model":"m","input":"hello","tools":[`)
		for i := range 300 {
			tool := fmt.Sprintf(`{"type":"function","name":"t%d"}`, i)
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(tool)
			total += len(tool)
			if i < maxTools {
				want = append(want, defView{fmt.Sprintf("t%d", i), "", len(tool)})
			}
		}
		b.WriteString("]}")
		cases = append(cases, c{"string input and too many tools", b.String(), true, requestView{
			Model: "m", Tools: want, ToolBytes: total, MessageBytes: len(`"hello"`), Messages: 1,
		}})
	}
	{
		// Only the results after the model's last turn are new: the older ones were read
		// from the requests before.
		old := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"old"}]}`
		a1 := `{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"Read","input":{}}]}`
		a2 := `{"role":"assistant","content":[{"type":"text","text":"two"},{"type":"tool_use","id":"b","name":"mcp__ahto__source_search","input":{}},{"type":"tool_use","id":"c","name":"Bash","input":{}}]}`
		u := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"b","content":[{"type":"text","text":"found"}]},{"type":"tool_result","tool_use_id":"c","is_error":true,"content":"exit 1"},{"type":"tool_result","tool_use_id":"z","content":"?"},{"type":"text","text":"go on"}]}`
		cases = append(cases, c{"anthropic results",
			`{"model":"m","messages":[` + a1 + `,` + old + `,` + a2 + `,` + u + `]}`,
			true, requestView{
				Model: "m", MessageBytes: len(a1) + len(old) + len(a2) + len(u), Messages: 4,
				Results: []resultView{
					{"b", "mcp__ahto__source_search", "ahto", len(`[{"type":"text","text":"found"}]`), false},
					{"c", "Bash", "", len(`"exit 1"`), true},
					{"z", "", "", len(`"?"`), false},
				},
			}})
	}
	{
		a := `{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{}"}},{"id":"c2","type":"function","function":{"name":"mcp__fs__list","arguments":"{}"}}]}`
		t1 := `{"role":"tool","tool_call_id":"c1","content":"abc"}`
		t2 := `{"role":"tool","tool_call_id":"c2","content":"de"}`
		cases = append(cases, c{"chat results",
			`{"model":"grok-4","messages":[` + a + `,` + t1 + `,` + t2 + `]}`,
			true, requestView{
				Model: "grok-4", MessageBytes: len(a) + len(t1) + len(t2), Messages: 3,
				Results: []resultView{{"c1", "read_file", "", len(`"abc"`), false}, {"c2", "mcp__fs__list", "fs", len(`"de"`), false}},
			}})
	}
	{
		r := `{"type":"reasoning","summary":[]}`
		f := `{"type":"function_call","call_id":"k","name":"shell","arguments":"{}"}`
		x := `{"type":"custom_tool_call","call_id":"p","name":"apply_patch","input":"*"}`
		o1 := `{"type":"function_call_output","call_id":"k","output":"ok"}`
		o2 := `{"type":"custom_tool_call_output","call_id":"p","output":"done"}`
		cases = append(cases, c{"responses results",
			`{"model":"gpt-5-codex","input":[` + r + `,` + f + `,` + x + `,` + o1 + `,` + o2 + `]}`,
			true, requestView{
				Model: "gpt-5-codex", MessageBytes: len(r) + len(f) + len(x) + len(o1) + len(o2), Messages: 5,
				Results: []resultView{{"k", "shell", "", len(`"ok"`), false}, {"p", "apply_patch", "", len(`"done"`), false}},
			}})
	}
	{
		// With no turn of the model's, the whole input is new: a Responses request that goes
		// on from previous_response_id sends only the results, named by no call it holds.
		o := `{"type":"function_call_output","call_id":"k","output":"ok"}`
		u := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"x"},{"type":"text","text":"hi"}]}`
		cases = append(cases,
			c{"no model turn, responses", `{"model":"m","input":[` + o + `]}`, true, requestView{
				Model: "m", MessageBytes: len(o), Messages: 1, Results: []resultView{{"k", "", "", len(`"ok"`), false}},
			}},
			c{"no model turn, messages", `{"model":"m","messages":[` + u + `]}`, true, requestView{
				Model: "m", MessageBytes: len(u), Messages: 1, Results: []resultView{{"a", "", "", len(`"x"`), false}},
			}},
		)
	}
	{
		// A new prompt after the results: when the model answered them, they went with the
		// request before and nothing here is new; when it did not, they are still read.
		a1 := `{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"Read","input":{}}]}`
		u1 := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"abc"}]}`
		a2 := `{"role":"assistant","content":[{"type":"text","text":"done"}]}`
		u2 := `{"role":"user","content":[{"type":"text","text":"next"}]}`
		cases = append(cases,
			c{"prompt after answered results", `{"model":"m","messages":[` + a1 + `,` + u1 + `,` + a2 + `,` + u2 + `]}`, true, requestView{
				Model: "m", MessageBytes: len(a1) + len(u1) + len(a2) + len(u2), Messages: 4,
			}},
			c{"prompt after unanswered results", `{"model":"m","messages":[` + a1 + `,` + u1 + `,` + u2 + `]}`, true, requestView{
				Model: "m", MessageBytes: len(a1) + len(u1) + len(u2), Messages: 3, Results: []resultView{{"a", "Read", "", len(`"abc"`), false}},
			}},
		)
	}
	cases = append(cases,
		c{"array", `[]`, false, requestView{}},
		c{"cut short", `{"model":"m","messages":[`, false, requestView{Model: "m"}},
	)

	var r Request
	for _, c := range cases {
		ok := r.Read([]byte(c.body))
		if got := viewRequest(&r); ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: ok %v, want %v\n got %+v\nwant %+v", c.name, ok, c.ok, got, c.want)
		}
		var fresh Request
		fresh.Read([]byte(c.body))
		if !reflect.DeepEqual(viewRequest(&r), viewRequest(&fresh)) {
			t.Errorf("%s: a reused Request differs from a new one", c.name)
		}
	}
}

func TestSplitMCPName(t *testing.T) {
	cases := []struct{ in, server, tool string }{
		{"mcp__ahto__source_search", "ahto", "source_search"},
		{"mcp__a__b__c", "a", "b__c"},
		{"mcp____x", "", ""},
		{"mcp__ahto__", "", ""},
		{"mcp__ahto", "", ""},
		{"read_file", "", ""},
	}
	for _, c := range cases {
		s, tool, ok := SplitMCPName([]byte(c.in))
		if string(s) != c.server || string(tool) != c.tool || ok != (c.server != "") {
			t.Errorf("SplitMCPName(%q) = %q, %q, %v", c.in, s, tool, ok)
		}
	}
}

// TestSetMCPName: the name SetMCPName writes is the one SplitMCPName reads, and it is cut
// at the field limit.
func TestSetMCPName(t *testing.T) {
	var f []byte
	for _, c := range []struct{ server, tool string }{{"ahto", "source_search"}, {"github", "get_issue"}, {"docs", "a__b"}} {
		SetMCPName(&f, c.server, c.tool)
		if want := MCPPrefix + c.server + MCPSep + c.tool; string(f) != want {
			t.Errorf("SetMCPName(%q, %q) = %q, want %q", c.server, c.tool, f, want)
		}
		if s, tool, ok := SplitMCPName(f); !ok || string(s) != c.server || string(tool) != c.tool {
			t.Errorf("SplitMCPName(%q) = %q, %q, %v", f, s, tool, ok)
		}
	}
	// No server, or a server with MCPSep in its name, is written as given but does not
	// read back: SplitMCPName refuses the first and cuts the second at its first MCPSep,
	// so the packet's Server field, not the name, is the one to trust.
	for _, c := range []struct{ server, tool, splitServer, splitTool string }{
		{"", "x", "", ""}, {"a__b", "x", "a", "b__x"},
	} {
		SetMCPName(&f, c.server, c.tool)
		if want := MCPPrefix + c.server + MCPSep + c.tool; string(f) != want {
			t.Errorf("SetMCPName(%q, %q) = %q, want %q", c.server, c.tool, f, want)
		}
		s, tool, ok := SplitMCPName(f)
		if ok != (c.splitServer != "") || string(s) != c.splitServer || string(tool) != c.splitTool {
			t.Errorf("SplitMCPName(%q) = %q, %q, %v; want %q, %q", f, s, tool, ok, c.splitServer, c.splitTool)
		}
	}
	SetMCPName(&f, strings.Repeat("s", maxField), "tool")
	if len(f) != maxField || !bytes.HasPrefix(f, []byte(MCPPrefix)) {
		t.Errorf("a long server: %d bytes, want %d", len(f), maxField)
	}
	if n := testing.AllocsPerRun(100, func() { SetMCPName(&f, "github", "get_issue") }); n != 0 && !racetest.Enabled {
		t.Errorf("%.0f allocations", n)
	}
}

func TestMCPServer(t *testing.T) {
	for in, want := range map[string]string{
		"docs": "docs", "mcp__docs": "docs", "mcp__docs__": "docs", "mcp__a__b__": "a__b",
		"mcp__": "", "": "", "mcp": "mcp", "docs__": "docs",
	} {
		if got := MCPServer(in); got != want {
			t.Errorf("MCPServer(%q) = %q, want %q", in, got, want)
		}
	}
	if n := testing.AllocsPerRun(100, func() { _ = MCPServer("mcp__docs__") }); n != 0 && !racetest.Enabled {
		t.Errorf("%.0f allocations", n)
	}
}

func TestNumber(t *testing.T) {
	cases := []struct {
		in string
		n  int64
		ok bool
	}{
		{"0", 0, true}, {"123", 123, true}, {"-5", -5, true}, {"1.9", 1, true}, {"1e3", 1, true},
		{"999999999999999999", 999999999999999999, true}, {"1234567890123456789", 0, false},
		{"", 0, false}, {"-", 0, false}, {"x", 0, false}, {`"5"`, 0, false}, {"null", 0, false},
	}
	for _, c := range cases {
		if n, ok := number([]byte(c.in)); n != c.n || ok != c.ok {
			t.Errorf("number(%q) = %d, %v; want %d, %v", c.in, n, ok, c.n, c.ok)
		}
	}
}

// TestStrings checks strLen and appendString against encoding/json.
func TestStrings(t *testing.T) {
	for _, v := range []string{
		`""`, `"plain"`, `"a\nb"`, `"\u00e9"`, `"é raw"`, `"\ud83d\ude00"`, `"\ud83d"`, `"\ud83dx"`,
		`"\ud83d\u0041"`, `"\"\\\/\b\f\r\t"`, `"\uDE00\ud83d"`, `"tab\u0009end"`,
	} {
		checkString(t, []byte(v))
	}
	cuts := []struct {
		v    string
		n    int
		want string
	}{
		{`"ééé"`, 5, "éé"}, {`"a\u00e9"`, 2, "a"}, {`"ab\qc"`, 10, "ab"}, {`"abc"`, 0, ""}, {`5`, 10, ""},
	}
	for _, c := range cuts {
		if got := appendString(nil, []byte(c.v), c.n); string(got) != c.want {
			t.Errorf("appendString(%s, %d) = %q, want %q", c.v, c.n, got, c.want)
		}
	}
}

// checkString compares strLen and appendString with encoding/json for v, a JSON string
// that encoding/json reads as written (valid UTF-8, nothing around the quotes).
func checkString(t *testing.T, v []byte) {
	t.Helper()
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		t.Fatalf("%s: %v", v, err)
	}
	if n := strLen(v); n != int64(len(s)) {
		t.Errorf("strLen(%s) = %d, want %d", v, n, len(s))
	}
	if got := appendString(nil, v, len(v)*3); string(got) != s {
		t.Errorf("appendString(%s) = %q, want %q", v, got, s)
	}
}

// TestZeroAlloc: a decoder or Request reused across replies does not allocate.
func TestZeroAlloc(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	for _, s := range streams {
		b, err := os.ReadFile("testdata/" + s.file)
		if err != nil {
			t.Fatal(err)
		}
		chunks := chunked(b, 64)
		d := NewDecoder(s.format)
		run := func() {
			d.Reset(s.format)
			for _, c := range chunks {
				feed(d, c)
			}
			d.Close()
		}
		run()
		if a := testing.AllocsPerRun(100, run); a != 0 {
			t.Errorf("%s: %v allocs per stream", s.file, a)
		}
	}
	body := []byte(`{"model":"gpt-4o","choices":[{"index":0,"message":{"content":"hi","tool_calls":[{"id":"c","function":{"name":"mcp__fs__read","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":9}}`)
	d := NewDecoder(FormatChat)
	body1 := func() {
		d.Reset(FormatChat)
		d.Body(body)
	}
	body1()
	if a := testing.AllocsPerRun(100, body1); a != 0 {
		t.Errorf("Body: %v allocs", a)
	}
	req := []byte(requestBody(50))
	var r Request
	read := func() { r.Read(req) }
	read()
	if a := testing.AllocsPerRun(100, read); a != 0 {
		t.Errorf("Request.Read: %v allocs", a)
	}
}

// requestBody is an Anthropic request offering n tools, about the size an agent sends,
// whose turns hand back tool results.
func requestBody(n int) string { return anthropicRequest(n, true) }

// anthropicRequest is requestBody, or without results the request the benchmarks read
// before the tap read tool results, so a change can be measured on the same body.
func anthropicRequest(n int, results bool) string {
	var b strings.Builder
	b.WriteString(`{"model":"claude-sonnet-4-5","max_tokens":32000,"stream":true,"system":[{"type":"text","text":"` +
		strings.Repeat("You are a coding agent. ", 200) + `"}],"tools":[`)
	for i := range n {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"mcp__ahto__tool_%d","description":"%s","input_schema":{"type":"object","properties":{"path":{"type":"string"},"limit":{"type":"integer"}},"required":["path"]}}`,
			i, strings.Repeat("Reads a thing. ", 20))
	}
	b.WriteString(`],"messages":[`)
	for i := range 40 {
		if i > 0 {
			b.WriteString(",")
		}
		if !results {
			fmt.Fprintf(&b, `{"role":"user","content":[{"type":"text","text":"%s"}]},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_%d","name":"Read","input":{"file_path":"a.go"}}]}`,
				strings.Repeat("Please look at this. ", 10), i)
			continue
		}
		fmt.Fprintf(&b, `{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_%d","content":"package a"},{"type":"text","text":"%s"}]},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_%d","name":"Read","input":{"file_path":"a.go"}}]}`,
			i-1, strings.Repeat("Please look at this. ", 10), i)
	}
	if !results {
		b.WriteString("]}")
		return b.String()
	}
	b.WriteString(`,{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_39","content":"package a"}]}]}`)
	return b.String()
}

// slowReader hands out its chunks one Read at a time and then blocks the test if read
// again, as a server that keeps the connection open after the reply would.
type slowReader struct {
	chunks []string
	t      *testing.T
}

func (r *slowReader) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		r.t.Error("read after the reply ended")
		return 0, io.EOF
	}
	n := copy(p, r.chunks[0])
	r.chunks = r.chunks[1:]
	return n, nil
}

func TestStream(t *testing.T) {
	const a = `{"choices":[{"index":0,"delta":{"content":"ab"}}]}`
	const u = `{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":2}}}`
	d := NewDecoder(FormatChat)
	var seen []string
	d.Each = func(data []byte) bool {
		seen = append(seen, string(data))
		return true
	}
	// Each sees every event but [DONE]; reading stops there, and what follows is not read.
	r := &slowReader{t: t, chunks: []string{"data: " + a + "\n\ndata: " + u + "\n\ndata: [DONE] \n\n", "data: later\n\n"}}
	r.chunks = r.chunks[:1]
	if err := d.Stream(r); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, []string{a, u}) || !d.Done || d.InputTokens != 7 || d.OutputTokens != 3 || d.CacheReadTokens != 2 {
		t.Errorf("seen %q, turn %+v", seen, view(&d.Turn))
	}

	// Events after [DONE] in the same read are not passed on.
	d.Reset(FormatChat)
	seen = nil
	if err := d.Stream(strings.NewReader("data: " + a + "\n\ndata: [DONE]\n\ndata: " + a + "\n\n")); err != nil || len(seen) != 1 {
		t.Errorf("after done: %v %q", err, seen)
	}

	// Each returning false stops the stream; a reply with no blank line at its end is read.
	d.Reset(FormatChat)
	seen = nil
	d.Each = func(data []byte) bool { seen = append(seen, string(data)); return false }
	r = &slowReader{t: t, chunks: []string{"data: " + a + "\n\n"}}
	if err := d.Stream(r); err != nil || len(seen) != 1 {
		t.Errorf("stop: %v %q", err, seen)
	}
	d.Reset(FormatChat)
	seen = nil
	d.Each = func(data []byte) bool { seen = append(seen, string(data)); return true }
	if err := d.Stream(strings.NewReader("data: " + a)); err != nil || len(seen) != 1 || d.Events != 1 {
		t.Errorf("no blank line: %v %q", err, seen)
	}

	// A failed read comes back.
	d.Reset(FormatChat)
	if err := d.Stream(io.MultiReader(strings.NewReader("data: "+a+"\n\n"), errReader{})); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("read error: %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestNotSSE(t *testing.T) {
	d := NewDecoder(FormatChat)
	if d.NotSSE() {
		t.Error("an empty reply is not a non-SSE one")
	}
	nd := `{"model":"m","choices":[{"index":0,"message":{"content":"hi"}}]}` + "\n"
	if err := d.Stream(strings.NewReader(nd)); err != nil {
		t.Fatal(err)
	}
	if !d.NotSSE() || d.Events != 0 || d.Bytes != int64(len(nd)) {
		t.Errorf("ndjson: %+v", view(&d.Turn))
	}
	if !d.Body([]byte(nd)) || d.TextBytes != 2 || string(d.Model) != "m" {
		t.Errorf("body fallback: %+v", view(&d.Turn))
	}
	d.Reset(FormatChat)
	if err := d.Stream(strings.NewReader(good)); err != nil || d.NotSSE() {
		t.Errorf("sse: %v %+v", err, view(&d.Turn))
	}
}

// TestSkillName reads the name of the skill a Skill call loads: from a streamed input cut at
// every byte, from a whole reply, and never from an input cut short or an MCP tool that is
// also called Skill.
func TestSkillName(t *testing.T) {
	block := func(name string) string {
		return `event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"` + name + `","input":{}}}` + "\n\n"
	}
	delta := func(part string) string {
		return `event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":` + part + `}}` + "\n\n"
	}
	stop := "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	d := NewDecoder(0)
	for _, c := range []struct {
		name, stream, want string
	}{
		{"split", block("Skill") + delta(`"{\"sk"`) + delta(`"ill\":\"p"`) + delta(`"df\",\"args\":\"x\"}"`) + stop, "pdf"},
		{"escaped", block("Skill") + delta(`"{\"skill\":\"p\\u0064f\"}"`) + stop, "pdf"},
		{"cut short", block("Skill") + delta(`"{\"skill\":\"pd"`) + stop, ""},
		{"too long", block("Skill") + delta(`"{\"a\":\"`+strings.Repeat("x", 2*skillInput)+`\",\"skill\":\"pdf\"}"`) + stop, ""},
		{"mcp", block("mcp__x__Skill") + delta(`"{\"skill\":\"pdf\"}"`) + stop, ""},
		{"another tool", block("Read") + delta(`"{\"skill\":\"pdf\"}"`) + stop, ""},
		{"plugin skill", block("Skill") + delta(`"{\"skill\":\"anthropic-skills:docx\"}"`) + stop, "anthropic-skills:docx"},
		{"not a name", block("Skill") + delta(`"{\"skill\":\"pdf; rm -rf /\"}"`) + stop, ""},
		{"name too long", block("Skill") + delta(`"{\"skill\":\"`+strings.Repeat("s", maxSkill+1)+`\"}"`) + stop, ""},
	} {
		b := []byte(c.stream)
		for k := 0; k <= len(b); k++ {
			decode(d, FormatAnthropic, b[:k], b[k:])
			if len(d.Tools) != 1 || string(d.Tools[0].Skill) != c.want {
				t.Fatalf("%s cut at %d: tools %+v, want skill %q", c.name, k, d.Tools, c.want)
			}
			if c.want != "" && len(d.Tools[0].input) != 0 {
				t.Fatalf("%s cut at %d: %d bytes of input kept after the name", c.name, k, len(d.Tools[0].input))
			}
		}
	}
	for _, c := range []struct{ body, want string }{
		{`{"content":[{"type":"tool_use","id":"t","name":"Skill","input":{"skill":"pdf"}}]}`, "pdf"},
		{`{"content":[{"type":"tool_use","id":"t","name":"mcp__x__Skill","input":{"skill":"pdf"}}]}`, ""},
		{`{"content":[{"type":"tool_use","id":"t","name":"Skill","input":{"skill":"a b"}}]}`, ""},
	} {
		d.Reset(FormatAnthropic)
		if !d.Body([]byte(c.body)) || len(d.Tools) != 1 || string(d.Tools[0].Skill) != c.want {
			t.Errorf("whole %s: tools %+v, want skill %q", c.body, d.Tools, c.want)
		}
	}
}

// hashOf is the arguments hash of JSON text.
func hashOf(s string) uint64 {
	var a argHash
	a.raw([]byte(s))
	return a.Sum()
}

// TestArgsHash checks that a call's arguments hash alike whether they came whole, as raw
// JSON or a JSON string, or in deltas, however they were spaced; that other arguments
// hash apart; and that a call without arguments hashes to 0.
func TestArgsHash(t *testing.T) {
	want := hashOf(`{"q":"a b"}`)
	if want == 0 || want != hashOf(" {\"q\" :\n\t\"a b\"} ") {
		t.Fatalf("spacing outside strings changes the hash")
	}
	for _, s := range []string{`{"q":"a  b"}`, `{"q":"ab"}`, `{"q":"a b","n":1}`, `{"q":"a \"b"}`} {
		if hashOf(s) == want {
			t.Errorf("%s hashes like %s", s, `{"q":"a b"}`)
		}
	}
	if hashOf("") != 0 || hashOf(" \n") != 0 {
		t.Error("no arguments should hash to 0")
	}
	var q argHash
	q.quoted([]byte(`"{\"q\":"`))
	q.quoted([]byte(`"\"a\u0020b\"}"`))
	if q.Sum() != want {
		t.Error("deltas with escapes hash unlike the whole")
	}
	q = argHash{}
	q.quoted([]byte(`"{\"q\":\"\u00e9\ud83d\ude00\"}"`))
	if q.Sum() != hashOf(`{"q":"é😀"}`) {
		t.Error("an escaped rune hashes unlike the rune")
	}
	long := []byte(` {"path" : "a/b.go", "old":"func f() {\n\treturn \"x\"\n}", "n": [1, 2 , 3], "s":"é😀 tail text past a word"} `)
	whole := hashOf(string(long))
	for i := range long { // whole words and single bytes mix alike wherever the text is split
		var a argHash
		a.raw(long[:i])
		a.raw(long[i:])
		if a.Sum() != whole {
			t.Fatalf("split at %d hashes unlike the whole", i)
		}
	}
	var b argHash
	for i := range long {
		b.raw(long[i : i+1])
	}
	if b.Sum() != whole {
		t.Error("byte by byte hashes unlike the whole")
	}
	if hashOf(`{"q":"abcdefgh"}`) == hashOf(`{"q":"abcdefg"}`+"\x00") {
		t.Error("a trailing zero byte hashes like the shorter text")
	}

	d := NewDecoder(0)
	sums := func() []uint64 {
		var s []uint64
		for _, tc := range d.Tools {
			s = append(s, tc.args.Sum())
		}
		return s
	}
	for _, s := range streams {
		b, err := os.ReadFile("testdata/" + s.file)
		if err != nil {
			t.Fatal(err)
		}
		decode(d, s.format, chunked(b, 7)...)
		for i, sum := range sums() {
			if sum == 0 {
				t.Errorf("%s: call %d has no arguments hash", s.file, i)
			}
		}
	}
	decode(d, FormatAnthropic, []byte("data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t\",\"name\":\"R\",\"input\":{}}}\n\n"),
		[]byte("data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"q\\\": \\\"a\"}}\n\n"),
		[]byte("data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\" b\\\"}\"}}\n\n"))
	streamed := sums()

	bodies := []struct {
		format Format
		body   string
	}{
		{FormatAnthropic, `{"content":[{"type":"tool_use","id":"t","name":"R","input":{ "q" : "a b" }}]}`},
		{FormatChat, `{"choices":[{"index":0,"message":{"tool_calls":[{"id":"c","function":{"name":"R","arguments":"{\"q\":\"a b\"}"}}]}}]}`},
		{FormatResponses, `{"output":[{"type":"function_call","call_id":"c","name":"R","arguments":"{\"q\": \"a b\"}"}]}`},
	}
	for _, c := range bodies {
		d.Reset(c.format)
		d.Body([]byte(c.body))
		if got := sums(); !reflect.DeepEqual(got, []uint64{want}) || !reflect.DeepEqual(streamed, got) {
			t.Errorf("%s: sums %v, streamed %v, want %v", c.format, got, streamed, want)
		}
	}
	d.Reset(FormatAnthropic)
	d.Body([]byte(`{"content":[{"type":"tool_use","id":"t","name":"R","input":{"q":"a b"}},{"type":"tool_use","id":"u","name":"R","input":{"q":"a c"}}]}`))
	if s := sums(); len(s) != 2 || s[0] != want || s[1] == want {
		t.Errorf("two calls: sums %v", s)
	}
}
