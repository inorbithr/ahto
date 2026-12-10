package history

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
)

// fakeHome makes a bench home with the Claude sign-in folder and says where they are.
func benchAcct(t *testing.T) (home, cfg string) {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home, cfg = filepath.Join(root, "ahtobench"), filepath.Join(root, "ahtobench", "claude-signin")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	return home, cfg
}

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The home holds an allowlist and nothing else: an entry that is not named is refused by name,
// whatever it is called, and the denylist is only a second line.
func TestBenchHomeAllowlist(t *testing.T) {
	home, cfg := benchAcct(t)
	if err := checkBenchHome(home, home, home, cfg); err != nil {
		t.Fatalf("home with only the sign-in: %v", err)
	}
	for _, rel := range homeAllowed {
		touch(t, filepath.Join(home, rel, "inner"))
	}
	own := filepath.Join(home, "bench-work")
	touch(t, filepath.Join(own, "clones", "f"))
	out := filepath.Join(home, "results", "runs.jsonl") // not made yet
	if err := checkBenchHome(home, home, home, cfg, own, out); err != nil {
		t.Fatalf("home with every allowed entry and the bench's own files: %v", err)
	}
	for _, rel := range []string{"notes.txt", "Documents/plan.md", ".config/other/x", ".local/share/other/x", ".cache/other", ".local/share/ahto/node.key", ".config/ahto/config.yaml", ".inorbit/token", "work/clone"} {
		p := filepath.Join(home, rel)
		touch(t, p)
		err := checkBenchHome(home, home, home, cfg, own, out)
		if err == nil || !strings.Contains(err.Error(), strings.Split(rel, "/")[0]) {
			t.Errorf("%s in the home: %v", rel, err)
		}
		_ = os.RemoveAll(filepath.Join(home, strings.Split(rel, "/")[0]))
		for _, a := range homeAllowed { // the walk above may have removed a shared parent
			touch(t, filepath.Join(home, a, "inner"))
		}
	}
	// An allowed entry that is a link is refused: it could lead anywhere.
	secret := t.TempDir()
	if err := os.RemoveAll(filepath.Join(home, ".local", "bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(home, ".local", "bin")); err != nil {
		t.Fatal(err)
	}
	if err := checkBenchHome(home, home, home, cfg, own, out); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("a link at .local/bin: %v", err)
	}
	// An own path outside the home adds nothing to what the home may hold.
	if err := os.Remove(filepath.Join(home, ".local", "bin")); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(home, "stray"))
	if err := checkBenchHome(home, home, home, cfg, secret); err == nil {
		t.Error("a stray entry passed because an own path was given elsewhere")
	}
}

// An account with a supplementary group (docker, sudo, adm, a shared group) is refused, by the
// account database's list and by getgroups.
func TestBenchGroups(t *testing.T) {
	if err := checkBenchGroups("1001", []string{"1001"}, []int{1001}); err != nil {
		t.Errorf("primary group only: %v", err)
	}
	if err := checkBenchGroups("1001", nil, nil); err != nil {
		t.Errorf("no groups listed: %v", err)
	}
	if err := checkBenchGroups("1001", []string{"1001", "999"}, []int{1001}); err == nil || !strings.Contains(err.Error(), "999") {
		t.Errorf("a group in the account database: %v", err)
	}
	if err := checkBenchGroups("1001", []string{"1001"}, []int{1001, 27}); err == nil || !strings.Contains(err.Error(), "27") {
		t.Errorf("a group of the process: %v", err)
	}
}

// Every XDG variable the claude child gets must be unset or under the bench home.
func TestBenchXDG(t *testing.T) {
	home, _ := benchAcct(t)
	other := t.TempDir()
	if err := checkXDG([]string{"PATH=/bin"}, home); err != nil {
		t.Errorf("none set: %v", err)
	}
	if err := checkXDG([]string{"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"), "XDG_CACHE_HOME=" + filepath.Join(home, "new", "cache")}, home); err != nil {
		t.Errorf("under the home: %v", err)
	}
	for _, name := range xdgPassed {
		if err := checkXDG([]string{name + "=" + other}, home); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s outside the home: %v", name, err)
		}
		if err := checkXDG([]string{name + "=relative/dir"}, home); err == nil {
			t.Errorf("%s relative: %v", name, err)
		}
	}
	// a link inside the home that leads out
	link := filepath.Join(home, "out")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if err := checkXDG([]string{"XDG_STATE_HOME=" + link}, home); err == nil {
		t.Error("XDG_STATE_HOME through a link out of the home")
	}
	// ahto's own folder under a data or config home
	touch(t, filepath.Join(home, ".local", "share", "ahto", "node.key"))
	if err := checkXDG([]string{"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share")}, home); err == nil {
		t.Error("ahto's data folder under XDG_DATA_HOME")
	}
	// XDG_RUNTIME_DIR is dropped from the child, so it is not judged
	if err := checkXDG([]string{"XDG_RUNTIME_DIR=/run/user/1000"}, home); err != nil {
		t.Errorf("XDG_RUNTIME_DIR: %v", err)
	}
}

// The real check puts the three together (this test process is whatever user runs the tests, so
// only the refusal is asserted: its home is not a bench home).
func TestCheckAccountRefusesThisUser(t *testing.T) {
	home, _ := benchAcct(t)
	if err := checkAccount(home, nil); err == nil {
		t.Error("the user running the tests was taken for the bench account")
	}
}

// A hard link to a file outside the clone (made by the agent's Bash) stops the grading: the
// test command never runs and the file outside is not changed.
func TestHardLinkInCloneIsRefused(t *testing.T) {
	unconfinedForTest(t)
	outside := filepath.Join(t.TempDir(), "account-file")
	if err := os.WriteFile(outside, []byte("canary"), 0o600); err != nil {
		t.Fatal(err)
	}
	clone := t.TempDir()
	if err := os.Link(outside, filepath.Join(clone, "innocent.txt")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	b := &bench{f: RunOptions{Lake: t.TempDir(), Work: t.TempDir()}}
	task := Task{ID: "h", Family: Fix, TestCmd: "echo pwned > innocent.txt"}
	ans, ok := b.gradeFix(context.Background(), task, clone)
	if ok || !strings.Contains(ans, "hard link") {
		t.Errorf("graded a clone with a hard link: %v %q", ok, ans)
	}
	if got, _ := os.ReadFile(outside); string(got) != "canary" {
		t.Errorf("the file outside is now %q", got)
	}
	// and a clean clone is graded
	clean := t.TempDir()
	if ans, ok := b.gradeFix(context.Background(), task, clean); !ok {
		t.Errorf("a clean clone: %s", ans)
	}
}

// writeUnder refuses a root that is a link, as it refuses a link in the path.
func TestWriteUnderRefusesRootLink(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "clone")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := writeUnder(link, "t_test.go", []byte("x")); err == nil {
		t.Error("wrote through a root that is a link")
	}
	if _, err := os.Stat(filepath.Join(target, "t_test.go")); err == nil {
		t.Error("the file was made in the link's target")
	}
	if err := writeUnder(filepath.Join(target, "missing"), "t_test.go", []byte("x")); err == nil {
		t.Error("wrote under a missing root")
	}
	if err := writeUnder(target, "sub/t_test.go", []byte("x")); err != nil {
		t.Errorf("a real root: %v", err)
	}
}

// The view refuses a toolchain folder that is not the one resolved at setup.
func TestNewViewVerifiesToolchain(t *testing.T) {
	good, evil := t.TempDir(), t.TempDir()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	link := filepath.Join(root, "tools")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	tc := toolchain{bins: []string{link}, ro: []string{link}}
	tc.pin()
	if err := tc.verify(); err != nil {
		t.Fatalf("unchanged: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evil, link); err != nil {
		t.Fatal(err)
	}
	if err := tc.verify(); err == nil {
		t.Error("a repointed toolchain folder was accepted")
	}
	b := &bench{}
	clone, home := t.TempDir(), t.TempDir()
	clone, _ = filepath.EvalSymlinks(clone)
	home, _ = filepath.EvalSymlinks(home)
	if _, err := b.newView(clone, home, tc); err == nil || !strings.Contains(err.Error(), "toolchain") {
		t.Errorf("newView with a repointed toolchain: %v", err)
	}
}

// A stub agent that makes one tool call whose output holds a canary, then ends.
type canaryAgent struct{}

func (canaryAgent) Info() agent.Info                   { return agent.Info{Name: "stub", Kind: "stub", Enabled: true} }
func (canaryAgent) Check(context.Context) agent.Status { return agent.Status{Ready: true} }
func (canaryAgent) Run(_ context.Context, _ agent.Task) (<-chan agent.Event, error) {
	ch := make(chan agent.Event, 4)
	ch <- agent.Event{Kind: agent.EventToolCall, Tool: &agent.ToolCall{ID: "1", Name: "Bash", Input: []byte(`{"command":"ls"}`)}}
	ch <- agent.Event{Kind: agent.EventToolResult, Tool: &agent.ToolCall{ID: "1", Name: "Bash", Output: "CANARY-FILE-CONTENT"}}
	ch <- agent.Event{Kind: agent.EventText, Text: "done"}
	ch <- agent.Event{Kind: agent.EventDone}
	close(ch)
	return ch, nil
}

// A fix run's trace keeps the calls and drops what the tools printed; other families keep it.
func TestFixTraceDropsToolOutput(t *testing.T) {
	unconfinedForTest(t)
	b := &bench{f: RunOptions{Lake: t.TempDir(), Work: t.TempDir()}}
	for fam, want := range map[string]bool{Fix: false, Lookup: true} {
		task := Task{ID: "t", Family: fam, TestCmd: "true"}
		rec, err := b.execute(context.Background(), Record{}, task, agent.Task{Dir: t.TempDir()}, canaryAgent{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(rec.Trace) != 1 || rec.Trace[0].Tool != "Bash" || rec.Trace[0].Input == "" {
			t.Fatalf("%s: trace %+v", fam, rec.Trace)
		}
		if got := strings.Contains(rec.Trace[0].Output, "CANARY"); got != want {
			t.Errorf("%s: output kept = %v, want %v", fam, got, want)
		}
	}
}

// A results file with a fix run in it is 0600, also when it existed as 0644; others stay shareable.
func TestResultsFileModes(t *testing.T) {
	old := setUmask(0o022)
	defer setUmask(old)
	dir := t.TempDir()
	fix, look := []Task{{Family: Fix}}, []Task{{Family: Lookup}}
	for name, c := range map[string]struct {
		ts   []Task
		pre  bool
		want os.FileMode
	}{"new fix": {fix, false, 0o600}, "old fix": {fix, true, 0o600}, "new lookup": {look, false, 0o644}} {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".jsonl")
		if c.pre {
			if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil { //nolint:gosec // a results file as an older run made it
				t.Fatal(err)
			}
		}
		f, err := openResults(p, c.ts)
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		if fi, _ := os.Stat(p); fi.Mode().Perm() != c.want {
			t.Errorf("%s: mode %v, want %v", name, fi.Mode().Perm(), c.want)
		}
	}
}

// claude-code never runs a fix task: its path runs git on a shared clone after the agent.
func TestClaudeCodeRefusesFixTasks(t *testing.T) {
	var out bytes.Buffer
	err := RunClaudeCode(context.Background(), ClaudeOptions{RunOptions: RunOptions{Arms: []string{ClaudeCode}, Seeds: 1}}, []Task{{ID: "f", Family: Fix}}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "fix tasks are not run by claude-code") {
		t.Errorf("claude-code with a fix task: %v", err)
	}
}

// A planted core.fsmonitor in a clone's config never runs: safeGit switches it off, and
// checkClone refuses the config before it runs git at all.
func TestPlantedFsmonitorNeverRuns(t *testing.T) {
	canary := filepath.Join(t.TempDir(), "canary")
	hook := filepath.Join(t.TempDir(), "fsm.sh")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho ran > "+canary+"\n"), 0o700); err != nil { //nolint:gosec // a planted program of the test
		t.Fatal(err)
	}
	clone := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", clone, "-c", "user.name=t", "-c", "user.email=t@e.x"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	touch(t, filepath.Join(clone, "f"))
	run("add", ".")
	run("commit", "-q", "-m", "x")
	pin := run("rev-parse", "HEAD")
	run("checkout", "-q", "--detach", pin)
	run("update-ref", "-d", "refs/heads/main")
	run("update-ref", "-d", "refs/heads/master")
	if err := checkClone(t.Context(), clone, pin); err != nil {
		t.Fatalf("a clean clone: %v", err)
	}
	appendConfig := func(text string) {
		t.Helper()
		cfg, err := os.OpenFile(filepath.Join(clone, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = cfg.WriteString(text)
		_ = cfg.Close()
	}
	ran := func() bool { _, err := os.Stat(canary); return err == nil }
	// the agent's Bash edits .git/config and touches a file (so git hashes it again)
	appendConfig("[core]\n\tfsmonitor = " + hook + "\n")
	touch(t, filepath.Join(clone, "f"))
	// 1. the planted fsmonitor never runs through safeGit, which switches it off ...
	if err := safeGit(t.Context(), clone, "status", "--porcelain", "--ignored").Run(); err != nil {
		t.Logf("status: %v", err)
	}
	if ran() {
		t.Fatal("the planted fsmonitor ran on the host")
	}
	// ... and the clone is refused by its config before any git runs
	if err := checkClone(t.Context(), clone, pin); err == nil || !strings.Contains(err.Error(), "config") {
		t.Errorf("a planted config was accepted: %v", err)
	}
	// 2. a planted filter (which no flag can name) runs through neither gitOut nor checkClone
	appendConfig("[filter \"x\"]\n\tclean = " + hook + "\n")
	if err := os.WriteFile(filepath.Join(clone, ".gitattributes"), []byte("f filter=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(clone, "f"))
	if _, err := gitOut(t.Context(), clone, "status", "--porcelain", "--ignored"); err == nil {
		t.Error("gitOut ran in a clone whose config names a filter")
	}
	if err := checkClone(t.Context(), clone, pin); err == nil {
		t.Error("checkClone accepted a clone whose config names a filter")
	}
	if ran() {
		t.Error("the planted filter ran on the host")
	}
}

// Nothing of the bench's environment reaches git, and the bench's own environment keeps only
// what it needs, with no secret and no write token.
func TestBenchEnvScrub(t *testing.T) {
	parent := []string{
		"PATH=/bin", "HOME=/h", "CLAUDE_CONFIG_DIR=/h/c", "GOFLAGS=-mod=mod", "UV_PYTHON=3.13", "MY_TEST_VAR=1",
		"AHTO_WRITE_TOKEN=secret-canary", "AWS_SECRET_ACCESS_KEY=secret-canary", "GITHUB_TOKEN=secret-canary",
		"SSH_AUTH_SOCK=/s", "XDG_RUNTIME_DIR=/run/user/1", "MISE_DATA_DIR=/m", "LC_ALL=C",
	}
	ts := []Task{{ID: "f", Family: Fix, TestEnv: []string{"MY_TEST_VAR"}}}
	env := benchEnvFor(parent, ts)
	if strings.Contains(strings.Join(env, "\n"), "secret-canary") {
		t.Errorf("a secret survived: %v", env)
	}
	for _, want := range []string{"PATH=/bin", "HOME=/h", "CLAUDE_CONFIG_DIR=/h/c", "GOFLAGS=-mod=mod", "UV_PYTHON=3.13", "MY_TEST_VAR=1", "MISE_DATA_DIR=/m", "LC_ALL=C", scrubMarker + "=1"} {
		if !slices.Contains(env, want) {
			t.Errorf("%s was dropped: %v", want, env)
		}
	}
	for _, bad := range []string{"SSH_AUTH_SOCK=/s", "XDG_RUNTIME_DIR=/run/user/1"} {
		if slices.Contains(env, bad) {
			t.Errorf("%s kept", bad)
		}
	}
	git := safeGitEnv(append(parent, "GIT_DIR=/etc"))
	if strings.Contains(strings.Join(git, "\n"), "canary") || slices.Contains(git, "GIT_DIR=/etc") {
		t.Errorf("git env: %v", git)
	}
	// the exec: only for a fix run, only once
	var gotEnv []string
	calls := 0
	exec := func(_ string, _, env []string) error { calls++; gotEnv = env; return nil }
	t.Setenv("AHTO_WRITE_TOKEN", "secret-canary")
	if err := scrubOwnEnv([]Task{{Family: Lookup}}, exec); err != nil || calls != 0 {
		t.Errorf("a run with no fix task re-ran: %d %v", calls, err)
	}
	if err := scrubOwnEnv(ts, exec); err != nil || calls != 1 {
		t.Fatalf("a fix run: %d %v", calls, err)
	}
	if strings.Contains(strings.Join(gotEnv, "\n"), "secret-canary") {
		t.Error("the re-run environment holds the canary")
	}
	t.Setenv(scrubMarker, "1")
	if err := scrubOwnEnv(ts, exec); err != nil || calls != 1 {
		t.Errorf("the second process ran again: %d %v", calls, err)
	}
}

// -parallel is 1 for a fix run and untouched otherwise.
func TestFixRunsSerially(t *testing.T) {
	var w bytes.Buffer
	if n := serialForFix([]Task{{Family: Fix}, {Family: Lookup}}, 4, &w); n != 1 || !strings.Contains(w.String(), "-parallel 4") {
		t.Errorf("fix: %d %q", n, w.String())
	}
	if n := serialForFix([]Task{{Family: Lookup}}, 4, &w); n != 4 {
		t.Errorf("lookup: %d", n)
	}
}
