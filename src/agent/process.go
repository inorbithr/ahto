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
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/procgroup"
	"github.com/inorbithr/ahto/src/internal/tail"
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
	runAs   *runUser // when not nil, the CLI runs as this user (agents.run_as)
	dir     string   // empty: a new empty folder, removed after the run
	stdin   string
	timeout time.Duration
	setting string   // the agent's settings key, named when the timeout ends the run
	secrets []string // masked in every event and error (redact.Values)
	done    func()   // when not nil, called once when the run ends or fails to start
}

// timeoutError is the error of a run the agent's timeout ended. It names the setting, so a
// slow model (a local one on a CPU) is not mistaken for a hang.
func timeoutError(setting string, d time.Duration) error {
	return fmt.Errorf("agent: timed out after %s: the run hit agents.%s.timeout; raise it for a slow model", d, setting)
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
		if p.runAs != nil { // the empty folder is the CLI's working folder, so it is the CLI's
			if err := p.runAs.chownDir(d); err != nil {
				cleanup()
				return nil, fmt.Errorf("agent: run_as: %w", err)
			}
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	if p.timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, p.timeout)
	}
	cmd := exec.CommandContext(runCtx, p.path, p.args...) //nolint:gosec // G204: the agent's own CLI, from the config or PATH
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, p.env, waitDelay
	if p.runAs != nil { // the run's own folder is its temp folder, not the gateway's
		cmd.Env = append(slices.Clone(p.env), "TMPDIR="+dir)
	}
	cmd.Stdin = strings.NewReader(p.stdin)
	procgroup.Kill(cmd)
	if p.runAs != nil {
		if err := procgroup.RunAs(cmd, p.runAs.uid, p.runAs.gid); err != nil {
			cancel()
			cleanup()
			return nil, fmt.Errorf("agent: run_as: %w", err)
		}
	}
	errTail := &tail.Buffer{Max: stderrTail}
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
	em := newEmitter(ctx, p.secrets...)
	go func() {
		defer cleanup()
		defer cancel()
		listening, scanErr := feed(out, ps, em)
		if !listening || scanErr != nil {
			cancel()
			_, _ = io.Copy(io.Discard, out)
		}
		waitErr := cmd.Wait()
		text, runErr := ps.result()
		switch {
		case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
			runErr = timeoutError(p.setting, p.timeout)
		case ctx.Err() != nil:
			runErr = ctx.Err()
		case scanErr != nil:
			runErr = fmt.Errorf("agent: reading output: %w", scanErr)
		case runErr != nil && !errors.Is(runErr, errNoResult):
			// The CLI reported its own error.
		case waitErr != nil:
			runErr = fmt.Errorf("agent: %s: %w%s", p.path, waitErr, errTail.Suffix())
		}
		if runErr != nil {
			text = ""
		}
		em.finish(text, runErr, exitCode(cmd.ProcessState))
	}()
	return em.ch, nil
}

// feed reads a CLI's output line by line, passes its JSON lines to ps and sends the
// events they make. It stops at the end of r, at a read error, or once nobody listens
// (listening is then false).
func feed(r io.Reader, ps parser, em *emitter) (listening bool, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	listening = true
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
	return listening, sc.Err()
}

// childEnv is the environment of a CLI run: the childenv.Base variables of ahto's own, the
// ones a CLI names in keep, the ones in set, and RunEnv.
func childEnv(keep []string, set map[string]string) []string {
	add := make([]string, 0, len(set)+1)
	for _, k := range slices.Sorted(maps.Keys(set)) {
		add = append(add, k+"="+set[k])
	}
	return childenv.Build(os.Environ(), slices.Concat(childenv.Base, keep), append(add, RunEnv+"=1")...)
}

// version runs `<path> --version` and returns its first line.
func version(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// ahto-scan: reviewed path is exec.LookPath of the agents.<name>.binary setting, the one argument is the constant --version (study 0063)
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

// exitCode is the exit status of a program that ran, or nil when it did not start or a
// signal ended it.
func exitCode(ps *os.ProcessState) *int {
	if ps == nil || ps.ExitCode() < 0 {
		return nil
	}
	c := ps.ExitCode()
	return &c
}
