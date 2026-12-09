package agent

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// runUser is the account an agent's program runs as (agents.run_as). The program is the
// vendor's, driven by a model that reads a stranger's repository, so it must not run as the
// gateway's user: that user owns the node key, the write token and the sessions. A run as
// another user cannot read what the gateway keeps 0600 in its 0700 folders. The gateway
// needs CAP_SETUID and CAP_SETGID to start a run as that user (CAP_CHOWN too, to hand it
// its home and the run's own files); a run that cannot be started as it never falls back
// to the gateway's user.
type runUser struct {
	uid, gid uint32
	home     string
}

// lookupRunUser resolves spec, a user name or a numeric uid. It refuses root and the
// gateway's own user, which would be no separation at all, and a home that is not an
// absolute path.
func lookupRunUser(spec string) (*runUser, error) {
	u, err := user.Lookup(spec)
	if err != nil {
		var unknown user.UnknownUserError
		if !errors.As(err, &unknown) {
			return nil, fmt.Errorf("agent: run_as %q: %w", spec, err)
		}
		if _, nerr := strconv.ParseUint(spec, 10, 32); nerr != nil {
			return nil, fmt.Errorf("agent: run_as %q: %w", spec, err)
		}
		if u, err = user.LookupId(spec); err != nil {
			return nil, fmt.Errorf("agent: run_as %q: %w", spec, err)
		}
	}
	uid, uerr := strconv.ParseUint(u.Uid, 10, 32)
	gid, gerr := strconv.ParseUint(u.Gid, 10, 32)
	switch {
	case uerr != nil || gerr != nil:
		return nil, fmt.Errorf("agent: run_as %q: no numeric uid and gid", spec)
	case uid == 0:
		return nil, fmt.Errorf("agent: run_as %q is root", spec)
	case uid == uint64(os.Geteuid()):
		return nil, fmt.Errorf("agent: run_as %q is the user the gateway runs as; use another one", spec)
	case !filepath.IsAbs(u.HomeDir):
		return nil, fmt.Errorf("agent: run_as %q has no home folder", spec)
	}
	return &runUser{uid: uint32(uid), gid: uint32(gid), home: filepath.Clean(u.HomeDir)}, nil
}

// env is a run's environment as this user: the gateway's home and per-user folders
// (XDG_*, which in the image point into the gateway's data) are replaced by this user's.
func (u *runUser) env(env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == "HOME" || k == "USER" || k == "LOGNAME" || strings.HasPrefix(k, "XDG_")
	})
	name := filepath.Base(u.home)
	if n, err := user.LookupId(strconv.FormatUint(uint64(u.uid), 10)); err == nil {
		name = n.Username
	}
	return append(out, "HOME="+u.home, "USER="+name, "LOGNAME="+name)
}

// chown hands path to this user.
func (u *runUser) chown(path string) error {
	return os.Chown(path, int(u.uid), int(u.gid))
}

// prepareHome makes the user's home (where the CLI keeps its sign-in and settings) and
// hands it over, 0700, so only this user reads the sign-in. It is safe to repeat. A home
// that others can read is tightened while the gateway still owns it; once it is the run
// user's, the gateway cannot chmod it, so a loose one is refused.
func (u *runUser) prepareHome() error {
	if err := os.MkdirAll(u.home, 0o700); err != nil {
		return err
	}
	fi, err := os.Stat(u.home)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(u.home, 0o700); err != nil { //nolint:gosec // G302: a folder, 0700 is the private mode
			return fmt.Errorf("it is open to others (mode %#o) and cannot be tightened: %w", fi.Mode().Perm(), err)
		}
	}
	return u.chown(u.home)
}
