package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/inorbithr/ahto/src/egress"
)

// codexAgent runs `codex exec --json`.
type codexAgent struct{ cliAgentBase }

func newCodex(cfg Config, mcp map[string]MCPServer, on bool) *codexAgent {
	return &codexAgent{cliAgentBase{name: Codex, cfg: cfg, mcp: mcp, on: on,
		api: egress.Route{Upstream: "https://api.openai.com", Header: "Authorization", Prefix: "/v1/"}}}
}

// Run starts the CLI. In API key mode it first starts a credential proxy for the run, so
// the CLI and everything it runs see only a placeholder key; the proxy closes with the run.
func (a *codexAgent) Run(ctx context.Context, t Task) (<-chan Event, error) {
	prompt := t.Prompt
	if t.System != "" {
		prompt = t.System + "\n\n" + prompt
	}
	proxy, done, err := a.keyProxy(ctx, "Bearer "+a.cfg.APIKey)
	if err != nil {
		return nil, err
	}
	return a.start(ctx, t, a.args(t, proxy), a.env(), prompt, &codexParser{}, done)
}

// args are the CLI's flags. In API key mode proxy is the run's credential proxy: the
// built-in OpenAI provider is pointed at it through the openai_base_url setting.
func (a *codexAgent) args(t Task, proxy string) []string {
	sandbox := "read-only"
	if a.cfg.Sandbox == SandboxWorkspaceWrite {
		sandbox = "workspace-write"
	}
	args := []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "-s", sandbox}
	if m := a.model(t); m != "" {
		args = append(args, "-m", m)
	}
	if proxy != "" {
		args = append(args, "-c", "openai_base_url="+tomlString(proxy+"/v1"))
	}
	for _, n := range sortedKeys(a.mcp) {
		s, key := a.mcp[n], "mcp_servers."+tomlKey(n)
		if s.URL != "" {
			args = append(args, "-c", key+".url="+tomlString(s.URL))
			continue
		}
		args = append(args, "-c", key+".command="+tomlString(s.Command[0]), "-c", key+".args="+tomlArray(s.Command[1:]))
		for _, k := range sortedKeys(s.Env) {
			args = append(args, "-c", key+".env."+tomlKey(k)+"="+tomlString(s.Env[k]))
		}
	}
	return append(args, "-")
}

// env is the CLI's environment. In API key mode CODEX_API_KEY holds the placeholder,
// never the real key: the run's credential proxy adds that.
func (a *codexAgent) env() []string {
	if a.cfg.Auth == AuthAPIKey {
		return childEnv([]string{"CODEX_HOME"}, proxyEnv("CODEX_API_KEY"))
	}
	// A subscription signs in through the CLI's own login in CODEX_HOME.
	return childEnv([]string{"CODEX_HOME"}, nil)
}

// tomlString writes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlArray(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = tomlString(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// tomlKey quotes a key unless it is a bare TOML key.
func tomlKey(k string) string {
	for _, r := range k {
		if !bareChar(r) {
			return tomlString(k)
		}
	}
	if k == "" {
		return `""`
	}
	return k
}

// codexParser reads the JSON lines of `codex exec --json`.
type codexParser struct {
	text  string
	err   error
	usage Usage
	ended bool
}

type codexLine struct {
	Type string `json:"type"`
	Item struct {
		ID               string          `json:"id"`
		Type             string          `json:"type"`
		Text             string          `json:"text"`
		Command          string          `json:"command"`
		AggregatedOutput string          `json:"aggregated_output"`
		ExitCode         *int            `json:"exit_code"`
		Status           string          `json:"status"`
		Server           string          `json:"server"`
		Tool             string          `json:"tool"`
		Arguments        json.RawMessage `json:"arguments"`
		Result           json.RawMessage `json:"result"`
		Error            json.RawMessage `json:"error"`
		Changes          json.RawMessage `json:"changes"`
	} `json:"item"`
	Usage struct {
		InputTokens       int64 `json:"input_tokens"`
		CachedInputTokens int64 `json:"cached_input_tokens"`
		OutputTokens      int64 `json:"output_tokens"`
	} `json:"usage"`
	Error   *struct{ Message string } `json:"error"`
	Message string                    `json:"message"`
}

func (p *codexParser) line(b []byte) []Event {
	var l codexLine
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	it := l.Item
	switch l.Type {
	case "item.started":
		switch it.Type {
		case "command_execution":
			in, _ := json.Marshal(map[string]string{"command": it.Command})
			return []Event{{Kind: EventToolCall, Tool: &ToolCall{ID: it.ID, Name: "shell", Input: in}}}
		case "mcp_tool_call":
			return []Event{{Kind: EventToolCall, Tool: &ToolCall{ID: it.ID, Name: it.Server + "__" + it.Tool, Input: it.Arguments}}}
		}
	case "item.completed":
		switch it.Type {
		case "agent_message":
			p.text = it.Text
			return []Event{{Kind: EventText, Text: it.Text}}
		case "command_execution":
			failed := it.Status == "failed" || it.ExitCode != nil && *it.ExitCode != 0
			return []Event{{Kind: EventToolResult, Tool: &ToolCall{ID: it.ID, Name: "shell", Output: it.AggregatedOutput, IsError: failed}}}
		case "mcp_tool_call":
			out, isErr := string(it.Result), len(it.Error) > 0 && string(it.Error) != "null"
			if isErr {
				out = string(it.Error)
			}
			return []Event{{Kind: EventToolResult, Tool: &ToolCall{ID: it.ID, Name: it.Server + "__" + it.Tool, Output: out,
				IsError: isErr || it.Status == "failed"}}}
		case "file_change":
			return []Event{{Kind: EventToolResult, Tool: &ToolCall{ID: it.ID, Name: "file_change", Output: string(it.Changes),
				IsError: it.Status == "failed"}}}
		}
	case "turn.completed":
		p.ended = true
		p.usage.InputTokens += l.Usage.InputTokens
		p.usage.CachedTokens += l.Usage.CachedInputTokens
		p.usage.OutputTokens += l.Usage.OutputTokens
		p.usage.Turns++
		u := p.usage
		return []Event{{Kind: EventUsage, Usage: &u}}
	case "turn.failed":
		p.ended = true
		if l.Error != nil {
			p.err = errors.New("codex: " + l.Error.Message)
		} else {
			p.err = errors.New("codex: the turn failed")
		}
	case "error":
		if p.err == nil && l.Message != "" {
			p.err = errors.New("codex: " + l.Message)
		}
	}
	return nil
}

func (p *codexParser) result() (string, error) {
	switch {
	case p.err != nil:
		return "", p.err
	case !p.ended:
		return "", errNoResult
	}
	return p.text, nil
}
