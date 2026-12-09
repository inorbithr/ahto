package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
)

// TestSettingsCustomAgentAndMCPEndToEnd runs the flow of the Settings page for a custom agent
// and an MCP server against a gateway built as `ahto serve` builds it, through the REST
// routes the page calls: POST and GET /v1/settings, GET /v1/agents and POST
// /v1/agents/<name>/ask. A fake chat endpoint and a fake MCP server stand in for the
// provider and the tool server; each wants the saved secret. Each "restart" is a new gateway
// on the same saved file (#1311). It proves: only the saved fields wait for a restart, the
// agent is not listed before it, an ask after it reaches both stubs with the saved key and
// header, a failing ask is a 409, an unset leaves the saved file empty and the next restart
// lists neither, and no secret is in the file after the unset, an answer, an error or a log.
func TestSettingsCustomAgentAndMCPEndToEnd(t *testing.T) {
	const (
		agentKey  = "sk-acme-very-secret"
		mcpSecret = "Bearer mcp-header-secret"
	)
	var (
		mu       sync.Mutex
		keys     []string
		headers  []string
		withTool int
	)
	var asks atomic.Int32
	var failing atomic.Bool
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() && r.URL.Path == "/v1/chat/completions" {
			http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			asks.Add(1)
			var req struct {
				Tools []json.RawMessage `json:"tools"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			keys = append(keys, r.Header.Get("Authorization"))
			withTool = len(req.Tools)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"pong\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":1}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(chat.Close)
	srv := mcp.NewServer(&mcp.Implementation{Name: "docs", Version: "1"}, nil)
	type in struct{}
	mcp.AddTool(srv, &mcp.Tool{Name: "ping", Description: "Answers pong."},
		func(context.Context, *mcp.CallToolRequest, in) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	docs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != mcpSecret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(docs.Close)

	saved := filepath.Join(t.TempDir(), "ahto", "settings.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	t.Setenv(EnvPrefix+"AGENTS_ENABLED", "true")
	var logs strings.Builder
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	log.Logger = zerolog.New(&logs)

	type post struct {
		Settings settingsList `json:"settings"`
		Restart  []string     `json:"restart"`
	}
	agentsList := func(h http.Handler) map[string]*agentv1.Agent {
		var l agentv1.ListAgentsResponse
		decode(t, loopback(t, h, http.MethodGet, "/v1/agents", ""), &l)
		m := map[string]*agentv1.Agent{}
		for _, a := range l.GetAgents() {
			m[a.GetName()] = a
		}
		return m
	}
	noSecrets := func(where, text string) {
		t.Helper()
		for _, s := range []string{agentKey, mcpSecret, "mcp-header-secret"} {
			if strings.Contains(text, s) {
				t.Errorf("%s shows a secret: %q", where, s)
			}
		}
	}

	// 1. Add a custom agent and an MCP server with a header secret, one field a row, save.
	serveSettings(t, nil, func(h http.Handler) {
		if _, ok := agentsList(h)["acme"]; ok {
			t.Fatal("acme listed before it was added")
		}
		body, _ := json.Marshal(map[string]any{"values": map[string]string{
			"agents.custom.acme.enabled": "true", "agents.custom.acme.protocol": "openai", "agents.custom.acme.base_url": chat.URL + "/v1",
			"agents.custom.acme.model": "m1", "agents.custom.acme.api_key": agentKey,
			"agents.mcp.servers.docs.url": docs.URL, "agents.mcp.servers.docs.headers.Authorization": mcpSecret,
		}})
		r := loopback(t, h, http.MethodPost, "/v1/settings", string(body))
		if r.code != http.StatusOK {
			t.Fatalf("save: %d %s", r.code, r.body)
		}
		var p post
		decodeJSON(t, r.body, &p)
		if !p.Settings.RestartNeeded || len(p.Restart) != 7 {
			t.Errorf("restart_needed %v, restart %v, want the 7 saved keys", p.Settings.RestartNeeded, p.Restart)
		}
		noSecrets("the save answer", string(r.body))
		// Only what was saved waits: not the defaults the new agent gets (ask_model, timeout, ...).
		n := 0
		for _, row := range p.Settings.Settings {
			if strings.HasPrefix(row.Key, "agents.custom.acme.") && row.Pending {
				n++
			}
		}
		if n != 5 {
			t.Errorf("%d rows of the new agent wait for a restart, want the 5 saved", n)
		}
		if got := p.Settings.get("agents.custom.acme.api_key").NextValue; !strings.HasPrefix(got, "sha256:") {
			t.Errorf("the agent key comes back as %q", got)
		}
		if got := p.Settings.get("agents.mcp.servers.docs.headers.Authorization").NextValue; !strings.HasPrefix(got, "sha256:") {
			t.Errorf("the header comes back as %q", got)
		}
		// Not running yet: the agent list does not have it.
		if _, ok := agentsList(h)["acme"]; ok {
			t.Error("the agent is listed before a restart")
		}
		// Test on the MCP card (#1329) opens the server as saved, before any restart and with no
		// chat agent running: the tool, then an error for a wrong saved header, the secret in neither.
		testMCP := func(name string) *agentv1.TestMCPServerResponse {
			var tr agentv1.TestMCPServerResponse
			r := loopback(t, h, http.MethodPost, "/v1/agents/mcp-servers/"+name+"/test", `{}`)
			noSecrets("TestMCPServer", string(r.body))
			decode(t, r, &tr)
			return &tr
		}
		if tr := testMCP("docs"); !tr.GetOk() || tr.GetToolCount() != 1 || len(tr.GetTools()) != 1 || tr.GetTools()[0] != "ping" {
			t.Errorf("Test of the saved server before a restart: %v", tr)
		}
		if r := loopback(t, h, http.MethodPost, "/v1/settings", `{"values":{"agents.mcp.servers.docs.headers.Authorization":"Bearer not-the-header"}}`); r.code != http.StatusOK {
			t.Fatalf("change the header: %d %s", r.code, r.body)
		}
		if tr := testMCP("docs"); tr.GetOk() || tr.GetError() == "" || strings.Contains(tr.GetError(), "not-the-header") {
			t.Errorf("Test with a wrong saved header: %v", tr)
		}
		restore, _ := json.Marshal(map[string]any{"values": map[string]string{"agents.mcp.servers.docs.headers.Authorization": mcpSecret}})
		if r := loopback(t, h, http.MethodPost, "/v1/settings", string(restore)); r.code != http.StatusOK {
			t.Fatalf("restore the header: %d %s", r.code, r.body)
		}
		if loopback(t, h, http.MethodPost, "/v1/agents/mcp-servers/nope/test", `{}`).code != http.StatusNotFound {
			t.Error("Test of a name the settings do not hold is not a 404")
		}
		mu.Lock()
		headers = nil // the check after the restart is of what an ask sends
		mu.Unlock()
		g := loopback(t, h, http.MethodGet, "/v1/settings", "")
		noSecrets("ListSettings", string(g.body))
	})
	file, err := os.ReadFile(saved)
	if err != nil || !strings.Contains(string(file), "acme:") || !strings.Contains(string(file), "docs:") {
		t.Fatalf("saved file: %q, %v", file, err)
	}

	// 2. Restart: listed and ready, nothing waits, Test (an ask) reaches both stubs with the saved
	// key and header, the chat request carries the MCP tool, and a failing endpoint is a 409.
	serveSettings(t, nil, func(h http.Handler) {
		a, ok := agentsList(h)["acme"]
		if !ok || !a.GetReady() || !a.GetEnabled() || a.GetKind() != "custom" || a.GetModel() != "m1" {
			t.Fatalf("after restart acme is %v", a)
		}
		var l settingsList
		g := loopback(t, h, http.MethodGet, "/v1/settings", "")
		decodeJSON(t, g.body, &l)
		if l.RestartNeeded || l.get("agents.custom.acme.model").Source != "saved" {
			t.Errorf("after restart: restart_needed %v, model %+v", l.RestartNeeded, l.get("agents.custom.acme.model"))
		}
		for _, row := range l.Settings {
			if row.Pending {
				t.Errorf("row %s waits for a restart after one", row.Key)
			}
		}
		noSecrets("ListSettings after restart", string(g.body))
		row := l.get("agents.mcp.servers.docs.headers.Authorization")
		if !strings.HasPrefix(row.Value, "sha256:") || row.Source != "saved" {
			t.Errorf("the header row is %+v, want a sha256 fingerprint", row)
		}

		var ask agentv1.AskResponse
		decode(t, loopback(t, h, http.MethodPost, "/v1/agents/acme/ask", `{"prompt":"ping","max_turns":1}`), &ask)
		if ask.GetText() != "pong" || asks.Load() != 1 {
			t.Errorf("ask answered %q after %d calls", ask.GetText(), asks.Load())
		}
		noSecrets("the ask answer", fmt.Sprint(&ask))
		mu.Lock()
		if len(keys) == 0 || slices.ContainsFunc(keys, func(k string) bool { return k != "Bearer "+agentKey }) {
			t.Errorf("the chat stub saw keys %q, want only the saved one", keys)
		}
		if len(headers) == 0 || slices.ContainsFunc(headers, func(h string) bool { return h != mcpSecret }) || withTool != 1 {
			t.Errorf("the MCP stub saw headers %q, chat request had %d tools", headers, withTool)
		}
		mu.Unlock()

		// A failing endpoint is an error without the key. A provider that echoes the key in its
		// error is redacted by #1325 (issue 1321); this stub's error does not carry the key.
		failing.Store(true)
		r := loopback(t, h, http.MethodPost, "/v1/agents/acme/ask", `{"prompt":"ping"}`)
		if r.code != http.StatusConflict {
			t.Errorf("a failing endpoint answered %d, want 409", r.code)
		}
		noSecrets("the ask error", string(r.body))
	})

	// 3. Remove both entries: unset each, and the saved file is empty.
	serveSettings(t, nil, func(h http.Handler) {
		r := loopback(t, h, http.MethodPost, "/v1/settings", `{"unset": ["agents.custom.acme", "agents.mcp.servers.docs"]}`)
		if r.code != http.StatusOK {
			t.Fatalf("unset: %d %s", r.code, r.body)
		}
		noSecrets("the unset answer", string(r.body))
		var p post
		decodeJSON(t, r.body, &p)
		for _, row := range p.Settings.Settings {
			if strings.HasPrefix(row.Key, "agents.custom.acme") || strings.HasPrefix(row.Key, "agents.mcp.servers.docs") {
				t.Errorf("%s is listed after the unset", row.Key)
			}
		}
		if code := loopback(t, h, http.MethodPost, "/v1/settings", `{"unset": ["agents.custom.acme"]}`).code; code != http.StatusBadRequest {
			t.Errorf("unsetting an entry twice answered %d", code)
		}
	})
	if data := readFile(t, saved); data != "" {
		t.Errorf("saved file after the last entry went: %s", data)
	}

	// 4. The next restart lists neither.
	serveSettings(t, nil, func(h http.Handler) {
		if _, ok := agentsList(h)["acme"]; ok {
			t.Error("acme still listed after remove and restart")
		}
		var l settingsList
		decodeJSON(t, loopback(t, h, http.MethodGet, "/v1/settings", "").body, &l)
		for _, row := range l.Settings {
			if strings.HasPrefix(row.Key, "agents.custom.acme") || strings.HasPrefix(row.Key, "agents.mcp.servers.docs") {
				t.Errorf("row %s survived the remove", row.Key)
			}
		}
	})

	// Nothing the run logged holds a secret.
	noSecrets("the logs", logs.String())
}

func decodeJSON(t *testing.T, body []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(body, out); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
}
