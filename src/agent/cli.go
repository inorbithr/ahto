package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/inorbithr/ahto/src/egress"
)

// apiKeyPlaceholder is the key a CLI holds in API key mode. The real key stays in ahto:
// the run's credential proxy swaps it in on the way out.
const apiKeyPlaceholder = "ahto-egress-placeholder" //nolint:gosec // G101: a placeholder, not a credential

// cliAgentBase is what the CLI drivers share: the settings, finding the binary, the
// readiness check and the credential proxy of API key mode.
type cliAgentBase struct {
	name string
	cfg  Config
	mcp  map[string]MCPServer
	on   bool
	api  egress.Route // the provider's API, for API key mode; Value is set per run
}

func (b *cliAgentBase) Info() Info {
	return Info{Name: b.name, Kind: KindCLI, Auth: b.cfg.Auth, Model: b.cfg.Model, Sandbox: b.cfg.Sandbox, Enabled: b.on}
}

func (b *cliAgentBase) Check(ctx context.Context) Status {
	if b.cfg.Auth == AuthAPIKey && b.cfg.APIKey == "" {
		return Status{Reason: fmt.Sprintf("auth is api_key but agents.%s.api_key is empty", b.name)}
	}
	path, err := exec.LookPath(b.cfg.Binary)
	if err != nil {
		return Status{Reason: fmt.Sprintf("%s is not installed or not on PATH", b.cfg.Binary)}
	}
	v, err := version(ctx, path)
	if err != nil {
		return Status{Reason: fmt.Sprintf("%s --version failed: %v", b.cfg.Binary, err)}
	}
	return Status{Ready: true, Version: v}
}

// start resolves the binary and starts one run of it. done, when not nil, is called once
// when the run ends, or at once when it cannot start.
func (b *cliAgentBase) start(ctx context.Context, t Task, args []string, env []string, stdin string, ps parser, done func()) (<-chan Event, error) {
	if done == nil {
		done = func() {}
	}
	if !b.on {
		done()
		return nil, ErrDisabled
	}
	if b.cfg.Auth == AuthAPIKey && b.cfg.APIKey == "" {
		done()
		return nil, fmt.Errorf("%w: agents.%s.api_key is empty", ErrNotReady, b.name)
	}
	path, err := exec.LookPath(b.cfg.Binary)
	if err != nil {
		done()
		return nil, fmt.Errorf("%w: %s is not installed", ErrNotReady, b.cfg.Binary)
	}
	return runProcess(ctx, proc{path: path, args: args, env: env, dir: t.Dir, stdin: stdin, timeout: b.cfg.Timeout, done: done}, ps)
}

// keyProxy starts the run's credential proxy in API key mode: a Route to b.api whose
// header carries value, the real key in the form the API wants. It returns the proxy's
// URL and its Close, to hand to start as done. In any other mode, or when the run cannot
// start anyway, it returns "" and nil.
func (b *cliAgentBase) keyProxy(ctx context.Context, value string) (string, func(), error) {
	if b.cfg.Auth != AuthAPIKey || b.cfg.APIKey == "" || !b.on {
		return "", nil, nil
	}
	r := b.api
	r.Value = value
	proxy, err := egress.Start(ctx, r)
	if err != nil {
		return "", nil, fmt.Errorf("agent: starting the credential proxy: %w", err)
	}
	return proxy.URL(), proxy.Close, nil
}

// proxyEnv is what a CLI in API key mode gets on top of its proxy's URL: the placeholder
// in keyVar, and 127.0.0.1 in front of NO_PROXY so an HTTP proxy in the environment does
// not capture the call to the local one.
func proxyEnv(keyVar string) map[string]string {
	set := map[string]string{keyVar: apiKeyPlaceholder}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		set[k] = strings.TrimSuffix("127.0.0.1,"+os.Getenv(k), ",")
	}
	return set
}

func (b *cliAgentBase) model(t Task) string {
	if t.Model != "" {
		return t.Model
	}
	return b.cfg.Model
}
