// Package gitdir finds the git folders of a repository by reading its files. It never
// runs git.
package gitdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Dirs are the git folders of the repository at dir. git is dir/.git, the folder a .git
// file points to, or dir itself when it is bare. common holds the objects, refs, config
// and hooks: git, except in a linked worktree, whose commondir file names it. A dir that
// is no repository is fs.ErrNotExist. Nothing is checked about what the files point at.
func Dirs(dir string) (git, common string, err error) {
	git = filepath.Join(dir, ".git")
	fi, err := os.Stat(git)
	switch {
	case err == nil && !fi.IsDir():
		b, err := os.ReadFile(git) //nolint:gosec // G304: the .git file of the repository asked about
		if err != nil {
			return "", "", err
		}
		p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok {
			return "", "", fmt.Errorf("%s: not a gitdir file", git)
		}
		git = filepath.Clean(From(dir, strings.TrimSpace(p)))
	case errors.Is(err, fs.ErrNotExist):
		if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
			return "", "", err
		}
		git = dir
	case err != nil:
		return "", "", err
	}
	if b, err := os.ReadFile(filepath.Join(git, "commondir")); err == nil { //nolint:gosec // G304: a git folder's own file, read only
		return git, filepath.Clean(From(git, strings.TrimSpace(string(b)))), nil
	}
	return git, git, nil
}

// From is p, taken from base when it is relative, as git reads the paths in its files.
func From(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}
