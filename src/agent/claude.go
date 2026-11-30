package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/inorbithr/ahto/src/egress"
)

// claudeAPIKeyPlaceholder is the key the CLI holds in API key mode. The real key stays in
// ahto: the run's credential proxy swaps it in on the way out.
const claudeAPIKeyPlaceholder = "ahto-egress-placeholder" //nolint:gosec // G101: a placeholder, not a credential

// claudeAgent runs `claude -p` with stream-json output.
type claudeAgent struct {
	cliAgentBase
	api egress.Route // the Anthropic API, for API key mode; Value is set per run
}

func newClaude(cfg Config, mcp map[string]MCPServer, on bool) *claudeAgent {
	return &claudeAgent{
		cliAgentBase: cliAgentBase{name: Claude, cfg: cfg, mcp: mcp, on: on},
		api:          egress.Route{Upstream: "https://api.anthropic.com", Header: "x-api-key", Prefix: "/v1/"},
	}
}

// Run starts the CLI. In API key mode it first starts a credential proxy for the run, so
// the CLI and everything it runs see only a placeholder key; the proxy closes with the run.
func (a *claudeAgent) Run(ctx context.Context, t Task) (<-chan Event, error) {
	ps := &claudeParser{names: map[string]string{}}
	if a.cfg.Auth != AuthAPIKey || a.cfg.APIKey == "" || !a.on {
		return a.start(ctx, t, a.args(t), a.env(""), t.Prompt, ps, nil)
	}
	r := a.api
	r.Value = a.cfg.APIKey
	proxy, err := egress.Start(ctx, r)
	if err != nil {
		return nil, fmt.Errorf("agent: starting the credential proxy: %w", err)
	}
	return a.start(ctx, t, a.args(t), a.env(proxy.URL()), t.Prompt, ps, proxy.Close)
}

func (a *claudeAgent) args(t Task) []string {
	mode := "dontAsk"
	if a.cfg.Sandbox == SandboxWorkspaceWrite {
		mode = "acceptEdits"
	}
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--no-session-persistence",
		"--permission-mode", mode, "--strict-mcp-config"}
	if m := a.model(t); m != "" {
		args = append(args, "--model", m)
	}
	if a.cfg.Auth == AuthAPIKey {
		args = append(args, "--bare")
	}
	if len(a.mcp) > 0 {
		args = append(args, "--mcp-config", claudeMCP(a.mcp))
	}
	if t.System != "" {
		args = append(args, "--append-system-prompt", t.System)
	}
	return args
}

// env is the CLI's environment. In API key mode proxy is the run's credential proxy: the
// CLI gets its URL and a placeholder key, never the real one.
func (a *claudeAgent) env(proxy string) []string {
	if a.cfg.Auth == AuthAPIKey {
		set := map[string]string{"ANTHROPIC_API_KEY": claudeAPIKeyPlaceholder, "ANTHROPIC_BASE_URL": proxy}
		// An HTTP proxy in the environment must not capture the call to the local one.
		for _, k := range []string{"NO_PROXY", "no_proxy"} {
			set[k] = strings.TrimSuffix("127.0.0.1,"+os.Getenv(k), ",")
		}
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
	}
	all := map[string]server{}
	for n, s := range servers {
		if s.URL != "" {
			all[n] = server{Type: "http", URL: s.URL}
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
}

type claudeLine struct {
	Type    string `json:"type"`
	Message struct {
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
	Result   string  `json:"result"`
	IsError  bool    `json:"is_error"`
	NumTurns int     `json:"num_turns"`
	CostUSD  float64 `json:"total_cost_usd"`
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
	case "assistant":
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
		out = append(out, Event{Kind: EventUsage, Usage: &Usage{InputTokens: l.Usage.InputTokens + l.Usage.CacheCreation,
			OutputTokens: l.Usage.OutputTokens, CachedTokens: l.Usage.CacheRead, CostUSD: l.CostUSD, Turns: l.NumTurns}})
	}
	return out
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
