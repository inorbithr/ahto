package history

// The grader runs code the agent wrote, so it sees a view of the host and not the host: its
// clone and its own HOME (read-write), its toolchain (read-only) and the system's read-only
// folders, nothing of the user's home (RFC 0031, issue 1355, PR 1373). confine_linux.go builds
// the view with user, mount, pid, IPC and UTS namespaces; confine_darwin.go with a sandbox-exec
// profile. Where neither works the grader is refused.

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// ErrNoConfinement is a platform that cannot hide the host's files from the grader.
var ErrNoConfinement = errors.New("the grader's view of the files cannot be restricted here")

// view is what the grader can see of the host's files, beside the system's read-only folders.
type view struct {
	rw   []string // the clone and the grader's HOME
	ro   []string // the toolchain
	root string   // Linux: an empty folder of ours the new root is built on
}

// hostHomes are the folders that must stay hidden: the home of this process's user, from
// $HOME and from the account database, each as given and with its symlinks resolved.
func hostHomes() []string {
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

// covers says whether parent is p or a folder above it.
func covers(parent, p string) bool {
	rel, err := filepath.Rel(parent, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// clean makes every path absolute with its symlinks resolved, refuses a path that does not
// exist, is the root, or is (or holds) a folder of forbid, drops a read-only path another one
// already holds, and keeps the order parents first.
func (v view) clean(forbid []string) (view, error) {
	fix := func(ps []string) ([]string, error) {
		var out []string
		for _, p := range ps {
			if p == "" {
				continue
			}
			abs, err := filepath.Abs(p)
			if err != nil {
				return nil, err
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
				if covers(r, f) {
					return nil, fmt.Errorf("the grader's view: %s holds %s, which must stay hidden", r, f)
				}
			}
			out = append(out, r)
		}
		return out, nil
	}
	rw, err := fix(v.rw)
	if err != nil {
		return v, err
	}
	ro, err := fix(v.ro)
	if err != nil {
		return v, err
	}
	var kept []string
	for _, p := range ro {
		covered := false
		for _, q := range ro {
			if q != p && covers(q, p) {
				covered = true
			}
		}
		if !covered && !contains(kept, p) {
			kept = append(kept, p)
		}
	}
	v.rw, v.ro = rw, kept
	return v, nil
}
