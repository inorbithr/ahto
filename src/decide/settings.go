package decide

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/loopback"
)

// The providers.
const (
	Local = "local"
	Jev   = "jev"
	Agent = "agent"
	Human = "human"
)

// The defaults of Settings.
const (
	DefaultBaseURL   = "http://127.0.0.1:8786"
	DefaultThreshold = 0.6
	DefaultTimeout   = 10 * time.Second
	DefaultHumanWait = 10 * time.Minute
	DefaultJevURL    = "https://api.edenai.run"
	DefaultJevModel  = "typesafe/jev-latest"
)

// Settings are the decide section of the config.
type Settings struct {
	// Provider answers a decision that names none: agent (default), local, jev or human, or an order such as agent,human: the first answers and
	// each later one is asked only the questions the one before abstained.
	Provider string `yaml:"provider"`
	// BaseURL is the local sidecar's address, used only when provider is local. It must be on this machine. Default
	// DefaultBaseURL.
	BaseURL string `yaml:"base_url"`
	// Threshold is the confidence under which an answer abstains, 0 to 1. Default
	// DefaultThreshold.
	Threshold float64 `yaml:"threshold"`
	// Timeout is how long a provider has to answer. Default DefaultTimeout.
	Timeout time.Duration `yaml:"timeout"`
	// Fallback is the provider asked when the local one cannot be reached: "" for none
	// (default) or agent. The hosted provider is never a fallback, and nothing falls back
	// from it.
	Fallback string `yaml:"fallback"`
	// Jev is the hosted provider. Off until it has a key.
	Jev JevSettings `yaml:"jev"`
	// Agent is the agent the agent provider asks.
	Agent AgentSettings `yaml:"agent"`
	// Human is the human provider. Off until it has a command.
	Human HumanSettings `yaml:"human"`
}

// JevSettings configure the hosted provider (TypeSafe Jev through Eden AI).
type JevSettings struct {
	// APIKey is the key. It turns the provider on; AHTO_DECIDE_JEV_API_KEY. It is a secret:
	// shown as a fingerprint, never as itself.
	APIKey string `yaml:"api_key"`
	// BaseURL is Eden AI's address. Must be https. Default DefaultJevURL.
	BaseURL string `yaml:"base_url"`
	// Model is the model to ask. Default DefaultJevModel.
	Model string `yaml:"model"`
}

// AgentSettings configure the agent provider. It uses the agent service's ask path, so
// the model is agents.<name>.ask_model, and agents must be enabled.
type AgentSettings struct {
	// Name is the agent to ask, or "default". Default "default".
	Name string `yaml:"name"`
}

// HumanSettings configure the human provider.
type HumanSettings struct {
	// Command is the program that shows the questions to a person and prints their answer
	// (see CommandApprover). It turns the provider on.
	Command []string `yaml:"command"`
	// Timeout is how long a person has to answer before every question abstains. It
	// replaces decide.timeout for this provider. Default DefaultHumanWait.
	Timeout time.Duration `yaml:"timeout"`
}

// SetDefaults fills the defaults.
func (s *Settings) SetDefaults() {
	s.Provider, s.BaseURL, s.Threshold, s.Timeout = Agent, DefaultBaseURL, DefaultThreshold, DefaultTimeout
	s.Jev.BaseURL, s.Jev.Model = DefaultJevURL, DefaultJevModel
	s.Agent.Name = "default"
	s.Human.Timeout = DefaultHumanWait
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	names := strings.Split(s.Provider, ",")
	for _, n := range names {
		switch n {
		case Local, Jev, Agent, Human:
		default:
			bad("decide.provider: %q, want local, jev, agent or human, or an order such as agent,human", n)
		}
	}
	if slices.Contains(names, Human) && len(s.Human.Command) == 0 {
		bad("decide.provider is human, but decide.human.command is not set")
	}
	if s.Human.Timeout < time.Second {
		bad("decide.human.timeout %s is under 1s", s.Human.Timeout)
	}
	if slices.Contains(names, Jev) && s.Jev.APIKey == "" {
		bad("decide.provider is jev, but decide.jev.api_key is not set")
	}
	switch s.Fallback {
	case "", Agent:
	default:
		bad("decide.fallback: %q, want empty or agent", s.Fallback)
	}
	if s.Threshold < 0 || s.Threshold > 1 {
		bad("decide.threshold %v is not between 0 and 1", s.Threshold)
	}
	if s.Timeout < 100*time.Millisecond {
		bad("decide.timeout %s is under 100ms", s.Timeout)
	}
	if u, err := parseURL(s.BaseURL); err != nil {
		bad("decide.base_url: %v", err)
	} else if !loopback.Host(u.Hostname()) {
		bad("decide.base_url %s is not on this machine: the local provider is a sidecar on loopback; use decide.provider jev for a hosted one", s.BaseURL)
	}
	if u, err := parseURL(s.Jev.BaseURL); err != nil {
		bad("decide.jev.base_url: %v", err)
	} else if u.Scheme != "https" && !loopback.Host(u.Hostname()) {
		bad("decide.jev.base_url %s must be https", s.Jev.BaseURL)
	}
	if s.Jev.Model == "" {
		bad("decide.jev.model is empty")
	}
	if s.Agent.Name == "" {
		bad("decide.agent.name is empty")
	}
	return errors.Join(errs...)
}

// parseURL reads an http or https base URL with a host and no credentials.
func parseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, errors.New("not a URL")
	case u.Scheme != "http" && u.Scheme != "https", u.Hostname() == "":
		return nil, fmt.Errorf("%q is not an http or https URL with a host", raw)
	case u.User != nil:
		return nil, errors.New("holds a user name or password; keys go in decide.jev.api_key")
	}
	return u, nil
}
