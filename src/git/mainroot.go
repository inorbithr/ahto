package git

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/internal/gitdir"
)

// MainRoot is the root of the repository dir is in: for a linked worktree the main repository's (the bare folder
// when that is bare), and dir itself outside a repository. It reads the repository's files and runs no git.
func MainRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		if fi, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			if fi.Mode().IsRegular() { // a linked .git is not followed
				if main := mainOf(d); main != "" {
					return main
				}
			}
			return d
		}
		if d == filepath.Dir(d) {
			return dir
		}
	}
}

// mainOf is the main repository's root of the linked worktree at d, "" when d is none. A .git file can name any
// folder, so it counts only when that folder is one of the repository's worktrees and names this .git in turn.
func mainOf(d string) string {
	git, common, err := gitdir.Dirs(d)
	if err != nil || !sameFile(filepath.Dir(git), filepath.Join(common, "worktrees")) {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(git, "gitdir")) //nolint:gosec // G304: a git folder's own file, compared only
	if err != nil || !sameFile(gitdir.From(git, strings.TrimSpace(string(b))), filepath.Join(d, ".git")) {
		return ""
	}
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	return common
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a) //nolint:gosec // G703: compared only, nothing of it is read
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}
