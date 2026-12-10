package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/internal/confine"
	"github.com/inorbithr/ahto/src/internal/confine/confinetest"
)

// envNames reads the NAME=value lines of a saved `env` into names.
func envNames(t *testing.T, file string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			m[k] = v
		}
	}
	return m
}

// The grader's test command sees PATH, a fresh HOME and the toolchain names of its language,
// never another variable of the bench: not a canary, not a token, not the real HOME.
func TestGraderEnvIsAnAllowList(t *testing.T) {
	unconfinedForTest(t) // the environment is not about confinement
	t.Setenv("AHTO_TEST_CANARY", "x")
	t.Setenv("GITHUB_TOKEN", "gh")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "oauth")
	t.Setenv("GOFLAGS", "-count=1")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:3128")
	t.Setenv("MISE_GITHUB_TOKEN", "mise")
	t.Setenv("MISE_DATA_DIR", "/real/mise/data")
	t.Setenv("MISE_CONFIG_DIR", "/real/mise/config")
	realHome := os.Getenv("HOME")
	work := t.TempDir()
	dir := filepath.Join(work, "fix-1")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "g", Family: Fix, TestCmd: `env > "$PWD/env.out"; test -z "${AHTO_TEST_CANARY-}"`}
	b := &bench{f: RunOptions{Lake: t.TempDir(), GraderNetworkOpen: true}}
	if ans, ok := b.gradeFix(context.Background(), task, dir); !ok {
		t.Fatalf("grader failed: %s", ans)
	}
	got := envNames(t, filepath.Join(dir, "env.out"))
	for _, n := range []string{"AHTO_TEST_CANARY", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "MISE_GITHUB_TOKEN", "MISE_DATA_DIR", "MISE_CONFIG_DIR", "HTTPS_PROXY", "USER", "SSH_AUTH_SOCK"} {
		if _, ok := got[n]; ok {
			t.Errorf("%s reached the grader", n)
		}
	}
	if got["HOME"] == "" || got["HOME"] == realHome || strings.HasPrefix(got["HOME"], dir+string(filepath.Separator)) {
		t.Errorf("HOME = %q, want a fresh one outside the clone (real %q)", got["HOME"], realHome)
	}
	if got["GOFLAGS"] != "-count=1" || got["GOPROXY"] != "off" {
		t.Errorf("toolchain names: GOFLAGS=%q GOPROXY=%q", got["GOFLAGS"], got["GOPROXY"])
	}
	allowed := []string{"PATH", "HOME", "TMPDIR", "GOFLAGS", "GOPROXY", "GOTOOLCHAIN", "GOROOT", "PWD", "OLDPWD", "SHLVL", "_"}
	for n := range got {
		if !slices.Contains(allowed, n) {
			t.Errorf("unexpected %s in the grader's environment", n)
		}
	}
	if len(b.homes) != 0 {
		t.Errorf("the grader's HOME was left behind: %v", b.homes)
	}
}

// Rust and Python grade with their own names and settings; a task may name more.
func TestGraderEnvPerLanguage(t *testing.T) {
	parent := []string{"PATH=/bin", "HOME=/real", "CARGO_HOME=/real/.cargo", "RUSTUP_HOME=/r", "UV_PYTHON=3.13", "MY_TOOL=1", "TOKEN=t"}
	has := func(env []string, kv string) bool { return slices.Contains(env, kv) }
	rust := graderEnv(parent, Task{Lang: Rust}, "/h", toolchain{bins: []string{"/tc/bin"}, env: []string{"RUSTUP_HOME=/tc/rustup"}}, false)
	if has(rust, "CARGO_HOME=/real/.cargo") || has(rust, "HOME=/real") || has(rust, "RUSTUP_HOME=/r") || !has(rust, "RUSTUP_HOME=/tc/rustup") || !has(rust, "PATH=/tc/bin:"+confine.SystemPath) || !has(rust, "CARGO_NET_OFFLINE=true") || !has(rust, "HOME=/h") {
		t.Errorf("rust env %v", rust)
	}
	py := graderEnv(parent, Task{Lang: Python, TestEnv: []string{"MY_TOOL"}}, "/h", toolchain{}, false)
	if !has(py, "UV_PYTHON=3.13") || !has(py, "UV_OFFLINE=1") || !has(py, "MY_TOOL=1") || has(py, "TOKEN=t") {
		t.Errorf("python env %v", py)
	}
}

// No name in the allow lists reads as a secret (a toolchain variable is never one).
func TestGraderNamesAreNotSecrets(t *testing.T) {
	ts, err := LoadTasks("")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range graderLangs {
		names = append(names, l.pass...)
	}
	for _, tk := range ts {
		names = append(names, tk.TestEnv...)
		if tk.Family == Fix {
			if _, ok := graderSpec(tk); !ok {
				t.Errorf("%s: language %q has no grader spec", tk.ID, tk.Lang)
			}
			if strings.Contains(tk.TestCmd, "uv run") != (tk.Lang == Python) {
				t.Errorf("%s: lang %q does not match its test command", tk.ID, tk.Lang)
			}
		}
	}
	for _, n := range names {
		for _, s := range []string{"TOKEN", "SECRET", "PASSWORD", "CREDENTIAL", "AUTH", "COOKIE", "KEY", "PRIVATE"} {
			if strings.Contains(strings.ToUpper(n), s) {
				t.Errorf("%s reads as a secret", n)
			}
		}
	}
}

// The prefetch runs before the agent with the same allow list and the grader's own HOME, so
// what it fetched is there when the (offline) grader runs; both are cleaned up.
func TestPrefetchSharesTheGraderHome(t *testing.T) {
	unconfinedForTest(t) // a flow test: the confinement has its own tests
	t.Setenv("AHTO_TEST_CANARY", "x")
	graderLangs["fake"] = graderLang{set: []string{"FAKE_OFFLINE=1"},
		prefetch: `test -z "${AHTO_TEST_CANARY-}" && echo fetched > "$HOME/dep"`}
	defer delete(graderLangs, "fake")
	dir := filepath.Join(t.TempDir(), "fix-2")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "p", Family: Fix, Lang: "fake", TestCmd: `test "$(cat "$HOME/dep")" = fetched && test "$FAKE_OFFLINE" = 1`}
	b := &bench{f: RunOptions{Lake: t.TempDir(), GraderNetworkOpen: true}}
	if err := b.prefetchFix(context.Background(), task, dir); err != nil {
		t.Fatal(err)
	}
	if ans, ok := b.gradeFix(context.Background(), task, dir); !ok {
		t.Fatalf("the grader did not see the prefetch: %s", ans)
	}
	task.Lang = "fake"
	graderLangs["fake"] = graderLang{prefetch: "exit 3"}
	if err := b.prefetchFix(context.Background(), task, dir); err == nil {
		t.Error("a failed prefetch was not reported")
	}
	if len(b.homes) != 0 {
		t.Errorf("a failed prefetch left its HOME: %v", b.homes)
	}
}

// With the network switched off the grader cannot reach a loopback listener; with
// -grader-network-open it can. Skipped where the platform cannot enforce it (the same
// answer CheckGraderNetwork gives the bench, which then refuses).
func TestGraderHasNoNetwork(t *testing.T) {
	ctx := context.Background()
	needConfinement(t)
	if err := CheckGraderNetwork(ctx); err != nil {
		if errors.Is(err, ErrNoNetworkIsolation) {
			confinetest.SkipOrFail(t, fmt.Errorf("no network isolation on %s: %w", runtime.GOOS, err))
		}
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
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
	dir := t.TempDir()
	task := Task{ID: "n", Family: Fix, TestCmd: "(exec 3<>/dev/tcp/127.0.0.1/" + strings.TrimPrefix(ln.Addr().String(), "127.0.0.1:") + ") 2>/dev/null"}
	b := &bench{f: RunOptions{Lake: t.TempDir()}}
	if ans, ok := b.runGrader(ctx, task, dir); ok {
		t.Errorf("the grader reached the network: %s", ans)
	}
	b.f.GraderNetworkOpen = true
	if ans, ok := b.runGrader(ctx, task, dir); !ok {
		t.Errorf("control: the open grader could not connect: %s", ans)
	}
}

// Where the isolation does not work the bench refuses a fix task, and the flag lifts it.
func TestSetupGraderRefusesWithoutIsolation(t *testing.T) {
	var warned bytes.Buffer
	if runtime.GOOS != "linux" {
		t.Skip("the real confiner is Linux's here; TestSetupGraderRefusesNonLinux covers the refusal")
	}
	b := &bench{f: RunOptions{}, stderr: &warned}
	fix := []Task{{ID: "f", Family: Fix}}
	if err := b.setupGrader(context.Background(), []Task{{ID: "l", Family: Lookup}}); err != nil {
		t.Errorf("no fix task, no check: %v", err)
	}
	b.f.GraderNetworkOpen = true
	// The real confiner: the flag lifts the network check only, never the files'.
	wantFiles := CheckGraderConfinement(context.Background(), true)
	if err := b.setupGrader(context.Background(), fix); (err == nil) != (wantFiles == nil) {
		t.Errorf("-grader-network-open: setupGrader %v, CheckGraderConfinement %v", err, wantFiles)
	}
	if !strings.Contains(warned.String(), "WARNING: -grader-network-open") {
		t.Errorf("no loud warning: %q", warned.String())
	}
	b.f.GraderNetworkOpen = false
	err := b.setupGrader(context.Background(), fix)
	if want := CheckGraderNetwork(context.Background()); (err == nil) != (want == nil) {
		t.Errorf("setupGrader %v, CheckGraderNetwork %v", err, want)
	}
}

// A bench run's claude gets no ssh agent and no setup-token (agent.Task.DropEnv); the
// agent's own test shows the canary and the dropped names never reach the CLI.
func TestBenchDropsSignInExtrasFromClaude(t *testing.T) {
	var at agent.Task
	(&bench{}).files(&at, Task{Family: Fix})
	for _, n := range []string{"SSH_AUTH_SOCK", "CLAUDE_CODE_OAUTH_TOKEN", "XDG_RUNTIME_DIR"} {
		if !slices.Contains(at.DropEnv, n) {
			t.Errorf("%s is not dropped", n)
		}
	}
	t.Setenv("SSH_AUTH_SOCK", "/s")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	for _, n := range []string{"SSH_AUTH_SOCK=", "XDG_RUNTIME_DIR="} {
		if slices.ContainsFunc(scrubbedEnv(), func(kv string) bool { return strings.HasPrefix(kv, n) }) {
			t.Errorf("claude auth status gets %s", n)
		}
	}
}

// unconfinedForTest swaps the grader's confiner for a double that runs the command as it is
// and records that it was asked to confine it (and with the network open or not). For the flow
// tests (grading, dispatch, cuts, refusals), which are not about confinement; the tests that
// are, and TestSetupGraderRefusesWithoutIsolation, use the real one.
func unconfinedForTest(t *testing.T) *confineLog {
	t.Helper()
	l := &confineLog{}
	oldCmd, oldFiles, oldNet, oldOS, oldHome := confineCmd, checkConfinement, checkNetwork, hostOS, checkAccount
	oldExec, oldProcs := checkExecPaths, refuseOtherProcesses
	t.Cleanup(func() {
		confineCmd, checkConfinement, checkNetwork, hostOS, checkAccount = oldCmd, oldFiles, oldNet, oldOS, oldHome
		checkExecPaths, refuseOtherProcesses = oldExec, oldProcs
	})
	hostOS = "linux"
	checkAccount = func(string, []string) error { return nil }
	checkExecPaths = func([]string) error { return nil }
	refuseOtherProcesses = func() error { return nil }
	confineCmd = func(cmd *exec.Cmd, _ confine.View, open bool) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.asked = append(l.asked, open)
		return nil
	}
	checkConfinement = func(context.Context, bool) error { return nil }
	checkNetwork = func(context.Context) error { return nil }
	return l
}

type confineLog struct {
	mu    sync.Mutex
	asked []bool // one per command, true when the network was open
}

// Asked is how many commands were put through the confiner.
func (l *confineLog) Asked() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.asked)
}

func TestUnconfinedDoubleRecordsTheAsk(t *testing.T) {
	l := unconfinedForTest(t)
	b := &bench{f: RunOptions{Lake: t.TempDir()}}
	if ans, ok := b.runGrader(context.Background(), Task{ID: "d", Family: Fix, TestCmd: "true"}, t.TempDir()); !ok {
		t.Fatalf("the double did not run the command: %s", ans)
	}
	if l.Asked() != 1 {
		t.Errorf("the grader asked to confine %d commands, want 1", l.Asked())
	}
	if err := b.setupGrader(context.Background(), []Task{{ID: "f", Family: Fix}}); err != nil {
		t.Errorf("setup with the double: %v", err)
	}
}

// A real fix run is refused on macOS (the sandbox profile is allow-default; same-user process
// arguments, environment and the keychain over mach stay reachable) and anywhere not Linux, even
// when the confiner would work and with -grader-network-open.
func TestSetupGraderRefusesNonLinux(t *testing.T) {
	unconfinedForTest(t)
	hostOS = "darwin"
	for _, open := range []bool{false, true} {
		b := &bench{f: RunOptions{GraderNetworkOpen: open}, stderr: &bytes.Buffer{}}
		err := b.setupGrader(context.Background(), []Task{{ID: "f", Family: Fix}})
		if !errors.Is(err, ErrLinuxOnly) {
			t.Errorf("open=%v: %v", open, err)
		}
	}
	b := &bench{}
	if err := b.setupGrader(context.Background(), []Task{{ID: "l", Family: Lookup}}); err != nil {
		t.Errorf("a run with no fix task is not refused: %v", err)
	}
	hostOS = "linux"
	if err := b.setupGrader(context.Background(), []Task{{ID: "f", Family: Fix}}); err != nil {
		t.Errorf("linux with the double: %v", err)
	}
}
