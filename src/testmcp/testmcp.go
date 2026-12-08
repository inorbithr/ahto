// Package testmcp is the one way tests open an MCP client session over streamable HTTP.
package testmcp

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/skills"
)

// Session opens an MCP session on an endpoint (query included, such as ".../mcp?tools=full")
// and closes it when the test ends. A nil hc is the default HTTP client.
func Session(t testing.TB, endpoint string, hc *http.Client) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: endpoint, DisableStandaloneSSE: true, HTTPClient: hc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// SkillCall is one JSON example of the ahto-mcp skill, sent as a call of the tool its fence
// names, and what came back.
type SkillCall struct {
	Tool   string
	Args   map[string]any
	Result *mcp.CallToolResult
	Err    error
}

// Text is the text of the result, or the error.
func (c SkillCall) Text() string {
	if c.Err != nil {
		return c.Err.Error()
	}
	var b strings.Builder
	for _, part := range c.Result.Content {
		if tc, ok := part.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// EmbeddedSkill is the SKILL.md the gateway serves and `ahto setup` installs, of this tree.
func EmbeddedSkill(t testing.TB) string {
	t.Helper()
	all, err := skills.All()
	if err != nil || len(all) == 0 {
		t.Fatalf("skills: %v", err)
	}
	for _, f := range all[0].Files {
		if f.Path == "SKILL.md" {
			return string(f.Data)
		}
	}
	t.Fatal("the skill has no SKILL.md")
	return ""
}

var (
	skillFence = regexp.MustCompile("(?m)^[ \t]*```json([^\n]*)\n(.*?)\n[ \t]*```")
)

// SkillFill is what a reader puts in for the placeholders of the examples: the repository's
// id, the text of a git diff and the commit. Each goes into a JSON string.
func SkillFill(id, diff, commit string) *strings.Replacer {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b[1 : len(b)-1]) }
	return strings.NewReplacer("<id>", q(id), "<git diff output>", q(diff), "<git rev-parse HEAD>", q(commit))
}

// StubSkillFill is SkillFill for a test gateway that has no repository.
func StubSkillFill() *strings.Replacer {
	return SkillFill("r1", "diff --git a/a.go b/a.go\n", "0123456789abcdef0123456789abcdef01234567")
}

// CallSkillExamples sends every JSON example of a skill document (a fence "```json impact"
// is a call of the tool impact) with the placeholders filled in by fill, and returns the answers.
// An example that names no tool or is not JSON fails the test.
func CallSkillExamples(t testing.TB, session *mcp.ClientSession, doc string, fill *strings.Replacer) []SkillCall {
	t.Helper()
	examples := skillFence.FindAllStringSubmatch(doc, -1)
	if len(examples) < 3 {
		t.Fatalf("%d JSON examples in the skill", len(examples))
	}
	var calls []SkillCall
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
		calls = append(calls, SkillCall{Tool: tool, Args: args, Result: res, Err: err})
	}
	return calls
}
