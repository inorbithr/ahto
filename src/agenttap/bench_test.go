package agenttap

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// benchStream is about 200 KiB of a reply in format f: text deltas the size models send,
// then the recorded stream's events (model, usage, tool calls, the end).
func benchStream(b *testing.B, f Format) []byte {
	b.Helper()
	text := strings.Repeat("go ", 8)
	var event string
	var file string
	switch f {
	case FormatAnthropic:
		event = `event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"` + text + `"}}`
		file = "anthropic.sse"
	case FormatResponses:
		event = `event: response.output_text.delta` + "\n" + `data: {"type":"response.output_text.delta","sequence_number":9,"item_id":"msg_1","output_index":3,"content_index":0,"delta":"` + text + `"}`
		file = "responses.sse"
	case FormatChat:
		event = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"grok-4","choices":[{"index":0,"delta":{"content":"` + text + `"},"finish_reason":null}]}`
		file = "chat.sse"
	}
	tail, err := os.ReadFile("testdata/" + file)
	if err != nil {
		b.Fatal(err)
	}
	var s bytes.Buffer
	for s.Len() < 200<<10 {
		s.WriteString(event)
		s.WriteString("\n\n")
	}
	s.Write(tail)
	return s.Bytes()
}

// BenchmarkDecoder tees a streamed reply through a reused decoder 1 KiB at a time, the
// way the gateway's response body hands it over.
func BenchmarkDecoder(b *testing.B) {
	for _, f := range []Format{FormatAnthropic, FormatResponses, FormatChat} {
		b.Run(f.String(), func(b *testing.B) {
			stream := benchStream(b, f)
			chunks := chunked(stream, 1<<10)
			d := NewDecoder(f)
			b.SetBytes(int64(len(stream)))
			b.ReportAllocs()
			for b.Loop() {
				d.Reset(f)
				for _, c := range chunks {
					_, _ = d.Write(c)
				}
				d.Close()
			}
			if !d.Done || d.Dropped != 0 {
				b.Fatalf("Done %v, Dropped %d", d.Done, d.Dropped)
			}
		})
	}
}

// baselineChunk is the shape the agent package's chat agent reads each chunk into.
type baselineChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    *int   `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		Details          *struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

// BenchmarkBaselineChat reads the chat stream the way the agent package's chat agent
// does today: a line scanner and encoding/json per chunk. It is the bar the decoder beats.
func BenchmarkBaselineChat(b *testing.B) {
	stream := benchStream(b, FormatChat)
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	var text strings.Builder
	for b.Loop() {
		text.Reset()
		var in int64
		sc := bufio.NewScanner(bytes.NewReader(stream))
		sc.Buffer(make([]byte, 64<<10), 8<<20)
		for sc.Scan() {
			data, ok := bytes.CutPrefix(sc.Bytes(), []byte("data:"))
			if !ok {
				continue
			}
			data = bytes.TrimSpace(data)
			if string(data) == "[DONE]" {
				break
			}
			var ch baselineChunk
			if err := json.Unmarshal(data, &ch); err != nil {
				b.Fatal(err)
			}
			if ch.Usage != nil {
				in += ch.Usage.PromptTokens
			}
			for _, c := range ch.Choices {
				text.WriteString(c.Delta.Content)
			}
		}
		if in == 0 {
			b.Fatal("no usage read")
		}
	}
}

// BenchmarkReadRequest reads a request offering 50 tools with a reused Request: "results"
// hands back a tool result in every turn, "plain" is the body without them, kept the same
// across changes so their cost compares like for like.
func BenchmarkReadRequest(b *testing.B) {
	for _, c := range []struct {
		name    string
		results bool
	}{{"results", true}, {"plain", false}} {
		b.Run(c.name, func(b *testing.B) {
			body := []byte(anthropicRequest(50, c.results))
			var r Request
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				r.Read(body)
			}
			want := 0
			if c.results {
				want = 1 // only the result after the model's last turn is new
			}
			if len(r.Tools) != 50 || len(r.Results) != want {
				b.Fatalf("%d tools, %d results", len(r.Tools), len(r.Results))
			}
		})
	}
}

// BenchmarkBaselineRequest reads the same request with encoding/json into the fields
// Request keeps.
func BenchmarkBaselineRequest(b *testing.B) {
	body := []byte(requestBody(50))
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		var r struct {
			Model    string            `json:"model"`
			Stream   bool              `json:"stream"`
			System   json.RawMessage   `json:"system"`
			Tools    []json.RawMessage `json:"tools"`
			Messages []json.RawMessage `json:"messages"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			b.Fatal(err)
		}
		for _, t := range r.Tools {
			var d struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(t, &d); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkSplitMCPName splits a tool name an agent gives an MCP tool.
func BenchmarkSplitMCPName(b *testing.B) {
	names := make([][]byte, 16)
	for i := range names {
		names[i] = fmt.Appendf(nil, "mcp__server_%d__tool_%d", i, i)
	}
	b.ReportAllocs()
	for b.Loop() {
		for _, n := range names {
			if _, _, ok := SplitMCPName(n); !ok {
				b.Fatal(n)
			}
		}
	}
}

// BenchmarkArgHash hashes 1 KiB of call arguments the two ways decode sees them: raw JSON
// (an Anthropic reply's input) and a JSON string with escapes (deltas, OpenAI arguments).
func BenchmarkArgHash(b *testing.B) {
	raw := []byte(`{"path":"` + strings.Repeat("src/a.go ", 110) + `","n":1}`)
	quoted, err := json.Marshal(string(raw))
	if err != nil {
		b.Fatal(err)
	}
	for _, c := range []struct {
		name string
		f    func(*argHash)
	}{
		{"raw", func(a *argHash) { a.raw(raw) }},
		{"quoted", func(a *argHash) { a.quoted(quoted) }},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			var a argHash
			for b.Loop() {
				a = argHash{}
				c.f(&a)
			}
			if a.Sum() == 0 {
				b.Fatal("no hash")
			}
		})
	}
}

// BenchmarkSkipString finds the end of one string: a long plain system prompt, a tool
// result with the escapes code carries, and the short keys every object has.
func BenchmarkSkipString(b *testing.B) {
	for _, c := range []struct{ name, s string }{
		{"long", `"` + strings.Repeat("You are a coding agent. ", 200) + `"`},
		{"escaped", `"` + strings.Repeat(`func main() {\n\tfmt.Println(\"hi\")\n}\n`, 50) + `"`},
		{"key", `"input_schema"`},
	} {
		b.Run(c.name, func(b *testing.B) {
			v := []byte(c.s)
			b.SetBytes(int64(len(v)))
			b.ReportAllocs()
			for b.Loop() {
				if skipString(v, 0) != len(v) {
					b.Fatal("string end")
				}
			}
		})
	}
}

// BenchmarkSkipValue skips a whole request body, the walk the decoders make over a value
// they do not read.
func BenchmarkSkipValue(b *testing.B) {
	v := []byte(requestBody(50))
	b.SetBytes(int64(len(v)))
	b.ReportAllocs()
	for b.Loop() {
		if skipValue(v, 0) != len(v) {
			b.Fatal("value end")
		}
	}
}
