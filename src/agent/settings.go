package agent

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Names of the built-in agents, in the order they are listed.
const (
	Claude  = "claude"
	Codex   = "codex"
	Grok    = "grok"
	Mistral = "mistral"
	Ollama  = "ollama"
)

// Names lists the built-in agents in order.
var Names = []string{Claude, Codex, Grok, Mistral, Ollama}

// Settings are the agents section of the config.
type Settings struct {
	// Enabled is the master switch for every agent. Off by default; AHTO_AGENTS_ENABLED.
	Enabled bool `yaml:"enabled"`
	// Default is the agent a run without a name uses. Default claude.
	Default string `yaml:"default"`
	// Claude runs the claude CLI.
	Claude Config `yaml:"claude"`
	// Codex runs the codex CLI.
	Codex Config `yaml:"codex"`
	// Grok talks to the xAI chat API.
	Grok Config `yaml:"grok"`
	// Mistral talks to the Mistral chat API.
	Mistral Config `yaml:"mistral"`
	// Ollama talks to an Ollama server's OpenAI-style API.
	Ollama Config `yaml:"ollama"`
	// MCP are the MCP servers every agent gets as tools.
	MCP MCP `yaml:"mcp"`
}

// Config is one agent's settings. Every agent has the same keys; Validate refuses the
// ones that do not apply to an agent.
type Config struct {
	// Enabled switches this agent on, when the master switch is on too.
	Enabled bool `yaml:"enabled"`
	// Auth is subscription (the signed-in CLI), api_key, or none.
	Auth string `yaml:"auth"`
	// Model is the model to ask for; empty lets a CLI pick its own.
	Model string `yaml:"model"`
	// Binary is the CLI to run (claude and codex). Default: the name, from PATH.
	Binary string `yaml:"binary"`
	// BaseURL is the chat API (grok, mistral, ollama).
	BaseURL string `yaml:"base_url"`
	// APIKey is the key for auth api_key; AHTO_AGENTS_<NAME>_API_KEY.
	APIKey string `yaml:"api_key"`
	// Sandbox is read_only or workspace_write (claude and codex). Default read_only.
	Sandbox string `yaml:"sandbox"`
	// Timeout bounds one run. Default 10m.
	Timeout time.Duration `yaml:"timeout"`
}

// MCP are the MCP servers given to the agents as tools.
type MCP struct {
	// Servers by name.
	Servers map[string]MCPServer `yaml:"servers"`
}

// MCPServer is one MCP server: a command spoken to over stdio, or a URL over
// streamable HTTP.
type MCPServer struct {
	// Command and its arguments, for a server over stdio.
	Command []string `yaml:"command"`
	// URL, for a server over streamable HTTP.
	URL string `yaml:"url"`
	// Env are extra variables for a command.
	Env map[string]string `yaml:"env"`
}

// DefaultTimeout bounds one run when no timeout is set.
const DefaultTimeout = 10 * time.Minute

// Defaults of the agents.
var defaults = map[string]Config{
	Claude:  {Enabled: true, Auth: AuthSubscription, Binary: "claude", Sandbox: SandboxReadOnly},
	Codex:   {Enabled: true, Auth: AuthSubscription, Binary: "codex", Sandbox: SandboxReadOnly},
	Grok:    {Auth: AuthAPIKey, Model: "grok-4", BaseURL: "https://api.x.ai/v1"},
	Mistral: {Auth: AuthAPIKey, Model: "devstral-medium-latest", BaseURL: "https://api.mistral.ai/v1"},
	Ollama:  {Auth: AuthNone, Model: "qwen2.5-coder:7b", BaseURL: "http://127.0.0.1:11434/v1"},
}

// SetDefaults fills what is not set. config.Load runs it before the config files are
// read, so a file or the environment overrides any of it.
func (s *Settings) SetDefaults() {
	if s.Default == "" {
		s.Default = Claude
	}
	for _, n := range Names {
		c, d := s.Get(n), defaults[n]
		if *c == (Config{}) {
			*c = d
		}
		if c.Auth == "" {
			c.Auth = d.Auth
		}
		if c.Binary == "" {
			c.Binary = d.Binary
		}
		if c.BaseURL == "" {
			c.BaseURL = d.BaseURL
		}
		if c.Sandbox == "" {
			c.Sandbox = d.Sandbox
		}
		if c.Timeout == 0 {
			c.Timeout = DefaultTimeout
		}
	}
}

// Get is the config of a built-in agent, nil for any other name.
func (s *Settings) Get(name string) *Config {
	switch name {
	case Claude:
		return &s.Claude
	case Codex:
		return &s.Codex
	case Grok:
		return &s.Grok
	case Mistral:
		return &s.Mistral
	case Ollama:
		return &s.Ollama
	}
	return nil
}

func cliAgent(name string) bool { return name == Claude || name == Codex }

// Validate refuses settings that cannot work or a key that does nothing for an agent.
func (s *Settings) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf("agents."+format, a...)) }
	if !slices.Contains(Names, s.Default) {
		bad("default: %q is not one of %v", s.Default, Names)
	}
	for _, n := range Names {
		c := s.Get(n)
		auths := []string{AuthAPIKey}
		switch {
		case cliAgent(n):
			auths = []string{AuthSubscription, AuthAPIKey}
		case n == Ollama:
			auths = []string{AuthNone, AuthAPIKey}
		}
		if !slices.Contains(auths, c.Auth) {
			bad("%s.auth: %q, want one of %v", n, c.Auth, auths)
		}
		if c.APIKey != "" && c.Auth != AuthAPIKey {
			bad("%s.api_key: set, but auth is %s", n, c.Auth)
		}
		if c.Timeout < 0 {
			bad("%s.timeout: %s is negative", n, c.Timeout)
		}
		if cliAgent(n) {
			if c.BaseURL != "" {
				bad("%s.base_url: a CLI agent has no base URL", n)
			}
			if c.Sandbox != SandboxReadOnly && c.Sandbox != SandboxWorkspaceWrite {
				bad("%s.sandbox: %q, want read_only or workspace_write", n, c.Sandbox)
			}
			if c.Binary == "" {
				bad("%s.binary: empty", n)
			}
			continue
		}
		if c.Binary != "" {
			bad("%s.binary: a chat agent runs no CLI", n)
		}
		if c.Sandbox != "" {
			bad("%s.sandbox: a chat agent runs no commands", n)
		}
		if u, err := url.Parse(c.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			bad("%s.base_url: %q is not an http(s) URL", n, c.BaseURL)
		}
		if c.Model == "" {
			bad("%s.model: a chat agent needs a model", n)
		}
	}
	for name, m := range s.MCP.Servers {
		if (len(m.Command) == 0) == (m.URL == "") {
			bad("mcp.servers.%s: set either command or url", name)
		}
		if m.URL != "" {
			if u, err := url.Parse(m.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				bad("mcp.servers.%s.url: %q is not an http(s) URL", name, m.URL)
			}
		}
	}
	return errors.Join(errs...)
}

// SetLive sets one of LiveKeys from its traced value (a string or a bool, as YAML
// decodes it) and reports whether key was one of them.
func (s *Settings) SetLive(key string, v any) bool {
	rest, ok := strings.CutPrefix(key, "agents.")
	if !ok {
		return false
	}
	str, _ := v.(string)
	b, isBool := v.(bool)
	if !isBool {
		b, _ = strconv.ParseBool(str)
	}
	switch rest {
	case "enabled":
		s.Enabled = b
		return true
	case "default":
		s.Default = str
		return true
	}
	name, field, _ := strings.Cut(rest, ".")
	c := s.Get(name)
	if c == nil {
		return false
	}
	switch field {
	case "enabled":
		c.Enabled = b
	case "auth":
		c.Auth = str
	case "model":
		c.Model = str
	case "sandbox":
		c.Sandbox = str
	default:
		return false
	}
	return true
}

// LiveKeys are the keys that apply at once when saved; the rest apply after a restart.
func LiveKeys() []string {
	keys := []string{"agents.enabled", "agents.default"}
	for _, n := range Names {
		for _, k := range []string{"enabled", "auth", "model", "sandbox"} {
			keys = append(keys, "agents."+n+"."+k)
		}
	}
	return keys
}
