package protocol

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The server lists its three prompts, each answers one user message that starts with
// the orientation and carries its arguments, and the instructions say which tool when.
func TestMCPPrompts(t *testing.T) {
	_, url := serve(t, Settings{})
	c := connectTo(t, url+"/mcp?tools=all")
	if in := c.InitializeResult().Instructions; !strings.Contains(in, "source_list_repositories") || !strings.Contains(in, PromptExplain) ||
		!strings.Contains(in, "hot_files") || !strings.Contains(in, "co_changes") || !strings.Contains(in, "introduced_by") ||
		!strings.Contains(in, "run_summary") || !strings.Contains(in, "run_changes") ||
		// The first test's questions (Study 0009), each one call: hot_files last, exported_api
		// container, language_breakdown path, explain_symbol for a definition and its callers.
		!strings.Contains(in, "args.last") || !strings.Contains(in, "args.container") ||
		!strings.Contains(in, "language_breakdown") || !strings.Contains(in, "explain_symbol") ||
		// A manifest's requires and their count come from the parsed list, not counted lines.
		!strings.Contains(in, "security_list_dependencies with ecosystem and direct_only") {
		t.Errorf("instructions lack the when-to-use hints: %q", in)
	}
	list, err := c.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range list.Prompts {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != strings.Join([]string{PromptExplain, PromptReview, PromptStart}, ",") {
		t.Fatalf("prompts: %v", names)
	}
	for _, tc := range []struct {
		name string
		args map[string]string
		want []string
	}{
		{PromptStart, nil, []string{"source_list_repositories", "List the repositories"}},
		{PromptExplain, map[string]string{"symbol": "Runtime.Run", "repo": "ahto"}, []string{`"Runtime.Run" in repository ahto`, "explain_symbol"}},
		{PromptReview, nil, []string{"Review commit HEAD.", "impact"}},
	} {
		res, err := c.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: tc.name, Arguments: tc.args})
		if err != nil || len(res.Messages) != 1 || res.Messages[0].Role != "user" {
			t.Fatalf("%s: %+v, %v", tc.name, res, err)
		}
		got := res.Messages[0].Content.(*mcp.TextContent).Text
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", tc.name, got, w)
			}
		}
	}
	if _, err := c.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: PromptExplain}); err == nil {
		t.Error("ahto_explain with no symbol: want an error")
	}
}
