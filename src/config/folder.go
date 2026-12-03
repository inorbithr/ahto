package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/internal/datadir"
)

// ErrOutsideRoots is a folder that lies outside the gateway's allowed roots
// (protocol.local_roots). It wraps nothing; callers map it to InvalidArgument.
var ErrOutsideRoots = errors.New("the folder is outside the gateway's allowed roots (protocol.local_roots)")

// LocalFolder is a folder a client named on the server's machine, as the server reads it:
// "file://" is dropped, "~/" is the home directory, a relative path is refused because the
// server's working directory means nothing to the caller, and the result is cleaned. When
// roots is non-empty the folder must lie within one of them, resolving symlinks on both
// sides so a link cannot escape a root; an empty roots allows any absolute path (the
// default). Adding a repository, adding a function and listing folders all take folders
// this way, so the root boundary cannot be skipped by reaching another surface.
func LocalFolder(raw string, roots []string) (string, error) {
	p, err := absFolder(raw)
	if err != nil {
		return "", err
	}
	if err := withinRoots(p, roots); err != nil {
		return "", err
	}
	return p, nil
}

// absFolder expands and cleans raw into an absolute path without touching the filesystem.
func absFolder(raw string) (string, error) {
	p := strings.TrimPrefix(raw, "file://")
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("no home directory for ~/: %w", err)
		}
		p = filepath.Join(home, rest)
	} else if p == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("no home directory for ~: %w", err)
		}
		p = home
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("give the folder as an absolute path or one starting with ~/")
	}
	return filepath.Clean(p), nil
}

// withinRoots reports nil when p (an absolute, cleaned path) lies within one of roots, or
// ErrOutsideRoots otherwise. Empty roots allows any path. Both p and each root are resolved
// through symlinks when they exist, so a symlink under a root that points elsewhere, or a
// candidate reached through a symlink, is judged by where it really is.
func withinRoots(p string, roots []string) error {
	if len(roots) == 0 {
		return nil
	}
	real := datadir.Real(p)
	for _, r := range roots {
		root, err := absFolder(r)
		if err != nil {
			// A root the operator cannot even express never widens access.
			continue
		}
		if contained(real, datadir.Real(root)) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrOutsideRoots, p)
}

// contained reports whether path is root itself or lies under it, by path segment so that
// /lake-of-secrets is not taken to be under /lake.
func contained(path, root string) bool {
	if path == root {
		return true
	}
	return strings.HasPrefix(path, root+string(os.PathSeparator))
}
