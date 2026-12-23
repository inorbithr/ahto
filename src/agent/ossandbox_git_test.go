//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"slices"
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
