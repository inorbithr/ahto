package protocol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// The bare /mcp lists the core tools and describe_tools only, yet every tool Allow and
// Deny keep answers by name, and the call log records it; a denied tool stays unknown.
func TestMCPCoreDefault(t *testing.T) {
	calls := NewCallLog()
	_, url := serveWith(t, Settings{MCP: MCP{Deny: []string{"base_get_*"}}}, Options{Calls: calls, Local: []Local{echo(t, "echo")}})
	bare := connectTo(t, url+"/mcp")
	names := toolNames(t, bare)
	if !slices.Contains(names, DescribeTools) {
		t.Errorf("bare /mcp has no %s: %v", DescribeTools, names)
	}
	for _, n := range names {
		if n != DescribeTools && !slices.Contains(coreTools, n) {
			t.Errorf("bare /mcp lists %s, not a core tool", n)
		}
	}
	if all := toolNames(t, connectTo(t, url+"/mcp?tools=all")); !slices.Contains(all, "base_ping") || !slices.Contains(all, "echo_say") || len(all) <= len(names) {
		t.Errorf("?tools=all: %v", all)
	}

	// Not listed, still called by name, in the view's brief answer form.
	for _, c := range []struct {
		name string
		args map[string]any
	}{{"base_ping", map[string]any{"message": "hi"}}, {"echo_say", map[string]any{"text": "hi"}}} {
		if res, err := bare.CallTool(t.Context(), &mcp.CallToolParams{Name: c.name, Arguments: c.args}); err != nil || res.IsError {
			t.Errorf("hidden %s on the bare /mcp: %+v, %v", c.name, res, err)
		}
	}
	// Denied: unknown on every view, and not named by describe_tools.
	if _, err := bare.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_get_info", Arguments: map[string]any{}}); err == nil {
		t.Error("denied base_get_info answered")
	}
	res, err := bare.CallTool(t.Context(), &mcp.CallToolParams{Name: DescribeTools})
	var described struct {
		Names []string `json:"names"`
	}
	if err != nil || res.IsError || json.Unmarshal([]byte(text(t, res)), &described) != nil ||
		!slices.Contains(described.Names, "base_ping") || !slices.Contains(described.Names, "echo_say") ||
		slices.ContainsFunc(described.Names, func(n string) bool { return strings.HasPrefix(n, "base_get_") }) {
		t.Errorf("describe_tools with no names: %v, %v", described.Names, err)
	}

	// The call log sees the hidden calls as it sees listed ones.
	list := calls.Sessions()
	if len(list) != 1 {
		t.Fatalf("call log sessions: %+v", list)
	}
	_, logged, _ := calls.Session(list[0].ID)
	var tools []string
	for _, c := range logged {
		tools = append(tools, c.Tool)
	}
	if !slices.Contains(tools, "base_ping") || !slices.Contains(tools, "echo_say") || !slices.Contains(tools, "base_get_info") {
		t.Errorf("call log: %v", tools)
	}
}

// ?tools= with group names lists only the tools of those groups, brief or full; a group
// no tool has lists nothing, and a word that is no group name is refused.
func TestMCPToolGroups(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	all := toolNames(t, connectTo(t, url+"/mcp?tools=full"))
	var base []string
	for _, n := range all {
		if toolGroup(n) == "base" {
			base = append(base, n)
		}
	}
	if len(base) == 0 || len(base) == len(all) {
		t.Fatalf("base tools %v of %v", base, all)
	}
	want := strings.Join(base, ",")

	for _, c := range []struct{ query, want string }{
		{"base", want + "," + DescribeTools},
		{"full,base", want},
		{"Base, nope ,full", want},
		{"base,base,full", want},
		{"nope", DescribeTools},
		{"full,echo", "echo_say"},
		{"full,echo,base", want + ",echo_say"},
	} {
		names := toolNames(t, connectTo(t, url+"/mcp?tools="+strings.ReplaceAll(c.query, " ", "%20")))
		if got := strings.Join(sortedWithout(names, DescribeTools), ","); got != strings.TrimSuffix(strings.TrimSuffix(c.want, DescribeTools), ",") ||
			strings.Contains(c.want, DescribeTools) != strings.Contains(strings.Join(names, ","), DescribeTools) {
			t.Errorf("?tools=%s: %v, want %s", c.query, names, c.want)
		}
	}

	// A listed tool calls; one outside the view does not.
	s := connectTo(t, url+"/mcp?tools=base")
	if res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"message": "hi"}}); err != nil || res.IsError {
		t.Errorf("base_ping in the base view: %+v, %v", res, err)
	}

	for _, q := range []string{"source_get_file", "a-b", "1x"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/mcp?tools="+q, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("?tools=%s: status %d, want 400", q, resp.StatusCode)
		}
	}
}

func TestRequestView(t *testing.T) {
	for _, c := range []struct {
		query string
		brief bool
		want  view
	}{
		{"", true, view{brief: true, core: true}}, // no words: the default view
		{" , ", false, view{core: true}},
		{"full", true, view{}},
		{"all", true, view{brief: true}},
		{"brief", true, view{brief: true}},
		{"source,full,brief", false, view{brief: true, groups: "source"}},
		{"task, source ,TASK", true, view{brief: true, groups: "source,task"}},
		{"core", false, view{core: true}},
		{"core,brief,source", false, view{brief: true, core: true, groups: "source"}},
		{"core+task", false, view{core: true, plus: "task"}},
		{"Core + Task+base,brief", false, view{brief: true, core: true, plus: "base,task"}},
		{"core+task,source", false, view{core: true, plus: "task", groups: "source"}},
		{"source+task", false, view{groups: "source,task"}}, // no core: a plus is a comma
		{"full,core%2Btask", false, view{core: true, plus: "task"}},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp?tools="+strings.ReplaceAll(c.query, " ", "%20"), nil)
		if got, err := requestView(r, view{brief: c.brief, core: true}); err != nil || got != c.want {
			t.Errorf("%q: %+v, %v; want %+v", c.query, got, err, c.want)
		}
	}
	// No ?tools= at all is the default view, which protocol.mcp.default_tools sets.
	bare := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", nil)
	for _, c := range []struct {
		mcp  MCP
		want view
	}{
		{MCP{}, view{brief: true, core: true}},
		{MCP{DefaultTools: DefaultToolsCore}, view{brief: true, core: true}},
		{MCP{DefaultTools: DefaultToolsAll}, view{brief: true}},
		{MCP{DefaultTools: DefaultToolsAll, Brief: briefOff()}, view{}},
	} {
		if got, err := requestView(bare, c.mcp.defaultView()); err != nil || got != c.want {
			t.Errorf("bare /mcp with %q: %+v, %v; want %+v", c.mcp.DefaultTools, got, err, c.want)
		}
	}
	// ?repo= names the repository a call naming none reads, with or without ?tools=.
	for q, want := range map[string]view{
		"repo=01ab":               {brief: true, core: true, repo: "01ab"},
		"tools=full&repo=+go/go+": {repo: "go/go"},
		"repo=":                   {brief: true, core: true},
		"repo=01ab&pin=1":         {brief: true, core: true, repo: "01ab", pin: true},
		"repo=01ab&pin=0":         {brief: true, core: true, repo: "01ab"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp?"+q, nil)
		if got, err := requestView(r, view{brief: true, core: true}); err != nil || got != want {
			t.Errorf("?%s: %+v, %v; want %+v", q, got, err, want)
		}
	}
	for _, q := range []string{"pin=1", "repo=a&pin=yes", "repo=a,b", "repo=" + strings.Repeat("x", maxRepoArg+1)} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp?"+q, nil)
		if _, err := requestView(r, view{}); err == nil {
			t.Errorf("?%.20s: no error", q)
		}
	}
	// A plus in the raw query is a plus, not the space a query string reads it as.
	for _, q := range []string{"tools=core+task", "tools=core%2Btask", "repo=x&tools=core+task"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp?"+q, nil)
		if got, err := requestView(r, view{brief: true, core: true}); err != nil || got.plus != "task" || !got.core {
			t.Errorf("?%s: %+v, %v", q, got, err)
		}
	}
	for _, w := range []string{"core+", "+task", "core++task", "core+a-b", "core+1x", "core+source_get_file", "core+full", "core+%00", "core+%zz"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp?tools="+w, nil)
		if _, err := requestView(r, view{}); err == nil {
			t.Errorf("?tools=%s: no error", w)
		}
	}
	if err := ValidateTools("core+task"); err != nil {
		t.Error(err)
	}
	if ValidateTools("core+") == nil {
		t.Error("core+ is valid")
	}
	if v := (view{core: true, plus: "task"}); !v.has("task_get_task") || !v.has("source_run_query") || v.has("source_stream_history") || v.has("security_get_posture") {
		t.Error("core plus has")
	}
	if v := (view{groups: "source,task"}); !v.has("task_get_task") || v.has("security_get_posture") || !(view{}).has("x") {
		t.Error("has")
	}
	if v := (view{core: true}); !v.has("source_run_query") || !v.has("function_call") || v.has("source_stream_history") || v.has("task_get_task") {
		t.Error("core has")
	}
	if v := (view{core: true, groups: "function"}); v.has("source_run_query") || !v.has("function_call") {
		t.Error("core with groups has")
	}
}

// One connection lists the core tools and the groups a plus names: core+task is the core
// list and the task group (here the echo group), the comma form still narrows, and a
// malformed plus is refused with a 400.
func TestMCPCorePlusGroups(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	bare := toolNames(t, connectTo(t, url+"/mcp"))
	plus := toolNames(t, connectTo(t, url+"/mcp?tools=core+echo"))
	if slices.Contains(bare, "echo_say") || !slices.Contains(plus, "echo_say") || !slices.Contains(plus, DescribeTools) {
		t.Fatalf("bare %v, core+echo %v", bare, plus)
	}
	if len(plus) != len(bare)+1 {
		t.Errorf("core+echo is the core list and echo_say only: %v", plus)
	}
	for _, n := range bare {
		if !slices.Contains(plus, n) {
			t.Errorf("core+echo lost %s", n)
		}
	}
	// The comma form keeps narrowing: core,echo is the core tools in the echo group, none.
	if got := toolNames(t, connectTo(t, url+"/mcp?tools=core,echo")); slices.Contains(got, "echo_say") || len(got) != 1 {
		t.Errorf("core,echo: %v", got)
	}
	// An added tool is listed briefly and calls.
	s := connectTo(t, url+"/mcp?tools=core%2Becho")
	if res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "echo_say", Arguments: map[string]any{"text": "hi"}}); err != nil || res.IsError {
		t.Errorf("echo_say on core+echo: %+v, %v", res, err)
	}
	for _, q := range []string{"core+", "+echo", "core++echo", "core+a-b"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/mcp?tools="+q, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("?tools=%s: status %d, want 400", q, resp.StatusCode)
		}
	}
	// describe_tools tells the truth about an unlisted tool.
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: DescribeTools})
	if err != nil || !strings.Contains(text(t, res), "cannot call it") || !strings.Contains(text(t, res), "core+task") {
		t.Errorf("describe_tools note: %v %v", err, res)
	}
}

// protocol.mcp.default_tools (the list of stdio) reads a ?tools= value too.
func TestDefaultToolsPlus(t *testing.T) {
	if v := (MCP{DefaultTools: "core+task"}).defaultView(); !v.core || v.plus != "task" || !v.brief {
		t.Errorf("core+task: %+v", v)
	}
	for _, d := range []string{"core+task", "core", "all", ""} {
		s := Settings{MCP: MCP{DefaultTools: d}}
		s.SetDefaults()
		if err := s.Validate(); err != nil {
			t.Errorf("%q: %v", d, err)
		}
	}
	for _, d := range []string{"core+", "most", "source+task", "core+full"} {
		s := Settings{MCP: MCP{DefaultTools: d}}
		s.SetDefaults()
		if s.Validate() == nil {
			t.Errorf("%q passed validation", d)
		}
	}
}

// sortedWithout is names without drop, in their order (the server lists by name).
func sortedWithout(names []string, drop string) []string {
	var out []string
	for _, n := range names {
		if n != drop {
			out = append(out, n)
		}
	}
	return out
}

// A view with ?repo= fills the repository of a call that names none, keeps one a call
// names, and leaves a tool that takes no repository as it was called.
func TestScopeRepo(t *testing.T) {
	schema := func(key string) map[string]any {
		return map[string]any{"type": "object", "properties": map[string]any{key: map[string]any{"type": "string"}, "q": map[string]any{"type": "string"}}}
	}
	g := &Gateway{}
	g.setEntries([]toolEntry{
		{full: &mcp.Tool{Name: "search", InputSchema: schema("repo")}},
		{full: &mcp.Tool{Name: "fn", InputSchema: schema("repository")}},
		{full: &mcp.Tool{Name: "ping", InputSchema: schema("message")}},
	})
	var seen string
	next := func(_ context.Context, _ string, req mcp.Request) (mcp.Result, error) {
		seen = string(req.(*mcp.CallToolRequest).Params.Arguments)
		return nil, nil
	}
	scoped := g.scopeRepo("tokio", false)(next)
	for _, c := range []struct{ tool, args, want string }{
		{"search", `{"q":"x"}`, `{"q":"x","repo":"tokio"}`},
		{"search", `{"q":"x","repo":"go"}`, `{"q":"x","repo":"go"}`},
		{"search", `{"repo":" "}`, `{"repo":"tokio"}`},
		{"search", ``, `{"repo":"tokio"}`},
		{"search", `null`, `{"repo":"tokio"}`},
		{"search", `[1]`, `[1]`},
		{"fn", `{"name":"hot_files"}`, `{"name":"hot_files","repository":"tokio"}`},
		{"ping", `{"message":"hi"}`, `{"message":"hi"}`},
		{"unknown", `{}`, `{}`},
	} {
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: c.tool, Arguments: json.RawMessage(c.args)}}
		if _, err := scoped(t.Context(), "tools/call", req); err != nil || seen != c.want {
			t.Errorf("%s %s: %s, %v; want %s", c.tool, c.args, seen, err, c.want)
		}
	}
}

// A pinned view is a read-only window on one repository: it fills the repository like a
// scoped view, and refuses another repository (by name or id alike), several, a tool that
// reads the lake whole, a write, and function_call; the direct built-ins stay. Each refusal
// fails on an unpinned view, where the same calls go through.
func TestScopeRepoPin(t *testing.T) {
	g := &Gateway{opts: Options{ResolveRepo: func(name string) (id, key string, ok bool) {
		switch strings.ToLower(name) {
		case "tokio", "01tokio", "github.com/tokio-rs/tokio":
			return "01tokio", "github.com/tokio-rs/tokio", true
		case "go/go", "01go":
			return "01go", "github.com/golang/go", true
		}
		return "", "", false
	}}}
	var entries []toolEntry
	byTool := map[string]*transcode.Rpc{}
	for _, rpc := range CatalogRpcs() {
		byTool[rpc.Tool] = rpc
	}
	for _, name := range []string{"source_get_file", "source_search", "source_list_repositories", "source_run_query",
		"source_get_schema", "source_remove_repository", "source_sync_repository", "source_set_sync_schedule", "function_call",
		"settings_restart_gateway"} {
		rpc := byTool[name]
		if rpc == nil {
			t.Fatalf("no rpc %s", name)
		}
		entries = append(entries, toolEntry{rpc: rpc, full: g.tool(rpc)})
	}
	entries = append(entries, g.directEntries(entries)...)
	g.setEntries(entries)
	var seen string
	next := func(_ context.Context, _ string, req mcp.Request) (mcp.Result, error) {
		seen = string(req.(*mcp.CallToolRequest).Params.Arguments)
		return nil, nil
	}
	run := func(pin bool, tool, args string) (string, bool) {
		seen = ""
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: tool, Arguments: json.RawMessage(args)}}
		res, err := g.scopeRepo("tokio", pin)(next)(t.Context(), "tools/call", req)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		r, _ := res.(*mcp.CallToolResult)
		return seen, r != nil && r.IsError
	}
	for _, c := range []struct {
		tool, args, want string
		refused          bool
	}{
		{"source_search", `{"q":"x"}`, `{"q":"x","repo":"tokio"}`, false},
		{"source_search", `{"repo":" "}`, `{"repo":"tokio"}`, false},
		{"source_search", `{"repo":"Tokio"}`, `{"repo":"tokio"}`, false},
		// The id of the pinned repository is the pinned repository, and so is its key.
		{"source_search", `{"repo":"01tokio"}`, `{"repo":"tokio"}`, false},
		{"source_get_file", `{"repo":"github.com/tokio-rs/tokio","path":"a"}`, `{"path":"a","repo":"tokio"}`, false},
		{"explain_symbol", `{"repository":"01tokio","name":"f"}`, `{"name":"f","repository":"tokio"}`, false},
		{"source_search", `{"repo":"go/go"}`, "", true},
		{"source_search", `{"repo":"01go"}`, "", true},
		{"source_search", `{"repo":"unknown"}`, "", true},
		{"source_search", `{"repo":7}`, "", true},
		{"source_get_file", `{"repo":"01go","path":"a"}`, "", true},
		{"explain_symbol", `{"repository":"go/go","name":"f"}`, "", true},
		// Several repositories, named plainly and not through a collision with repository.
		{"explain_symbol", `{"name":"f","repositories":["tokio","go/go"]}`, "", true},
		{"source_search", `{"repositories":["tokio"]}`, "", true},
		// Tools that read the lake whole, writes on the pinned repository, wasm functions.
		{"source_list_repositories", `{}`, "", true},
		{"source_run_query", `{"sql":"select 1"}`, "", true},
		{"source_get_schema", `{}`, "", true},
		{"source_remove_repository", `{"repo":"tokio"}`, "", true},
		{"source_sync_repository", `{"repo":"tokio"}`, "", true},
		{"source_set_sync_schedule", `{"repo":"tokio"}`, "", true},
		{"function_call", `{"name":"w","repository":"tokio"}`, "", true},
		// A gateway restart is a write that is no part of a repository: refused on a pinned view.
		{"settings_restart_gateway", `{}`, "", true},
		{"nonesuch", `{}`, "", true},
		{DescribeTools, `{}`, `{}`, false},
	} {
		got, refused := run(true, c.tool, c.args)
		if refused != c.refused || got != c.want {
			t.Errorf("pin %s %s: %q refused=%v; want %q refused=%v", c.tool, c.args, got, refused, c.want, c.refused)
		}
	}
	// function_call is refused for what it can read, not as a write.
	if msg := g.pinRefusal(&argSet{}, "function_call", "repository", "tokio"); !strings.Contains(msg, "can read every repository") {
		t.Errorf("function_call refusal %q", msg)
	}
	// Unpinned, the refused calls are served as written.
	for _, c := range []struct{ tool, args string }{
		{"source_search", `{"repo":"go/go"}`}, {"source_list_repositories", `{}`}, {"source_remove_repository", `{"repo":"tokio"}`},
		{"function_call", `{"name":"w","repository":"tokio"}`}, {"source_search", `{"repositories":["tokio"]}`},
	} {
		if got, refused := run(false, c.tool, c.args); refused || !strings.Contains(got, c.args[1:len(c.args)-1]) {
			t.Errorf("unpinned %s %s: %q refused=%v", c.tool, c.args, got, refused)
		}
	}
	// Without a resolver the text decides.
	bare := &Gateway{}
	bare.setEntries(entries)
	if bare.samePin("tokio", "01tokio") || !bare.samePin("tokio", "TOKIO") {
		t.Error("samePin without ResolveRepo")
	}
}

// A pinned view serves the files of its repository only, by name or id, and answers not
// found for another, as for a repository the lake lacks; its list has no schema resource.
func TestPinnedResources(t *testing.T) {
	g := &Gateway{opts: Options{ResolveRepo: func(name string) (id, key string, ok bool) {
		switch name {
		case "tokio", "01tokio":
			return "01tokio", "k1", true
		case "go/go", "01go":
			return "01go", "k2", true
		}
		return "", "", false
	}}}
	pinned := view{repo: "tokio", pin: true}
	h := g.readFile(nil, pinned)
	for _, uri := range []string{"ahto://01go/HEAD/a.txt", "ahto://go%2Fgo/HEAD/a.txt", "ahto://nope/HEAD/a.txt"} {
		_, err := h(t.Context(), &mcp.ReadResourceRequest{Params: &mcp.ReadResourceParams{URI: uri}})
		if err == nil || !errors.Is(err, mcp.ResourceNotFoundError(uri)) && !strings.Contains(err.Error(), "not found") {
			t.Errorf("%s: %v; want not found", uri, err)
		}
	}
	// The pinned repository, by id, passes the pin: the call then needs a backend, which this
	// gateway lacks, so it fails there and not as not found.
	func() {
		defer func() { _ = recover() }()
		_, err := h(t.Context(), &mcp.ReadResourceRequest{Params: &mcp.ReadResourceParams{URI: "ahto://01tokio/HEAD/a.txt"}})
		if err != nil && strings.Contains(err.Error(), "not found") {
			t.Errorf("the pinned repository by id: %v", err)
		}
	}()
}

// Every tool that reads one repository takes repo and repository alike: the alias is
// rewritten to the advertised name, both names with one value are fine, and both with
// different values are refused.
func TestAliasRepo(t *testing.T) {
	schema := func(key string) map[string]any {
		return map[string]any{"type": "object", "properties": map[string]any{key: map[string]any{"type": "string"}, "q": map[string]any{"type": "string"}}}
	}
	g := &Gateway{}
	g.setEntries([]toolEntry{
		{full: &mcp.Tool{Name: "source_list_history", InputSchema: schema("repo")}},
		{full: &mcp.Tool{Name: "security_get_posture", InputSchema: schema("repo")}},
		{full: &mcp.Tool{Name: "explain_symbol", InputSchema: schema("repository")}},
		{full: &mcp.Tool{Name: "both", InputSchema: map[string]any{"properties": map[string]any{"repo": 1, "repository": 1}}}},
		{full: &mcp.Tool{Name: "ping", InputSchema: schema("message")}},
		{full: &mcp.Tool{Name: "source_search", InputSchema: schema("text")}},
		{full: &mcp.Tool{Name: "function_call", InputSchema: schema("name")}},
	})
	var seen string
	next := func(_ context.Context, _ string, req mcp.Request) (mcp.Result, error) {
		seen = string(req.(*mcp.CallToolRequest).Params.Arguments)
		return nil, nil
	}
	h := g.aliasArgs(next)
	for _, c := range []struct{ tool, args, want, fail string }{
		{"source_list_history", `{"repository":"a","q":"x"}`, `{"q":"x","repo":"a"}`, ""},
		{"security_get_posture", `{"repository":"a"}`, `{"repo":"a"}`, ""},
		{"source_list_history", `{"repo":"a"}`, `{"repo":"a"}`, ""},
		{"explain_symbol", `{"repo":"a","q":"x"}`, `{"q":"x","repository":"a"}`, ""},
		{"explain_symbol", `{"repo":"a","repository":"a"}`, `{"repository":"a"}`, ""},
		{"explain_symbol", `{"repository":"a"}`, `{"repository":"a"}`, ""},
		{"explain_symbol", `{"repo":"a","repository":"b"}`, "", "differ"},
		{"source_list_history", `{"repo":"a","repository":"b"}`, "", "differ"},
		{"both", `{"repo":"a","repository":"b"}`, `{"repo":"a","repository":"b"}`, ""},
		{"explain_symbol", `[1]`, `[1]`, ""},
		{"explain_symbol", ``, ``, ""},
		{"ping", `{"repository":"a"}`, `{"repository":"a"}`, ""},
		// Other names of text and name; the real one wins.
		{"source_search", `{"query":"a"}`, `{"text":"a"}`, ""},
		{"source_search", `{"pattern":"a"}`, `{"text":"a"}`, ""},
		{"source_search", `{"query":"a","text":"b"}`, `{"text":"b"}`, ""},
		{"source_search", `{"query":"a","pattern":"b"}`, `{"text":"a"}`, ""},
		{"ping", `{"query":"a"}`, `{"query":"a"}`, ""},
		{"function_call", `{"symbol":"a"}`, `{"name":"a"}`, ""},
		{"function_call", `{"symbol":"a","name":"b"}`, `{"name":"b"}`, ""},
		{"source_search", `{"symbol":"a"}`, `{"symbol":"a"}`, ""},
		// No alias in the arguments: they pass byte for byte, spacing and order kept.
		{"source_list_history", `{ "q" : "x",  "repo" : "a" }`, `{ "q" : "x",  "repo" : "a" }`, ""},
		{"explain_symbol", `{ "q" : "repository" }`, `{ "q" : "repository" }`, ""},
		// An escaped spelling of the alias is still read as the alias.
		{"source_list_history", `{"repo\u0073itory":"a"}`, `{"repo":"a"}`, ""},
		// An escaped alias next to a differing real key is still the conflict error.
		{"source_list_history", `{"repo":"a","repo\u0073itory":"b"}`, "", "differ"},
		// A nested "repository" key is not the alias: the arguments pass untouched.
		{"source_list_history", `{"q":{"repository":"b"},"repo":"a"}`, `{"q":{"repository":"b"},"repo":"a"}`, ""},
	} {
		seen = ""
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: c.tool, Arguments: json.RawMessage(c.args)}}
		res, err := h(t.Context(), "tools/call", req)
		if c.fail != "" {
			r, _ := res.(*mcp.CallToolResult)
			if err != nil || r == nil || !r.IsError || !strings.Contains(text(t, r), c.fail) || seen != "" {
				t.Errorf("%s %s: %v, %v, %q; want a tool error with %q", c.tool, c.args, res, err, seen, c.fail)
			}
			continue
		}
		if err != nil || seen != c.want {
			t.Errorf("%s %s: %s, %v; want %s", c.tool, c.args, seen, err, c.want)
		}
	}
}

// An MCP request whose session the gateway no longer holds is a 401 with a challenge, so a
// client that fetches its headers from a command fetches them again; a live session and a
// request with none go on to the transport (2026-12-17).
func TestMCPUnknownSessionIs401(t *testing.T) {
	for _, public := range []bool{false, true} {
		t.Run(fmt.Sprintf("public=%v", public), func(t *testing.T) { mcpUnknownSession401(t, public) })
	}
}

// mcpUnknownSession401 checks the 401 on a gateway that is public or not: a dead session
// header is refused on both, a request with no session is served (a visitor on a public one).
func mcpUnknownSession401(t *testing.T, public bool) {
	live, dead := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	_, url := serveWith(t, Settings{}, Options{
		Public: public,
		Identity: Identity{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }, SessionError: func(c *Caller) error {
			if c.Session == sha256.Sum256(must(hex.DecodeString(live))) {
				return nil
			}
			return status.Error(codes.Unauthenticated, "sign in first")
		}},
	})
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	post := func(header ...string) (int, string) {
		return do(t, "POST", url+"/mcp", init, append([]string{"Content-Type", "application/json", "Accept", "application/json, text/event-stream"}, header...)...)
	}
	if code, body := post(SessionHeader, dead); code != http.StatusUnauthorized || !strings.Contains(body, "sign in first") {
		t.Fatalf("an unknown session: %d %s", code, body)
	}
	if code, body := post(SessionHeader, live); code != http.StatusOK {
		t.Fatalf("a live session: %d %s", code, body)
	}
	if code, body := post(); code != http.StatusOK {
		t.Fatalf("no session: %d %s", code, body)
	}
	req, _ := http.NewRequestWithContext(t.Context(), "POST", url+"/mcp", strings.NewReader(init))
	req.Header.Set(SessionHeader, dead)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.Header.Get("WWW-Authenticate") == "" {
		t.Fatal("a 401 without a WWW-Authenticate challenge")
	}
}
