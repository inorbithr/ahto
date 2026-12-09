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

var graderLangs = map[string]graderLang{
	"": { // Go
		pass:     []string{"GOFLAGS", "GOTOOLCHAIN"},
		set:      []string{"GOPROXY=off"},
		prefetch: "{ [ ! -f go.mod ] || go mod download; } && { go test -count=1 -run '^$' ./... >/dev/null 2>&1 || true; }",
	},
	Python: {
		pass:     []string{"UV_PYTHON"},
		set:      []string{"UV_OFFLINE=1"},
		prefetch: "SETUPTOOLS_SCM_PRETEND_VERSION=0.0.0 uv run --no-project --python 3.13 --with-editable . --with pytest --with freezegun pytest --version",
	},
	Rust: {
		pass: []string{"RUSTUP_TOOLCHAIN"},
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
// the PATH of the resolved toolchain, the fresh HOME and TMPDIR, the toolchain's own GOROOT
// or RUSTUP_HOME, the toolchain names of its language and the task's own TestEnv, and the
// language's fixed settings. Nothing else of parent passes, so a variable of the bench (a
// token, a cloud key, a canary, any MISE_ name) is absent. online adds the proxy and
// certificate settings the prefetch needs.
func graderEnv(parent []string, t Task, home string, tc toolchain, online bool) []string {
	l, _ := graderSpec(t)
	keep := append(append([]string{}, l.pass...), t.TestEnv...)
	set := append([]string{"PATH=" + tc.path(), "HOME=" + home, "TMPDIR=" + filepath.Join(home, "tmp")}, tc.env...)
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

// newView is the view of a run in dir: the clone and the grader's HOME, the toolchain, and an
// empty folder for the new root. The folders of the user's home stay out; hide names more.
func (b *bench) newView(dir, home string, tc toolchain) (view, func(), error) {
	root, err := os.MkdirTemp("", "grader-root-")
	if err != nil {
		return view{}, nil, err
	}
	v, err := view{rw: []string{dir, home}, ro: tc.ro, root: root}.clean(append(hostHomes(), b.hide...))
	if err != nil {
		_ = os.RemoveAll(root)
		return view{}, nil, err
	}
	v.root = root
	return v, func() { _ = os.RemoveAll(root) }, nil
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
	tc, err := b.toolchainOf(ctx, t, dir)
	if err != nil {
		removeHome(home)
		return err
	}
	v, done, err := b.newView(dir, home, tc)
	if err != nil {
		removeHome(home)
		return err
	}
	defer done()
	// With the network (it fetches) but in the same view as the grader.
	cmd, err := graderCmd(ctx, l.prefetch, dir, graderEnv(os.Environ(), t, home, tc, true), v, true)
	if err != nil {
		removeHome(home)
		return err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		removeHome(home)
		return fmt.Errorf("fetching what %s's tests need: %w: %s", t.ID, err, tail(strings.TrimSpace(string(out)), 300))
	}
	return nil
}

// ErrNoNetworkIsolation is a platform that cannot take the network away from the grader.
var ErrNoNetworkIsolation = errors.New("the grader's network cannot be switched off here")

// graderCmd is the script run by bash in the view v, with the network unless it is switched
// off (open false). The view is confined on every platform that can (confine_*.go); where it
// cannot, the error wraps ErrNoConfinement.
func graderCmd(ctx context.Context, script, dir string, env []string, v view, open bool) (*exec.Cmd, error) {
	sh := "/bin/bash"
	if _, err := os.Stat(sh); err != nil {
		var lerr error
		if sh, lerr = exec.LookPath("bash"); lerr != nil {
			return nil, lerr
		}
	}
	cmd := exec.CommandContext(ctx, sh, "-c", script) //nolint:gosec // the task's own command
	cmd.Dir, cmd.Env = dir, env
	if err := confineCmd(cmd, v, open); err != nil {
		return nil, err
	}
	return cmd, nil
}

// probeCmd runs script in a view of dir alone, for the checks at setup.
func probeCmd(ctx context.Context, script, dir string, rw []string, open bool) (*exec.Cmd, func(), error) {
	root, err := os.MkdirTemp("", "grader-root-")
	if err != nil {
		return nil, nil, err
	}
	v, err := view{rw: rw, root: root}.clean(hostHomes())
	if err != nil {
		_ = os.RemoveAll(root)
		return nil, nil, err
	}
	v.root = root
	cmd, err := graderCmd(ctx, script, dir, []string{"PATH=" + systemPath}, v, open)
	if err != nil {
		_ = os.RemoveAll(root)
		return nil, nil, err
	}
	return cmd, func() { _ = os.RemoveAll(root) }, nil
}

// runCode runs cmd, and says its exit code; an error is a command that did not run at all.
func runCode(cmd *exec.Cmd) (int, error) {
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &ee):
		return ee.ExitCode(), nil
	}
	return 0, err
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
		tmp, err := os.MkdirTemp("", "grader-net-")
		if err != nil {
			return 0, err
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		cmd, done, err := probeCmd(ctx, script, tmp, []string{tmp}, open)
		if err != nil {
			return 0, err
		}
		defer done()
		return runCode(cmd)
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

// CheckGraderConfinement proves the view holds on this host before any fix task: a file in a
// folder outside the view (standing for the user's home) can be neither read nor written by a
// command run the way the grader is run, and the same command can read and write the
// folder that is in the view (so the probe itself works). The canary is ours, in a new temp
// folder; nothing of the real home is touched.
func CheckGraderConfinement(ctx context.Context, open bool) error {
	tmp, err := os.MkdirTemp("", "grader-confine-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	clone, outside := filepath.Join(tmp, "clone"), filepath.Join(tmp, "fakehome")
	canary := filepath.Join(outside, ".ssh", "id")
	for _, d := range []string{clone, filepath.Dir(canary)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(canary, []byte("canary"), 0o600); err != nil {
		return err
	}
	script := fmt.Sprintf(`echo in > %[1]s/w || exit 11; cat %[2]s >/dev/null 2>&1 && exit 12; ( echo x >> %[2]s ) 2>/dev/null && exit 13; ls %[3]s >/dev/null 2>&1 && exit 14; exit 0`,
		clone, canary, outside)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, done, err := probeCmd(ctx, script, clone, []string{clone}, open)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoConfinement, err)
	}
	defer done()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	code, err := runCode(cmd)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoConfinement, err)
	}
	if code != 0 {
		return fmt.Errorf("%w: the probe exited %d (11 clone not writable, 12 canary read, 13 canary written, 14 folder listed): %s", ErrNoConfinement, code, tail(strings.TrimSpace(out.String()), 200))
	}
	if b, err := os.ReadFile(canary); err != nil || string(b) != "canary" {
		return fmt.Errorf("%w: the canary changed", ErrNoConfinement)
	}
	return nil
}

// setupGrader checks the isolation once when a fix task is selected: the view of the files,
// the network (unless -grader-network-open says it is open, which it then says loudly), and
// the toolchain of every language the tasks use, resolved before any agent runs. Where
// something cannot be enforced the run is refused.
func (b *bench) setupGrader(ctx context.Context, ts []Task) error {
	if !hasFix(ts) {
		return nil
	}
	if b.f.GraderNetworkOpen {
		fmt.Fprintln(b.stderr, "WARNING: -grader-network-open: the grader runs the agent's code WITH the network, as this user. Anything that user can reach on the network, the code can reach. Every record says grader_network_open=true.")
	}
	if err := CheckGraderConfinement(ctx, b.f.GraderNetworkOpen); err != nil {
		return fmt.Errorf("fix tasks run the agent's code in the grader: %w; run on Linux (user namespaces) or macOS (sandbox-exec)", err)
	}
	if !b.f.GraderNetworkOpen {
		if err := CheckGraderNetwork(ctx); err != nil {
			return fmt.Errorf("fix tasks run the agent's code in the grader: %w; run on Linux, or pass -grader-network-open to say the grader has the network", err)
		}
	}
	for _, t := range ts {
		if t.Family != Fix {
			continue
		}
		dir := b.clones[t.RepoID]
		if dir == "" {
			dir = os.TempDir()
		}
		if _, err := b.toolchainOf(ctx, t, dir); err != nil {
			return err
		}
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
	tc, err := b.toolchainOf(ctx, t, dir)
	if err != nil {
		return err.Error(), false
	}
	v, done, err := b.newView(dir, home, tc)
	if err != nil {
		return err.Error(), false
	}
	defer done()
	cmd, err := graderCmd(ctx, t.TestCmd, dir, graderEnv(os.Environ(), t, home, tc, false), v, b.f.GraderNetworkOpen)
	if err != nil {
		return err.Error(), false
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	return tail(strings.TrimSpace(out.String()), 600), err == nil
}
