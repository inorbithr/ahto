package agent

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"golang.org/x/mod/semver"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/runas"
)

// cliAgentBase is what the CLI drivers share: the settings, finding the binary, the
// readiness check and the credential proxy of API key mode.
type cliAgentBase struct {
	name string
	kind string // KindCLI when empty
	cfg  Config
	mcp  map[string]MCPServer
	on   bool
	api  egress.Route // the provider's API, for API key mode; Value is set per run
	// minKey is the oldest CLI release ("0.167.0") whose API key mode goes through the
	// run's proxy; empty means any. An older CLI is refused in API key mode.
	minKey string

	// runAs is agents.run_as: the user the program runs as (runas.go). Empty runs it as
	// the gateway's own user.
	runAs string

	verMu   sync.Mutex
	ver     string // the CLI's --version line
	verRead bool   // ver is set
}

// keyRoute is the run's credential proxy as a CLI sees it: its URL and the per-run token
// the CLI sends as its API key. The real key stays in ahto; the proxy accepts only the
// token and swaps the real key in on the way out. The zero value means no proxy.
type keyRoute struct{ url, token string }

// setRunAs is called by the registry with agents.run_as.
func (b *cliAgentBase) setRunAs(spec string) { b.runAs = spec }

// runUser resolves agents.run_as and checks its home, which the image makes; nil, nil when
// it is not set. The gateway never makes or changes the home: it is the run user's.
func (b *cliAgentBase) runUser() (*runUser, error) {
	if b.runAs == "" {
		return nil, nil
	}
	u, err := lookupRunUser(b.runAs)
	if err == nil {
		if err = runas.CheckHome(u.home, u.uid); err != nil {
			err = fmt.Errorf("agent: run_as: %w", err)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotReady, err)
	}
	return u, nil
}

func (b *cliAgentBase) Info() Info {
	return Info{Name: b.name, Kind: cmp.Or(b.kind, KindCLI), Auth: b.cfg.Auth, Model: b.cfg.Model, Sandbox: b.cfg.Sandbox, Enabled: b.on, AskModel: b.cfg.AskModel, Models: b.cfg.Models}
}

func (b *cliAgentBase) Check(ctx context.Context) Status {
	if b.cfg.Auth == AuthAPIKey && b.cfg.APIKey == "" {
		return Status{Reason: fmt.Sprintf("auth is api_key but agents.%s.api_key is empty", settingKey(b.name, b.kind))}
	}
	path, err := exec.LookPath(b.cfg.Binary)
	if err != nil {
		return Status{Reason: fmt.Sprintf("%s is not installed or not on PATH", b.cfg.Binary)}
	}
	v, err := version(ctx, path)
	if err != nil {
		return Status{Reason: fmt.Sprintf("%s --version failed: %v", b.cfg.Binary, err)}
	}
	b.verMu.Lock()
	b.ver, b.verRead = v, true
	b.verMu.Unlock()
	if err := b.keyVersionOK(v); err != nil {
		return Status{Reason: err.Error(), Version: v}
	}
	return Status{Ready: true, Version: v}
}

// keyVersionOK reports why API key mode cannot run with the CLI release in line, the
// output of --version, or nil when it can or the agent is in another mode.
func (b *cliAgentBase) keyVersionOK(line string) error {
	if b.cfg.Auth != AuthAPIKey || b.minKey == "" {
		return nil
	}
	f := strings.Fields(line)
	if len(f) == 0 || !semver.IsValid("v"+f[len(f)-1]) {
		return fmt.Errorf("%w: cannot read the %s version from %q; API key mode needs %s or newer", ErrNotReady, b.cfg.Binary, line, b.minKey)
	}
	if got := f[len(f)-1]; semver.Compare("v"+got, "v"+b.minKey) < 0 {
		return fmt.Errorf("%w: %s %s is too old for API key mode, which needs %s or newer; update it or use the subscription", ErrNotReady, b.cfg.Binary, got, b.minKey)
	}
	return nil
}

// keyVersion checks the CLI release before an API key run. The version is read once per
// agent and kept. A CLI that is not found passes here, so start reports it as missing.
func (b *cliAgentBase) keyVersion(ctx context.Context) error {
	if b.cfg.Auth != AuthAPIKey || b.minKey == "" {
		return nil
	}
	b.verMu.Lock()
	defer b.verMu.Unlock()
	if !b.verRead {
		path, err := exec.LookPath(b.cfg.Binary)
		if err != nil {
			return nil
		}
		v, err := version(ctx, path)
		if err != nil {
			return fmt.Errorf("%w: %s --version failed: %w", ErrNotReady, b.cfg.Binary, err)
		}
		b.ver, b.verRead = v, true
	}
	return b.keyVersionOK(b.ver)
}

// start resolves the binary and starts one run of it. done, when not nil, is called once
// when the run ends, or at once when it cannot start.
func (b *cliAgentBase) start(ctx context.Context, t Task, args []string, env []string, stdin string, ps parser, done func(), token string) (<-chan Event, error) {
	u, err := b.runUser()
	if err != nil {
		if done != nil {
			done()
		}
		return nil, err
	}
	return b.startAs(ctx, t, args, env, stdin, ps, done, token, u)
}

// startAs is start for a run as u (nil: the gateway's own user), which the caller resolved
// with runUser so it could hand its own files to u (Run of claude does).
func (b *cliAgentBase) startAs(ctx context.Context, t Task, args []string, env []string, stdin string, ps parser, done func(), token string, u *runUser) (<-chan Event, error) {
	if done == nil {
		done = func() {}
	}
	if !b.on {
		done()
		return nil, ErrDisabled
	}
	if b.cfg.Auth == AuthAPIKey && b.cfg.APIKey == "" {
		done()
		return nil, fmt.Errorf("%w: agents.%s.api_key is empty", ErrNotReady, settingKey(b.name, b.kind))
	}
	path, err := exec.LookPath(b.cfg.Binary)
	if err != nil {
		done()
		return nil, fmt.Errorf("%w: %s is not installed", ErrNotReady, b.cfg.Binary)
	}
	dir := t.Dir
	if u != nil {
		if path, args, env, err = u.command(path, args, env, dir); err != nil {
			done()
			return nil, err
		}
		dir = "" // the helper sets the working folder
	}
	return runProcess(ctx, proc{path: path, args: args, env: env, runAs: u, dir: dir, stdin: stdin, timeout: b.cfg.Timeout, setting: settingKey(b.name, b.kind), done: done, secrets: agentSecrets(b.cfg, b.mcp, token)}, ps)
}

// keyProxy starts the run's credential proxy in API key mode: a Route to b.api whose
// header carries value, the real key in the form the API wants. It first checks the CLI
// release. It returns the proxy's URL and token, and its Close to hand to start as done.
// In any other mode, or when the run cannot start anyway, it returns a zero keyRoute and
// nil.
func (b *cliAgentBase) keyProxy(ctx context.Context, value string) (keyRoute, func(), error) {
	if b.cfg.Auth != AuthAPIKey || b.cfg.APIKey == "" || !b.on {
		return keyRoute{}, nil, nil
	}
	if err := b.keyVersion(ctx); err != nil {
		return keyRoute{}, nil, err
	}
	r := b.api
	r.Value = value
	proxy, err := egress.Start(ctx, r)
	if err != nil {
		return keyRoute{}, nil, fmt.Errorf("agent: starting the credential proxy: %w", err)
	}
	return keyRoute{url: proxy.URL(), token: proxy.Token()}, proxy.Close, nil
}

// proxyEnv is what a CLI in API key mode gets on top of its proxy's URL: the run's token
// in keyVar, and 127.0.0.1 in front of NO_PROXY so an HTTP proxy in the environment does
// not capture the call to the local one.
func proxyEnv(keyVar, token string) map[string]string {
	set := map[string]string{keyVar: token}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		set[k] = strings.TrimSuffix("127.0.0.1,"+os.Getenv(k), ",")
	}
	return set
}

func (b *cliAgentBase) model(t Task) string {
	if t.Model != "" {
		return t.Model
	}
	return b.cfg.DefaultModel(t.Job)
}
