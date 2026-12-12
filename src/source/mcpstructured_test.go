package source

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
)

// TestMCPStructuredContent calls real backend tools over MCP (issue 377) and checks that
// structuredContent, which the full list sends beside the text, is a JSON object that
// validates against the tool's own outputSchema. It covers a unary tool, a line-paged
// one, a server stream (base_watch, answered as a Collected) and function_call, whose rows
// MCP rewrites; the brief list sends text only.
func TestMCPStructuredContent(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	for _, p := range []string{"a.go", "b.go", "c.go"} {
		gittest.Commit(t, w, p, "package x\n", "add "+p)
	}
	gittest.Git(t, w, "tag", "v1") // the crawl fetches tags too
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	// One worker slot gets the whole share of lake.limits.query_memory. The default four
	// slots cut a worker's memory cap to a fraction of the host's memory, and a worker that
	// SELECT 1 started from this busy test binary was refused with resource_exhausted (CI run
	// 48160835455); the lake here is three tiny files.
	s.Limits.QueryRunning = 1
	crawlInto(t, s, w, false)
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: src.FunctionResolve(), Builtins: src.Builtins(), Logger: zerolog.Nop()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fns.Close(t.Context()) })
		local, err := fns.Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, fns.Surfaces()
	})
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()

	full, brief, schema := mcpSession(t, f.url, "?tools=full", nil), mcpSession(t, f.url, "", nil), mcpSession(t, f.url, "?tools=schema", nil)
	schemas := map[string]*jsonschema.Resolved{}
	list, err := full.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		b, _ := json.Marshal(tool.OutputSchema)
		var rs jsonschema.Schema
		if err := json.Unmarshal(b, &rs); err != nil {
			t.Fatalf("%s: outputSchema: %v", tool.Name, err)
		}
		if schemas[tool.Name], err = rs.Resolve(nil); err != nil {
			t.Fatalf("%s: outputSchema does not resolve: %v", tool.Name, err)
		}
	}

	// A client of the brief list of ?tools=schema gets the outputSchema of every tool.
	if sl, err := schema.ListTools(t.Context(), nil); err != nil || len(sl.Tools) == 0 {
		t.Fatal(err)
	} else {
		for _, tool := range sl.Tools {
			if tool.Name != protocol.DescribeTools && tool.OutputSchema == nil {
				t.Errorf("%s: no outputSchema in the schema list", tool.Name)
			}
		}
	}

	calls := []struct {
		tool string
		args map[string]any
	}{
		{"source_list_repositories", map[string]any{}},
		{"source_get_file", map[string]any{"repo": repo, "path": "a.go"}},
		{"base_watch", map[string]any{"count": 3, "interval_ms": 1}},
		{"base_ping", map[string]any{"message": "hi"}},
		{"source_run_query", map[string]any{"sql": "SELECT 1 AS a, 'x' AS b, NULL AS c"}},
	}
	if duckdb.ArrowBuilt { // a built-in runs over Arrow
		calls = append(calls, struct {
			tool string
			args map[string]any
		}{"function_call", map[string]any{"name": "hot_files", "repository": repo, "args": map[string]any{"limit": 2}}})
	}
	for _, c := range calls {
		res, err := full.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
		if err != nil || res.IsError || len(res.Content) == 0 {
			text := ""
			if res != nil && len(res.Content) > 0 {
				if tc, ok := res.Content[0].(*mcp.TextContent); ok {
					text = tc.Text
				}
			}
			t.Errorf("%s: %q, %v", c.tool, text, err)
			continue
		}
		obj, ok := res.StructuredContent.(map[string]any)
		if !ok {
			t.Errorf("%s: structuredContent is %T, want an object", c.tool, res.StructuredContent)
			continue
		}
		// The client decodes numbers as json.Number, which the validator reads as a string.
		raw, _ := json.Marshal(obj)
		var plain map[string]any
		if err := json.Unmarshal(raw, &plain); err != nil {
			t.Fatal(err)
		}
		if err := schemas[c.tool].Validate(plain); err != nil {
			t.Errorf("%s: structuredContent does not validate against its outputSchema: %v\n%v", c.tool, err, obj)
		}
		// The brief list of ?tools=schema sends the same answer with structuredContent that
		// validates too (issue 387).
		if res, err := schema.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args}); err != nil || res.IsError {
			t.Errorf("%s schema: %v", c.tool, err)
		} else if obj, ok := res.StructuredContent.(map[string]any); !ok {
			t.Errorf("%s schema: structuredContent is %T", c.tool, res.StructuredContent)
		} else {
			raw, _ := json.Marshal(obj)
			var plain map[string]any
			_ = json.Unmarshal(raw, &plain)
			if err := schemas[c.tool].Validate(plain); err != nil {
				t.Errorf("%s schema: %v", c.tool, err)
			}
		}
		// The brief default sends the same answer as text only.
		if res, err := brief.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args}); err != nil || res.IsError || res.StructuredContent != nil {
			t.Errorf("%s brief: structuredContent %v, %v", c.tool, res != nil && res.StructuredContent != nil, err)
		}
	}
}
