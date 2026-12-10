// Package confine runs a command with a view of the host and not the host. The fix
// family's grader runs code the agent wrote, so it sees: its clone and its own HOME
// (read-write), its toolchain (read-only) and the system's read-only folders, nothing of the
// user's home (RFC 0031, issue 1355, PR 1373). confine_linux.go builds the view with
// bubblewrap (user, mount, pid, IPC and UTS namespaces); confine_darwin.go with a sandbox-exec
// profile. Where neither works the command is refused.
package confine

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
)

// SystemPath is the PATH folders every view holds (the system's, read-only).
const SystemPath = "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// ErrNoConfinement is a platform that cannot hide the host's files from the grader.
var ErrNoConfinement = errors.New("the grader's view of the files cannot be restricted here")

// View is what the grader can see of the host's files, beside the system's read-only folders.
type View struct {
	RW []string // the clone and the grader's HOME
	RO []string // the toolchain
}

// HostHomes are the folders that must stay hidden: the home of this process's user, from
// $HOME and from the account database, each as given and with its symlinks resolved.
func HostHomes() []string {
	var out []string
	add := func(p string) {
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		out = append(out, filepath.Clean(p))
		if r, err := filepath.EvalSymlinks(p); err == nil {
			out = append(out, r)
		}
	}
	add(os.Getenv("HOME"))
	if u, err := user.Current(); err == nil {
		add(u.HomeDir)
	}
	return out
}

// Covers says whether parent is p or a folder above it.
func Covers(parent, p string) bool {
	rel, err := filepath.Rel(parent, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// PlainDir refuses p unless it is a folder that is not itself a symbolic link (Lstat, so the
// link is not followed).
func PlainDir(p string) error {
	fi, err := os.Lstat(p)
	switch {
	case err != nil:
		return err
	case fi.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%s is a symbolic link", p)
	case !fi.IsDir():
		return fmt.Errorf("%s is not a folder", p)
	}
	return nil
}

// Clean makes every path absolute with its symlinks resolved, refuses a path that does not
// exist, is the root, or is (or holds) a folder of forbid, drops a read-only path another one
// already holds, and keeps the order parents first. A read-write path may be one the agent made,
// so it must not itself be a symbolic link: binding a link's target read-write would hand over
// whatever the agent pointed it at.
func (v View) Clean(forbid []string) (View, error) {
	fix := func(ps []string, plain bool) ([]string, error) {
		var out []string
		for _, p := range ps {
			if p == "" {
				continue
			}
			abs, err := filepath.Abs(p)
			if err != nil {
				return nil, err
			}
			if plain {
				if err := PlainDir(abs); err != nil {
					return nil, fmt.Errorf("the grader's view: read-write path: %w", err)
				}
			}
			r, err := filepath.EvalSymlinks(abs)
			if err != nil {
				return nil, fmt.Errorf("the grader's view: %w", err)
			}
			if strings.ContainsAny(r, "\"\\\n") {
				return nil, fmt.Errorf("the grader's view: %q has a character the sandbox profile cannot hold", r)
			}
			if r == "/" {
				return nil, errors.New("the grader's view: the root cannot be bound")
			}
			for _, f := range forbid {
				if Covers(r, f) {
					return nil, fmt.Errorf("the grader's view: %s holds %s, which must stay hidden", r, f)
				}
			}
			out = append(out, r)
		}
		return out, nil
	}
	rw, err := fix(v.RW, true)
	if err != nil {
		return v, err
	}
	ro, err := fix(v.RO, false)
	if err != nil {
		return v, err
	}
	var kept []string
	for _, p := range ro {
		covered := false
		for _, q := range ro {
			if q != p && Covers(q, p) {
				covered = true
			}
		}
		if !covered && !slices.Contains(kept, p) {
			kept = append(kept, p)
		}
	}
	v.RW, v.RO = rw, kept
	return v, nil
}
