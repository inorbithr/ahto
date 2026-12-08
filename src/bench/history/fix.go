package history

// The fix family asks an agent to repair a real bug of a public repository and grades the
// result by running the tests the upstream fix commit added (Study 0009, issue 1220). The
// plain and ahto git arms run it unchanged except for two things: the agent also has Edit and
// Write, and each run works in its own copy of the clone, because the run changes it.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/agent"
)

// fixTestTimeout bounds the grading run of a task's tests.
const fixTestTimeout = 10 * time.Minute

// runFix is run for a fix task: a private copy of the clone, the agent in it, the tests, and
// the copy removed. There is no clone check: the run is meant to change the files.
func (b *bench) runFix(ctx context.Context, rec Record, t Task, at agent.Task, a agent.Agent) (Record, error) {
	dir, err := os.MkdirTemp(b.f.Work, "fix-")
	if err != nil {
		return rec, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--no-hardlinks", b.clones[t.RepoID], dir).CombinedOutput(); err != nil { //nolint:gosec // git with paths the bench made
		return rec, fmt.Errorf("copying the clone: %w: %s", err, shorten(string(out), 200))
	}
	at.Dir = dir
	return b.execute(ctx, rec, t, at, a, nil)
}

// gradeFix puts the fix commit's test files over the run's copy and runs the task's test
// command there. It passes when the command exits zero; the answer is what it printed last.
func (b *bench) gradeFix(ctx context.Context, t Task, dir string) (string, bool) {
	mirror := mirrorOf(b.f.Lake, t).dir
	for _, p := range t.Tests {
		blob, err := exec.CommandContext(ctx, "git", "-C", mirror, "show", t.Fix+":"+p).Output() //nolint:gosec // git with the task's own paths
		if err != nil {
			return "no test file " + p + " at the fix: " + err.Error(), false
		}
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err.Error(), false
		}
		if err := os.WriteFile(dst, blob, 0o644); err != nil { //nolint:gosec // a source file of a clone
			return err.Error(), false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, fixTestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-c", t.TestCmd) //nolint:gosec // the task's own command
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return tail(strings.TrimSpace(out.String()), 600), err == nil
}
