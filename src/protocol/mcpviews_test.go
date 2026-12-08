package protocol

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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

// A pinned view fills the repository like a scoped one, but refuses a call that names
// another repository, and a tool that takes none (it would read across the lake). It fails
// on a view without pin, where the same calls go through.
func TestScopeRepoPin(t *testing.T) {
	schema := func(key string) map[string]any {
		return map[string]any{"type": "object", "properties": map[string]any{key: map[string]any{"type": "string"}, "q": map[string]any{"type": "string"}}}
	}
	g := &Gateway{}
	g.setEntries([]toolEntry{
		{full: &mcp.Tool{Name: "search", InputSchema: schema("repo")}},
		{full: &mcp.Tool{Name: "fn", InputSchema: schema("repository")}},
		{full: &mcp.Tool{Name: "source_list_repositories", InputSchema: schema("q")}},
	})
	var seen string
	next := func(_ context.Context, _ string, req mcp.Request) (mcp.Result, error) {
		seen = string(req.(*mcp.CallToolRequest).Params.Arguments)
		return nil, nil
	}
	for _, c := range []struct {
		tool, args, want string
		refused          bool
	}{
		{"search", `{"q":"x"}`, `{"q":"x","repo":"tokio"}`, false},
		{"search", `{"repo":" "}`, `{"repo":"tokio"}`, false},
		{"search", `{"repo":"Tokio"}`, `{"repo":"Tokio"}`, false},
		{"fn", `{"repository":"tokio"}`, `{"repository":"tokio"}`, false},
		{"search", `{"repo":"go/go"}`, "", true},
		{"fn", `{"repository":"go/go"}`, "", true},
		{"search", `{"repo":7}`, "", true},
		{"source_list_repositories", `{}`, "", true},
		{DescribeTools, `{}`, `{}`, false},
	} {
		seen = ""
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: c.tool, Arguments: json.RawMessage(c.args)}}
		res, err := g.scopeRepo("tokio", true)(next)(t.Context(), "tools/call", req)
		got, _ := res.(*mcp.CallToolResult)
		if err != nil || c.refused != (got != nil && got.IsError) || seen != c.want {
			t.Errorf("pin %s %s: %q, %+v, %v; want %q refused=%v", c.tool, c.args, seen, got, err, c.want, c.refused)
		}
	}
	// The same refused calls are served when the view is not pinned.
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "search", Arguments: json.RawMessage(`{"repo":"go/go"}`)}}
	if _, err := g.scopeRepo("tokio", false)(next)(t.Context(), "tools/call", req); err != nil || seen != `{"repo":"go/go"}` {
		t.Errorf("unpinned: %q, %v", seen, err)
	}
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
	})
	var seen string
	next := func(_ context.Context, _ string, req mcp.Request) (mcp.Result, error) {
		seen = string(req.(*mcp.CallToolRequest).Params.Arguments)
		return nil, nil
	}
	h := g.aliasRepo(next)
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
