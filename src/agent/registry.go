package agent

import (
	"context"
	"net/http"
	"os"
	"sync"
)

// Options are what a Registry needs besides the settings.
type Options struct {
	// Version is ahto's version, given to MCP servers.
	Version string
	// HTTP is the client of the chat agents; nil means http.DefaultClient.
	HTTP *http.Client
	// Getenv reads the key of a custom agent (CustomKeyEnv); nil means os.Getenv.
	Getenv func(string) string
	// SavedMCP, when set, reads agents.mcp.servers as the settings give it now, a saved
	// change included, so TestMCPServer tests what a restart will run. Nil, or an error,
	// leaves the servers of the last Reload.
	SavedMCP func(ctx context.Context) (map[string]MCPServer, error)
}

// Registry holds the agents of the current settings. Reload swaps them all at once; a
// run already started keeps the agent it started with.
type Registry struct {
	opts Options

	mu       sync.RWMutex
	agents   map[string]Agent
	order    []string // Names, then the custom agents by name
	fallback string
	dispatch Dispatch
	// detach are the caps on detached runs (agents.max_detached_per_person, agents.max_detached).
	detachPerson, detachGateway int
	taskRuns                    bool                 // agents.task_runs
	mcp                         map[string]MCPServer // every server of agents.mcp.servers, enabled or not
}

// NewRegistry builds the agents of s.
func NewRegistry(s Settings, opts Options) *Registry {
	r := &Registry{opts: opts}
	r.Reload(s)
	return r
}

// Reload builds the agents of s and replaces the ones in use. Inside a run (RunEnv is
// set) every agent is off, so an agent that starts ahto cannot start agents through it.
func (r *Registry) Reload(s Settings) {
	all := s.Enabled && os.Getenv(RunEnv) == ""
	mcp := activeMCP(s.MCP.Servers)
	getenv := r.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	order := append([]string(nil), Names...)
	agents := make(map[string]Agent, len(Names)+len(s.Custom))
	for _, n := range Names {
		cfg := *s.Get(n)
		on := all && cfg.Enabled
		switch n {
		case Claude:
			agents[n] = newClaude(cfg, mcp, on)
		case Codex:
			agents[n] = newCodex(cfg, mcp, on)
		default:
			agents[n] = r.api(n, KindChat, cfg, s.Claude.Binary, mcp, on)
		}
	}
	for _, n := range sortedKeys(s.Custom) {
		if agents[n] != nil {
			continue // Validate refuses a custom name that is a built-in
		}
		cfg := customConfig(s.Custom[n], getenv(CustomKeyEnv(n)))
		agents[n] = r.api(n, KindCustom, cfg, s.Claude.Binary, mcp, all && cfg.Enabled)
		order = append(order, n)
	}
	for _, a := range agents {
		if c, ok := a.(interface{ setRunAs(string) }); ok {
			c.setRunAs(s.RunAs)
		}
	}
	r.mu.Lock()
	r.agents, r.order, r.fallback, r.dispatch, r.mcp = agents, order, s.Default, s.Dispatch, s.MCP.Servers
	r.detachPerson, r.detachGateway, r.taskRuns = s.MaxDetachedPerPerson, s.MaxDetached, s.TaskRuns
	r.mu.Unlock()
}

// api builds an API agent by its protocol: anthropic runs the claude CLI in API key mode
// with base_url behind the run's credential proxy, openai the chat driver. These are the
// only two drivers; there is no third path (RFC 0016).
func (r *Registry) api(name, kind string, cfg Config, claude string, mcp map[string]MCPServer, on bool) Agent {
	if cfg.Protocol == ProtocolAnthropic {
		cfg.Binary = claude
		return newClaudeAs(name, kind, cfg, mcp, on)
	}
	a := newChat(name, cfg, mcp, on, r.opts.HTTP, r.opts.Version)
	a.kind = kind
	return a
}

// TaskRuns is agents.task_runs in use.
func (r *Registry) TaskRuns() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.taskRuns
}

// Dispatch is the dispatch settings in use (RFC 0030).
func (r *Registry) Dispatch() Dispatch {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.dispatch
}

// DetachLimits are the caps on detached runs in use: per person and for the gateway.
func (r *Registry) DetachLimits() (person, gateway int) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.detachPerson, r.detachGateway
}

// MCPServer is the server of that name under agents.mcp.servers, enabled or not: as the
// settings give it now (Options.SavedMCP), else as the agents run it.
func (r *Registry) MCPServer(ctx context.Context, name string) (MCPServer, bool) {
	if r.opts.SavedMCP != nil {
		if m, err := r.opts.SavedMCP(ctx); err == nil {
			s, ok := m[name]
			return s, ok
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.mcp[name]
	return m, ok
}

// Default is the name of the agent "default" means.
func (r *Registry) Default() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.fallback
}

// Get is the agent of a name; "" and "default" are the default agent.
func (r *Registry) Get(name string) (Agent, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if name == "" || name == "default" {
		name = r.fallback
	}
	a, ok := r.agents[name]
	if !ok {
		return nil, ErrUnknown
	}
	return a, nil
}

// Listed is an agent with its status.
type Listed struct {
	Info
	Status
}

// List checks every agent at once and answers in the order of Names, then the custom
// agents by name. A disabled agent is not checked.
func (r *Registry) List(ctx context.Context) []Listed {
	r.mu.RLock()
	agents := make([]Agent, 0, len(r.order))
	for _, n := range r.order {
		agents = append(agents, r.agents[n])
	}
	r.mu.RUnlock()
	out := make([]Listed, len(agents))
	var wg sync.WaitGroup
	for i, a := range agents {
		out[i].Info = a.Info()
		if !out[i].Enabled {
			out[i].Reason = "disabled in the settings"
			continue
		}
		wg.Go(func() { out[i].Status = a.Check(ctx) })
	}
	wg.Wait()
	return out
}
