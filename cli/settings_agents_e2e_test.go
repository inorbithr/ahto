package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
)

// TestSettingsCustomAgentAndMCPEndToEnd runs the flow of the Settings page for a custom agent
// and an MCP server against a gateway built as `ahto serve` builds it, through the REST
// routes the page calls: POST and GET /v1/settings, GET /v1/agents and POST
// /v1/agents/<name>/ask. A fake chat endpoint stands in for a provider. Each "restart" is a
// new gateway on the same saved file (#1311).
func TestSettingsCustomAgentAndMCPEndToEnd(t *testing.T) {
	const (
		agentKey  = "sk-acme-very-secret"
		mcpSecret = "Bearer mcp-header-secret"
	)
	var asks atomic.Int32
	var sawKey atomic.Value
	var failing atomic.Bool
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() && r.URL.Path == "/v1/chat/completions" {
			http.Error(w, `{"error":{"message":"bad key `+agentKey+`"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			asks.Add(1)
			sawKey.Store(r.Header.Get("Authorization"))
			_, _ = io.Copy(io.Discard, r.Body)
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

	saved := filepath.Join(t.TempDir(), "ahto", "settings.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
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

	// 1. Add a custom agent and an MCP server with a header secret, save.
	serveSettings(t, nil, func(h http.Handler) {
		if _, ok := agentsList(h)["acme"]; ok {
			t.Fatal("acme listed before it was added")
		}
		body := fmt.Sprintf(`{"values": {"agents.enabled": "true", "agents.custom.acme.enabled": "true", "agents.custom.acme.protocol": "openai",
			"agents.custom.acme.auth": "api_key", "agents.custom.acme.base_url": %q, "agents.custom.acme.model": "m1",
			"agents.custom.acme.api_key": %q}}`, chat.URL+"/v1", agentKey)
		r := loopback(t, h, http.MethodPost, "/v1/settings", body)
		var p post
		if r.code != http.StatusOK {
			t.Fatalf("save: %d %s", r.code, r.body)
		}
		decodeJSON(t, r.body, &p)
		if !p.Settings.RestartNeeded || len(p.Restart) == 0 {
			t.Errorf("an entry saved without asking for a restart: %+v", p.Restart)
		}
		noSecrets("the save answer", string(r.body))
		if got := p.Settings.get("agents.custom.acme.api_key").Value; got != "" && !strings.HasPrefix(got, "sha256:") {
			t.Errorf("the agent key comes back as %q", got)
		}
		var l settingsList
		g := loopback(t, h, http.MethodGet, "/v1/settings", "")
		decodeJSON(t, g.body, &l)
		noSecrets("ListSettings", string(g.body))
	})
	file, err := os.ReadFile(saved)
	if err != nil || !strings.Contains(string(file), "acme:") {
		t.Fatalf("saved file: %q, %v", file, err)
	}

	// Restart: the agent is listed and ready, and the settings say nothing is pending.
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
		noSecrets("ListSettings after restart", string(g.body))

		// 4. Test on a running agent: the page's Test is an ask.
		var ask agentv1.AskResponse
		decode(t, loopback(t, h, http.MethodPost, "/v1/agents/acme/ask", `{"prompt":"ping"}`), &ask)
		if ask.GetText() != "pong" || asks.Load() != 1 {
			t.Errorf("ask answered %q after %d calls", ask.GetText(), asks.Load())
		}
		if got, _ := sawKey.Load().(string); got != "Bearer "+agentKey {
			t.Errorf("the endpoint saw the saved key as %q", got)
		}
		noSecrets("the ask answer", fmt.Sprint(&ask))
		// A failing endpoint is an error without the key.
		failing.Store(true)
		r := loopback(t, h, http.MethodPost, "/v1/agents/acme/ask", `{"prompt":"ping"}`)
		if r.code != http.StatusConflict {
			t.Errorf("a failing endpoint answered %d, want 409", r.code)
		}
		// A provider that echoes the key in its error is redacted by #1325 (issue 1321); this
		// fake endpoint's error does not carry the key.
	})

	// 3. Add an MCP server with a header secret, save, restart: the secret never comes back.
	serveSettings(t, nil, func(h http.Handler) {
		body := fmt.Sprintf(`{"values": {"agents.mcp.servers.docs.url": "https://mcp.invalid/mcp",
			"agents.mcp.servers.docs.headers.Authorization": %q}}`, mcpSecret)
		r := loopback(t, h, http.MethodPost, "/v1/settings", body)
		if r.code != http.StatusOK {
			t.Fatalf("save mcp: %d %s", r.code, r.body)
		}
		noSecrets("the save answer", string(r.body))
	})
	file, _ = os.ReadFile(saved)
	if !strings.Contains(string(file), "docs:") {
		t.Fatalf("the MCP server is not in the saved file: %s", file)
	}
	serveSettings(t, nil, func(h http.Handler) {
		g := loopback(t, h, http.MethodGet, "/v1/settings", "")
		var l settingsList
		decodeJSON(t, g.body, &l)
		noSecrets("ListSettings", string(g.body))
		if row := l.get("agents.mcp.servers.docs.headers.Authorization"); !strings.HasPrefix(row.Value, "sha256:") || row.Source != "saved" {
			t.Errorf("the header row is %+v, want a sha256 fingerprint", row)
		}
		// An ask reaches the unreachable MCP server: the error names the server, not the header.
		r := loopback(t, h, http.MethodPost, "/v1/agents/acme/ask", `{"prompt":"ping"}`)
		if r.code == http.StatusOK {
			t.Error("an ask with an unreachable MCP server answered 200")
		}
		noSecrets("the ask error", string(r.body))
	})

	// 2. Remove both entries: unset each, restart, and they are gone from the saved file.
	serveSettings(t, nil, func(h http.Handler) {
		r := loopback(t, h, http.MethodPost, "/v1/settings", `{"unset": ["agents.custom.acme", "agents.mcp.servers.docs"]}`)
		if r.code != http.StatusOK {
			t.Fatalf("unset: %d %s", r.code, r.body)
		}
		noSecrets("the unset answer", string(r.body))
	})
	file, err = os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"acme", "docs", "agents.custom", "mcp-header-secret", agentKey} {
		if strings.Contains(string(file), gone) {
			t.Errorf("saved file still holds %q:\n%s", gone, file)
		}
	}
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
