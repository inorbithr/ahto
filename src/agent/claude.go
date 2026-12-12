package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/internal/loopback"
)

// claudeAgent runs `claude -p` with stream-json output.
type claudeAgent struct{ cliAgentBase }

func newClaude(cfg Config, mcp map[string]MCPServer, on bool) *claudeAgent {
	return newClaudeAs(Claude, "", cfg, mcp, on)
}

// newClaudeAs is the claude driver under another name and kind: an agent with protocol
// anthropic runs the claude CLI in API key mode against its base_url (RFC 0016).
func newClaudeAs(name, kind string, cfg Config, mcp map[string]MCPServer, on bool) *claudeAgent {
	return &claudeAgent{cliAgentBase{name: name, kind: kind, cfg: cfg, mcp: mcp, on: on,
		api: egress.Route{Upstream: cmp.Or(cfg.BaseURL, AnthropicAPI), Header: "x-api-key", Prefix: "/v1/"}}}
}

// modelHost is the host of the model API the agent's route sends to (its base_url), and
// whether that host is this machine. A run's patch names this host, not a fixed one.
func (a *claudeAgent) modelHost() (host string, local bool) {
	u, err := url.Parse(a.api.Upstream)
	if err != nil {
		return "", false
	}
	return u.Hostname(), loopback.Host(u.Hostname())
}

// anthropicAPI says whether the agent's route goes to the Anthropic API, the only place
// the CLI's own price (total_cost_usd) is a real one.
func (a *claudeAgent) anthropicAPI() bool {
	h, _ := a.modelHost()
	return strings.EqualFold(h, ModelAPIHost)
}

// Run starts the CLI. In API key mode it first starts a credential proxy for the run, so
// the CLI and everything it runs see only the run's token, never the real key; the proxy
// closes with the run.
func (a *claudeAgent) Run(ctx context.Context, t Task) (<-chan Event, error) {
	if a.model(t) == "" { // never leave the model to the CLI's own default
		return nil, errors.New("agent: claude has no model: set agents.claude.model")
	}
	proxy, done, err := a.keyProxy(ctx, a.cfg.APIKey)
	if err != nil {
		return nil, err
	}
	u, err := a.runUser()
	if err != nil {
		if done != nil {
			done()
		}
		return nil, err
	}
	args, done, err := privateMCPConfig(a.args(t, false), a.mcp, done, u)
	if err != nil {
		return nil, err
	}
	return a.startAs(ctx, t, args, a.env(proxy), t.Prompt, &claudeParser{names: map[string]string{}, noCost: !a.anthropicAPI(), onInit: t.OnInit}, done, proxy.token, u)
}

// privateMCPConfig moves the --mcp-config JSON into a file only the user can read when a
// server has headers or env, which are secrets that must not show on the command line.
// The file is removed when the run ends, through the done it returns. A run as another user
// (u, agents.run_as) gets the file handed to it, still 0600.
func privateMCPConfig(args []string, servers map[string]MCPServer, done func(), u *runUser) ([]string, func(), error) {
	i := slices.Index(args, "--mcp-config")
	if i < 0 || !slices.ContainsFunc(slices.Collect(maps.Values(servers)), func(s MCPServer) bool {
		return len(s.Headers) > 0 || len(s.Env) > 0
	}) {
		return args, done, nil
	}
	f, err := os.CreateTemp("", "ahto-mcp-*.json") // mode 0600
	if err == nil {
		_, err = f.WriteString(args[i+1])
		if err == nil && u != nil {
			err = u.chown(f.Name())
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}
	if err != nil {
		if done != nil {
			done()
		}
		return nil, nil, fmt.Errorf("agent: mcp config: %w", err)
	}
	args = slices.Clone(args)
	args[i+1] = f.Name()
	return args, func() {
		_ = os.Remove(f.Name())
		if done != nil {
			done()
		}
	}, nil
}

// sandboxSettings turn on the CLI's sandbox for Task.Sandboxed.
const sandboxSettings = `{"sandbox":{"enabled":true,"autoAllowBashIfSandboxed":true,"allowUnsandboxedCommands":false}}`

// args are the CLI's arguments. vm is a run inside a sandbox (RFC 0030): the microVM is
// the boundary, so every tool is allowed there, the CLI's own sandbox (Task.Sandboxed) is
// not used, and the host's MCP servers, which the guest cannot reach, are left out. The
// repository is a stranger's there, so its project and local settings
// (.claude/settings.json and settings.local.json) are not read: their hooks, env and
// apiKeyHelper would run or point the credential somewhere before the agent has done
// anything. Only the guest's own, empty, user settings load.
func (a *claudeAgent) args(t Task, vm bool) []string {
	mode := "dontAsk"
	switch {
	case vm:
		mode = "bypassPermissions"
	case a.cfg.Sandbox == SandboxWorkspaceWrite:
		mode = "acceptEdits"
	}
	sandboxed := t.Sandboxed && !vm
	if sandboxed {
		mode = "default" // dontAsk refuses sandboxed Bash; default lets the sandbox allow it
	}
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--no-session-persistence",
		"--permission-mode", mode, "--strict-mcp-config"}
	args = append(args, "--model", a.model(t))
	if a.cfg.Auth == AuthAPIKey {
		args = append(args, "--bare")
	}
	if vm && !t.Isolated {
		args = append(args, "--setting-sources", "user")
	}
	if len(a.mcp) > 0 && !vm {
		args = append(args, "--mcp-config", claudeMCP(a.mcp))
	}
	if t.System != "" {
		args = append(args, "--append-system-prompt", t.System)
	}
	if t.MaxTurns > 0 {
		args = append(args, "--max-turns", strconv.Itoa(t.MaxTurns))
	}
	if t.BudgetUSD > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(t.BudgetUSD, 'f', -1, 64))
	}
	if t.Tools != nil {
		args = append(args, "--tools", strings.Join(t.Tools, ","))
	}
	if len(t.Allow) > 0 {
		args = append(args, "--allowedTools", strings.Join(t.Allow, ","))
	}
	if len(t.Deny) > 0 {
		args = append(args, "--disallowedTools", strings.Join(t.Deny, ","))
	}
	if t.Isolated {
		args = append(args, "--setting-sources", "")
	} else if t.ProjectOnly && !vm {
		args = append(args, "--setting-sources", "project")
	}
	if sandboxed {
		args = append(args, "--settings", sandboxSettings)
	}
	return args
}

// env is the CLI's environment. In API key mode proxy is the run's credential proxy: the
// CLI gets its URL and the run's token as its key, never the real one.
func (a *claudeAgent) env(proxy keyRoute) []string {
	if a.cfg.Auth == AuthAPIKey {
		set := proxyEnv("ANTHROPIC_API_KEY", proxy.token)
		set["ANTHROPIC_BASE_URL"] = proxy.url
		return childEnv([]string{"CLAUDE_CONFIG_DIR"}, set)
	}
	// A subscription signs in through the CLI's own config, or a token from
	// `claude setup-token`.
	return childEnv([]string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"}, nil)
}

// claudeMCP is the --mcp-config JSON for the configured servers.
func claudeMCP(servers map[string]MCPServer) string {
	type server struct {
		Type    string            `json:"type,omitempty"`
		Command string            `json:"command,omitempty"`
		Args    []string          `json:"args,omitempty"`
		Env     map[string]string `json:"env,omitempty"`
		URL     string            `json:"url,omitempty"`
		Headers map[string]string `json:"headers,omitempty"`
	}
	all := map[string]server{}
	for n, s := range servers {
		if s.URL != "" {
			all[n] = server{Type: "http", URL: s.URL, Headers: s.Headers}
			continue
		}
		all[n] = server{Command: s.Command[0], Args: s.Command[1:], Env: s.Env}
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": all})
	return string(b)
}

// claudeParser reads the stream-json lines of `claude -p`.
type claudeParser struct {
	names   map[string]string // tool_use id to tool name
	text    string
	isError bool
	done    bool
	seen    map[string]bool           // assistant message ids already counted: parallel tool calls share one id
	run     Usage                     // the running total, from the assistant lines' message.usage
	noCost  bool                      // the base URL is not the Anthropic API: the CLI's price is a guess, drop it
	onInit  func(apiKeySource string) // Task.OnInit
}

type claudeLine struct {
	Type         string `json:"type"`
	Subtype      string `json:"subtype"`
	APIKeySource string `json:"apiKeySource"`
	Message      struct {
		ID    string `json:"id"`
		Usage *struct {
			InputTokens   int64 `json:"input_tokens"`
			OutputTokens  int64 `json:"output_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
			IsError   bool            `json:"is_error"`
		} `json:"content"`
	} `json:"message"`
	Result   string   `json:"result"`
	IsError  bool     `json:"is_error"`
	NumTurns int      `json:"num_turns"`
	CostUSD  *float64 `json:"total_cost_usd"`
	Usage    struct {
		InputTokens   int64 `json:"input_tokens"`
		OutputTokens  int64 `json:"output_tokens"`
		CacheRead     int64 `json:"cache_read_input_tokens"`
		CacheCreation int64 `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

func (p *claudeParser) line(b []byte) []Event {
	var l claudeLine
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	var out []Event
	switch l.Type {
	case "system":
		if l.Subtype == "init" && p.onInit != nil {
			p.onInit(l.APIKeySource)
		}
	case "assistant":
		if u := l.Message.Usage; u != nil && l.Message.ID != "" && !p.seen[l.Message.ID] {
			// The CLI's assistant lines carry the API message's usage (Agent SDK cost-tracking
			// docs, read 2026-12-11): count each message id once. Its output_tokens is the
			// count at message_start, a placeholder, so the running total's output is a lower
			// bound; the result line has the real one. No price comes with it.
			if p.seen == nil {
				p.seen = map[string]bool{}
			}
			p.seen[l.Message.ID] = true
			p.run.InputTokens += u.InputTokens + u.CacheCreation
			p.run.OutputTokens += u.OutputTokens
			p.run.CachedTokens += u.CacheRead
			p.run.Turns++
			r := p.run
			out = append(out, Event{Kind: EventUsage, Usage: &r})
		}
		for _, c := range l.Message.Content {
			switch c.Type {
			case "text":
				if strings.TrimSpace(c.Text) != "" {
					out = append(out, Event{Kind: EventText, Text: c.Text})
				}
			case "tool_use":
				p.names[c.ID] = c.Name
				out = append(out, Event{Kind: EventToolCall, Tool: &ToolCall{ID: c.ID, Name: c.Name, Input: c.Input}})
			}
		}
	case "user":
		for _, c := range l.Message.Content {
			if c.Type == "tool_result" {
				out = append(out, Event{Kind: EventToolResult, Tool: &ToolCall{ID: c.ToolUseID, Name: p.names[c.ToolUseID],
					Output: contentText(c.Content), IsError: c.IsError}})
			}
		}
	case "result":
		p.done, p.text, p.isError = true, l.Result, l.IsError
		cost, known := p.cost(l.CostUSD)
		out = append(out, Event{Kind: EventUsage, Usage: &Usage{InputTokens: l.Usage.InputTokens + l.Usage.CacheCreation,
			OutputTokens: l.Usage.OutputTokens, CachedTokens: l.Usage.CacheRead, CostUSD: cost, Turns: l.NumTurns,
			Final: true, CostKnown: known}})
	}
	return out
}

// cost is the CLI's total_cost_usd and whether it is a price: 0 and unknown when the CLI
// gave none or the tokens were not Anthropic's (the CLI prices them as Claude tokens
// whatever the base URL is).
func (p *claudeParser) cost(c *float64) (float64, bool) {
	if p.noCost || c == nil {
		return 0, false
	}
	return *c, true
}

func (p *claudeParser) result() (string, error) {
	switch {
	case !p.done:
		return "", errNoResult
	case p.isError:
		msg := strings.TrimSpace(p.text)
		if msg == "" {
			msg = "the run failed"
		}
		return "", errors.New("claude: " + msg)
	}
	return p.text, nil
}

// contentText reads a tool result's content: a string, or a list of text blocks.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// sortedKeys lists a map's keys in order, so the flags a CLI gets are stable.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
