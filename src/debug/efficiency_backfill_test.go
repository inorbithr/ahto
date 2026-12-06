package debug

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
)

// backfillPost reads a transcript fixture of the agent tap package the way
// `ahto agent tap --backfill` does and posts it to the tap's transcript route.
func backfillPost(t *testing.T, tap *agenttap.Tap, claude bool, file, session string) {
	t.Helper()
	data, err := os.ReadFile("../agenttap/testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var post []byte
	b := agenttap.NewBackfill(claude, session, func(p *agenttap.Packet) { post = p.AppendWire(post) })
	if err := b.Read(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, agenttap.TranscriptURL("x"), bytes.NewReader(post))
	w := httptest.NewRecorder()
	tap.ServeHTTP(w, req)
	if w.Code != http.StatusOK || strings.Contains(string(post), "content-marker-4a") {
		t.Fatalf("post = %d, marker in post: %v", w.Code, strings.Contains(string(post), "content-marker-4a"))
	}
}

// TestGetAgentEfficiencyBackfill: the efficiency table covers a session read from the
// agent's own files: calls, results, errors, retries and a skill load, each joined to its
// reply by session and turn.
func TestGetAgentEfficiencyBackfill(t *testing.T) {
	ring := agenttap.NewRing(256)
	tap, err := agenttap.NewTap(t.Context(), ring, nil, agenttap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tap.Close)
	s := NewServer(nil, nil, nil)
	s.SetTap(tap)
	backfillPost(t, tap, true, "transcript-claude.jsonl", "s-claude")
	backfillPost(t, tap, false, "transcript-codex.jsonl", "s-codex")

	type row struct{ called, results, errors, retries, loaded int64 }
	want := map[string]map[string]row{
		"s-claude": {
			"Bash":              {called: 2, results: 2, errors: 1, retries: 1},
			"mcp__docs__search": {called: 1, results: 1},
			"Skill":             {called: 1, results: 1},
		},
		"s-codex": {
			"shell":             {called: 2, results: 2, errors: 1, retries: 1},
			"mcp__docs__search": {called: 1, results: 1},
		},
	}
	for session, rows := range want {
		resp, err := s.GetAgentEfficiency(t.Context(), &debugv1.GetAgentEfficiencyRequest{Session: session})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]row{}
		for _, r := range resp.GetTools() {
			name := r.GetName()
			if name == "" {
				name = r.GetMcpServer()
			}
			got[name] = row{r.GetCalled(), r.GetResults(), r.GetErrors(), r.GetRetries(), r.GetLoaded()}
		}
		for name, w := range rows {
			// The MCP row's key is its tool name; the efficiency report names it by server and tool.
			g, ok := got[name]
			if !ok {
				for k, v := range got {
					if strings.HasSuffix(name, "__"+k) || k == name {
						g, ok = v, true
					}
				}
			}
			if !ok || g != w {
				t.Errorf("%s %s = %+v (found %v), want %+v; rows %+v", session, name, g, ok, w, got)
			}
		}
		if n := resp.GetUnmatchedResults(); n != 0 {
			t.Errorf("%s: %d results matched no call", session, n)
		}
		if resp.GetSummary().GetReplies() == 0 || resp.GetSummary().GetInputTokens() == 0 {
			t.Errorf("%s: summary %v holds no replies or tokens", session, resp.GetSummary())
		}
	}
}
