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
	"runtime"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/confine"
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

// The grader's HOME is made by the bench, never at a path the agent can name beforehand. Each run
// of a clone dir has a private root (homeRootFor, mode 0700, from os.MkdirTemp: an unpredictable
// name). The prefetch fills root/prefetch before the agent runs. After the agent has run,
// graderHomeFor makes root/home: the prefetched folder is renamed to it (a rename moves a planted
// symlink as a symlink, which is then refused), or, with nothing prefetched, os.Mkdir makes it
// and fails when it exists. Either way the result must be a real folder, not a link and equal
// to its own EvalSymlinks, or the run is refused (RFC 0031, issue 1355, PR 1373).

// newHomeRoot makes the private root of one run's HOME folders, with its symlinks resolved.
func newHomeRoot(work string) (string, error) {
	root, err := os.MkdirTemp(work, "home-")
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		_ = os.RemoveAll(root)
		return "", err
	}
	return real, nil
}

// homeRootFor is the root of dir's HOME folders, made if the run has none yet.
func (b *bench) homeRootFor(dir string) (string, error) {
	b.homeMu.Lock()
	defer b.homeMu.Unlock()
	if root, ok := b.homes[dir]; ok {
		return root, nil
	}
	root, err := newHomeRoot(b.f.Work)
	if err != nil {
		return "", err
	}
	if b.homes == nil {
		b.homes = map[string]string{}
	}
	b.homes[dir] = root
	return root, nil
}

// dropHome removes everything of dir's run HOME folders; it is safe to call again.
func (b *bench) dropHome(dir string) {
	b.homeMu.Lock()
	root, ok := b.homes[dir]
	delete(b.homes, dir)
	b.homeMu.Unlock()
	if ok {
		removeHome(root)
	}
}

// prefetchHomeFor starts dir's run with a fresh prefetch HOME (any earlier one of dir is dropped).
func (b *bench) prefetchHomeFor(dir string) (string, error) {
	b.dropHome(dir)
	root, err := b.homeRootFor(dir)
	if err != nil {
		return "", err
	}
	pre := filepath.Join(root, "prefetch")
	if err := os.Mkdir(pre, 0o700); err != nil {
		b.dropHome(dir)
		return "", err
	}
	if err := os.Mkdir(filepath.Join(pre, "tmp"), 0o700); err != nil {
		b.dropHome(dir)
		return "", err
	}
	return pre, nil
}

// graderHomeFor is the HOME the grader runs in, made now (after the agent): see the comment above.
func (b *bench) graderHomeFor(dir string) (string, error) {
	root, err := b.homeRootFor(dir)
	if err != nil {
		return "", err
	}
	home, pre := filepath.Join(root, "home"), filepath.Join(root, "prefetch")
	if _, err := os.Lstat(pre); err == nil {
		if err := confine.PlainDir(pre); err != nil {
			return "", fmt.Errorf("the prefetched HOME: %w", err)
		}
		if _, err := os.Lstat(home); err == nil {
			return "", fmt.Errorf("the grader's HOME %s exists already", home)
		}
		if err := os.Rename(pre, home); err != nil {
			return "", fmt.Errorf("the grader's HOME: %w", err)
		}
	} else if err := os.Mkdir(home, 0o700); err != nil { // fails when anything is there
		return "", fmt.Errorf("the grader's HOME: %w", err)
	}
	if err := plainHome(home); err != nil {
		return "", err
	}
	tmp := filepath.Join(home, "tmp")
	if confine.PlainDir(tmp) != nil {
		_ = os.RemoveAll(tmp) // a link or file in its place: removed, never followed
		if err := os.Mkdir(tmp, 0o700); err != nil {
			return "", err
		}
	}
	return home, nil
}

// plainHome refuses a HOME that is a link, or whose path is not its own EvalSymlinks.
func plainHome(home string) error {
	if err := confine.PlainDir(home); err != nil {
		return fmt.Errorf("the grader's HOME: %w", err)
	}
	if r, err := filepath.EvalSymlinks(home); err != nil || r != filepath.Clean(home) {
		return fmt.Errorf("the grader's HOME %s is not its own real path (%s)", home, r)
	}
	return nil
}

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
func (b *bench) newView(dir, home string, tc toolchain) (confine.View, error) {
	if err := plainHome(home); err != nil {
		return confine.View{}, err
	}
	if err := tc.verify(); err != nil { // the folders bound read-only are the ones resolved before the agent ran
		return confine.View{}, err
	}
	return confine.View{RW: []string{dir, home}, RO: tc.ro}.Clean(append(confine.HostHomes(), b.hide...))
}

// prefetchFix fetches what t's tests need from the network into the run's grader HOME. It runs
// in the clean clone, before the agent: never on code the agent wrote. A task of a language
// with no prefetch has nothing to fetch.
func (b *bench) prefetchFix(ctx context.Context, t Task, dir string) error {
	if err := b.recheckHome(); err != nil { // before each task: the agent of the last one ran as this user
		return err
	}
	l, ok := graderSpec(t)
	if !ok || l.prefetch == "" {
		return nil
	}
	home, err := b.prefetchHomeFor(dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, fixTestTimeout)
	defer cancel()
	tc, err := b.toolchainOf(ctx, t, dir)
	if err != nil {
		b.dropHome(dir)
		return err
	}
	v, err := b.newView(dir, home, tc)
	if err != nil {
		b.dropHome(dir)
		return err
	}
	// With the network (it fetches) but in the same view as the grader.
	cmd, err := graderCmd(ctx, l.prefetch, dir, graderEnv(os.Environ(), t, home, tc, true), v, true)
	if err != nil {
		b.dropHome(dir)
		return err
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		b.dropHome(dir)
		return fmt.Errorf("fetching what %s's tests need: %w: %s", t.ID, err, tail(strings.TrimSpace(string(out)), 300))
	}
	return nil
}

// ErrNoNetworkIsolation is a platform that cannot take the network away from the grader.
var ErrNoNetworkIsolation = errors.New("the grader's network cannot be switched off here")

// The confiner is the grader's one seam to the platform. Production uses the real confinement
// and its setup checks; the flow tests (grading, dispatch, cuts, refusals) swap it for a double
// (unconfinedForTest) so they need no bwrap, and the tests about confinement never do.
var (
	confineCmd       = confine.Cmd
	checkConfinement = CheckGraderConfinement
	checkNetwork     = CheckGraderNetwork
	// hostOS is the platform setupGrader judges; tests swap it.
	hostOS = runtime.GOOS
)

// ErrLinuxOnly is a real fix run on a platform other than Linux. The macOS confiner
// (confine_darwin.go) is a sandbox-exec profile that allows everything and denies some things:
// it hides files and the network, but it does not stop the agent's code reading the
// environment and arguments of the same user's other processes (KERN_PROCARGS2), or reaching
// the keychain and other services over mach. So the fix family refuses to run for real on
// macOS: RFC 0031 and the run ask for #1220 name Linux (bubblewrap, user namespaces) as the
// only place it runs. The macOS profile stays for development and its own tests.
var ErrLinuxOnly = errors.New("fix tasks run the agent's code only on Linux")

// graderCmd is the script run by bash in the view v, with the network unless it is switched
// off (open false). The view is confined on every platform that can (confine_*.go); where it
// cannot, the error wraps confine.ErrNoConfinement.
func graderCmd(ctx context.Context, script, dir string, env []string, v confine.View, open bool) (*exec.Cmd, error) {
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
func probeCmd(ctx context.Context, script, dir string, rw []string, open bool) (*exec.Cmd, error) {
	v, err := confine.View{RW: rw}.Clean(confine.HostHomes())
	if err != nil {
		return nil, err
	}
	return graderCmd(ctx, script, dir, []string{"PATH=" + confine.SystemPath}, v, open)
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
		cmd, err := probeCmd(ctx, script, tmp, []string{tmp}, open)
		if err != nil {
			return 0, err
		}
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
	cmd, err := probeCmd(ctx, script, clone, []string{clone}, open)
	if err != nil {
		return fmt.Errorf("%w: %w", confine.ErrNoConfinement, err)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	code, err := runCode(cmd)
	if err != nil {
		return fmt.Errorf("%w: %w", confine.ErrNoConfinement, err)
	}
	if code != 0 {
		return fmt.Errorf("%w: the probe exited %d (11 clone not writable, 12 canary read, 13 canary written, 14 folder listed): %s", confine.ErrNoConfinement, code, tail(strings.TrimSpace(out.String()), 200))
	}
	if b, err := os.ReadFile(canary); err != nil || string(b) != "canary" {
		return fmt.Errorf("%w: the canary changed", confine.ErrNoConfinement)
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
		_, _ = fmt.Fprintln(b.stderr, "WARNING: -grader-network-open: the grader runs the agent's code WITH the network, as this user. Anything that user can reach on the network, the code can reach. Every record says grader_network_open=true.")
	}
	if hostOS != "linux" {
		return fmt.Errorf("%w: on %s the sandbox profile is allow-default with denies, and the agent's code could read other processes' arguments and environment and reach the keychain over mach; run on Linux (bubblewrap)", ErrLinuxOnly, hostOS)
	}
	if err := checkConfinement(ctx, b.f.GraderNetworkOpen); err != nil {
		return fmt.Errorf("fix tasks run the agent's code in the grader: %w; run on Linux with user namespaces and bubblewrap", err)
	}
	if !b.f.GraderNetworkOpen {
		if err := checkNetwork(ctx); err != nil {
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
	b.sealToolchains() // every language is resolved, in a clean clone, before any agent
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
// removes the run's HOME after. The HOME is made here, after the agent has run (graderHomeFor).
func (b *bench) runGrader(ctx context.Context, t Task, dir string) (string, bool) {
	defer b.dropHome(dir)
	home, err := b.graderHomeFor(dir)
	if err != nil {
		return err.Error(), false
	}
	ctx, cancel := context.WithTimeout(ctx, fixTestTimeout)
	defer cancel()
	tc, err := b.toolchainOf(ctx, t, dir)
	if err != nil {
		return err.Error(), false
	}
	v, err := b.newView(dir, home, tc)
	if err != nil {
		return err.Error(), false
	}
	cmd, err := graderCmd(ctx, t.TestCmd, dir, graderEnv(os.Environ(), t, home, tc, false), v, b.f.GraderNetworkOpen)
	if err != nil {
		return err.Error(), false
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	return tail(strings.TrimSpace(out.String()), 600), err == nil
}
