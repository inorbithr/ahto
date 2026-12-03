package protocol

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Over every tool of the catalog (issue 299): a field marked REQUIRED in the .proto file
// is in "required" of the full and the brief tool, a required or enum argument has a
// description in the brief tool, an enum lists the short names the server takes, and the
// tool has an outputSchema in the full list (an object, with no "required") and none in the
// brief one (issue 377: it would send every answer twice, see the size logged below).
func TestMCPToolSchemas(t *testing.T) {
	g, url := serve(t, Settings{})
	var fullBytes, briefBytes, briefWithOutput, withRequired, withOutput int
	for _, rpc := range catalogRpcs() {
		full := g.tool(rpc)
		brief := briefTool(full)
		fb, _ := json.Marshal(full)
		bb, _ := json.Marshal(brief)
		fullBytes, briefBytes = fullBytes+len(fb), briefBytes+len(bb)

		var want []string
		fields := rpc.Method.Input().Fields()
		for i := range fields.Len() {
			if transcode.Required(fields.Get(i)) {
				want = append(want, string(fields.Get(i).Name()))
			}
		}
		for _, tool := range []*mcp.Tool{full, brief} {
			in := tool.InputSchema.(map[string]any)
			var got []string
			reqs, _ := in["required"].([]any)
			for _, r := range reqs {
				got = append(got, r.(string))
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: required %v, want %v", tool.Name, got, want)
			}
		}
		if len(want) > 0 {
			withRequired++
			props := brief.InputSchema.(map[string]any)["properties"].(map[string]any)
			for _, name := range want {
				if d, _ := props[name].(map[string]any)["description"].(string); d == "" && transcode.Comment(fields.ByName(protoreflect.Name(name))) != "" {
					t.Errorf("%s: required %s has no description in the brief tool", brief.Name, name)
				}
			}
		}
		if full.OutputSchema == nil || brief.OutputSchema != nil {
			t.Errorf("%s: outputSchema full %v, brief %v", full.Name, full.OutputSchema != nil, brief.OutputSchema != nil)
		}
		if full.OutputSchema != nil {
			withOutput++
			bo := *brief
			bo.OutputSchema = full.OutputSchema
			bob, _ := json.Marshal(&bo)
			briefWithOutput += len(bob)
			if o, _ := full.OutputSchema.(map[string]any); o["type"] != "object" {
				t.Errorf("%s: outputSchema type %v, MCP wants an object", full.Name, o["type"])
			}
			if _, ok := full.OutputSchema.(map[string]any)["required"]; ok {
				t.Errorf("%s: an outputSchema must not require what MCP answers prune", full.Name)
			}
		}
	}
	t.Logf("tools/list over the catalog: full %d B, brief %d B (%d B with outputSchemas); %d tools with required, %d with an outputSchema",
		fullBytes, briefBytes, briefWithOutput, withRequired, withOutput)
	if withRequired < 40 || withOutput != len(catalogRpcs()) {
		t.Errorf("%d tools with required, %d with an outputSchema", withRequired, withOutput)
	}

	// The names an enum lists are the names the server takes: "doing" and "depends_on".
	rpcs := map[string]*transcode.Rpc{}
	for _, rpc := range catalogRpcs() {
		rpcs[rpc.Tool] = rpc
	}
	for tool, want := range map[string]struct{ arg, name, body string }{
		"task_set_state": {"state", "doing", `{"id":"t1","state":"doing"}`},
		"task_add_link":  {"kind", "depends_on", `{"from_id":"a","to_id":"b","kind":"depends_on"}`},
	} {
		rpc := rpcs[tool]
		in := g.tool(rpc).InputSchema.(map[string]any)["properties"].(map[string]any)[want.arg].(map[string]any)
		if !slices.Contains(in["enum"].([]any), any(want.name)) {
			t.Errorf("%s.%s enum %v lacks %q", tool, want.arg, in["enum"], want.name)
		}
		if _, err := Decode(rpc, []byte(want.body)); err != nil {
			t.Errorf("%s refuses %q: %v", tool, want.name, err)
		}
	}

	// Over the wire the full list and the brief list of ?tools=schema (issue 387) have an
	// outputSchema; the brief default has none.
	for view, s := range map[string]*mcp.ClientSession{"full": connectTo(t, url+"/mcp?tools=full"), "schema": connectTo(t, url+"/mcp?tools=schema"), "brief": connect(t, url)} {
		for _, tool := range listTools(t, s) {
			if tool.Name == "task_get" && (tool.OutputSchema != nil) != (view != "brief") {
				t.Errorf("%s list: task_get outputSchema %v", view, tool.OutputSchema != nil)
			}
		}
	}
}

// structuredContent is the answer when it is a JSON object, and absent otherwise.
func TestStructuredResult(t *testing.T) {
	if r := structuredResult([]byte(`{"a":1}`)); r.StructuredContent == nil {
		t.Error("an object answer has no structuredContent")
	}
	for _, s := range []string{`[1]`, `plain text`, `{"cut`, ``} {
		if r := structuredResult([]byte(s)); r.StructuredContent != nil {
			t.Errorf("%q has structuredContent", s)
		}
	}
}

// The rows of function_call, function_test and source_run_query are lists of typed cells
// and the run is an object of its three fields (issue 388).
func TestMCPRowsSchemaTyped(t *testing.T) {
	g, _ := serve(t, Settings{})
	seen := 0
	for _, rpc := range catalogRpcs() {
		if rpc.Tool != "function_call" && rpc.Tool != "function_test" && rpc.Tool != "source_run_query" {
			continue
		}
		seen++
		props := g.tool(rpc).OutputSchema.(map[string]any)["properties"].(map[string]any)
		rows := props["rows"].(map[string]any)["items"].(map[string]any)
		cell, _ := rows["items"].(map[string]any)
		if cell == nil || cell["type"] == nil {
			t.Errorf("%s: rows cells are untyped: %v", rpc.Tool, rows)
		}
		if cols, _ := props["columns"].(map[string]any); cols == nil || cols["items"].(map[string]any)["type"] != "string" {
			t.Errorf("%s: columns %v", rpc.Tool, props["columns"])
		}
		if run, ok := props["run"].(map[string]any); rpc.Tool != "source_run_query" && (!ok || run["properties"] == nil || run["additionalProperties"] != false) {
			t.Errorf("%s: run %v", rpc.Tool, props["run"])
		}
	}
	if seen != 3 {
		t.Errorf("found %d of the 3 row tools", seen)
	}
}
