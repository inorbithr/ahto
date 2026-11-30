package agent

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Live tests talk to real agents. Each runs only when its variable is set:
//
//	AHTO_AGENT_LIVE_OLLAMA=http://127.0.0.1:11434/v1   (AHTO_AGENT_LIVE_OLLAMA_MODEL, default qwen2.5:0.5b)
//	AHTO_AGENT_LIVE_CLI=claude,codex                    (the signed-in CLIs on PATH)
//	AHTO_AGENT_LIVE_CLI=claude and ANTHROPIC_API_KEY    (claude in API key mode, through the credential proxy)
//	AHTO_AGENT_LIVE_CLI=codex and OPENAI_API_KEY        (codex in API key mode, through the credential proxy)
//
// They check the plumbing (a ready check, a streamed answer, usage, a tool call through
// MCP), not how good a model is.

func TestLiveOllama(t *testing.T) {
	base := os.Getenv("AHTO_AGENT_LIVE_OLLAMA")
	if base == "" {
		t.Skip("set AHTO_AGENT_LIVE_OLLAMA to an Ollama /v1 URL")
	}
	model := os.Getenv("AHTO_AGENT_LIVE_OLLAMA_MODEL")
	if model == "" {
		model = "qwen2.5:0.5b"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cfg := Config{Enabled: true, Auth: AuthNone, Model: model, BaseURL: base, Timeout: 4 * time.Minute}

	if s := newChat(Ollama, Config{Enabled: true, Auth: AuthNone, Model: "ahto-no-such-model", BaseURL: base}, nil, true, nil, "").Check(ctx); s.Ready {
		t.Errorf("a missing model is ready: %+v", s)
	}
	a := newChat(Ollama, cfg, nil, true, nil, "live")
	if s := a.Check(ctx); !s.Ready {
		t.Fatalf("not ready: %s", s.Reason)
	}
	ch, err := a.Run(ctx, Task{Prompt: "Reply with the single word pong."})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Collect(ctx, ch)
	if err != nil || strings.TrimSpace(r.Text) == "" || r.Usage.OutputTokens == 0 {
		t.Fatalf("plain run %q %+v %v", r.Text, r.Usage, err)
	}
	t.Logf("plain: %q, usage %+v, kinds %s", r.Text, r.Usage, kinds(r.Events))

	tools := newChat(Ollama, cfg, map[string]MCPServer{"calc": {URL: calcServer(t)}}, true, nil, "live")
	ch, err = tools.Run(ctx, Task{
		Prompt:   "Use the calc__add tool to add 19 and 23, then say the result.",
		System:   "You must call a tool when one fits.",
		MaxTurns: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err = Collect(ctx, ch)
	if err != nil {
		t.Fatalf("tool run: %v", err)
	}
	called := false
	for _, e := range r.Events {
		if e.Kind == EventToolResult && e.Tool != nil && !e.Tool.IsError && strings.Contains(e.Tool.Output, "42") {
			called = true
		}
	}
	t.Logf("tools: %q, usage %+v, kinds %s", r.Text, r.Usage, kinds(r.Events))
	if !called {
		t.Errorf("the model did not call calc__add with a good result")
	}
}

func TestLiveCLI(t *testing.T) {
	names := os.Getenv("AHTO_AGENT_LIVE_CLI")
	if names == "" {
		t.Skip("set AHTO_AGENT_LIVE_CLI to claude,codex")
	}
	for _, n := range strings.Split(names, ",") {
		t.Run(n, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			var s Settings
			s.Enabled = true
			s.SetDefaults()
			c := s.Get(n)
			if c == nil || !cliAgent(n) {
				t.Fatalf("%s is not a CLI agent", n)
			}
			c.Enabled = true
			r := NewRegistry(s, Options{Version: "live"})
			a, err := r.Get(n)
			if err != nil {
				t.Fatal(err)
			}
			if st := a.Check(ctx); !st.Ready {
				t.Fatalf("not ready: %s", st.Reason)
			}
			ch, err := a.Run(ctx, Task{Prompt: "Reply with the single word pong.", Dir: t.TempDir(), MaxTurns: 1})
			if err != nil {
				t.Fatal(err)
			}
			res, err := Collect(ctx, ch)
			if err != nil || !strings.Contains(strings.ToLower(res.Text), "pong") {
				t.Fatalf("run %q %v", res.Text, err)
			}
			t.Logf("%s: %q, usage %+v, kinds %s", n, res.Text, res.Usage, kinds(res.Events))
		})
	}
}

// TestLiveAPIKey runs the real claude and codex CLIs in API key mode. The CLI holds only
// the run's token, so an answer proves the run's credential proxy added the real key.
func TestLiveAPIKey(t *testing.T) {
	var s Settings
	s.SetDefaults()
	for _, c := range []struct {
		name, keyVar string
		cfg          Config
		start        func(Config) Agent
		env          func(Agent) []string
	}{
		{Claude, "ANTHROPIC_API_KEY", s.Claude,
			func(c Config) Agent { return newClaude(c, nil, true) },
			func(a Agent) []string { return a.(*claudeAgent).env(keyRoute{url: "http://127.0.0.1:1", token: "t"}) }},
		{Codex, "OPENAI_API_KEY", s.Codex,
			func(c Config) Agent { return newCodex(c, nil, true) },
			func(a Agent) []string { return a.(*codexAgent).env(keyRoute{url: "http://127.0.0.1:1", token: "t"}) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			key := os.Getenv(c.keyVar)
			if !slices.Contains(strings.Split(os.Getenv("AHTO_AGENT_LIVE_CLI"), ","), c.name) || key == "" {
				t.Skipf("set AHTO_AGENT_LIVE_CLI=%s and %s", c.name, c.keyVar)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			cfg := c.cfg
			cfg.Enabled, cfg.Auth, cfg.APIKey = true, AuthAPIKey, key
			a := c.start(cfg)
			for _, kv := range c.env(a) {
				if strings.Contains(kv, key) {
					t.Fatal("the CLI would get the real key")
				}
			}
			ch, err := a.Run(ctx, Task{Prompt: "Reply with the single word pong.", Dir: t.TempDir(), MaxTurns: 1})
			if err != nil {
				t.Fatal(err)
			}
			res, err := Collect(ctx, ch)
			if err != nil || !strings.Contains(strings.ToLower(res.Text), "pong") {
				t.Fatalf("run %q %v", res.Text, err)
			}
			t.Logf("%s api key: %q, usage %+v", c.name, res.Text, res.Usage)
		})
	}
}
