package testmcp

import (
	"encoding/json"
	"net/http"
	"os"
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
// file in AHTO_AGENT_SKILL, the skill of the image under test) is called, and none may answer
// invalid_argument. A repository the gateway does not have answers not_found, which is fine.
func TestAgentPathSkills(t *testing.T) {
	session := agentSession(t)
	doc, err := os.ReadFile(os.Getenv("AHTO_AGENT_SKILL"))
	if err != nil {
		t.Fatalf("the skill setup installed: %v", err)
	}
	for _, c := range CallSkillExamples(t, session, string(doc)) {
		if c.Err != nil || strings.Contains(c.Text(), "invalid_argument") {
			t.Errorf("%s %v answers %q, %v", c.Tool, c.Args, c.Text(), c.Err)
		}
	}
}
