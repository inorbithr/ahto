package protocol

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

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
		{"", true, view{brief: true}},
		{"full", true, view{}},
		{"source,full,brief", false, view{brief: true, groups: "source"}},
		{"task, source ,TASK", true, view{brief: true, groups: "source,task"}},
		{"core", false, view{core: true}},
		{"core,brief,source", false, view{brief: true, core: true, groups: "source"}},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp?tools="+strings.ReplaceAll(c.query, " ", "%20"), nil)
		if got, err := requestView(r, c.brief); err != nil || got != c.want {
			t.Errorf("%q: %+v, %v; want %+v", c.query, got, err, c.want)
		}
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
