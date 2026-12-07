package protocol

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/skills"
)

// fnStub is a function service that records the calls that reach it.
type fnStub struct {
	functionv1.UnimplementedFunctionServiceServer
	mu    sync.Mutex
	calls []*functionv1.CallRequest
}

func (f *fnStub) Call(_ context.Context, r *functionv1.CallRequest) (*functionv1.CallResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r)
	return &functionv1.CallResponse{}, nil
}

func (f *fnStub) last(t *testing.T) *functionv1.CallRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("no call reached the function service")
	}
	return f.calls[len(f.calls)-1]
}

// The bare /mcp lists explain_symbol, explain_change, impact, relevant_tests and hot_files as read-only
// tools; calling one on a loopback gateway with a write token and no Ahto-Write header
// works, as a Call of a built-in only reads; the same Call of a function that is not a
// built-in is still refused.
func TestMCPDirectBuiltins(t *testing.T) {
	stub := new(fnStub)
	fn := Local{Name: "function", Desc: &functionv1.FunctionService_ServiceDesc, Impl: stub}
	_, url := serveWith(t, Settings{WriteToken: "s3cret-write-token"}, Options{
		Local: []Local{fn},
		Builtin: func(name string) bool {
			return slices.Contains([]string{"explain_symbol", "impact", "relevant_tests", "explain_change"}, name)
		},
	})
	bare := connectTo(t, url+"/mcp")
	listed := map[string]*mcp.Tool{}
	for _, tool := range listTools(t, bare) {
		listed[tool.Name] = tool
	}
	// function_call reaches built-ins and sandboxed wasm functions, which only read: its
	// hints say so, though a wasm Call still needs a write grant.
	if a := listed["function_call"].Annotations; !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
		t.Errorf("function_call hints: %+v", a)
	}
	for _, name := range []string{"explain_symbol", "explain_change", "impact", "relevant_tests", "hot_files"} {
		tool := listed[name]
		if tool == nil {
			t.Errorf("bare /mcp lacks %s", name)
			continue
		}
		a := tool.Annotations
		if a == nil || !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
			t.Errorf("%s hints: %+v", name, a)
		}
		props, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		want := []string{"repository", "commit", "name", "path", "limit"}
		switch name {
		case "hot_files":
			want = []string{"repository", "commit", "last", "since", "until", "path", "limit"}
			if last, _ := props["last"].(map[string]any); last["type"] != "integer" {
				t.Errorf("hot_files last: %v", last)
			}
		case "explain_symbol":
		default:
			want = append(want, "paths", "diff")
		}
		for _, p := range want {
			if _, ok := props[p]; !ok {
				t.Errorf("%s has no property %s", name, p)
			}
		}
	}
	if !slices.Contains(coreTools, "source_get_file_summary") || !slices.Contains(coreTools, "source_get_commit") {
		t.Error("core tools lack source_get_file_summary or source_get_commit")
	}

	// The new tool, and function_call with the same name, pass the write gate.
	res, err := bare.CallTool(t.Context(), &mcp.CallToolParams{Name: "explain_symbol", Arguments: map[string]any{
		"repository": "r1", "commit": "abc", "name": "Parse", "path": "a.go", "limit": 5,
	}})
	if err != nil || res.IsError {
		t.Fatalf("explain_symbol: %+v, %v", res, err)
	}
	got := stub.last(t)
	if got.GetName() != "explain_symbol" || got.GetRepository() != "r1" || got.GetCommitOid() != "abc" ||
		got.GetArgs()["name"] != "Parse" || got.GetArgs()["path"] != "a.go" || got.GetArgs()["limit"] != "5" {
		t.Errorf("forwarded %v", got)
	}
	res, err = bare.CallTool(t.Context(), &mcp.CallToolParams{Name: "impact", Arguments: map[string]any{"paths": []string{"a.go", "b.go"}}})
	if err != nil || res.IsError || stub.last(t).GetArgs()["paths"] != "a.go,b.go" {
		t.Errorf("impact with a list of paths: %+v, %v, %v", res, err, stub.last(t))
	}
	if res, err = bare.CallTool(t.Context(), &mcp.CallToolParams{Name: "function_call", Arguments: map[string]any{"name": "explain_symbol"}}); err != nil || res.IsError {
		t.Errorf("function_call of a built-in: %+v, %v", res, err)
	}
	// repo is an alias of repository on every direct built-in; both names that differ are refused.
	for _, name := range []string{"explain_symbol", "impact", "relevant_tests", "explain_change"} {
		res, err = bare.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"repo": "r2", "name": "Parse"}})
		if err != nil || res.IsError || stub.last(t).GetRepository() != "r2" || stub.last(t).GetName() != name {
			t.Errorf("%s with repo: %+v, %v, %v", name, res, err, stub.last(t))
		}
		res, err = bare.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"repo": "r2", "repository": "r3", "name": "Parse"}})
		if err != nil || !res.IsError || !strings.Contains(text(t, res), "differ") {
			t.Errorf("%s with repo and repository that differ: %+v, %v", name, res, err)
		}
	}
	// Bad input is a tool error, not a call.
	for _, args := range []map[string]any{{}, {"name": "x", "nope": 1}} {
		if res, err = bare.CallTool(t.Context(), &mcp.CallToolParams{Name: "explain_symbol", Arguments: args}); err != nil || !res.IsError {
			t.Errorf("explain_symbol %v: %+v, %v", args, res, err)
		}
	}

	// A function that is not a built-in (a wasm one) stays a write.
	n := len(stub.calls)
	res, err = bare.CallTool(t.Context(), &mcp.CallToolParams{Name: "function_call", Arguments: map[string]any{"name": "my_wasm"}})
	if err != nil || !res.IsError || !strings.Contains(text(t, res), "write-token") {
		t.Errorf("a wasm function without the token: %+v, %v", res, err)
	}
	if len(stub.calls) != n {
		t.Error("the refused call reached the function service")
	}
}

// A gateway with no Builtin hook treats every Call as a write, as before.
func TestMCPDirectBuiltinsNeedHook(t *testing.T) {
	fn := Local{Name: "function", Desc: &functionv1.FunctionService_ServiceDesc, Impl: new(fnStub)}
	_, url := serveWith(t, Settings{WriteToken: "s3cret-write-token"}, Options{Local: []Local{fn}})
	res, err := connectTo(t, url+"/mcp").CallTool(t.Context(), &mcp.CallToolParams{Name: "explain_symbol", Arguments: map[string]any{"name": "x"}})
	if err != nil || !res.IsError {
		t.Errorf("without the hook: %+v, %v", res, err)
	}
}

// function_call given the name of an MCP tool says it is a tool, not a function; a name no
// tool has keeps the backend's own not_found.
func TestFunctionCallToolNameHint(t *testing.T) {
	stub := &fnNotFound{}
	fn := Local{Name: "function", Desc: &functionv1.FunctionService_ServiceDesc, Impl: stub}
	_, url := serveWith(t, Settings{WriteToken: "s3cret-write-token"}, Options{Local: []Local{fn}, Builtin: func(string) bool { return true }})
	cs := connectTo(t, url+"/mcp")
	call := func(name string) string {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "function_call", Arguments: map[string]any{"name": name}})
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError || len(res.Content) == 0 {
			t.Fatalf("%s: want a tool error, got %+v", name, res)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	got := call("function_list")
	for _, want := range []string{"not_found", "function_list is a tool, not a function", "call it directly", "function_list names the functions"} {
		if !strings.Contains(got, want) {
			t.Errorf("tool name: %q lacks %q", got, want)
		}
	}
	if got := call("no_such_thing"); strings.Contains(got, "is a tool") || !strings.Contains(got, "no function") {
		t.Errorf("unknown name: %q", got)
	}
}

// fnNotFound answers every Call with the not_found the function service gives.
type fnNotFound struct {
	functionv1.UnimplementedFunctionServiceServer
}

func (*fnNotFound) Call(_ context.Context, r *functionv1.CallRequest) (*functionv1.CallResponse, error) {
	return nil, status.Errorf(codes.NotFound, "no function %q", r.GetName())
}

// Every JSON example of the ahto-mcp skill is a call of the tool its fence names (```json
// impact): sent as written, with the placeholders filled in, none may be refused as an
// invalid argument. The skill is the one source: the embedded copy the gateway serves.
func TestSkillExamplesCall(t *testing.T) {
	all, err := skills.All()
	if err != nil || len(all) == 0 {
		t.Fatalf("skills: %v", err)
	}
	var doc string
	for _, f := range all[0].Files {
		if f.Path == "SKILL.md" {
			doc = string(f.Data)
		}
	}
	fence := regexp.MustCompile("(?m)^[ \t]*```json([^\n]*)\n(.*?)\n[ \t]*```")
	examples := fence.FindAllStringSubmatch(doc, -1)
	if len(examples) < 3 {
		t.Fatalf("%d JSON examples in the skill", len(examples))
	}
	stub := new(fnStub)
	fn := Local{Name: "function", Desc: &functionv1.FunctionService_ServiceDesc, Impl: stub}
	_, url := serveWith(t, Settings{}, Options{
		Local: []Local{fn},
		Builtin: func(name string) bool {
			return slices.Contains([]string{"explain_symbol", "impact", "relevant_tests", "explain_change"}, name)
		},
	})
	session := connectTo(t, url+"/mcp")
	fill := strings.NewReplacer("<id>", "r1", "<git diff output>", "diff --git a/a.go b/a.go\\n--- a/a.go\\n+++ b/a.go\\n@@ -1,2 +1,2 @@\\n package a\\n-var x = 1\\n+var x = 2\\n", "<git rev-parse HEAD>", "0123456789abcdef0123456789abcdef01234567")
	for _, m := range examples {
		tool := strings.TrimSpace(m[1])
		if tool == "" {
			t.Errorf("a JSON example names no tool (write ```json <tool>): %s", m[2])
			continue
		}
		var args map[string]any
		if err := json.Unmarshal([]byte(fill.Replace(m[2])), &args); err != nil {
			t.Errorf("%s example is not JSON: %v: %s", tool, err, m[2])
			continue
		}
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError {
			t.Errorf("%s %v: %+v, %v", tool, args, res, err)
		}
		// The real gateway refuses a diff without a hunk, which the stub does not check.
		if d, ok := stub.last(t).GetArgs()["diff"]; ok && (!strings.Contains(d, "\n@@ ") || !strings.Contains(d, "\n+")) {
			t.Errorf("%s: the diff has no hunk with a changed line: %q", tool, d)
		}
	}
}
