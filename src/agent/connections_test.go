package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/config"
)

// fakeUpstream is a TLS API that answers "pong" and keeps what each request asked for:
// its method, path and key header.
type fakeUpstream struct {
	*httptest.Server
	mu  sync.Mutex
	got []string
}

func newUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	u := &fakeUpstream{}
	u.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-Api-Key")
		if key == "" {
			key = r.Header.Get("Authorization")
		}
		u.mu.Lock()
		u.got = append(u.got, r.Method+" "+r.URL.Path+" "+key)
		u.mu.Unlock()
		_, _ = io.WriteString(w, "pong")
	}))
	t.Cleanup(u.Close)
	return u
}

func (u *fakeUpstream) last() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.got) == 0 {
		return ""
	}
	return u.got[len(u.got)-1]
}

// fakeClaude is a claude CLI that checks it has no real key, calls the messages API
// through the run's proxy with the run's token, and answers its arguments and the body.
func fakeClaude(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not on PATH")
	}
	return fakeCLI(t, `if [ "$1" = --version ]; then echo "9.9.9 (Claude Code)"; exit 0; fi
env | grep -q real-key && exit 4
case "$ANTHROPIC_BASE_URL" in http://127.0.0.1:*) ;; *) exit 5 ;; esac
body=$(curl -sf -X POST -H "x-api-key: $ANTHROPIC_API_KEY" "$ANTHROPIC_BASE_URL/v1/messages") || exit 7
printf '{"type":"result","result":"%s %s","is_error":false,"num_turns":1}\n' "$body" "$*"`)
}

// TestBaseURLThroughProxy runs claude and codex in API key mode with a base_url: the
// run's credential proxy sends the CLI's requests to it, path and all, with the real key.
// The claude case is the worked example of RFC 0016: base_url is DeepSeek's
// Anthropic-compatible endpoint, here a fake one at the same path.
func TestBaseURLThroughProxy(t *testing.T) {
	ctx := context.Background()
	up := newUpstream(t)

	c := newClaude(Config{Auth: AuthAPIKey, APIKey: "real-key", BaseURL: up.URL + "/anthropic", Model: "deepseek-flash",
		Sandbox: SandboxReadOnly, Binary: fakeClaude(t), Timeout: time.Minute}, nil, true)
	c.api.Transport = up.Client().Transport
	r, err := Collect(ctx, mustRun(ctx, t, c))
	if err != nil || !strings.HasPrefix(r.Text, "pong ") || !strings.Contains(r.Text, "--model deepseek-flash") {
		t.Fatalf("claude run %q %v", r.Text, err)
	}
	if got := up.last(); got != "POST /anthropic/v1/messages real-key" {
		t.Errorf("claude upstream got %q", got)
	}

	cli := fakeCLI(t, `if [ "$1" = --version ]; then echo "codex-cli `+codexMinKey+`"; exit 0; fi
for a in "$@"; do case "$a" in openai_base_url=*) base=$(echo "${a#openai_base_url=}" | tr -d '"') ;; esac; done
body=$(curl -sf -X POST -H "Authorization: Bearer $CODEX_API_KEY" "$base/responses") || exit 7
printf '{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"%s"}}\n' "$body"
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'`)
	x := newCodex(Config{Auth: AuthAPIKey, APIKey: "real-key", BaseURL: up.URL + "/compat", Sandbox: SandboxReadOnly,
		Binary: cli, Timeout: time.Minute}, nil, true)
	x.api.Transport = up.Client().Transport
	if r, err := Collect(ctx, mustRun(ctx, t, x)); err != nil || r.Text != "pong" {
		t.Fatalf("codex run %q %v", r.Text, err)
	}
	if got := up.last(); got != "POST /compat/v1/responses Bearer real-key" {
		t.Errorf("codex upstream got %q", got)
	}
}

// agentsOnly is a config with only the agents, loaded the way ahto loads its own.
type agentsOnly struct {
	Agents Settings `yaml:"agents"`
}

func (a *agentsOnly) SetDefaults(config.Environment) { a.Agents.SetDefaults() }
func (a *agentsOnly) Validate() error                { return a.Agents.Validate() }

// TestDeepSeekFromEnv sets only AHTO_AGENTS_DEEPSEEK_API_KEY: deepseek is then a ready
// agent that runs the claude CLI against its Anthropic-compatible endpoint with its
// model, the key behind the run's proxy.
func TestDeepSeekFromEnv(t *testing.T) {
	ctx := context.Background()
	cli := fakeClaude(t)
	env := map[string]string{"AHTO_AGENTS_ENABLED": "true", "AHTO_AGENTS_DEEPSEEK_API_KEY": "real-key", "AHTO_AGENTS_CLAUDE_BINARY": cli}
	cfg, err := config.Load[agentsOnly](ctx, config.Development, config.Env("AHTO_", func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}))
	if err != nil {
		t.Fatal(err)
	}
	ds := cfg.Agents.DeepSeek
	if ds.Protocol != ProtocolAnthropic || ds.BaseURL != "https://api.deepseek.com/anthropic" || ds.Model != "deepseek-flash" {
		t.Errorf("deepseek defaults %+v", ds)
	}
	r := NewRegistry(cfg.Agents, Options{})
	a, err := r.Get(DeepSeek)
	if err != nil {
		t.Fatal(err)
	}
	if s := a.Check(ctx); !s.Ready {
		t.Fatalf("deepseek not ready: %s", s.Reason)
	}
	if i := a.Info(); i.Kind != KindChat || i.Model != "deepseek-flash" || !i.Enabled {
		t.Errorf("info %+v", i)
	}

	// The same agent at a fake upstream on the same path.
	up := newUpstream(t)
	ca := a.(*claudeAgent)
	ca.api.Upstream, ca.api.Transport = up.URL+"/anthropic", up.Client().Transport
	res, err := Collect(ctx, mustRun(ctx, t, ca))
	if err != nil || !strings.Contains(res.Text, "--model deepseek-flash") || !strings.Contains(res.Text, "--bare") {
		t.Fatalf("run %q %v", res.Text, err)
	}
	if got := up.last(); got != "POST /anthropic/v1/messages real-key" {
		t.Errorf("upstream got %q", got)
	}
}

// TestCustomAgents adds two custom agents: one on the openai protocol against a fake
// chat server, one on the anthropic protocol through the claude CLI. Their keys come
// from AHTO_AGENTS_<NAME>_API_KEY; they list after the built-ins with kind custom.
func TestCustomAgents(t *testing.T) {
	ctx := context.Background()
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		return []string{`{"choices":[{"delta":{"content":"hi"}}]}`}
	}}
	up := newUpstream(t)
	var s Settings
	s.SetDefaults()
	s.Enabled = true
	s.Claude.Binary = fakeClaude(t)
	s.Custom = map[string]Config{
		"my-llm": {Enabled: true, Model: "m1", BaseURL: f.start(t)},
		"acme":   {Enabled: true, Protocol: ProtocolAnthropic, Model: "acme-1", BaseURL: up.URL + "/v2"},
	}
	s.Default = "my-llm"
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{"AHTO_AGENTS_MY_LLM_API_KEY": "llm-key", "AHTO_AGENTS_ACME_API_KEY": "real-key"}
	r := NewRegistry(s, Options{Getenv: func(k string) string { return keys[k] }})

	list := r.List(ctx)
	var names []string
	for _, l := range list {
		names = append(names, l.Name)
	}
	if want := append(slices.Clone(Names), "acme", "my-llm"); !slices.Equal(names, want) {
		t.Fatalf("order %v, want %v", names, want)
	}
	for _, l := range list[len(Names):] {
		if l.Kind != KindCustom || l.Auth != AuthAPIKey || !l.Ready {
			t.Errorf("%s: %+v", l.Name, l)
		}
	}

	a, err := r.Get("default")
	if err != nil {
		t.Fatal(err)
	}
	if res, err := Collect(ctx, mustRun(ctx, t, a)); err != nil || res.Text != "hi" {
		t.Fatalf("my-llm run %q %v", res.Text, err)
	}
	if got := f.auth[len(f.auth)-1]; got != "Bearer llm-key" {
		t.Errorf("my-llm sent %q", got)
	}

	b, _ := r.Get("acme")
	ca := b.(*claudeAgent)
	ca.api.Transport = up.Client().Transport
	if res, err := Collect(ctx, mustRun(ctx, t, ca)); err != nil || !strings.Contains(res.Text, "--model acme-1") {
		t.Fatalf("acme run %q %v", res.Text, err)
	}
	if got := up.last(); got != "POST /v2/v1/messages real-key" {
		t.Errorf("acme upstream got %q", got)
	}

	// Without its key a custom agent says which setting to fill.
	r = NewRegistry(s, Options{Getenv: func(string) string { return "" }})
	b, _ = r.Get("acme")
	if st := b.Check(ctx); st.Ready || !strings.Contains(st.Reason, "agents.custom.acme.api_key") {
		t.Errorf("acme without a key %+v", st)
	}
}

// TestValidateConnections refuses what cannot work for custom agents, protocols,
// base_url and MCP headers.
func TestValidateConnections(t *testing.T) {
	var s Settings
	s.SetDefaults()
	s.Claude.BaseURL = "https://example.test"
	s.Codex.Auth, s.Codex.BaseURL = AuthAPIKey, "http://plain.test"
	s.Grok.Protocol = "smoke-signals"
	s.DeepSeek.Auth = AuthNone
	s.Custom = map[string]Config{
		"claude":  {Model: "m", BaseURL: "https://x.test"},
		"bad.dot": {Model: "m", BaseURL: "https://x.test"},
		"tool":    {Model: "m", BaseURL: "https://x.test", Binary: "x", Sandbox: SandboxReadOnly},
		"sub":     {Model: "m", BaseURL: "https://x.test", Auth: AuthSubscription},
		"plain":   {Model: "m", Protocol: ProtocolAnthropic, BaseURL: "http://x.test"},
		"nomodel": {BaseURL: "https://x.test"},
	}
	s.MCP.Servers = map[string]MCPServer{
		"cmd":  {Command: []string{"x"}, Headers: map[string]string{"Authorization": "t"}},
		"web":  {URL: "https://m.test", Headers: map[string]string{"Bad Name": "t"}},
		"fine": {URL: "https://m.test", Headers: map[string]string{"Authorization": "Bearer t"}},
	}
	err := s.Validate()
	for _, want := range []string{
		"agents.claude.base_url: for auth api_key only",
		"agents.codex.base_url: \"http://plain.test\" is not an https URL",
		"agents.grok.protocol",
		"agents.deepseek.auth",
		"agents.custom.claude: \"claude\" is a built-in name",
		"agents.custom.bad.dot: a name",
		"agents.custom.tool.binary", "agents.custom.tool.sandbox",
		"agents.custom.sub.auth",
		"agents.custom.plain.base_url",
		"agents.custom.nomodel.model",
		"agents.mcp.servers.cmd.headers", "agents.mcp.servers.web.headers",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error on %s, got %v", want, err)
		}
	}
	if err != nil && strings.Contains(err.Error(), "servers.fine") {
		t.Errorf("a url server with a header is valid: %v", err)
	}
}

// TestMCPHeaders gives a URL server a header: claude gets it in a private config file,
// codex through an environment variable named on its command line, and the chat
// driver's MCP client sends it. No header value is on a command line. A server that is
// not enabled is left out.
func TestMCPHeaders(t *testing.T) {
	ctx := context.Background()
	off := false
	servers := activeMCP(map[string]MCPServer{
		"web": {URL: "https://m.test/mcp", Headers: map[string]string{"Authorization": "Bearer mcp-secret"}},
		"off": {URL: "https://off.test", Enabled: &off},
	})
	if _, ok := servers["off"]; ok || len(servers) != 1 {
		t.Fatalf("active %v", servers)
	}

	c := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Binary: "claude"}, servers, true)
	args := c.args(Task{}, false)
	i := slices.Index(args, "--mcp-config")
	var parsed struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if i < 0 || json.Unmarshal([]byte(args[i+1]), &parsed) != nil || parsed.MCPServers["web"].Headers["Authorization"] != "Bearer mcp-secret" {
		t.Fatalf("claude mcp config %v", args)
	}
	closed := false
	moved, done, err := privateMCPConfig(args, servers, func() { closed = true }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(moved, " "), "mcp-secret") {
		t.Errorf("secret on the command line: %v", moved)
	}
	path := moved[i+1]
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("config file %v %v", st, err)
	}
	if b, _ := os.ReadFile(path); string(b) != args[i+1] {
		t.Errorf("config file holds %s", b)
	}
	done()
	if _, err := os.Stat(path); !os.IsNotExist(err) || !closed {
		t.Errorf("after the run: file %v, done called %v", err, closed)
	}

	x := newCodex(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Binary: "codex"}, servers, true)
	line := strings.Join(x.args(Task{}, ""), " ")
	envVar := mcpHeaderEnv("web", "Authorization")
	if !strings.Contains(line, `mcp_servers.web.env_http_headers.Authorization="`+envVar+`"`) || strings.Contains(line, "mcp-secret") {
		t.Errorf("codex args %s", line)
	}
	if v, _ := envOf(x.env(keyRoute{}), envVar); v != "Bearer mcp-secret" {
		t.Errorf("codex env %s = %q", envVar, v)
	}

	// The chat driver's MCP client sends the header to the server.
	calc := calcHandler()
	var seen sync.Map
	guard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("Authorization"), true)
		if r.Header.Get("Authorization") != "Bearer mcp-secret" {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		calc.ServeHTTP(w, r)
	}))
	t.Cleanup(guard.Close)
	tb, err := openTools(ctx, map[string]MCPServer{"calc": {URL: guard.URL, Headers: map[string]string{"Authorization": "Bearer mcp-secret"}}}, "test")
	if err != nil {
		t.Fatalf("open tools with the header: %v", err)
	}
	_ = tb.Close()
	if _, ok := seen.Load("Bearer mcp-secret"); !ok {
		t.Error("the MCP server never saw the header")
	}
	if _, err := openTools(ctx, map[string]MCPServer{"calc": {URL: guard.URL}}, "test"); err == nil {
		t.Error("the guard let a request without the header through")
	}
}
