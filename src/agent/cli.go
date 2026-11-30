package agent

import (
	"context"
	"fmt"
	"os/exec"
)

// cliAgentBase is what the CLI drivers share: the settings, finding the binary, and the
// readiness check.
type cliAgentBase struct {
	name string
	cfg  Config
	mcp  map[string]MCPServer
	on   bool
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

func (b *cliAgentBase) model(t Task) string {
	if t.Model != "" {
		return t.Model
	}
	return b.cfg.Model
}
