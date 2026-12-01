package protocol

import (
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCP lists the tools that read, and of the writes only those protocol.mcp.writes names
// (function_call when unset). A write it does not list cannot be called over MCP, and
// REST still serves it.
func TestMCPWrites(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		name  string
		mcp   MCP
		lists bool
	}{
		{"unset", MCP{}, false},
		{"none", MCP{Writes: []string{}}, false},
		{"another", MCP{Writes: []string{"function_*"}}, false},
		{"by tool name", MCP{Writes: []string{"echo_say"}}, true},
		{"by short name", MCP{Writes: []string{"echo.Say"}}, true},
		{"every write", MCP{Writes: []string{"*"}}, true},
		{"said to read", MCP{Tools: map[string]Tool{"echo_say": {ReadOnly: &yes}}}, true},
		{"denied", MCP{Writes: []string{"*"}, Deny: []string{"echo_*"}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, url := serveWith(t, Settings{MCP: c.mcp}, Options{Local: []Local{echo(t, "echo")}})
			session := connect(t, url)
			names := toolNames(t, session)
			if !slices.Contains(names, "base_ping") || slices.Contains(names, "echo_say") != c.lists {
				t.Fatalf("tools %v; echo_say listed should be %v", names, c.lists)
			}
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "echo_say", Arguments: map[string]any{"text": "x"}})
			called := err == nil && !res.IsError
			if called != c.lists {
				t.Errorf("call: %+v, %v; should work: %v", res, err, c.lists)
			}
			if code, body := do(t, "POST", url+"/v1/echo/say", `{"text":"rest"}`); code != 200 || !strings.Contains(body, "echo: rest") {
				t.Errorf("rest: %d %s", code, body)
			}
		})
	}
	// A read stays listed whatever writes says, and a read said to write is held back.
	_, url := serveWith(t, Settings{MCP: MCP{Tools: map[string]Tool{"base_ping": {ReadOnly: &no}}}}, Options{})
	if names := toolNames(t, connect(t, url)); slices.Contains(names, "base_ping") || !slices.Contains(names, "base_get_info") {
		t.Errorf("tools %v; base_ping said to write should not be listed", names)
	}
}
