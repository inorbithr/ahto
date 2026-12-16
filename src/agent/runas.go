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
	return checkRunUser(spec, u, os.Geteuid(), os.Getegid(), dataOwner())
}

// checkRunUser refuses root (uid or gid 0), the gateway's own user or group, the owner of
// the gateway's data folder (dataUID, -1 when unknown), and a home that is not a clean
// absolute path.
func checkRunUser(spec string, u *user.User, euid, egid, dataUID int) (*runUser, error) {
	uid, uerr := strconv.ParseUint(u.Uid, 10, 32)
	gid, gerr := strconv.ParseUint(u.Gid, 10, 32)
	switch {
	case uerr != nil || gerr != nil:
		return nil, fmt.Errorf("agent: run_as %q: no numeric uid and gid", spec)
	case uid == 0 || gid == 0:
		return nil, fmt.Errorf("agent: run_as %q is root (uid %d, gid %d)", spec, uid, gid)
	case int(uid) == euid || int(gid) == egid:
		return nil, fmt.Errorf("agent: run_as %q shares the uid or gid the gateway runs as; use another user and group", spec)
	case int(uid) == dataUID:
		return nil, fmt.Errorf("agent: run_as %q may not be the data folder's owner (uid %d); use another user", spec, uid)
	case !filepath.IsAbs(u.HomeDir) || filepath.Clean(u.HomeDir) != u.HomeDir:
		return nil, fmt.Errorf("agent: run_as %q has no clean absolute home folder", spec)
	}
	return &runUser{uid: uint32(uid), gid: uint32(gid), home: u.HomeDir}, nil
}

// env is a run's environment as this user: the gateway's home, per-user folders (XDG_*,
// which in the image point into the gateway's data), temp folders and CLAUDE_CONFIG_DIR are
// dropped and this user's own set; runProcess adds TMPDIR, the run's own folder.
func (u *runUser) env(env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == "HOME" || k == "USER" || k == "LOGNAME" || k == "TMPDIR" || k == "TMP" || k == "TEMP" || k == "CLAUDE_CONFIG_DIR" || strings.HasPrefix(k, "XDG_")
	})
	name := filepath.Base(u.home)
	if n, err := user.LookupId(strconv.FormatUint(uint64(u.uid), 10)); err == nil {
		name = n.Username
	}
	return append(out, "HOME="+u.home, "USER="+name, "LOGNAME="+name, "CLAUDE_CONFIG_DIR="+filepath.Join(u.home, ".claude"))
}

// chownFile hands the open file f to this user: through the descriptor, so a path swapped
// for a link after it was made is not followed.
func (u *runUser) chownFile(f *os.File) error {
	return f.Chown(int(u.uid), int(u.gid))
}
