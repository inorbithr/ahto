package agent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
)

// RunEnv is set in the environment of every agent ahto starts. A registry that finds it
// set turns every agent off, so an agent cannot start ahto agents in turn.
const RunEnv = "AHTO_AGENT_RUN"

// errNoResult is a parser's error when the CLI stopped before its final line. A CLI that
// also exited non-zero is then reported with its exit status and stderr instead.
var errNoResult = errors.New("agent: the CLI ended without a result")

// parser turns the JSON lines of one CLI run into events.
type parser interface {
	// line reads one line of the CLI's output.
	line(b []byte) []Event
	// result is the final answer, or the error the CLI reported.
	result() (string, error)
}

// proc is one CLI run.
type proc struct {
	path    string
	args    []string
	env     []string
	dir     string // empty: a new empty folder, removed after the run
	stdin   string
	timeout time.Duration
	done    func() // when not nil, called once when the run ends or fails to start
}

const (
	maxLine    = 8 << 20 // the longest JSON line read from a CLI
	stderrTail = 4 << 10 // how much of stderr an error keeps
	waitDelay  = 5 * time.Second
)

// runProcess starts the CLI and streams the events its parser makes.
func runProcess(ctx context.Context, p proc, ps parser) (<-chan Event, error) {
	done := p.done
	if done == nil {
		done = func() {}
	}
	dir, cleanup := p.dir, done
	if dir == "" {
		d, err := os.MkdirTemp("", "ahto-agent-*")
		if err != nil {
			done()
			return nil, err
		}
		dir, cleanup = d, func() { _ = os.RemoveAll(d); done() }
	}
	runCtx, cancel := context.WithCancel(ctx)
	if p.timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, p.timeout)
	}
	cmd := exec.CommandContext(runCtx, p.path, p.args...) //nolint:gosec // G204: the agent's own CLI, from the config or PATH
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, p.env, waitDelay
	cmd.Stdin = strings.NewReader(p.stdin)
	group(cmd)
	errTail := &tail{max: stderrTail}
	cmd.Stderr = errTail
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		cleanup()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		cleanup()
		return nil, fmt.Errorf("agent: starting %s: %w", p.path, err)
	}
	em := newEmitter(ctx)
	go func() {
		defer cleanup()
		defer cancel()
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64<<10), maxLine)
		listening := true
		for listening && sc.Scan() {
			b := bytes.TrimSpace(sc.Bytes())
			if len(b) == 0 || b[0] != '{' {
				continue
			}
			for _, ev := range ps.line(b) {
				if listening = em.send(ev); !listening {
					break
				}
			}
		}
		scanErr := sc.Err()
		if !listening || scanErr != nil {
			cancel()
			_, _ = io.Copy(io.Discard, out)
		}
		waitErr := cmd.Wait()
		text, runErr := ps.result()
		switch {
		case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
			runErr = fmt.Errorf("agent: timed out after %s", p.timeout)
		case ctx.Err() != nil:
			runErr = ctx.Err()
		case scanErr != nil:
			runErr = fmt.Errorf("agent: reading output: %w", scanErr)
		case runErr != nil && !errors.Is(runErr, errNoResult):
			// The CLI reported its own error.
		case waitErr != nil:
			runErr = fmt.Errorf("agent: %s: %w%s", p.path, waitErr, errTail.suffix())
		}
		if runErr != nil {
			text = ""
		}
		em.finish(text, runErr, exitCode(cmd.ProcessState))
	}()
	return em.ch, nil
}

// agentEnv are the variables of ahto's own environment that every program an agent run
// starts gets: what it needs to start, find the user's files and reach the network.
// Everything else, such as cloud keys or tokens in ahto's environment, is dropped.
var agentEnv = slices.Concat([]string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "TMPDIR", "TZ", "LANG", "LC_*",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"SSH_AUTH_SOCK", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	// Windows needs these to start a program and find the user's folders.
	"SYSTEMROOT", "COMSPEC", "PATHEXT", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP",
}, childenv.Proxy)

// childEnv is the environment of a CLI run: the agentEnv variables of ahto's own, the
// ones a CLI names in keep, the ones in set, and RunEnv.
func childEnv(keep []string, set map[string]string) []string {
	add := make([]string, 0, len(set)+1)
	for _, k := range slices.Sorted(maps.Keys(set)) {
		add = append(add, k+"="+set[k])
	}
	return childenv.Build(os.Environ(), slices.Concat(agentEnv, keep), append(add, RunEnv+"=1")...)
}

// version runs `<path> --version` and returns its first line.
func version(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = childEnv(nil, nil)
	cmd.WaitDelay = time.Second
	b, err := cmd.Output()
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return first, nil
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append(t.b[:0], t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tail) suffix() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := strings.TrimSpace(string(t.b))
	if s == "" {
		return ""
	}
	return ": " + s
}

// exitCode is the exit status of a program that ran, or nil when it did not start or a
// signal ended it.
func exitCode(ps *os.ProcessState) *int {
	if ps == nil || ps.ExitCode() < 0 {
		return nil
	}
	c := ps.ExitCode()
	return &c
}
