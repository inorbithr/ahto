package source

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/protocol"
)

// coldKeys is how many distinct cache keys a cold arm has: the limit of a built-in is
// from 1 to 500, and the key of a cached answer includes it.
const coldKeys = 500

// mcpClient is an MCP session and the bytes of the HTTP answers it read.
type mcpClient struct {
	*mcp.ClientSession
	wire atomic.Int64
}

// wireCounter counts the bytes of every answer body, which for a stateless JSON
// response is the JSON-RPC response itself.
type wireCounter struct{ c *mcpClient }

func (w wireCounter) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.Body = &countBody{ReadCloser: resp.Body, n: &w.c.wire}
	}
	return resp, err
}

type countBody struct {
	io.ReadCloser
	n *atomic.Int64
}

func (c *countBody) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// benchMCP serves the gateway over srv's source service and a new function server (so a
// new, empty answer cache) and answers an MCP session connected to it.
//
// The transport is streamable HTTP against an httptest server, as mcp_test.go does: the
// gateway does not expose its *mcp.Server (only ServeMCP over a stream and the HTTP
// handlers), so an in-memory transport would need an exported accessor in non-test code.
// The HTTP hop adds loopback and JSON-RPC framing to every number.
func benchMCP(b testing.TB, srv *Server, query string) *mcpClient {
	b.Helper()
	srvLocal, err := srv.Local()
	if err != nil {
		b.Fatal(err)
	}
	fns := benchFunctions(b, srv)
	fnLocal, err := fns.Local()
	if err != nil {
		b.Fatal(err)
	}
	url := gatewayURL(b, "bench", []protocol.Local{srvLocal, fnLocal}, slices.Concat(srv.Surfaces(), fns.Surfaces()))
	c := &mcpClient{}
	c.ClientSession = mcpSession(b, url, query, &http.Client{Transport: wireCounter{c}})
	return c
}

// mcpAnswer is one tool answer: its text, and the sizes of what came over the wire.
type mcpAnswer struct {
	text       string
	structured int // bytes of structuredContent, 0 when the tool sends none
	wire       int // bytes of the JSON-RPC response
}

// benchToolCall makes one tool call and fails unless it succeeded with text in it.
func benchToolCall(b testing.TB, c *mcpClient, tool string, args map[string]any) mcpAnswer {
	before := c.wire.Load()
	res, err := c.CallTool(b.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		b.Fatalf("%s: %v", tool, err)
	}
	if len(res.Content) == 0 {
		b.Fatalf("%s: no content", tool)
	}
	t, ok := res.Content[0].(*mcp.TextContent)
	if !ok || res.IsError || t.Text == "" {
		b.Fatalf("%s: isError %v, content %+v", tool, res.IsError, res.Content[0])
	}
	a := mcpAnswer{text: t.Text, wire: int(c.wire.Load() - before)}
	if res.StructuredContent != nil {
		sc, _ := json.Marshal(res.StructuredContent)
		a.structured = len(sc)
	}
	return a
}

// mcpRows is the answer of function_call.
type mcpRows struct {
	Columns []string        `json:"columns"`
	Rows    [][]any         `json:"rows"`
	Run     json.RawMessage `json:"run"`
}

// withoutRun is a function_call answer with its run and its cached flag (an id and a time, and whether
// the answer came from the cache, are different on every call) left out, so a cold and a cached answer to the same call compare.
func withoutRun(tb testing.TB, text string) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		tb.Fatalf("answer is not a JSON object: %v: %.200s", err, text)
	}
	delete(m, "run")
	delete(m, "cached")
	out, _ := json.Marshal(m) // keys sorted, so equal answers are equal bytes
	return string(out)
}

// checkMCPAnswer fails unless the answer of tool holds what a correct answer must: the
// target and its file for explain_symbol, a dependent or co-change for impact, and the
// file's bytes as the generator wrote them (want) for get_file. It answers the decoded rows.
func checkMCPAnswer(tb testing.TB, tool, name string, a mcpAnswer, want string) {
	tb.Helper()
	if tool == "explain_symbol" { // the direct built-in answers as function_call does
		tool, name = "function_call", "explain_symbol"
	}
	switch tool {
	case "function_call":
		var r mcpRows
		if err := json.Unmarshal([]byte(a.text), &r); err != nil || len(r.Columns) == 0 || len(r.Rows) == 0 || len(r.Run) == 0 {
			tb.Fatalf("%s: not rows with a run: %v: %.300s", name, err, a.text)
		}
		switch name {
		case "explain_symbol":
			if !strings.Contains(a.text, `"`+benchTarget+`"`) || !strings.Contains(a.text, benchTargetPath) {
				tb.Fatalf("explain_symbol does not name %s in %s: %.400s", benchTarget, benchTargetPath, a.text)
			}
		case "impact":
			sec := slices.Index(r.Columns, "section")
			var dep bool
			for _, row := range r.Rows {
				if s, _ := row[max(sec, 0)].(string); sec >= 0 && (s == "caller" || s == "co_change" || s == "test") {
					dep = true
				}
			}
			if !dep {
				tb.Fatalf("impact has no caller, co_change or test row: %.400s", a.text)
			}
		}
	case "source_get_schema":
		if !strings.Contains(a.text, `"name":"commits"`) || !strings.Contains(a.text, `"name":"blobs"`) {
			tb.Fatalf("get_schema does not list the lake tables: %.300s", a.text)
		}
	case "source_get_file":
		var f struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(a.text), &f); err != nil || f.Text != want {
			tb.Fatalf("get_file text is %d bytes, want the %d bytes of the file: %v", len(f.Text), len(want), err)
		}
	}
}

// mcpTool is one tool of the benchmark: the MCP tool, the built-in or file it asks for,
// and the arguments of a call (a function_call takes a limit, to make a call the cache has
// not seen; 0 leaves the default).
type mcpTool struct {
	name, tool string
	cached     bool // the function server caches its answers, so it has a cold arm
	scoped     bool // the session is a scoped view (/mcp?repo=<id>)
	args       func(limit int) map[string]any
}

func mcpTools(repo string) []mcpTool {
	fn := func(name string, args map[string]any) mcpTool {
		return mcpTool{name: name, tool: "function_call", cached: true, args: func(limit int) map[string]any {
			a := map[string]any{}
			for k, v := range args {
				a[k] = v
			}
			if limit > 0 {
				a["limit"] = limit
			}
			return map[string]any{"name": name, "repository": repo, "args": a}
		}}
	}
	file := func(name string, scoped bool, args map[string]any) mcpTool {
		return mcpTool{name: name, tool: "source_get_file", scoped: scoped, args: func(int) map[string]any { return args }}
	}
	return []mcpTool{
		fn("explain_symbol", map[string]any{"name": benchTarget}),
		fn("impact", map[string]any{"paths": benchTargetPath}),
		// get_schema walks the table list this change unified (lake.TableNames), so the
		// benchmark covers the changed path, not only the hot paths around it.
		{name: "get_schema", tool: "source_get_schema", args: func(int) map[string]any { return map[string]any{} }},
		{name: "get_file", tool: "source_get_file", args: func(int) map[string]any {
			return map[string]any{"repo": repo, "path": benchTargetPath, "content": true}
		}},
		// The scoped view fills in the repo; with the alias it renames repository to repo.
		file("scoped_get_file", true, map[string]any{"path": benchTargetPath, "content": true}),
		file("scoped_alias_get_file", true, map[string]any{"repository": repo, "path": benchTargetPath, "content": true}),
		// A direct built-in: its arguments are rewritten into those of function_call.
		{name: "direct_explain_symbol", tool: "explain_symbol", cached: true, args: func(limit int) map[string]any {
			a := map[string]any{"repository": repo, "name": benchTarget}
			if limit > 0 {
				a["limit"] = limit
			}
			return a
		}},
	}
}

// benchQuery is the query of the session a tool is called on.
func benchQuery(tl mcpTool, repo string) string {
	if tl.scoped {
		return "?repo=" + url.QueryEscape(repo)
	}
	return ""
}

// TestMCPCallPayload checks what BenchmarkMCPCall measures, so that go test catches a
// broken payload without anyone running a benchmark: each tool's answer holds what a
// correct one must (checkMCPAnswer), a cached answer is the cold one byte for byte (but
// its run), and it is not sent twice (as text and as structuredContent).
func TestMCPCallPayload(t *testing.T) {
	duckdbtest.NeedArrow(t)
	w := benchRepo(t)
	srv, repo := benchServer(t, w)
	want, err := os.ReadFile(filepath.Join(w, benchTargetPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range mcpTools(repo) {
		c := benchMCP(t, srv, benchQuery(tl, repo))
		first := benchToolCall(t, c, tl.tool, tl.args(coldKeys)) // cold: the built-in runs
		checkMCPAnswer(t, tl.tool, tl.name, first, string(want))
		again := benchToolCall(t, c, tl.tool, tl.args(coldKeys))
		checkMCPAnswer(t, tl.tool, tl.name, again, string(want))
		// A cold answer has no cached field (false is left out); a cached one says true.
		if tl.cached && (strings.Contains(first.text, `"cached"`) || !strings.Contains(again.text, `"cached":true`)) {
			t.Errorf("%s: cold and cached answers do not say so: %.40s, %.40s", tl.name, first.text, again.text)
		}
		checkMCPShape(t, tl, first)
		if tl.cached && withoutRun(t, first.text) != withoutRun(t, again.text) {
			t.Errorf("%s: the cached answer differs from the cold one: %s", tl.name, firstDiff(withoutRun(t, first.text), withoutRun(t, again.text)))
		}
		if first.structured != 0 {
			t.Errorf("%s: answer sent as structuredContent too (%d bytes beside %d of text)", tl.name, first.structured, len(first.text))
		}
		t.Logf("%s: %d bytes of text, %d on the wire", tl.name, len(first.text), first.wire)
	}
}

// BenchmarkMCPCall measures a whole tool call the way an agent makes it (RFC 0043 D3):
// the MCP client, the gateway's MCP surface (g.call), Gateway.Invoke (admit, authorize,
// claim), the in-process gRPC hop, the source or function service, and the JSON back. The
// agent arms of agenttools_bench_test.go call function.Server.Call directly and leave all
// of that out. Run with mise run bench:mcp.
//
// ns/op is the mean; p50-ns and p99-ns come from one duration per iteration, collected in
// a preallocated slice and sorted once at the end. wire-B is the bytes of the JSON-RPC
// response, text-B the bytes of its text block and struct-B those of structuredContent
// (0 when the tool sends none). Every answer is checked as TestMCPCallPayload does. A warm
// arm makes one call first, so the answer is cached. A cold arm gives each call a limit the
// cache has not seen, so the built-in runs; after coldKeys calls it builds a new gateway
// and function server (off the clock) for a new cache. get_file and get_schema have no
// answer cache, so they have no cold arm.
func BenchmarkMCPCall(b *testing.B) {
	duckdbtest.NeedArrow(b)
	w := benchRepo(b)
	srv, repo := benchServer(b, w)
	want, err := os.ReadFile(filepath.Join(w, benchTargetPath))
	if err != nil {
		b.Fatal(err)
	}
	run := func(b *testing.B, tl mcpTool, cold bool) {
		limit := func(i int) int {
			if cold {
				return i%coldKeys + 1
			}
			return 0
		}
		c := benchMCP(b, srv, benchQuery(tl, repo))
		first := benchToolCall(b, c, tl.tool, tl.args(limit(0))) // fails here if the tool cannot answer
		checkMCPAnswer(b, tl.tool, tl.name, first, string(want))
		d := make([]time.Duration, 0, max(b.N, 1))
		var last mcpAnswer
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; b.Loop(); i++ {
			if cold && i > 0 && i%coldKeys == 0 {
				b.StopTimer()
				c = benchMCP(b, srv, benchQuery(tl, repo))
				b.StartTimer()
			}
			a := tl.args(limit(i))
			t := time.Now()
			last = benchToolCall(b, c, tl.tool, a)
			d = append(d, time.Since(t))
		}
		b.StopTimer()
		checkMCPAnswer(b, tl.tool, tl.name, last, string(want))
		slices.Sort(d)
		if len(d) > 0 {
			b.ReportMetric(float64(d[len(d)/2]), "p50-ns")
			b.ReportMetric(float64(d[min(len(d)-1, len(d)*99/100)]), "p99-ns")
		}
		b.ReportMetric(float64(last.wire), "wire-B")
		b.ReportMetric(float64(len(last.text)), "text-B")
		b.ReportMetric(float64(last.structured), "struct-B")
	}
	for _, tl := range mcpTools(repo) {
		b.Run(tl.name+"/warm", func(b *testing.B) { run(b, tl, false) })
		if tl.cached {
			b.Run(tl.name+"/cold", func(b *testing.B) { run(b, tl, true) })
		}
	}
}

// firstDiff says where two strings first differ.
func firstDiff(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return fmt.Sprintf("at byte %d: %.80q against %.80q", i, a[max(i-20, 0):], b[max(i-20, 0):])
}

// checkMCPShape fails when an answer carries what pruning leaves out: a matched column that
// is all "name", a null cell at the end of a row, a false flag, an unspecified enum, or the
// definition a caller is of when the name has one definition only.
func checkMCPShape(tb testing.TB, tl mcpTool, a mcpAnswer) {
	tb.Helper()
	for _, bad := range []string{`"matched"`, `":false`, `_UNSPECIFIED`, `,null]`, `"name_source"`} {
		if strings.Contains(a.text, bad) {
			tb.Errorf("%s: the answer holds %s: %.300s", tl.name, bad, a.text)
		}
	}
	if tl.tool == "explain_symbol" && strings.Contains(a.text, ` call of `) || strings.Contains(a.text, ` use of `) {
		tb.Errorf("%s: a caller names its definition, though the name has one: %.300s", tl.name, a.text)
	}
}
