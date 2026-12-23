//go:build unix

package agent

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/sandbox"
)

// gitBase is a scratch folder with its own home and data folder.
func gitBase(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	return base
}

// put makes empty files and their folders.
func put(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// checkout lays out the files of a plain checkout in dir.
func checkout(t *testing.T, dir string) string {
	t.Helper()
	for _, f := range []string{"HEAD", "config", "objects/x", "hooks/h"} {
		put(t, filepath.Join(dir, ".git", f))
	}
	return dir
}

// gitPolicy is the policy of a tab in dir with set, checked as a caller checks it.
func gitPolicy(t *testing.T, set OSSandbox, dir string) sandbox.Policy {
	t.Helper()
	p, err := DefaultPolicy(set, Task{Dir: dir}, "", "linux")
	if err == nil {
		err = p.Validate()
	}
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// held fails for each path that a provider would let the program write or make.
func held(t *testing.T, p sandbox.Policy, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if !slices.Contains(p.Read, path) && !slices.Contains(p.Sealed, path) {
			t.Errorf("not held: %s", path)
		}
	}
}

// TestGitNamesHeld proves every git folder of a repository holds config and commondir
// with the hooks, there or not.
func TestGitNamesHeld(t *testing.T) {
	base := gitBase(t)
	a := checkout(t, filepath.Join(base, "a"))
	git := a + "/.git"
	put(t, git+"/worktrees/w/gitdir", git+"/modules/lib/HEAD")
	p := gitPolicy(t, OSSandbox{}, a)
	for _, dir := range []string{git, git + "/worktrees/w", git + "/modules/lib"} {
		for _, name := range []string{"config", "config.worktree", "commondir"} {
			held(t, p, dir+"/"+name)
		}
	}
	held(t, p, git+"/hooks", git+"/info", git+"/modules/lib/hooks", git+"/modules/lib/info", git+"/worktrees/w/gitdir")
}

// TestGitLinkHeld proves a name that is a link is held itself, with what it leads to,
// and that a link to nothing is held too.
func TestGitLinkHeld(t *testing.T) {
	base := gitBase(t)
	a := checkout(t, filepath.Join(base, "a"))
	git := a + "/.git"
	put(t, a+"/tools/h")
	if err := os.RemoveAll(git + "/hooks"); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"hooks": "../tools", "info": "../via", "config.worktree": "../none"} {
		if err := os.Symlink(to, filepath.Join(git, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("tools", a+"/via"); err != nil {
		t.Fatal(err)
	}
	p := gitPolicy(t, OSSandbox{}, a)
	held(t, p, git+"/hooks", a+"/tools", git+"/info", a+"/via", git+"/config.worktree", a+"/none")
	for _, name := range []string{git + "/hooks", git + "/info", a + "/via", git + "/config.worktree"} {
		if !slices.Contains(p.Sealed, name) {
			t.Errorf("the link's own name is not held: %s", name)
		}
	}
}

// TestGitWorktreesOfAnyName proves a repository whose path reads as a pattern still has
// its linked worktrees' folders held.
func TestGitWorktreesOfAnyName(t *testing.T) {
	base := gitBase(t)
	a := checkout(t, filepath.Join(base, "x[1]"))
	w := a + "/.git/worktrees/w"
	put(t, w+"/commondir", w+"/gitdir")
	held(t, gitPolicy(t, OSSandbox{}, a), w+"/commondir", w+"/gitdir", w+"/config.worktree")
}

// TestGitModuleNamedObjects proves a submodule whose name ends in objects is held.
func TestGitModuleNamedObjects(t *testing.T) {
	base := gitBase(t)
	a := checkout(t, filepath.Join(base, "a"))
	for _, m := range []string{a + "/.git/modules/objects", a + "/.git/modules/lib/objects"} {
		put(t, m+"/HEAD", m+"/config", m+"/objects/x", m+"/hooks/h")
	}
	// A HEAD beside a submodule, which a program can make, changes nothing.
	for _, head := range []string{"", a + "/.git/modules/HEAD", a + "/.git/modules/lib/HEAD"} {
		if head != "" {
			put(t, head)
		}
		p := gitPolicy(t, OSSandbox{}, a)
		for _, m := range []string{a + "/.git/modules/objects", a + "/.git/modules/lib/objects"} {
			held(t, p, m+"/hooks", m+"/config")
		}
	}
}

// A link with a name before a .. leads elsewhere than its text says once that name is a
// link too, so it is refused; one that only starts with .. is followed.
func TestGitLinkThroughAName(t *testing.T) {
	base := gitBase(t)
	a := checkout(t, filepath.Join(base, "a"))
	put(t, a+"/deep/dir/f")
	hooks := a + "/.git/hooks"
	link := func(to string) {
		t.Helper()
		if err := errors.Join(os.RemoveAll(hooks), os.Symlink(to, hooks)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("deep/dir", a+"/x"); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"../x/../late", a + "/x/../late"} {
		link(to)
		if _, err := DefaultPolicy(OSSandbox{}, Task{Dir: a}, "", "linux"); err == nil || !strings.Contains(err.Error(), "..") {
			t.Errorf("a hooks link to %s: %v", to, err)
		}
	}
	link("../late/")
	held(t, gitPolicy(t, OSSandbox{}, a), a+"/late", hooks)
}

// TestPlainFolderWithHead proves a folder that only has a file HEAD is no repository.
func TestPlainFolderWithHead(t *testing.T) {
	base := gitBase(t)
	put(t, base+"/h/HEAD")
	if p := gitPolicy(t, OSSandbox{}, base+"/h"); len(p.Sealed) != 0 {
		t.Errorf("sealed = %v", p.Sealed)
	}
}

// TestGitInEveryWriteFolder proves a repository a setting lets the program write is held
// as its own folder is.
func TestGitInEveryWriteFolder(t *testing.T) {
	base := gitBase(t)
	a, o := checkout(t, filepath.Join(base, "a")), checkout(t, filepath.Join(base, "o"))
	p := gitPolicy(t, OSSandbox{Write: []string{o}}, a)
	held(t, p, a+"/.git/hooks", a+"/.git/config", o+"/.git/hooks", o+"/.git/config", o+"/.git/commondir")
}
