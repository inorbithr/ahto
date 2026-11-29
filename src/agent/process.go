package agent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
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
}

const (
	maxLine    = 8 << 20 // the longest JSON line read from a CLI
	stderrTail = 4 << 10 // how much of stderr an error keeps
	waitDelay  = 5 * time.Second
)

// runProcess starts the CLI and streams the events its parser makes.
func runProcess(ctx context.Context, p proc, ps parser) (<-chan Event, error) {
	dir, cleanup := p.dir, func() {}
	if dir == "" {
		d, err := os.MkdirTemp("", "ahto-agent-*")
		if err != nil {
			return nil, err
		}
		dir, cleanup = d, func() { _ = os.RemoveAll(d) }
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
		em.finish(text, runErr)
	}()
	return em.ch, nil
}

// childEnv is the environment of a CLI run: ahto's own, without the variables in drop,
// with the ones in set, and with RunEnv.
func childEnv(drop []string, set map[string]string) []string {
	skip := map[string]bool{RunEnv: true}
	for _, k := range drop {
		skip[k] = true
	}
	for k := range set {
		skip[k] = true
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !skip[k] {
			env = append(env, kv)
		}
	}
	for k, v := range set {
		env = append(env, k+"="+v)
	}
	return append(env, RunEnv+"=1")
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
