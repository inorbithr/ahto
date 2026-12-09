package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/testwait"
)

func parseLines(p parser, lines ...string) []Event {
	var out []Event
	for _, l := range lines {
		out = append(out, p.line([]byte(l))...)
	}
	return out
}

func kinds(evs []Event) string {
	var k []string
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

func TestClaudeParser(t *testing.T) {
	p := &claudeParser{names: map[string]string{}}
	evs := parseLines(p,
		`{"type":"system","subtype":"init","model":"m"}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hm"},{"type":"text","text":"Looking."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"a.go"},{"type":"text","text":"b.go"}]}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"denied","is_error":true}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"  "}]}}`,
		`{"type":"result","subtype":"success","result":"Two files.","is_error":false,"num_turns":2,"total_cost_usd":0.01,"usage":{"input_tokens":10,"cache_creation_input_tokens":5,"cache_read_input_tokens":7,"output_tokens":3}}`,
	)
	if got, want := kinds(evs), "text,tool_call,tool_result,tool_result,usage"; got != want {
		t.Fatalf("kinds %s, want %s", got, want)
	}
	if c := evs[1].Tool; c.Name != "Bash" || string(c.Input) != `{"command":"ls"}` {
		t.Errorf("tool call %+v", c)
	}
	if r := evs[2].Tool; r.Name != "Bash" || r.Output != "a.go\nb.go" || r.IsError {
		t.Errorf("tool result %+v", r)
	}
	if r := evs[3].Tool; r.Output != "denied" || !r.IsError {
		t.Errorf("error result %+v", r)
	}
	if u := evs[4].Usage; *u != (Usage{InputTokens: 15, OutputTokens: 3, CachedTokens: 7, CostUSD: 0.01, Turns: 2}) {
		t.Errorf("usage %+v", u)
	}
	if text, err := p.result(); text != "Two files." || err != nil {
		t.Errorf("result %q %v", text, err)
	}

	p = &claudeParser{names: map[string]string{}}
	parseLines(p, `{"type":"result","subtype":"error_max_turns","is_error":true,"result":"Reached max turns"}`)
	if _, err := p.result(); err == nil || !strings.Contains(err.Error(), "Reached max turns") {
		t.Errorf("is_error result: %v", err)
	}
	if _, err := (&claudeParser{}).result(); !errors.Is(err, errNoResult) {
		t.Errorf("no result: %v", err)
	}
}

func TestCodexParser(t *testing.T) {
	p := &codexParser{}
	evs := parseLines(p,
		`{"type":"thread.started","thread_id":"x"}`,
		`{"type":"turn.started"}`,
		`{"type":"item.completed","item":{"id":"i0","type":"error","message":"a warning"}}`,
		`{"type":"item.started","item":{"id":"i1","type":"command_execution","command":"ls","status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"ls","aggregated_output":"a.go\n","exit_code":0,"status":"completed"}}`,
		`{"type":"item.started","item":{"id":"i2","type":"mcp_tool_call","server":"ahto","tool":"search","arguments":{"q":"x"},"status":"in_progress"}}`,
		`{"type":"item.completed","item":{"id":"i2","type":"mcp_tool_call","server":"ahto","tool":"search","result":{"content":[]},"error":null,"status":"completed"}}`,
		`{"type":"item.completed","item":{"id":"i3","type":"command_execution","command":"false","aggregated_output":"","exit_code":1,"status":"failed"}}`,
		`{"type":"item.completed","item":{"id":"i4","type":"agent_message","text":"One file."}}`,
		`{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":40,"output_tokens":9}}`,
	)
	if got, want := kinds(evs), "tool_call,tool_result,tool_call,tool_result,tool_result,text,usage"; got != want {
		t.Fatalf("kinds %s, want %s", got, want)
	}
	if c := evs[0].Tool; c.Name != "shell" || string(c.Input) != `{"command":"ls"}` {
		t.Errorf("shell call %+v", c)
	}
	if r := evs[1].Tool; r.Output != "a.go\n" || r.IsError {
		t.Errorf("shell result %+v", r)
	}
	if c := evs[2].Tool; c.Name != "ahto__search" || string(c.Input) != `{"q":"x"}` {
		t.Errorf("mcp call %+v", c)
	}
	if r := evs[3].Tool; r.IsError || r.Output != `{"content":[]}` {
		t.Errorf("mcp result %+v", r)
	}
	if !evs[4].Tool.IsError {
		t.Error("a failed command is not an error")
	}
	if u := evs[6].Usage; *u != (Usage{InputTokens: 100, CachedTokens: 40, OutputTokens: 9, Turns: 1}) {
		t.Errorf("usage %+v", u)
	}
	if text, err := p.result(); text != "One file." || err != nil {
		t.Errorf("result %q %v", text, err)
	}

	p = &codexParser{}
	parseLines(p, `{"type":"turn.started"}`, `{"type":"turn.failed","error":{"message":"usage limit"}}`)
	if _, err := p.result(); err == nil || err.Error() != "codex: usage limit" {
		t.Errorf("turn.failed: %v", err)
	}
	if _, err := (&codexParser{}).result(); !errors.Is(err, errNoResult) {
		t.Errorf("no turn: %v", err)
	}
}

func envOf(env []string, k string) (string, bool) {
	for _, kv := range env {
		if n, v, _ := strings.Cut(kv, "="); n == k {
			return v, true
		}
	}
	return "", false
}

func TestClaudeArgsAndEnv(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "from-shell")
	t.Setenv(RunEnv, "0")
	mcp := map[string]MCPServer{"ahto": {Command: []string{"ahto", "mcp"}, Env: map[string]string{"A": "1"}}, "web": {URL: "https://example.test/mcp"}}
	a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: "m1"}, mcp, true)
	args := a.args(Task{Model: "m2", System: "be brief"}, false)
	for _, want := range [][]string{{"--permission-mode", "dontAsk"}, {"--model", "m2"}, {"--append-system-prompt", "be brief"}} {
		if i := slices.Index(args, want[0]); i < 0 || args[i+1] != want[1] {
			t.Errorf("args %v: want %v", args, want)
		}
	}
	if slices.Contains(args, "--bare") {
		t.Error("--bare with a subscription")
	}
	for _, f := range []string{"--max-turns", "--max-budget-usd", "--tools", "--allowedTools", "--disallowedTools", "--setting-sources"} {
		if slices.Contains(args, f) {
			t.Errorf("%s without asking: %v", f, args)
		}
	}
	shaped := a.args(Task{MaxTurns: 25, BudgetUSD: 0.35, Tools: []string{}, Allow: []string{"Bash(git log:*)", "Read"},
		Deny: []string{"mcp__ahto__task_add_task"}, Isolated: true, Sandboxed: true}, false)
	for _, want := range [][]string{{"--max-turns", "25"}, {"--max-budget-usd", "0.35"}, {"--tools", ""}, {"--allowedTools", "Bash(git log:*),Read"},
		{"--disallowedTools", "mcp__ahto__task_add_task"}, {"--setting-sources", ""},
		{"--permission-mode", "default"}, {"--settings", sandboxSettings}} {
		if i := slices.Index(shaped, want[0]); i < 0 || shaped[i+1] != want[1] {
			t.Errorf("shaped args %v: want %v", shaped, want)
		}
	}
	var cfg struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(args[slices.Index(args, "--mcp-config")+1]), &cfg); err != nil {
		t.Fatal(err)
	}
	if s := cfg.MCPServers["ahto"]; s["command"] != "ahto" || s["args"].([]any)[0] != "mcp" {
		t.Errorf("stdio server %v", s)
	}
	if s := cfg.MCPServers["web"]; s["type"] != "http" || s["url"] != "https://example.test/mcp" {
		t.Errorf("http server %v", s)
	}
	env := a.env(keyRoute{})
	if _, ok := envOf(env, "ANTHROPIC_API_KEY"); ok {
		t.Error("the shell's API key reaches a subscription run")
	}
	if v, _ := envOf(env, RunEnv); v != "1" {
		t.Errorf("%s=%q", RunEnv, v)
	}

	a = newClaude(Config{Auth: AuthAPIKey, APIKey: "k", Sandbox: SandboxWorkspaceWrite}, nil, true)
	args = a.args(Task{}, false)
	if !slices.Contains(args, "--bare") || args[slices.Index(args, "--permission-mode")+1] != "acceptEdits" || slices.Contains(args, "--mcp-config") {
		t.Errorf("api key args %v", args)
	}
	// In a sandbox the VM is the boundary: every tool, and no MCP servers of the host.
	a = newClaude(Config{Auth: AuthAPIKey, APIKey: "k"}, mcp, true)
	args = a.args(Task{}, true)
	if !slices.Contains(args, "--bare") || slices.Contains(args, "--mcp-config") || args[slices.Index(args, "--permission-mode")+1] != "bypassPermissions" {
		t.Errorf("sandbox args %v", args)
	}
	// The repository's own settings, with their hooks, are not read in a sandbox; here
	// the user's folder is theirs, so every source loads.
	if i := slices.Index(args, "--setting-sources"); i < 0 || args[i+1] != "user" {
		t.Errorf("sandbox args read the repository's settings: %v", args)
	}
	if slices.Contains(a.args(Task{}, false), "--setting-sources") {
		t.Error("a run here limits the setting sources")
	}
	// In a sandbox the turn limit holds, the CLI's own sandbox stays off (the VM is the
	// boundary) and Isolated loads no settings at all, with one --setting-sources.
	args = a.args(Task{MaxTurns: 3, Isolated: true, Sandboxed: true}, true)
	if i := slices.Index(args, "--max-turns"); i < 0 || args[i+1] != "3" {
		t.Errorf("sandbox args lack the turn limit: %v", args)
	}
	if args[slices.Index(args, "--permission-mode")+1] != "bypassPermissions" || slices.Contains(args, "--settings") {
		t.Errorf("sandbox args turn on the CLI's sandbox: %v", args)
	}
	if i := slices.Index(args, "--setting-sources"); i < 0 || args[i+1] != "" || slices.Contains(args[i+1:], "--setting-sources") {
		t.Errorf("isolated sandbox args %v", args)
	}
	// Nor are the repository's MCP servers (.mcp.json) started: --strict-mcp-config with
	// no --mcp-config means none, in either auth mode (RFC 0030).
	for _, auth := range []string{AuthAPIKey, AuthSubscription} {
		args := newClaude(Config{Auth: auth, APIKey: "k"}, mcp, true).args(Task{}, true)
		if !slices.Contains(args, "--strict-mcp-config") || slices.Contains(args, "--mcp-config") {
			t.Errorf("%s sandbox args may start the repository's MCP servers: %v", auth, args)
		}
	}
	env = a.env(keyRoute{url: "http://127.0.0.1:1", token: "run-token"})
	if v, _ := envOf(env, "ANTHROPIC_API_KEY"); v != "run-token" {
		t.Errorf("api key env %q", v)
	}
	if v, _ := envOf(env, "ANTHROPIC_BASE_URL"); v != "http://127.0.0.1:1" {
		t.Errorf("base url env %q", v)
	}
}

// TestChildEnvIsAllowList checks that a run gets only the variables it needs: a secret in
// ahto's own environment never reaches a CLI or an MCP server unless it is handed over.
func TestChildEnvIsAllowList(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws")
	t.Setenv("GITHUB_TOKEN", "gh")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "oauth")
	t.Setenv("LC_CTYPE", "UTF-8")
	sub := newClaude(Config{Auth: AuthSubscription}, nil, true).env(keyRoute{})
	key := newClaude(Config{Auth: AuthAPIKey, APIKey: "k"}, nil, true).env(keyRoute{url: "http://127.0.0.1:1", token: "t"})
	codex := newCodex(Config{Auth: AuthSubscription}, nil, true).env(keyRoute{})
	mcp := childEnv(nil, map[string]string{"GITHUB_TOKEN": "given"})
	for name, env := range map[string][]string{"claude": sub, "claude api key": key, "codex": codex, "mcp": mcp} {
		if _, ok := envOf(env, "AWS_SECRET_ACCESS_KEY"); ok {
			t.Errorf("%s: a secret in ahto's environment reached the run", name)
		}
		for _, k := range []string{"PATH", "HOME", "LC_CTYPE"} {
			if _, ok := envOf(env, k); !ok && os.Getenv(k) != "" {
				t.Errorf("%s: %s is missing", name, k)
			}
		}
		if v, _ := envOf(env, RunEnv); v != "1" {
			t.Errorf("%s: %s=%q", name, RunEnv, v)
		}
	}
	if v, _ := envOf(sub, "CLAUDE_CODE_OAUTH_TOKEN"); v != "oauth" {
		t.Errorf("a subscription run lost its sign-in token: %q", v)
	}
	if _, ok := envOf(key, "CLAUDE_CODE_OAUTH_TOKEN"); ok {
		t.Error("an API key run got the subscription token")
	}
	if _, ok := envOf(sub, "GITHUB_TOKEN"); ok {
		t.Error("claude got GITHUB_TOKEN")
	}
	if v, _ := envOf(mcp, "GITHUB_TOKEN"); v != "given" {
		t.Errorf("an MCP server lost the variable its config sets: %q", v)
	}
}

func TestCodexArgsAndEnv(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "from-shell")
	t.Setenv("CODEX_API_KEY", "from-shell")
	t.Setenv("NO_PROXY", "example.test")
	t.Setenv("no_proxy", "")
	mcp := map[string]MCPServer{
		"my srv": {Command: []string{`/bin/a "b"`, "x\ty"}, Env: map[string]string{"K": `v\w`}},
		"web":    {URL: "https://example.test/mcp"},
	}
	a := newCodex(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly}, mcp, true)
	got := strings.Join(a.args(Task{}, ""), " ")
	want := `exec --json --skip-git-repo-check --ephemeral -s read-only` +
		` -c mcp_servers."my srv".command="/bin/a \"b\"" -c mcp_servers."my srv".args=["x\u0009y"]` +
		` -c mcp_servers."my srv".env.K="v\\w" -c mcp_servers.web.url="https://example.test/mcp" -`
	if got != want {
		t.Errorf("args\n got %s\nwant %s", got, want)
	}
	env := a.env(keyRoute{})
	for _, k := range []string{"OPENAI_API_KEY", "CODEX_API_KEY"} {
		if _, ok := envOf(env, k); ok {
			t.Errorf("%s reaches a subscription run", k)
		}
	}
	if v, _ := envOf(env, "NO_PROXY"); v != "example.test" {
		t.Errorf("a subscription run's NO_PROXY changed: %q", v)
	}

	a = newCodex(Config{Auth: AuthAPIKey, APIKey: "real-key", Sandbox: SandboxWorkspaceWrite, Model: "m"}, nil, true)
	got = strings.Join(a.args(Task{}, "http://127.0.0.1:1"), " ")
	want = `exec --json --skip-git-repo-check --ephemeral -s workspace-write -m m -c model_provider="openai" -c openai_base_url="http://127.0.0.1:1/v1" -`
	if got != want {
		t.Errorf("api key args\n got %s\nwant %s", got, want)
	}
	env = a.env(keyRoute{url: "http://127.0.0.1:1", token: "run-token"})
	for _, kv := range env {
		if strings.Contains(kv, "real-key") {
			t.Errorf("the real key is in the environment: %s", kv)
		}
	}
	if v, _ := envOf(env, "CODEX_API_KEY"); v != "run-token" {
		t.Errorf("api key env %q", v)
	}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		if v, _ := envOf(env, k); !strings.HasPrefix(v, "127.0.0.1,") && v != "127.0.0.1" {
			t.Errorf("%s=%q does not start with 127.0.0.1", k, v)
		}
	}
	if v, _ := envOf(env, "NO_PROXY"); v != "127.0.0.1,example.test" {
		t.Errorf("NO_PROXY=%q lost the inherited value", v)
	}
}

// fakeCLI writes a shell script that stands in for a CLI.
func fakeCLI(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	path := filepath.Join(t.TempDir(), "fake")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunFakeCLI(t *testing.T) {
	ctx := context.Background()
	t.Setenv("ANTHROPIC_API_KEY", "from-shell")
	ok := fakeCLI(t, `if [ "$1" = --version ]; then echo "9.9.9 (Fake)"; exit 0; fi
[ "$AHTO_AGENT_RUN" = 1 ] || exit 3
[ -z "$ANTHROPIC_API_KEY" ] || exit 4
p=$(cat)
echo "starting up"
printf '{"type":"assistant","message":{"content":[{"type":"text","text":"in %s"}]}}\n' "$(basename "$PWD")"
printf '{"type":"result","result":"echo: %s","is_error":false,"num_turns":1}\n' "$p"`)

	a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: ok, Timeout: time.Minute}, nil, true)
	if s := a.Check(ctx); !s.Ready || s.Version != "9.9.9 (Fake)" {
		t.Errorf("check %+v", s)
	}
	ch, err := a.Run(ctx, Task{Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Collect(ctx, ch)
	if err != nil || r.Text != "echo: hello" {
		t.Fatalf("run %q %v", r.Text, err)
	}
	if got := kinds(r.Events); got != "text,usage,done" {
		t.Errorf("kinds %s", got)
	}
	if c := r.Events[len(r.Events)-1].ExitCode; c == nil || *c != 0 {
		t.Errorf("done exit code %v, want 0", c)
	}
	if !strings.HasPrefix(r.Events[0].Text, "in ahto-agent-") {
		t.Errorf("not run in its own folder: %q", r.Events[0].Text)
	}

	crash := fakeCLI(t, `echo "not signed in" >&2; exit 1`)
	r, err = Collect(ctx, mustRun(ctx, t, newClaude(Config{Model: ClaudeSonnet, Binary: crash, Sandbox: SandboxReadOnly}, nil, true)))
	if err == nil || !strings.Contains(err.Error(), "exit status 1: not signed in") || r.Text != "" {
		t.Errorf("crash: %q %v", r.Text, err)
	}
	if c := r.Events[len(r.Events)-1].ExitCode; c == nil || *c != 1 {
		t.Errorf("crash exit code %v, want 1", c)
	}

	slow := fakeCLI(t, `sleep 30`)
	start := time.Now()
	_, err = Collect(ctx, mustRun(ctx, t, newCodex(Config{Binary: slow, Sandbox: SandboxReadOnly, Timeout: 300 * time.Millisecond}, nil, true)))
	if err == nil || !strings.Contains(err.Error(), "timed out after 300ms") || !strings.Contains(err.Error(), "agents.codex.timeout") {
		t.Errorf("timeout: %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("timeout took %s: the process group was not killed", d)
	}

	cctx, cancel := context.WithCancel(ctx)
	ch = mustRun(cctx, t, newCodex(Config{Binary: slow, Sandbox: SandboxReadOnly}, nil, true))
	time.AfterFunc(200*time.Millisecond, cancel)
	start = time.Now()
	for range ch {
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("cancel took %s", d)
	}

	if _, err := newClaude(Config{Model: ClaudeSonnet, Binary: ok}, nil, false).Run(ctx, Task{}); !errors.Is(err, ErrDisabled) {
		t.Errorf("disabled: %v", err)
	}
	missing := newClaude(Config{Model: ClaudeSonnet, Binary: filepath.Join(t.TempDir(), "none")}, nil, true)
	if _, err := missing.Run(ctx, Task{}); !errors.Is(err, ErrNotReady) {
		t.Errorf("missing: %v", err)
	}
	if s := missing.Check(ctx); s.Ready || !strings.Contains(s.Reason, "not installed") {
		t.Errorf("missing check %+v", s)
	}
	if s := newClaude(Config{Binary: ok, Auth: AuthAPIKey}, nil, true).Check(ctx); s.Ready {
		t.Errorf("api key without a key is ready: %+v", s)
	}
}

func mustRun(ctx context.Context, t *testing.T, a Agent) <-chan Event {
	t.Helper()
	ch, err := a.Run(ctx, Task{})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestSettings(t *testing.T) {
	var s Settings
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if s.Default != Claude || s.Claude.Binary != "claude" || s.Ollama.Timeout != DefaultTimeout || s.Enabled {
		t.Errorf("defaults %+v", s)
	}
	s.Default = "gpt"
	s.Claude.Auth = AuthNone
	s.Grok.APIKey, s.Grok.Auth = "k", AuthAPIKey
	s.Ollama.APIKey = "k"
	s.Mistral.Binary = "mistral"
	s.Codex.BaseURL = "http://x"
	s.MCP.Servers = map[string]MCPServer{"both": {Command: []string{"a"}, URL: "http://b"}, "ftp": {URL: "ftp://x"}}
	err := s.Validate()
	for _, want := range []string{"agents.default", "agents.claude.auth", "agents.ollama.api_key", "agents.mistral.binary",
		"agents.codex.base_url", "mcp.servers.both", "mcp.servers.ftp.url"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error on %s, got %v", want, err)
		}
	}
	if err != nil && strings.Contains(err.Error(), "agents.grok") {
		t.Errorf("grok with a key is valid: %v", err)
	}
}

func TestSetLive(t *testing.T) {
	var s Settings
	s.SetDefaults()
	for _, k := range LiveKeys() {
		if !s.SetLive(k, "") {
			t.Errorf("live key %s not handled", k)
		}
	}
	s.SetDefaults()
	// YAML gives a bool; a saved string "true" works too.
	if !s.SetLive("agents.enabled", true) || !s.SetLive("agents.grok.enabled", "true") || !s.Enabled || !s.Grok.Enabled {
		t.Errorf("enabled %+v", s)
	}
	if !s.SetLive("agents.default", Ollama) || !s.SetLive("agents.ollama.model", "m2") || s.Default != Ollama || s.Ollama.Model != "m2" {
		t.Errorf("strings %+v", s)
	}
	for _, k := range []string{"log.level", "agents.grok.api_key", "agents.grok.base_url", "agents.gpt.model", "agents.mcp"} {
		if s.SetLive(k, "x") {
			t.Errorf("%s is not live", k)
		}
	}
}

// TestClaudeAPIKeyThroughProxy runs a fake claude in API key mode twice: the CLI's
// environment holds no real key, only the run's token and proxy URL, and the key still
// reaches the upstream because the proxy adds it. Each run gets a new token.
func TestClaudeAPIKeyThroughProxy(t *testing.T) {
	ctx := context.Background()
	gotKey := make(chan string, 1)
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey <- r.Header.Get("X-Api-Key")
		_, _ = io.WriteString(w, "pong")
	}))
	defer up.Close()
	cli := fakeCLI(t, `env | grep -q real-key && exit 4
case "$ANTHROPIC_BASE_URL" in http://127.0.0.1:*) ;; *) exit 5 ;; esac
[ ${#ANTHROPIC_API_KEY} -eq 43 ] || exit 6
curl -sf "$ANTHROPIC_BASE_URL/v1/messages" && exit 9
body=$(curl -sf -H "x-api-key: $ANTHROPIC_API_KEY" "$ANTHROPIC_BASE_URL/v1/messages") || exit 7
printf '{"type":"result","result":"%s %s %s","is_error":false,"num_turns":1}\n' "$ANTHROPIC_BASE_URL" "$body" "$(printf %s "$ANTHROPIC_API_KEY" | tr 'a-zA-Z' 'b-zaB-ZA')"`) // shifted (no rev on every host): the real token is masked in the events
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not on PATH")
	}

	a := newClaude(Config{Auth: AuthAPIKey, APIKey: "real-key", Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
	a.api.Upstream, a.api.Transport = up.URL, up.Client().Transport
	var tokens []string
	for range 2 {
		r, err := Collect(ctx, mustRun(ctx, t, a))
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		f := strings.Fields(r.Text)
		if len(f) != 3 || f[1] != "pong" {
			t.Fatalf("result %q", r.Text)
		}
		if k := <-gotKey; k != "real-key" {
			t.Errorf("the upstream got key %q", k)
		}
		waitClosed(t, f[0])
		tokens = append(tokens, f[2])
	}
	if tokens[0] == tokens[1] {
		t.Error("two runs got the same token")
	}
}

// TestCodexAPIKeyThroughProxy runs a fake codex in API key mode twice: the CLI's
// environment holds no real key, only the run's token, its flags choose the OpenAI
// provider and point it at the run's proxy, and the key still reaches the upstream as a
// bearer token because the proxy adds it. Each run gets a new token.
func TestCodexAPIKeyThroughProxy(t *testing.T) {
	ctx := context.Background()
	gotAuth := make(chan string, 1)
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth <- r.Method + " " + r.URL.Path + " " + r.Header.Get("Authorization")
		_, _ = io.WriteString(w, "pong")
	}))
	defer up.Close()
	cli := fakeCLI(t, `if [ "$1" = --version ]; then echo "codex-cli `+codexMinKey+`"; exit 0; fi
env | grep -q real-key && exit 4
base= provider=
for a in "$@"; do case "$a" in
openai_base_url=*) base=$(echo "${a#openai_base_url=}" | tr -d '"') ;;
'model_provider="openai"') provider=1 ;;
esac; done
case "$base" in http://127.0.0.1:*/v1) ;; *) exit 5 ;; esac
[ -n "$provider" ] || exit 10
[ ${#CODEX_API_KEY} -eq 43 ] || exit 6
case "$NO_PROXY" in 127.0.0.1*) ;; *) exit 8 ;; esac
curl -sf -X POST -H "Authorization: Bearer wrong" "$base/responses" && exit 9
body=$(curl -sf -X POST -H "Authorization: Bearer $CODEX_API_KEY" "$base/responses") || exit 7
printf '{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"%s %s %s"}}\n' "$base" "$body" "$(printf %s "$CODEX_API_KEY" | tr 'a-zA-Z' 'b-zaB-ZA')"
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'`)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not on PATH")
	}

	a := newCodex(Config{Auth: AuthAPIKey, APIKey: "real-key", Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
	a.api.Upstream, a.api.Transport = up.URL, up.Client().Transport
	var tokens []string
	for range 2 {
		r, err := Collect(ctx, mustRun(ctx, t, a))
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		f := strings.Fields(r.Text)
		if len(f) != 3 || f[1] != "pong" {
			t.Fatalf("result %q", r.Text)
		}
		if got := <-gotAuth; got != "POST /v1/responses Bearer real-key" {
			t.Errorf("the upstream got %q", got)
		}
		waitClosed(t, strings.TrimSuffix(f[0], "/v1"))
		tokens = append(tokens, f[2])
	}
	if tokens[0] == tokens[1] {
		t.Error("two runs got the same token")
	}
}

// TestCodexAPIKeyNeedsVersion refuses API key mode with a codex older than codexMinKey,
// or one whose version cannot be read, before the proxy starts or the CLI runs. The
// version is read once per agent. A subscription run does not need the check.
func TestCodexAPIKeyNeedsVersion(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		version string
		ok      bool
	}{
		{"codex-cli 0.166.0", false},
		{"codex-cli 0.9.99", false},
		{"codex-cli dev", false},
		{"", false},
		{"codex-cli " + codexMinKey, true},
		{"codex-cli 0.170.1", true},
		{"codex-cli 1.0.0", true},
	} {
		dir := t.TempDir()
		cli := fakeCLI(t, `if [ "$1" = --version ]; then echo x >> "`+dir+`/probes"; echo "`+c.version+`"; exit 0; fi
touch "`+dir+`/ran"
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'`)
		cfg := Config{Auth: AuthAPIKey, APIKey: "real-key", Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}
		a := newCodex(cfg, nil, true)
		for range 2 {
			ch, err := a.Run(ctx, Task{})
			if c.ok {
				if err != nil {
					t.Fatalf("%q: %v", c.version, err)
				}
				if _, err := Collect(ctx, ch); err != nil {
					t.Fatalf("%q: %v", c.version, err)
				}
				continue
			}
			if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), codexMinKey) {
				t.Fatalf("%q: err %v", c.version, err)
			}
			if strings.Contains(err.Error(), "real-key") {
				t.Fatalf("the error holds the key: %v", err)
			}
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "probes")); string(b) != "x\n" {
			t.Errorf("%q: --version ran %d times, want once", c.version, strings.Count(string(b), "x"))
		}
		if _, err := os.Stat(filepath.Join(dir, "ran")); (err == nil) != c.ok {
			t.Errorf("%q: the CLI ran: %v", c.version, err == nil)
		}
		if s := a.Check(ctx); s.Ready != c.ok {
			t.Errorf("%q: check %+v", c.version, s)
		}
		cfg.Auth = AuthSubscription
		if s := newCodex(cfg, nil, true).Check(ctx); !s.Ready {
			t.Errorf("%q: a subscription check %+v", c.version, s)
		}
	}
}

// TestProxyClosesWhenStartFails starts both drivers in API key mode with a CLI that cannot
// run: the run's credential proxy must not outlive the failed start.
func TestProxyClosesWhenStartFails(t *testing.T) {
	ctx := context.Background()
	bad := fakeCLI(t, "")
	if err := os.WriteFile(bad, []byte("#!/nonexistent/interpreter\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "none")
	before := runtime.NumGoroutine()
	for _, bin := range []string{missing, bad} {
		cfg := Config{Auth: AuthAPIKey, APIKey: "real-key", Sandbox: SandboxReadOnly, Binary: bin}
		for _, a := range []Agent{newClaude(cfg, nil, true), newCodex(cfg, nil, true)} {
			if _, err := a.Run(ctx, Task{}); err == nil {
				t.Fatalf("%s with %s started", a.Info().Name, bin)
			}
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && runtime.NumGoroutine() > before {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Errorf("%d goroutines before, %d after the failed starts: a proxy is still open", before, n)
	}
}

// waitClosed fails the test unless the proxy at url stops answering soon.
func waitClosed(t *testing.T, url string) {
	t.Helper()
	testwait.Eventually(t, "the proxy to stop answering after the run ended", func() bool {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url+"/v1/x", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return true
		}
		_ = resp.Body.Close()
		return false
	})
}

// TestClaudeCostOnlyForAnthropic: the CLI prices tokens as Claude tokens, so a run against
// another base_url keeps no cost.
func TestClaudeCostOnlyForAnthropic(t *testing.T) {
	line := []byte(`{"type":"result","subtype":"success","result":"x","num_turns":1,"total_cost_usd":0.01,"usage":{"input_tokens":1,"output_tokens":1}}`)
	for noCost, want := range map[bool]float64{false: 0.01, true: 0} {
		p := &claudeParser{names: map[string]string{}, noCost: noCost}
		if got := p.line(line)[0].Usage.CostUSD; got != want {
			t.Errorf("noCost %v: cost %v, want %v", noCost, got, want)
		}
	}
	for base, want := range map[string]bool{"": true, "https://api.anthropic.com": true, "https://models.example": false, "http://127.0.0.1:11434": false} {
		if got := newClaude(Config{BaseURL: base}, nil, true).anthropicAPI(); got != want {
			t.Errorf("base %q: anthropicAPI %v, want %v", base, got, want)
		}
	}
}

// ProjectOnly loads the project's settings and nothing of the user's; Isolated still wins.
func TestClaudeProjectOnlySettings(t *testing.T) {
	a := newClaude(Config{Auth: AuthSubscription, Model: "m1"}, nil, true)
	args := a.args(Task{ProjectOnly: true}, false)
	if i := slices.Index(args, "--setting-sources"); i < 0 || args[i+1] != "project" {
		t.Errorf("project only: %v", args)
	}
	args = a.args(Task{ProjectOnly: true, Isolated: true}, false)
	if i := slices.Index(args, "--setting-sources"); i < 0 || args[i+1] != "" || slices.Contains(args[i+1:], "--setting-sources") {
		t.Errorf("isolated wins: %v", args)
	}
}

// The init line's apiKeySource reaches Task.OnInit; other lines do not.
func TestClaudeInitKeySource(t *testing.T) {
	var got []string
	p := &claudeParser{names: map[string]string{}, onInit: func(s string) { got = append(got, s) }}
	p.line([]byte(`{"type":"system","subtype":"init","apiKeySource":"none"}`))
	p.line([]byte(`{"type":"system","subtype":"other","apiKeySource":"x"}`))
	p.line([]byte(`{"type":"system","subtype":"init"}`))
	p.line([]byte(`{"type":"result","result":"x"}`))
	if len(got) != 2 || got[0] != "none" || got[1] != "" {
		t.Errorf("OnInit saw %q", got)
	}
}

// A CLI that prints the run's plain proxy token, on stdout or on stderr, shows the mask
// in the events and the error, never the token (#1321).
func TestCLIProxyTokenMasked(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		script string
		fails  bool
	}{
		"stdout": {`printf '{"type":"result","result":"tok %s","is_error":false,"num_turns":1}\n' "$ANTHROPIC_API_KEY"`, false},
		"stderr": {`echo "bad $ANTHROPIC_API_KEY" >&2; exit 3`, true},
	} {
		t.Run(name, func(t *testing.T) {
			saved := filepath.Join(t.TempDir(), "token")
			cli := fakeCLI(t, `printf %s "$ANTHROPIC_API_KEY" > `+saved+"\n"+tc.script)
			a := newClaude(Config{Auth: AuthAPIKey, APIKey: "real-key", Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
			r, err := Collect(ctx, mustRun(ctx, t, a))
			tok, _ := os.ReadFile(saved)
			if len(tok) == 0 {
				t.Fatal("the CLI saw no token")
			}
			all := r.Text
			if err != nil {
				all += err.Error()
			}
			for _, e := range r.Events {
				all += e.Text
			}
			if strings.Contains(all, string(tok)) || !strings.Contains(all, "[secret]") || (err != nil) != tc.fails {
				t.Errorf("err %v, events %q", err, all)
			}
		})
	}
}

// A claude run gets none of the shell's variables beyond the allow list, and none that
// Task.DropEnv names: what the CLI's Bash tool sees is the CLI's own environment.
func TestClaudeRunEnvDropsCanaryAndDropEnv(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AHTO_TEST_CANARY", "x")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "t")
	seen := filepath.Join(t.TempDir(), "env")
	cli := fakeCLI(t, `env > `+seen+"\n"+`printf '{"type":"result","result":"ok","is_error":false,"num_turns":1}\n'`)
	a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
	if _, err := Collect(ctx, mustRun(ctx, t, a)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(seen)
	if strings.Contains(string(b), "AHTO_TEST_CANARY") {
		t.Error("a variable of the shell reached the CLI")
	}
	if !strings.Contains(string(b), "SSH_AUTH_SOCK=") || !strings.Contains(string(b), "CLAUDE_CODE_OAUTH_TOKEN=") {
		t.Fatal("the control: without DropEnv the sign-in variables are passed")
	}
	ch, err := a.Run(ctx, Task{Prompt: "x", DropEnv: []string{"SSH_AUTH_SOCK", "CLAUDE_CODE_OAUTH_TOKEN"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Collect(ctx, ch); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(seen)
	for _, n := range []string{"AHTO_TEST_CANARY", "SSH_AUTH_SOCK=", "CLAUDE_CODE_OAUTH_TOKEN="} {
		if strings.Contains(string(b), n) {
			t.Errorf("%s reached the CLI", n)
		}
	}
	if !strings.Contains(string(b), "PATH=") || !strings.Contains(string(b), "HOME=") {
		t.Error("PATH or HOME is missing")
	}
}

// TestClaudeArgsHostileSystem: a system prompt a remote caller sends, even one that reads as
// flags, is the one argument after --append-system-prompt and adds no flag of its own; the
// prompt itself goes on stdin, never on the command line.
func TestClaudeArgsHostileSystem(t *testing.T) {
	a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: "m1"}, nil, true)
	hostile := "--dangerously-skip-permissions --permission-mode bypassPermissions"
	plain := a.args(Task{System: "x"}, false)
	args := a.args(Task{System: hostile, Prompt: "--settings /etc/passwd"}, false)
	i := slices.Index(args, "--append-system-prompt")
	if i < 0 || args[i+1] != hostile || len(args) != len(plain) {
		t.Errorf("args %v", args)
	}
	for j, x := range args {
		if j != i+1 && (x == hostile || strings.Contains(x, "/etc/passwd")) {
			t.Errorf("the hostile text is a second argument: %v", args)
		}
	}
}
