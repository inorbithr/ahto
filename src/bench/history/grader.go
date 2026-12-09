package history

// The fix family's grader runs a task's test command on code the agent edited. It gets its own
// environment (never the bench's), a fresh HOME, and no network where the platform can enforce
// that (RFC 0031, issue 1355, PR 1373). What the tests need from the network is fetched before
// the agent runs (prefetchFix), in the same HOME the grader then uses.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
)

// Python is the Lang of a fix task whose tests run through uv and pytest; an empty Lang is Go.
const Python = "python"

// graderLang is what the grader and the prefetch of one language get.
type graderLang struct {
	// pass are the names of bench variables the tests may see, beyond PATH. Names only: a
	// variable that reads as a secret is never a toolchain variable (TestGraderNamesAreNotSecrets).
	pass []string
	// set are fixed variables of the grading run: they keep the tools from reaching for the
	// network the run does not have.
	set []string
	// prefetch runs in the clean clone before the agent, with the network, in the grader's HOME.
	prefetch string
}

// miseNames let a mise shim on PATH find its install under the fresh HOME: folders, not secrets.
var miseNames = []string{"MISE_DATA_DIR", "MISE_CONFIG_DIR"}

var graderLangs = map[string]graderLang{
	"": { // Go
		pass:     append([]string{"GOFLAGS", "GOTOOLCHAIN", "GOROOT"}, miseNames...),
		set:      []string{"GOPROXY=off"},
		prefetch: "{ [ ! -f go.mod ] || go mod download; } && { go test -count=1 -run '^$' ./... >/dev/null 2>&1 || true; }",
	},
	Python: {
		pass:     append([]string{"UV_PYTHON"}, miseNames...),
		set:      []string{"UV_OFFLINE=1"},
		prefetch: "SETUPTOOLS_SCM_PRETEND_VERSION=0.0.0 uv run --no-project --python 3.13 --with-editable . --with pytest --with freezegun pytest --version",
	},
	Rust: {
		pass: append([]string{"RUSTUP_HOME", "RUSTUP_TOOLCHAIN"}, miseNames...),
		// CARGO_HOME is the fresh one (HOME/.cargo), not the user's: that folder can hold credentials.
		set:      []string{"CARGO_NET_OFFLINE=true"},
		prefetch: "cargo fetch --locked",
	},
}

// graderSpec is the language's spec for t; a task of an unknown language has none.
func graderSpec(t Task) (graderLang, bool) {
	l, ok := graderLangs[t.Lang]
	return l, ok
}

// graderEnv is the whole environment of t's test command (or, with online, its prefetch):
// PATH, the fresh HOME and TMPDIR, the toolchain names of its language and the task's own
// TestEnv, and the language's fixed settings. Nothing else of parent passes, so a variable
// of the bench (a token, a cloud key, a canary) is absent. online adds the proxy and
// certificate settings the prefetch needs.
func graderEnv(parent []string, t Task, home string, online bool) []string {
	l, _ := graderSpec(t)
	keep := append(append([]string{"PATH"}, l.pass...), t.TestEnv...)
	set := []string{"HOME=" + home, "TMPDIR=" + filepath.Join(home, "tmp")}
	if online {
		keep = append(keep, childenv.Proxy...)
		keep = append(keep, "SSL_CERT_FILE", "SSL_CERT_DIR")
		if t.Lang == "" { // Go fetches through the proxy the bench's user chose
			keep = append(keep, "GOPROXY", "GONOSUMDB", "GOSUMDB")
		}
		return childenv.Build(parent, keep, set...)
	}
	return childenv.Build(parent, keep, append(set, l.set...)...)
}

// graderHome is the fresh HOME of the run in dir: next to the clone, never inside it.
func graderHome(dir string) string { return filepath.Clean(dir) + ".home" }

// removeHome deletes a grader HOME; the Go module cache is read-only, so it is made writable first.
func removeHome(home string) {
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700) //nolint:gosec // a folder of our own temp HOME, made writable to delete it
		}
		return nil
	})
	_ = os.RemoveAll(home)
}

// prefetchFix fetches what t's tests need from the network into the run's grader HOME. It runs
// in the clean clone, before the agent: never on code the agent wrote. A task of a language
// with no prefetch has nothing to fetch.
func (b *bench) prefetchFix(ctx context.Context, t Task, dir string) error {
	l, ok := graderSpec(t)
	if !ok || l.prefetch == "" {
		return nil
	}
	home := graderHome(dir)
	if err := os.MkdirAll(filepath.Join(home, "tmp"), 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, fixTestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-c", l.prefetch) //nolint:gosec // the language's fixed command, on the clean clone
	cmd.Dir, cmd.Env = dir, graderEnv(os.Environ(), t, home, true)
	if out, err := cmd.CombinedOutput(); err != nil {
		removeHome(home)
		return fmt.Errorf("fetching what %s's tests need: %w: %s", t.ID, err, tail(strings.TrimSpace(string(out)), 300))
	}
	return nil
}

// ErrNoNetworkIsolation is a platform that cannot take the network away from the grader.
var ErrNoNetworkIsolation = errors.New("the grader's network cannot be switched off here")

// graderCmd is the task's test command with the isolation of this platform (grader_*.go). It
// returns ErrNoNetworkIsolation (wrapped) where there is none and open is false.
func graderCmd(ctx context.Context, script, dir string, env []string, open bool) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, "bash", "-c", script) //nolint:gosec // the task's own command
	cmd.Dir, cmd.Env = dir, env
	if open {
		return cmd, nil
	}
	if err := isolateNetwork(cmd); err != nil {
		return nil, err
	}
	return cmd, nil
}

// CheckGraderNetwork proves the platform's isolation holds: a command run the way the grader
// is run cannot connect to a listener on this host's loopback, and the same command without
// the isolation can (so the probe itself works). Run at setup, before any fix task.
func CheckGraderNetwork(ctx context.Context) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	script := fmt.Sprintf("(exec 3<>/dev/tcp/127.0.0.1/%d) 2>/dev/null && exit 7; exit 0", ln.Addr().(*net.TCPAddr).Port)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	exit := func(open bool) (int, error) {
		cmd, err := graderCmd(ctx, script, os.TempDir(), []string{"PATH=" + os.Getenv("PATH")}, open)
		if err != nil {
			return 0, err
		}
		err = cmd.Run()
		var ee *exec.ExitError
		switch {
		case err == nil:
			return 0, nil
		case errors.As(err, &ee):
			return ee.ExitCode(), nil
		}
		return 0, err
	}
	if code, err := exit(true); err != nil {
		return fmt.Errorf("the network probe does not work here: %w", err)
	} else if code != 7 {
		return fmt.Errorf("the network probe does not work here: the open control exited %d, not 7", code)
	}
	code, err := exit(false)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrNoNetworkIsolation, err)
	case code != 0:
		return fmt.Errorf("%w: a grader command still reached a loopback listener", ErrNoNetworkIsolation)
	}
	return nil
}

// setupGrader checks the isolation once when a fix task is selected. Where it cannot be
// enforced, the run is refused unless -grader-network-open says the network is open.
func (b *bench) setupGrader(ctx context.Context, ts []Task) error {
	if !hasFix(ts) || b.f.GraderNetworkOpen {
		return nil
	}
	if err := CheckGraderNetwork(ctx); err != nil {
		return fmt.Errorf("fix tasks run the agent's code in the grader: %w; run on Linux, or pass -grader-network-open to say the grader has the network", err)
	}
	return nil
}

func hasFix(ts []Task) bool {
	for _, t := range ts {
		if t.Family == Fix {
			return true
		}
	}
	return false
}

// runGrader runs t's test command in dir with the grader's environment and isolation, and
// removes the run's HOME after.
func (b *bench) runGrader(ctx context.Context, t Task, dir string) (string, bool) {
	home := graderHome(dir)
	if err := os.MkdirAll(filepath.Join(home, "tmp"), 0o700); err != nil {
		return err.Error(), false
	}
	defer removeHome(home)
	ctx, cancel := context.WithTimeout(ctx, fixTestTimeout)
	defer cancel()
	cmd, err := graderCmd(ctx, t.TestCmd, dir, graderEnv(os.Environ(), t, home, false), b.f.GraderNetworkOpen)
	if err != nil {
		return err.Error(), false
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	return tail(strings.TrimSpace(out.String()), 600), err == nil
}
