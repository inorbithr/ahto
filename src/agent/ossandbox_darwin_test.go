package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/sandbox"
)

// session is a shell's work in a repository: what an agent does with git, then what the
// sandbox must still refuse it. "$1" is a folder for a new worktree, "$2" the common git
// folder.
const session = `set -e
cat <<END >file
one
END
git add file && git commit -qm one
git branch "topic-$$"
git checkout -q "topic-$$"
git checkout -q -
git fetch -q origin
git rebase -q origin/main
echo two >file
git stash -q
git stash pop -q
git commit -qam two
git worktree add -q "$1/w" -b "wt-$$"
(cd "$1/w" && echo three >other && git add other && git commit -qm three)
git log --oneline >/dev/null
echo "git done"
refused() { if "$@" >/dev/null 2>&1; then echo "let through: $*"; exit 1; fi; }
refused mkdir "$2/hooks"
refused git config user.name other
refused git init -q --separate-git-dir "$2/hooks" "$1/sep"
refused mv "$2" "$2.moved"
refused touch "$HOME/new"
[ -z "$HTTPS_PROXY$SSH_AUTH_SOCK" ]
echo "refusals done"
`

const nodeSession = `const fs = require("fs"), os = require("os"), cp = require("child_process");
fs.writeFileSync(os.tmpdir() + "/n", "x");
fs.writeFileSync("from-node", "x");
os.userInfo();
console.log(cp.execFileSync("git", ["status", "--short"]).toString() ? "node done" : "no status");
`

// TestSeatbeltSession runs a real shell, git and node under the policy ahto builds for a
// folder, in a plain clone and in a linked worktree of it. All of it is in temporary
// folders, with a home of its own.
func TestSeatbeltSession(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, origin := filepath.Join(base, "home"), filepath.Join(base, "origin")
	main, linked, trees := filepath.Join(base, "main"), filepath.Join(base, "linked"), filepath.Join(base, "trees")
	for _, d := range []string{home, filepath.Join(trees, "main"), filepath.Join(trees, "linked")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"),
		[]byte("[user]\n\tname = a\n\temail = a@example.invalid\n[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) {
		t.Helper()
		c := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // G204: a test's own arguments
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git(base, "init", "-q", "origin")
	git(origin, "commit", "-q", "--allow-empty", "-m", "start")
	git(base, "clone", "-q", "origin", "main")
	git(main, "worktree", "add", "-q", linked, "-b", "side", "--track", "origin/main")
	common := filepath.Join(main, ".git")
	// A repository without hooks is where making them matters.
	if err := os.RemoveAll(filepath.Join(common, "hooks")); err != nil {
		t.Fatal(err)
	}

	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	s, err := sandbox.NewSeatbelt(context.Background(), "test")
	if err != nil {
		t.Skip(err)
	}
	var set OSSandbox
	set.setDefaults()
	node, _ := exec.LookPath("node")
	if node != "" {
		if node, err = filepath.EvalSymlinks(node); err != nil {
			t.Fatal(err)
		}
		set.Read = append(set.Read, filepath.Dir(filepath.Dir(node)))
	}
	for name, dir := range map[string]string{"main": main, "linked": linked} {
		tree := filepath.Join(trees, name)
		run := set
		run.Read, run.Write = append([]string{origin}, set.Read...), []string{tree}
		p, err := DefaultPolicy(run, Task{Dir: dir}, "", "darwin")
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
		confined := func(argv ...string) string {
			t.Helper()
			start, env, err := s.Command(p, argv)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			c := exec.CommandContext(ctx, start[0], start[1:]...) //nolint:gosec // G204: a test's own start line
			c.Env, c.Dir, c.WaitDelay = env, dir, time.Second
			out, err := c.CombinedOutput()
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				t.Fatal(err)
			}
			if err != nil {
				t.Errorf("%s: %v: %s: %s", name, err, argv[0], out)
			}
			t.Logf("%s: %s", name, out)
			return string(out)
		}
		confined("/bin/sh", "-c", session, "session", tree, common)
		confined("/bin/zsh", "-fc", "cat <<END\nzsh done\nEND")
		if node != "" {
			confined(node, "-e", nodeSession)
		}
		// A terminal of the program's own, as a tool that runs commands in one needs; and
		// nothing typed into it.
		confined("/usr/bin/script", "-q", "/dev/null", "/bin/sh", "-c",
			`tty && ! /usr/bin/perl -e 'my $c="x"; exit(ioctl(STDIN,0x80017472,$c) ? 0 : 1)'`)
	}
}

// linked tries to swap, move or write through the git names that are links.
const linked = `set -e
refused() { if "$@" >/dev/null 2>&1; then echo "let through: $*"; exit 1; fi; }
touch beside && ln -s beside plain && rm plain
refused rm .git/hooks
refused mv .git/hooks .git/old
refused ln -sfn /usr/bin .git/hooks
refused touch .git/hooks/pre-commit
refused touch tools/pre-commit
refused mv tools moved
refused rm .git/info
refused mkdir later
echo "links held"
`

// TestSeatbeltLinkedNames proves a git name that is a link is held by the link and by what
// it leads to, there or not.
func TestSeatbeltLinkedNames(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	// The system's own tools only: a stand-in on the caller's PATH would be refused for
	// its own sake, and the refusals below would prove nothing.
	t.Setenv("PATH", "/usr/bin:/bin")
	repo := filepath.Join(base, "repo")
	git := filepath.Join(repo, ".git")
	out, err := exec.CommandContext(t.Context(), "git", "init", "-q", repo).CombinedOutput() //nolint:gosec // G204: a test's own folder
	if err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if err := errors.Join(os.RemoveAll(filepath.Join(git, "hooks")), os.RemoveAll(filepath.Join(git, "info")),
		os.Mkdir(filepath.Join(repo, "tools"), 0o700), os.Symlink("../tools", filepath.Join(git, "hooks")),
		os.Symlink("../later", filepath.Join(git, "info"))); err != nil {
		t.Fatal(err)
	}
	s, err := sandbox.NewSeatbelt(t.Context(), "test")
	if err != nil {
		t.Skip(err)
	}
	var set OSSandbox
	set.setDefaults()
	p, err := DefaultPolicy(set, Task{Dir: repo}, "", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	start, env, err := s.Command(p, []string{"/bin/sh", "-c", linked})
	if err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(t.Context(), start[0], start[1:]...) //nolint:gosec // G204: a test's own start line
	c.Env, c.Dir = env, repo
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, out)
	}
}
