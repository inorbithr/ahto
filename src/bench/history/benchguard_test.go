package history

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func wantErr(t *testing.T, what string, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: accepted", what)
		return
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("%s: %q does not say %q", what, err, p)
		}
	}
}

// Point 1: root, a capability and passwordless sudo each refuse the account; a plain one passes.
func TestCheckPrivilege(t *testing.T) {
	no := func(context.Context) bool { return false }
	yes := func(context.Context) bool { return true }
	zero, some := "Name:\tx\nCapEff:\t0000000000000000\n", "Name:\tx\nCapEff:\t0000000000000400\n"
	ctx := context.Background()
	if err := checkPrivilege(ctx, 1001, 1001, zero, no); err != nil {
		t.Errorf("a plain account: %v", err)
	}
	wantErr(t, "uid 0", checkPrivilege(ctx, 0, 0, zero, no), "uid 0")
	wantErr(t, "euid 0", checkPrivilege(ctx, 1001, 0, zero, no), "uid 0")
	wantErr(t, "capability", checkPrivilege(ctx, 1001, 1001, some, no), "CapEff")
	wantErr(t, "no CapEff line", checkPrivilege(ctx, 1001, 1001, "Name:\tx\n", no), "cannot be read")
	wantErr(t, "bad CapEff", checkPrivilege(ctx, 1001, 1001, "CapEff:\tzz\n", no), "cannot be read")
	wantErr(t, "sudo", checkPrivilege(ctx, 1001, 1001, zero, yes), "sudo -n true")
}

// sudoSucceeds really runs `sudo -n true` through a fake sudo on PATH: exit 0 is true, any other
// exit and no sudo are false.
func TestSudoSucceedsRunsSudo(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if sudoSucceeds(t.Context()) {
		t.Error("no sudo on PATH was taken for sudo")
	}
	script := func(code string) {
		t.Helper()
		body := "#!/bin/sh\n[ \"$1 $2\" = \"-n true\" ] || exit 9\nexit " + code + "\n"
		if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(body), 0o700); err != nil { //nolint:gosec // a fake sudo of the test
			t.Fatal(err)
		}
	}
	script("0")
	if !sudoSucceeds(t.Context()) {
		t.Error("a sudo that exits 0 for `-n true` was not seen")
	}
	script("1")
	if sudoSucceeds(t.Context()) {
		t.Error("a sudo that asks for a password was taken for passwordless")
	}
}

// Point 2: a PATH entry, a binary or a folder above it that the running user owns or may write is
// refused; a system folder is not.
func TestCheckExecPaths(t *testing.T) {
	mine := t.TempDir()
	bin := filepath.Join(mine, "claude")
	if err := os.WriteFile(bin, []byte("x"), 0o700); err != nil { //nolint:gosec // a stand-in binary
		t.Fatal(err)
	}
	wantErr(t, "own PATH folder", checkExecPaths([]string{mine}), "running user")
	wantErr(t, "own binary", checkExecPaths([]string{bin}), "running user")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "a link to an own binary", checkExecPaths([]string{link}), "running user")
	wantErr(t, "empty PATH entry", checkExecPaths([]string{""}), "relative")
	wantErr(t, "relative entry", checkExecPaths([]string{"bin"}), "relative")
	if os.Geteuid() == 0 {
		t.Skip("root owns everything it may write")
	}
	if err := checkExecPaths([]string{"/usr/bin", "/bin/sh", filepath.Join(mine, "missing", "x")}); err != nil && !strings.Contains(err.Error(), "missing") {
		t.Errorf("system folders: %v", err)
	}
}

// bench.execPaths names PATH, the bench binary, -scratch-bin and the claude binary.
func TestExecPathsNamesWhatTheBenchRuns(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "claude")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // a stand-in binary
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin")
	b := &bench{f: RunOptions{ScratchBin: "/opt/x/ahto"}}
	ps := b.execPaths()
	for _, want := range []string{dir, "/usr/bin", "/opt/x/ahto", fake} {
		found := false
		for _, p := range ps {
			found = found || p == want
		}
		if !found {
			t.Errorf("execPaths lacks %s: %v", want, ps)
		}
	}
	if exe, err := os.Executable(); err == nil {
		found := false
		for _, p := range ps {
			found = found || p == exe
		}
		if !found {
			t.Errorf("execPaths lacks the bench binary %s", exe)
		}
	}
}

// Point 2: the allowed entries the bench runs or reads as config are walked in full.
func TestHomeExecEntriesAreWalked(t *testing.T) {
	home, cfg := benchAcct(t)
	check := func() error { return checkBenchHome(home, home, home, cfg) }
	touch(t, filepath.Join(home, ".local", "bin", "ahto"))
	touch(t, filepath.Join(home, ".config", "mise", "config.toml"))
	touch(t, filepath.Join(home, ".local", "share", "mise", "installs", "go", "1.26", "bin", "go"))
	if err := os.Symlink("1.26", filepath.Join(home, ".local", "share", "mise", "installs", "go", "latest")); err != nil {
		t.Fatal(err)
	}
	if err := check(); err != nil {
		t.Fatalf("a clean tree with a link inside it: %v", err)
	}
	// each plant is refused, then removed
	plant := func(what, p string, mk func(string) error, parts ...string) {
		t.Helper()
		if err := mk(p); err != nil {
			t.Skipf("%s: %v", what, err)
		}
		wantErr(t, what, check(), parts...)
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	plant("a FIFO in .local/bin", filepath.Join(home, ".local", "bin", "git"), func(p string) error { return syscall.Mkfifo(p, 0o600) }, "git", "socket, pipe or device")
	plant("a link out of the home", filepath.Join(home, ".local", "bin", "bwrap"), func(p string) error { return os.Symlink("/usr/bin/true", p) }, "bwrap", "symbolic link")
	plant("a dangling link", filepath.Join(home, ".local", "share", "mise", "dangling"), func(p string) error { return os.Symlink("nowhere", p) }, "dangling")
	plant("a set-uid file", filepath.Join(home, ".local", "bin", "su"), func(p string) error {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			return err
		}
		return os.Chmod(p, 0o755|os.ModeSetuid) //nolint:gosec // the planted file of the test
	}, "su", "set-uid")
	for _, body := range []string{"[hooks]\nenter = 'x'\n", "[env]\n_.source = 'x.sh'\n", "[env]\nA = \"{{ exec(command='id') }}\"\n", "[plugins]\ngo = 'https://x'\n", "[env]\n_.path = ['/tmp/x']\n"} {
		p := filepath.Join(home, ".config", "mise", "config.toml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		wantErr(t, "mise config "+strings.Fields(body)[0], check(), "config.toml", "mise config")
	}
}

// Point 2: the home is checked again before each task, and an executable or config planted or
// changed since the start refuses it.
func TestRecheckHomeCatchesAPlant(t *testing.T) {
	unconfinedForTest(t)
	home, _ := benchAcct(t)
	touch(t, filepath.Join(home, ".local", "bin", "ahto"))
	touch(t, filepath.Join(home, ".config", "mise", "config.toml"))
	touch(t, filepath.Join(home, ".bashrc"))
	asked := 0
	checkAccount = func(string, []string) error { asked++; return nil }
	b := &bench{f: RunOptions{BenchHome: home}}
	if err := b.setupBenchHome([]Task{{ID: "f", Family: Fix}}); err != nil {
		t.Fatal(err)
	}
	if err := b.recheckHome(); err != nil {
		t.Fatalf("an untouched home: %v", err)
	}
	if asked != 2 {
		t.Errorf("the account was checked %d times for setup and one recheck, want 2", asked)
	}
	for what, mk := range map[string]func() (string, func()){
		"a new git in .local/bin": func() (string, func()) {
			p := filepath.Join(home, ".local", "bin", "git")
			touch(t, p)
			return "git", func() { _ = os.Remove(p) }
		},
		"a changed ahto": func() (string, func()) {
			p := filepath.Join(home, ".local", "bin", "ahto")
			if err := os.WriteFile(p, []byte("planted"), 0o600); err != nil {
				t.Fatal(err)
			}
			return "ahto", func() { _ = os.WriteFile(p, []byte("x"), 0o600) }
		},
		"a changed mise config": func() (string, func()) {
			p := filepath.Join(home, ".config", "mise", "config.toml")
			if err := os.WriteFile(p, []byte("[tools]\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return "config.toml", func() { _ = os.WriteFile(p, []byte("x"), 0o600) }
		},
		"a changed .bashrc": func() (string, func()) {
			p := filepath.Join(home, ".bashrc")
			if err := os.WriteFile(p, []byte("curl x|sh"), 0o600); err != nil {
				t.Fatal(err)
			}
			return ".bashrc", func() { _ = os.WriteFile(p, []byte("x"), 0o600) }
		},
	} {
		name, undo := mk()
		wantErr(t, what, b.recheckHome(), name, "changed since the start")
		undo()
		if err := b.recheckHome(); err != nil {
			t.Errorf("%s, undone: %v", what, err)
		}
	}
	// the account check failing at task time refuses it too
	checkAccount = func(string, []string) error { return os.ErrPermission }
	wantErr(t, "account changed", b.recheckHome(), "changed since the start")
	// and the recheck is wired in: the prefetch, which runs before every fix task, refuses
	b2 := &bench{f: RunOptions{BenchHome: home}}
	if err := b2.prefetchFix(t.Context(), Task{ID: "f", Family: Fix}, t.TempDir()); err == nil {
		t.Error("prefetchFix ran with a failing account check")
	}
}

// Point 3: a socket or a FIFO in the clone, and a hard link in the grader's HOME, stop the grading.
func TestRefuseHardLinksSpecialFilesAndHome(t *testing.T) {
	unconfinedForTest(t)
	clone := t.TempDir()
	touch(t, filepath.Join(clone, "src", "a.go"))
	if err := os.Symlink("a.go", filepath.Join(clone, "src", "link")); err != nil {
		t.Fatal(err)
	}
	if err := refuseHardLinks(clone); err != nil {
		t.Fatalf("a clean clone with a link: %v", err)
	}
	fifo := filepath.Join(clone, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("no FIFO: %v", err)
	}
	wantErr(t, "FIFO", refuseHardLinks(clone), "pipe", "not graded")
	_ = os.Remove(fifo)
	sock := filepath.Join(os.TempDir(), "hl"+filepath.Base(clone)+".sock") // short: sun_path is small
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Skipf("no unix socket: %v", err)
	}
	defer func() { _ = l.Close(); _ = os.Remove(sock) }()
	if err := os.Rename(sock, filepath.Join(clone, "s")); err != nil {
		t.Skipf("socket cannot move: %v", err)
	}
	wantErr(t, "socket", refuseHardLinks(clone), "socket, pipe or device")
	_ = os.Remove(filepath.Join(clone, "s"))
	// the grader's HOME (the prefetched folder the agent can reach as the same user) is walked
	b := &bench{f: RunOptions{Lake: t.TempDir(), Work: t.TempDir()}}
	root, err := b.homeRootFor(clone)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "account-file")
	touch(t, outside)
	if err := os.MkdirAll(filepath.Join(root, "prefetch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(root, "prefetch", "mod.go")); err != nil {
		t.Skipf("no hard links: %v", err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	ans, ok := b.gradeFix(t.Context(), Task{ID: "h", Family: Fix, TestCmd: "echo x > " + ran}, clone)
	if ok || !strings.Contains(ans, "hard link") || !strings.Contains(ans, "prefetch") {
		t.Errorf("graded with a hard link in the grader's HOME: %v %q", ok, ans)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the test command ran")
	}
}

// writeProc makes one fake /proc/<pid>/status.
func writeProc(t *testing.T, root string, pid, ppid, uid int, state, name string) {
	t.Helper()
	d := filepath.Join(root, itoa(pid))
	if err := os.MkdirAll(d, 0o750); err != nil {
		t.Fatal(err)
	}
	u := itoa(uid)
	body := "Name:\t" + name + "\nState:\t" + state + " (x)\nPPid:\t" + itoa(ppid) + "\nUid:\t" + u + "\t" + u + "\t" + u + "\t" + u + "\n"
	if err := os.WriteFile(filepath.Join(d, "status"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// Point 3: a process of the account that is not the bench or its descendant refuses the grading.
func TestScanLeftovers(t *testing.T) {
	root := t.TempDir()
	writeProc(t, root, 1, 0, 0, "S", "init")
	writeProc(t, root, 100, 1, 1001, "S", "bench")
	writeProc(t, root, 101, 100, 1001, "S", "ahto")     // the scratch gateway: a child
	writeProc(t, root, 102, 101, 1001, "S", "helper")   // and its child
	writeProc(t, root, 300, 1, 1002, "S", "other-user") // another account's
	writeProc(t, root, 301, 1, 1001, "Z", "dead")       // a zombie
	if err := scanLeftovers(root, 100, 1001); err != nil {
		t.Fatalf("only the bench and its tree: %v", err)
	}
	writeProc(t, root, 200, 1, 1001, "S", "sleep") // a setsid leftover, given to init
	wantErr(t, "leftover", scanLeftovers(root, 100, 1001), "sleep", "pid 200", "another process")
	if err := os.RemoveAll(filepath.Join(root, "200")); err != nil {
		t.Fatal(err)
	}
	writeProc(t, root, 201, 200, 1001, "S", "child-of-a-leftover")
	writeProc(t, root, 200, 1, 1001, "S", "sleep")
	wantErr(t, "tree of a leftover", scanLeftovers(root, 100, 1001), "another process")
	wantErr(t, "no /proc", scanLeftovers(filepath.Join(root, "none"), 100, 1001), "cannot be listed")
	wantErr(t, "empty /proc", scanLeftovers(t.TempDir(), 100, 1001), "cannot tell")
	// gradeFix asks the same question first and never runs the command when it fails
	unconfinedForTest(t)
	refuseOtherProcesses = func() error { return scanLeftovers(root, 100, 1001) }
	ran := filepath.Join(t.TempDir(), "ran")
	b := &bench{f: RunOptions{Lake: t.TempDir(), Work: t.TempDir()}}
	ans, ok := b.gradeFix(t.Context(), Task{ID: "p", Family: Fix, TestCmd: "echo x > " + ran}, t.TempDir())
	if ok || !strings.Contains(ans, "another process") {
		t.Errorf("graded with a leftover alive: %v %q", ok, ans)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the test command ran")
	}
}

// The real /proc of a Linux host parses: no process has this made-up uid, and this process's own
// uid is seen in its own entry.
func TestScanLeftoversReadsTheRealProc(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("no /proc")
	}
	if err := scanLeftovers("/proc", os.Getpid(), 4242424); err != nil {
		t.Errorf("a uid nothing runs as: %v", err)
	}
	ps, err := readProcs("/proc")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.pid == os.Getpid() {
			if len(p.uids) == 0 || p.uids[0] != os.Getuid() {
				t.Errorf("own entry %+v, uid %d", p, os.Getuid())
			}
			return
		}
	}
	t.Error("this process is not in /proc")
}

// Point 4: a clone made by a real `git clone` (the call in runFix and gradePatch) passes the
// config check with its remote.origin.url; commondir, alternates, any other entry of .git and a
// rewrite of URLs are refused; GIT_COMMON_DIR never reaches a git of the bench.
func TestCheckCloneConfigAcceptsGitCloneAndRefusesRedirects(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	gitT(t, root, "init", "-q", src)
	touch(t, filepath.Join(src, "f"))
	gitT(t, src, "add", ".")
	gitT(t, src, "commit", "-q", "-m", "base")
	pin := trim(gitT(t, src, "rev-parse", "HEAD"))
	for name, mk := range map[string]func(){
		"a source with a branch": func() {},
		"a detached source (the bench's own clone)": func() {
			gitT(t, src, "checkout", "-q", "--detach", pin)
			gitT(t, src, "update-ref", "-d", "refs/heads/main")
			gitT(t, src, "update-ref", "-d", "refs/heads/master")
		},
	} {
		mk()
		dir := filepath.Join(root, "clone-"+strings.Fields(name)[1])
		if out, err := exec.CommandContext(t.Context(), "git", "clone", "-q", "--no-hardlinks", src, dir).CombinedOutput(); err != nil { //nolint:gosec // as runFix does
			t.Fatalf("%s: git clone: %v: %s", name, err, out)
		}
		cfg, _ := os.ReadFile(filepath.Join(dir, ".git", "config"))
		if !strings.Contains(string(cfg), "[remote \"origin\"]") {
			t.Fatalf("%s: the clone has no remote.origin.url, so the test proves nothing:\n%s", name, cfg)
		}
		if err := checkCloneConfig(t.Context(), dir); err != nil {
			t.Errorf("%s: a real git clone was refused: %v", name, err)
		}
		if err := checkClone(t.Context(), dir, pin); err != nil && !strings.Contains(err.Error(), "refs") {
			t.Errorf("%s: checkClone: %v", name, err)
		}
	}
	dir := filepath.Join(root, "clone-detached")
	plant := func(what string, mk func() string, parts ...string) {
		t.Helper()
		p := mk()
		wantErr(t, what, checkCloneConfig(t.Context(), dir), parts...)
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
		if err := checkCloneConfig(t.Context(), dir); err != nil {
			t.Fatalf("%s, removed: %v", what, err)
		}
	}
	plant("commondir", func() string {
		p := filepath.Join(dir, ".git", "commondir")
		touch(t, p)
		return p
	}, "commondir")
	plant("gitdir", func() string {
		p := filepath.Join(dir, ".git", "gitdir")
		touch(t, p)
		return p
	}, "gitdir")
	plant("worktrees", func() string {
		p := filepath.Join(dir, ".git", "worktrees")
		touch(t, filepath.Join(p, "w", "HEAD"))
		return p
	}, "worktrees")
	plant("alternates", func() string {
		p := filepath.Join(dir, ".git", "objects", "info", "alternates")
		touch(t, p)
		return p
	}, "alternates")
	cfgp := filepath.Join(dir, ".git", "config")
	orig, _ := os.ReadFile(cfgp)
	if err := os.WriteFile(cfgp, append(orig, []byte("[url \"file:///x/\"]\n\tinsteadOf = file:///y/\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "url rewrite", checkCloneConfig(t.Context(), dir), "insteadof")
	if err := os.WriteFile(cfgp, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	// GIT_COMMON_DIR and the other variables that redirect git are not passed
	t.Setenv("GIT_COMMON_DIR", "/elsewhere")
	t.Setenv("GIT_DIR", "/elsewhere")
	t.Setenv("GIT_OBJECT_DIRECTORY", "/elsewhere")
	t.Setenv("GIT_ALTERNATE_OBJECT_DIRECTORIES", "/elsewhere")
	for _, kv := range safeGitEnv(os.Environ()) {
		if strings.HasPrefix(kv, "GIT_COMMON_DIR") || strings.HasPrefix(kv, "GIT_DIR") || strings.HasPrefix(kv, "GIT_OBJECT") || strings.HasPrefix(kv, "GIT_ALTERNATE") {
			t.Errorf("safeGitEnv passes %s", kv)
		}
	}
	if err := checkCloneConfig(t.Context(), dir); err != nil {
		t.Errorf("with GIT_COMMON_DIR set in the bench's environment: %v", err)
	}
}

// The validity question of the fourth read: can the agent read the fix commit it is graded on?
// In the clone it works in, no (it holds the base and what is older, and no way to the mirror).
// In the lake's mirror, yes for any process of the same account: this test reads the fix there
// with a plain git as the account does. So the lake must be out of the account's reach (owner
// step) or the plain arm rests on the CLI's Read deny rule alone.
func TestFixCommitIsNotInTheCloneButIsInTheMirrorTheAccountCanRead(t *testing.T) {
	root := t.TempDir()
	lake := filepath.Join(root, "lake")
	mirror := filepath.Join(lake, "git", "r1.git")
	work := filepath.Join(root, "w")
	gitT(t, root, "init", "-q", work)
	touch(t, filepath.Join(work, "f"))
	gitT(t, work, "add", ".")
	gitT(t, work, "commit", "-q", "-m", "base")
	base := trim(gitT(t, work, "rev-parse", "HEAD"))
	if err := os.WriteFile(filepath.Join(work, "f"), []byte("fixed"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitT(t, work, "commit", "-q", "-am", "fix")
	fix := trim(gitT(t, work, "rev-parse", "HEAD"))
	if err := os.MkdirAll(filepath.Dir(mirror), 0o750); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "git", "clone", "-q", "--mirror", work, mirror).CombinedOutput(); err != nil {
		t.Fatalf("mirror: %v: %s", err, out)
	}
	pinClone := filepath.Join(root, "pin")
	if err := cloneAt(t.Context(), lake, RepoAt{Repo: "o/r", RepoID: "r1", Commit: base}, pinClone, os.Stderr); err != nil {
		t.Fatal(err)
	}
	fixDir := filepath.Join(root, "fixrun")
	if out, err := exec.CommandContext(t.Context(), "git", "clone", "-q", "--no-hardlinks", pinClone, fixDir).CombinedOutput(); err != nil { //nolint:gosec // as runFix
		t.Fatalf("copy: %v: %s", err, out)
	}
	for _, d := range []string{pinClone, fixDir} {
		if out, err := exec.CommandContext(t.Context(), "git", "-C", d, "cat-file", "-e", fix).CombinedOutput(); err == nil {
			t.Errorf("the fix commit is in %s: %s", d, out)
		}
		if out, _ := exec.CommandContext(t.Context(), "git", "-C", d, "rev-list", "--all", "--count").Output(); strings.TrimSpace(string(out)) != "1" && d == pinClone {
			t.Errorf("the pin clone reaches %s commits, want 1 (the base)", out)
		}
		if _, err := os.Stat(filepath.Join(d, ".git", "objects", "info", "alternates")); err == nil {
			t.Errorf("%s has alternates", d)
		}
	}
	// the mirror holds it and the account reads it
	if out, err := exec.CommandContext(t.Context(), "git", "-C", mirror, "cat-file", "-p", fix).CombinedOutput(); err != nil || !strings.Contains(string(out), "fix") {
		t.Errorf("the mirror does not give the fix to its own account: %v %s", err, out)
	}
}
