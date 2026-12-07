package testmcp

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The tests below are the MCP half of the new-agent-path check (scripts/deploy-check.sh
// agent-path, mise run agent:path): they dial a gateway in a container with the headers its
// helper printed, and skip when the script has not set the variables.

// agentSession opens a session at AHTO_AGENT_URL with the headers of AHTO_AGENT_HEADERS (the
// JSON object `ahto mcp-headers` prints).
func agentSession(t *testing.T) *mcp.ClientSession {
	t.Helper()
	url, raw := os.Getenv("AHTO_AGENT_URL"), os.Getenv("AHTO_AGENT_HEADERS")
	if url == "" {
		t.Skip("AHTO_AGENT_URL is not set: this runs from scripts/deploy-check.sh agent-path")
	}
	var h map[string]string
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		t.Fatalf("AHTO_AGENT_HEADERS is not a JSON object: %v", err)
	}
	return Session(t, url, &http.Client{Transport: headerTransport(h)})
}

type headerTransport map[string]string

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// TestAgentPathSession is step 2 and 4: initialize (Session), tools/list and
// source_list_repositories answer with the helper's session.
func TestAgentPathSession(t *testing.T) {
	session := agentSession(t)
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) == 0 {
		t.Fatalf("tools/list: %v, %v", tools, err)
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "source_list_repositories", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("source_list_repositories: %+v, %v", res, err)
	}
}

// TestAgentPathSkills is step 3: every JSON example of the SKILL.md that setup installed (the
// file in AHTO_AGENT_SKILL, the skill of the image under test) is called on the real gateway,
// with the id of the repository the script crawled (found with source_list_repositories), the
// text of a git diff with a real hunk (AHTO_AGENT_DIFF) and that repository's commit
// (AHTO_AGENT_COMMIT). None may answer an error: not invalid_argument, and not a not_found for
// the repository either.
func TestAgentPathSkills(t *testing.T) {
	session := agentSession(t)
	doc, err := os.ReadFile(os.Getenv("AHTO_AGENT_SKILL"))
	if err != nil {
		t.Fatalf("the skill setup installed: %v", err)
	}
	diff, err := os.ReadFile(os.Getenv("AHTO_AGENT_DIFF"))
	if err != nil || !strings.Contains(string(diff), "\n@@ ") {
		t.Fatalf("AHTO_AGENT_DIFF holds no diff with a hunk: %v", err)
	}
	list, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "source_list_repositories", Arguments: map[string]any{}})
	if err != nil || list.IsError {
		t.Fatalf("source_list_repositories: %+v, %v", list, err)
	}
	id := firstRepositoryID(t, SkillCall{Result: list}.Text())
	fill := SkillFill(id, string(diff), os.Getenv("AHTO_AGENT_COMMIT"))
	for _, c := range CallSkillExamples(t, session, string(doc), fill) {
		if text := c.Text(); c.Err != nil || (c.Result != nil && c.Result.IsError) || strings.Contains(text, "invalid_argument") {
			t.Errorf("%s %v answers %q, %v", c.Tool, c.Args, text, c.Err)
		}
	}
}

// firstRepositoryID is the id in the first row of a source_list_repositories answer.
func firstRepositoryID(t *testing.T, text string) string {
	t.Helper()
	m := regexp.MustCompile(`"(?:repository_)?id"\s*:\s*"([^"]+)"`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no repository in the gateway: %s", text)
	}
	return m[1]
}
