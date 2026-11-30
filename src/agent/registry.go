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
}

// Registry holds the agents of the current settings. Reload swaps them all at once; a
// run already started keeps the agent it started with.
type Registry struct {
	opts Options

	mu       sync.RWMutex
	agents   map[string]Agent
	fallback string
	dispatch Dispatch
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
	mcp := s.MCP.Servers
	agents := make(map[string]Agent, len(Names))
	for _, n := range Names {
		cfg := *s.Get(n)
		on := all && cfg.Enabled
		switch n {
		case Claude:
			agents[n] = newClaude(cfg, mcp, on)
		case Codex:
			agents[n] = newCodex(cfg, mcp, on)
		default:
			agents[n] = newChat(n, cfg, mcp, on, r.opts.HTTP, r.opts.Version)
		}
	}
	r.mu.Lock()
	r.agents, r.fallback, r.dispatch = agents, s.Default, s.Dispatch
	r.mu.Unlock()
}

// Dispatch is the dispatch settings in use (RFC 0030).
func (r *Registry) Dispatch() Dispatch {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.dispatch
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

// List checks every agent at once and answers in the order of Names. A disabled agent is
// not checked.
func (r *Registry) List(ctx context.Context) []Listed {
	r.mu.RLock()
	agents := make([]Agent, 0, len(Names))
	for _, n := range Names {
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
