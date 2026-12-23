package agent

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/internal/repoglob"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/firecracker"
	"github.com/libp2p/go-libp2p/core/peer"
)

// Names of the built-in agents, in the order they are listed.
const (
	Claude   = "claude"
	Codex    = "codex"
	Grok     = "grok"
	Mistral  = "mistral"
	Ollama   = "ollama"
	DeepSeek = "deepseek"
)

// Names lists the built-in agents in order.
var Names = []string{Claude, Codex, Grok, Mistral, Ollama, DeepSeek}

// Protocols an API agent speaks (every agent but claude and codex).
const (
	// ProtocolAnthropic is the Anthropic Messages API, run through the claude CLI in API
	// key mode: base_url is the credential proxy's upstream. Preferred where a provider
	// offers it.
	ProtocolAnthropic = "anthropic"
	// ProtocolOpenAI is an OpenAI-style /chat/completions API, run by the chat driver.
	ProtocolOpenAI = "openai"
)

// reserved are the names a custom agent cannot take: the built-ins, and "default",
// which a run uses for the default agent.
var reserved = append([]string{"default"}, Names...)

// Settings are the agents section of the config.
type Settings struct {
	// Enabled is the master switch for every agent. Off by default; AHTO_AGENTS_ENABLED.
	Enabled bool `yaml:"enabled"`
	// Default is the agent a run without a name uses. Default claude.
	Default string `yaml:"default"`
	// RunAs is the user the agents' programs (claude, codex) run as, a name or a numeric
	// uid, so they cannot read what the gateway's user owns: its keys, write token and
	// sessions. The gateway needs CAP_SETUID, CAP_SETGID and CAP_CHOWN for it; a run it
	// cannot start as that user fails, it never runs as the gateway's user. The user's home
	// holds the CLI's sign-in (~/.claude). Empty runs them as the gateway's own user, as
	// before. Unix only; AHTO_AGENTS_RUN_AS.
	RunAs string `yaml:"run_as"`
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
	// DeepSeek talks to the DeepSeek API, through its Anthropic-compatible endpoint by
	// default.
	DeepSeek Config `yaml:"deepseek"`
	// Custom are API agents a person adds, by name: an Anthropic-compatible or an
	// OpenAI-style endpoint. A key may come from AHTO_AGENTS_<NAME>_API_KEY.
	Custom map[string]Config `yaml:"custom"`
	// MCP are the MCP servers every agent gets as tools.
	MCP MCP `yaml:"mcp"`
	// Dispatch runs agents on other peers of the network, and takes runs from them, in a
	// sandbox (RFC 0030).
	Dispatch Dispatch `yaml:"dispatch"`
	// OSSandbox is the OS-level sandbox of agent programs (RFC 0061).
	OSSandbox OSSandbox `yaml:"os_sandbox"`
	// MaxDetachedPerPerson is how many runs one person may have running after their call
	// ended (RunRequest.keep_running); one more is refused with RESOURCE_EXHAUSTED. 0
	// turns detaching off. Default DefaultMaxDetachedPerPerson.
	MaxDetachedPerPerson int `yaml:"max_detached_per_person"`
	// MaxDetached is the same for the whole gateway. Default DefaultMaxDetached.
	MaxDetached int `yaml:"max_detached"`
	// TaskRuns lets a run name the task it serves and the run that started it (task_id and
	// parent_run_id of Run, Ask and Dispatch; RFC 0056 step 1). Off by default: the two
	// fields are then ignored and a run is tied to no task. AHTO_AGENTS_TASK_RUNS.
	TaskRuns bool `yaml:"task_runs"`
}

// The defaults of the caps on detached runs.
const (
	DefaultMaxDetachedPerPerson = 2
	DefaultMaxDetached          = 8
)

// Dispatch is where runs go (Peers, on the caller) and what this peer takes (Accept,
// Repos and the sandbox, on the peer).
type Dispatch struct {
	// Peers are the peers a run may name in on, by name. A request names a peer, never an
	// address.
	Peers map[string]DispatchPeer `yaml:"peers"`
	// Accept takes runs that other peers dispatch here. Off by default.
	Accept bool `yaml:"accept"`
	// Repos are the repositories this peer may fetch for a dispatched run: globs (path.Match)
	// over the normalized URL, host/path such as github.com/acme/*. Empty allows none. A run
	// also needs the repository shared with the caller's network at run access
	// (p2p.networks share).
	Repos []string `yaml:"repos"`
	// EgressHosts are the hosts a dispatched run may ask to reach from its sandbox, besides
	// the model API, which it always reaches. A run that names another host is refused
	// before any sandbox starts. Empty allows the model API only.
	EgressHosts []string `yaml:"egress_hosts"`
	// MaxRuns is how many dispatched runs this peer runs at once; one more is refused with
	// RESOURCE_EXHAUSTED before it fetches anything. 0 is DefaultMaxRuns.
	MaxRuns int `yaml:"max_runs"`
	// Firecracker is the sandbox provider dispatched runs use. It is opened only when
	// Accept is on and its paths are set, and only on Linux.
	Firecracker firecracker.Config `yaml:"firecracker"`
}

// DefaultMaxRuns is how many dispatched runs a peer runs at once when max_runs is 0.
const DefaultMaxRuns = 2

// maxRuns is MaxRuns, or DefaultMaxRuns for 0.
func (d Dispatch) maxRuns() int {
	if d.MaxRuns > 0 {
		return d.MaxRuns
	}
	return DefaultMaxRuns
}

// egressAllowed says whether this peer lets a dispatched run reach host: the model API,
// or a host of EgressHosts. Host names compare without case.
func (d Dispatch) egressAllowed(host string) bool {
	if strings.EqualFold(host, ModelAPIHost) {
		return true
	}
	return slices.ContainsFunc(d.EgressHosts, func(h string) bool { return strings.EqualFold(h, host) })
}

// DispatchPeer is how this peer reaches another one: its gateway's address and its id.
type DispatchPeer struct {
	// URL is the peer gateway's https URL; plain http is allowed for a loopback host only.
	URL string `yaml:"url"`
	// PeerID is the peer's node id, as `ahto p2p id` prints it there. This node signs in only to a challenge that
	// names it, so a gateway at URL that is not this peer cannot use the signature.
	PeerID string `yaml:"peer_id"`
	// CAFile is a PEM file of the CA that signed the peer's certificate; empty uses the
	// system roots.
	CAFile string `yaml:"ca_file"`
}

// Config is one agent's settings. Every agent has the same keys; Validate refuses the
// ones that do not apply to an agent.
type Config struct {
	// Enabled switches this agent on, when the master switch is on too.
	Enabled bool `yaml:"enabled"`
	// Auth is subscription (the signed-in CLI), api_key, or none.
	Auth string `yaml:"auth"`
	// Model is the default model of a run (a job that edits code): one of Models. Claude
	// ships pinned to a full id; empty on codex lets the CLI pick its own, the one
	// agent with no id ahto can check.
	Model string `yaml:"model"`
	// AskModel is the default model of an ask (a read-only question), one of Models.
	// Empty uses Model.
	AskModel string `yaml:"ask_model"`
	// Models are the models a run of this agent may use, by full id, never a floating
	// alias. A model outside the list is refused, here and on a peer. Empty allows
	// Model alone.
	Models []string `yaml:"models"`
	// Binary is the CLI to run (claude and codex). Default: the name, from PATH.
	Binary string `yaml:"binary"`
	// Protocol is anthropic or openai, for an API agent: the API base_url speaks.
	Protocol string `yaml:"protocol"`
	// BaseURL is the API of an API agent. On claude and codex in api_key mode it is the
	// upstream the credential proxy forwards to; empty is the vendor's API.
	BaseURL string `yaml:"base_url"`
	// APIKey is the key for auth api_key; AHTO_AGENTS_<NAME>_API_KEY.
	APIKey string `yaml:"api_key"`
	// Sandbox is read_only or workspace_write (claude and codex). Default read_only.
	Sandbox string `yaml:"sandbox"`
	// Timeout bounds one run. Default 10m.
	Timeout time.Duration `yaml:"timeout"`
	// SandboxMCP lets a run this peer takes in a sandbox have ahto's MCP (claude only),
	// read-only on the run's one repository, through the gate. Default false. The run must
	// also ask with --mcp; a run that asks of a peer with this off is refused.
	SandboxMCP bool `yaml:"sandbox_mcp"`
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
	// Headers are sent with every request to a URL server, such as Authorization. Their
	// values are secrets.
	Headers map[string]string `yaml:"headers"`
	// Enabled set to false leaves the server out. Default true.
	Enabled *bool `yaml:"enabled"`
}

// on says whether the server is given to the agents.
func (m MCPServer) on() bool { return m.Enabled == nil || *m.Enabled }

// activeMCP are the servers that are on.
func activeMCP(servers map[string]MCPServer) map[string]MCPServer {
	out := make(map[string]MCPServer, len(servers))
	for n, m := range servers {
		if m.on() {
			out[n] = m
		}
	}
	return out
}

// DefaultTimeout bounds one run when no timeout is set.
const DefaultTimeout = 10 * time.Minute

// The pinned claude models (RFC 0016): full ids, never the floating aliases, so a CLI
// update cannot change the model of a run. ClaudeSonnet is the default of a run and the
// one the bench uses, ClaudeHaiku the default of an ask.
const (
	ClaudeHaiku  = "claude-haiku-5-5"
	ClaudeSonnet = "claude-sonnet-5-5"
	ClaudeOpus   = "claude-opus-5-5"
)

// The pinned codex models: the ids the codex CLI lists for its own sign-in (its model
// catalog, read from codex-cli 0.167.0 on 2026-12-01). CodexDefault is the default of
// both kinds of job; the CLI's own pick is never used.
const (
	CodexDefault = "gpt-6.1-sol"
	CodexTerra   = "gpt-6.1-terra"
)

// The kinds of job a model is chosen for: an ask is a read-only question, a run edits
// code, here or on a peer.
const (
	JobAsk = "ask"
	JobRun = "run"
)

// DefaultModel is the model a job of that kind uses when the caller names none.
func (c Config) DefaultModel(job string) string {
	if job == JobAsk && c.AskModel != "" {
		return c.AskModel
	}
	return c.Model
}

// allowedModels are the models the agent may use: Models, else Model alone.
func (c Config) allowedModels() []string {
	if len(c.Models) > 0 {
		return c.Models
	}
	if c.Model != "" {
		return []string{c.Model}
	}
	return nil
}

// ResolveModel is the model of a job of that kind: requested, or the kind's default when
// it is empty. ok is false when requested is not one of the allowed models, or when
// the agent has no default to fall back on and the CLI picks its own: model is then "".
func (c Config) ResolveModel(job, requested string) (model string, ok bool) {
	if requested == "" {
		return c.DefaultModel(job), true
	}
	return requested, slices.Contains(c.allowedModels(), requested)
}

// The providers' API roots: the default base URLs of the agents that speak to them, and
// the upstreams of the agent tap (package agenttap).
const (
	AnthropicAPI = "https://api.anthropic.com"
	OpenAIAPI    = "https://api.openai.com"
	ChatGPTAPI   = "https://chatgpt.com/backend-api"
	XAIAPI       = "https://api.x.ai"
)

// Local reports whether the agent's model is served on this machine: its base URL's host
// is loopback (Ollama by default).
func (c Config) Local() bool {
	u, err := url.Parse(c.BaseURL)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && loopback.Host(u.Hostname())
}

// OllamaDefault is the model the ollama agent starts with. It must make structured tool
// calls through Ollama (qwen2.5-coder writes the call as text, so MCP never runs).
const OllamaDefault = "qwen3-coder:30b"

// Defaults of the agents.
var defaults = map[string]Config{
	Claude:  {Enabled: true, Auth: AuthSubscription, Binary: "claude", Sandbox: SandboxReadOnly, Model: ClaudeSonnet, AskModel: ClaudeHaiku, Models: []string{ClaudeHaiku, ClaudeSonnet, ClaudeOpus}},
	Codex:   {Enabled: true, Auth: AuthSubscription, Binary: "codex", Sandbox: SandboxReadOnly, Model: CodexDefault, Models: []string{CodexDefault, CodexTerra}},
	Grok:    {Auth: AuthAPIKey, Model: "grok-4", BaseURL: XAIAPI + "/v1"},
	Mistral: {Auth: AuthAPIKey, Model: "devstral-medium-latest", BaseURL: "https://api.mistral.ai/v1"},
	Ollama:  {Auth: AuthNone, Model: OllamaDefault, BaseURL: "http://127.0.0.1:11434/v1"},
	// DeepSeek: its Anthropic-compatible endpoint takes tool use (RFC 0016), so it runs
	// through the claude CLI. On by default: a key in AHTO_AGENTS_DEEPSEEK_API_KEY is all
	// it needs.
	DeepSeek: {Enabled: true, Auth: AuthAPIKey, Protocol: ProtocolAnthropic, Model: "deepseek-flash", BaseURL: "https://api.deepseek.com/anthropic"},
}

// SetDefaults fills what is not set. config.Load runs it before the config files are
// read, so a file or the environment overrides any of it.
func (s *Settings) SetDefaults() {
	s.MaxDetachedPerPerson, s.MaxDetached = DefaultMaxDetachedPerPerson, DefaultMaxDetached
	s.OSSandbox.setDefaults()
	if s.Default == "" {
		s.Default = Claude
	}
	for _, n := range Names {
		c, d := s.Get(n), defaults[n]
		if reflect.ValueOf(*c).IsZero() {
			*c = d
			c.Models = slices.Clone(d.Models)
		}
		if c.Model == "" {
			c.Model = d.Model
		}
		if c.AskModel == "" {
			c.AskModel = d.AskModel
		}
		if len(c.Models) == 0 {
			c.Models = slices.Clone(d.Models)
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
		if c.Protocol == "" && !cliAgent(n) {
			c.Protocol = cmp.Or(d.Protocol, ProtocolOpenAI)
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
	case DeepSeek:
		return &s.DeepSeek
	}
	return nil
}

func cliAgent(name string) bool { return name == Claude || name == Codex }

// customConfig is a custom entry with what is not set filled in: auth api_key, protocol
// openai and the default timeout. key, when not empty, is the key from the environment
// (AHTO_AGENTS_<NAME>_API_KEY); it wins over the file, as a variable does everywhere.
func customConfig(c Config, key string) Config {
	c.Auth = cmp.Or(c.Auth, AuthAPIKey)
	c.Protocol = cmp.Or(c.Protocol, ProtocolOpenAI)
	if c.Timeout == 0 {
		c.Timeout = DefaultTimeout
	}
	if key != "" && c.Auth == AuthAPIKey {
		c.APIKey = key
	}
	return c
}

// settingKey is where an agent's settings live under agents: its name, or custom.<name>.
func settingKey(name, kind string) string {
	if kind == KindCustom {
		return "custom." + name
	}
	return name
}

// envName is name as an environment variable segment: upper case, "-" and "." as "_".
func envName(name string) string {
	return strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(name))
}

// CustomKeyEnv is the variable a custom agent's key may come from:
// AHTO_AGENTS_<NAME>_API_KEY, the name in capitals with dashes as underscores.
func CustomKeyEnv(name string) string {
	return "AHTO_AGENTS_" + envName(name) + "_API_KEY"
}

// Validate refuses settings that cannot work or a key that does nothing for an agent.
func (s *Settings) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf("agents."+format, a...)) }
	if !slices.Contains(Names, s.Default) && !s.isCustom(s.Default) {
		bad("default: %q is not one of %v or a custom agent", s.Default, Names)
	}
	if s.RunAs != "" && runtime.GOOS == "windows" {
		bad("run_as: running as another user needs a Unix system")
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
		if c.SandboxMCP && n != Claude {
			bad("%s.sandbox_mcp: only claude runs in a sandbox", n)
		}
		if cliAgent(n) {
			if c.Protocol != "" {
				bad("%s.protocol: a CLI agent speaks its own", n)
			}
			if c.BaseURL != "" {
				if c.Auth != AuthAPIKey {
					bad("%s.base_url: for auth api_key only; a subscription reaches the vendor's API", n)
				} else if !httpsURL(c.BaseURL) {
					bad("%s.base_url: %q is not an https URL", n, c.BaseURL)
				}
			}
			if c.Sandbox != SandboxReadOnly && c.Sandbox != SandboxWorkspaceWrite {
				bad("%s.sandbox: %q, want read_only or workspace_write", n, c.Sandbox)
			}
			if c.Binary == "" {
				bad("%s.binary: empty", n)
			}
			if (n == Claude || n == Codex) && c.Model == "" {
				bad("%s.model: %s is pinned to a model; set model and models", n, n)
			}
			errs = append(errs, checkModels(n, *c)...)
			continue
		}
		errs = append(errs, apiAgent(n, *c)...)
	}
	for _, n := range slices.Sorted(maps.Keys(s.Custom)) {
		key := "custom." + n
		if !sandbox.ValidID(n) {
			bad("%s: a name is 1 to 60 letters, digits and dashes", key)
		}
		if slices.Contains(reserved, n) {
			bad("%s: %q is a built-in name", key, n)
		}
		c := customConfig(s.Custom[n], "")
		if c.Auth != AuthAPIKey && c.Auth != AuthNone {
			bad("%s.auth: %q, want api_key or none", key, c.Auth)
		}
		if c.APIKey != "" && c.Auth != AuthAPIKey {
			bad("%s.api_key: set, but auth is %s", key, c.Auth)
		}
		if c.Timeout < 0 {
			bad("%s.timeout: %s is negative", key, c.Timeout)
		}
		if c.SandboxMCP {
			bad("%s.sandbox_mcp: only claude runs in a sandbox", key)
		}
		errs = append(errs, apiAgent(key, c)...)
	}
	errs = append(errs, s.Dispatch.validate()...)
	s.OSSandbox.validate(bad)
	if s.MaxDetachedPerPerson < 0 || s.MaxDetached < 0 {
		errs = append(errs, errors.New("agents.max_detached_per_person and agents.max_detached: 0 or more"))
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
		if len(m.Headers) > 0 && m.URL == "" {
			bad("mcp.servers.%s.headers: for a url server only; a command gets env", name)
		}
		for h := range m.Headers {
			if h == "" || strings.ContainsAny(h, " :\t\r\n") {
				bad("mcp.servers.%s.headers: %q is not a header name", name, h)
			}
		}
	}
	return errors.Join(errs...)
}

// apiAgent checks the keys of an agent that talks to an API, built-in or custom: key is
// its path under agents. The anthropic protocol runs the claude CLI behind the
// credential proxy, so it needs a key and an https URL.
func apiAgent(key string, c Config) []error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf("agents."+key+"."+format, a...)) }
	if c.Binary != "" {
		bad("binary: an API agent runs no CLI of its own")
	}
	if c.Sandbox != "" {
		bad("sandbox: an API agent runs no commands")
	}
	switch c.Protocol {
	case ProtocolOpenAI:
		if u, err := url.Parse(c.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			bad("base_url: %q is not an http(s) URL", c.BaseURL)
		}
	case ProtocolAnthropic:
		if c.Auth != AuthAPIKey {
			bad("auth: the anthropic protocol runs behind the credential proxy, which needs api_key")
		}
		if !httpsURL(c.BaseURL) {
			bad("base_url: %q is not an https URL; the anthropic protocol needs one", c.BaseURL)
		}
	default:
		bad("protocol: %q, want anthropic or openai", c.Protocol)
	}
	if c.Model == "" {
		bad("model: an API agent needs a model")
	}
	return append(errs, checkModels(key, c)...)
}

// checkModels refuses a default, or an ask default, that is not one of the allowed
// models, and a blank or repeated entry of the list. key is the agent's path under agents.
func checkModels(key string, c Config) []error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf("agents."+key+"."+format, a...)) }
	allowed := c.allowedModels()
	for i, m := range c.Models {
		if strings.TrimSpace(m) == "" {
			bad("models[%d]: empty", i)
		} else if slices.Index(c.Models, m) != i {
			bad("models[%d]: %q is listed twice", i, m)
		}
	}
	if c.Model != "" && !slices.Contains(allowed, c.Model) {
		bad("model: %q is not in models %v", c.Model, allowed)
	}
	if c.AskModel != "" && !slices.Contains(allowed, c.AskModel) {
		bad("ask_model: %q is not in models %v", c.AskModel, allowed)
	}
	return errs
}

// httpsURL says whether raw is a base URL a route may use: https, or http to a loopback
// host (loopback.HTTPSOrLocal).
func httpsURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && loopback.HTTPSOrLocal(u)
}

// isCustom says whether name is a custom agent.
func (s *Settings) isCustom(name string) bool {
	_, ok := s.Custom[name]
	return ok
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
	case "ask_model":
		c.AskModel = str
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
		for _, k := range []string{"enabled", "auth", "model", "ask_model", "sandbox"} {
			keys = append(keys, "agents."+n+"."+k)
		}
	}
	return keys
}

// validate checks the dispatch settings: every peer URL is https, or http on loopback,
// and every repo glob is a valid pattern.
func (d *Dispatch) validate() []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(d.Peers)) {
		if !sandbox.ValidID(name) {
			errs = append(errs, fmt.Errorf("agents.dispatch.peers.%s: a name is 1 to 60 letters, digits and dashes", name))
		}
		if _, err := peerURL(d.Peers[name].URL); err != nil {
			errs = append(errs, fmt.Errorf("agents.dispatch.peers.%s.url: %w", name, err))
		}
		if _, err := peer.Decode(d.Peers[name].PeerID); err != nil {
			errs = append(errs, fmt.Errorf("agents.dispatch.peers.%s.peer_id: %q is not a node id", name, d.Peers[name].PeerID))
		}
	}
	for i, g := range d.Repos {
		if !repoglob.Valid(g) {
			errs = append(errs, fmt.Errorf("agents.dispatch.repos[%d]: %q is not a host/path glob", i, g))
		}
	}
	for i, h := range d.EgressHosts {
		if err := egress.CheckName(h); err != nil {
			errs = append(errs, fmt.Errorf("agents.dispatch.egress_hosts[%d]: %w", i, err))
		}
	}
	if d.MaxRuns < 0 {
		errs = append(errs, errors.New("agents.dispatch.max_runs: 0 or more"))
	}
	return errs
}

// peerURL parses a peer gateway's URL: https, or http to a loopback host, with no path,
// user or query.
func peerURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Hostname() == "" || u.Opaque != "":
		return nil, fmt.Errorf("%q is not a URL", raw)
	case u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "":
		return nil, fmt.Errorf("%q: give the scheme, host and port only", raw)
	case loopback.HTTPSOrLocal(u):
		return u, nil
	case u.Scheme == "http":
		return nil, fmt.Errorf("%q: plain http is for a loopback host only; use https", raw)
	}
	return nil, fmt.Errorf("%q: the scheme is https", raw)
}
