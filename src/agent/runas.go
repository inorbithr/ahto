package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/inorbithr/ahto/src/internal/peeruid"
	"github.com/inorbithr/ahto/src/runas"
)

// runUser is the account an agent's program runs as (agents.run_as). The program is the
// vendor's, driven by a model that reads a stranger's repository, so it must not run as the
// gateway's user: that user owns the node key, the write token and the sessions. A run as
// another user cannot read what the gateway keeps 0600 in its 0700 folders.
//
// The gateway holds no privilege for this. It starts the helper ahto-runas (src/runas),
// the one program with CAP_SETUID and CAP_SETGID, which only the gateway's group can run
// and which switches to the one user its root-owned config names. A run that cannot be
// started that way never falls back to the gateway's user.
type runUser struct {
	uid, gid uint32
	name     string
	home     string
	// mcp is this run's private MCP config JSON, when its servers carry headers or env. It
	// goes to the helper on a pipe and never touches the gateway's disk; privateMCPConfig
	// sets it, and a runUser is made per run.
	mcp string
}

// lookupRunUser resolves spec, a user name or a numeric uid, and refuses what is no
// separation at all (checkRunUser).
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
	return checkRunUser(spec, u, os.Geteuid(), os.Getegid())
}

// checkRunUser refuses root (uid or gid 0), the gateway's own user or group, and a home
// that is not a clean absolute path. spec names the user in the errors.
func checkRunUser(spec string, u *user.User, euid, egid int) (*runUser, error) {
	uid, uerr := strconv.ParseUint(u.Uid, 10, 32)
	gid, gerr := strconv.ParseUint(u.Gid, 10, 32)
	switch {
	case uerr != nil || gerr != nil:
		return nil, fmt.Errorf("agent: run_as %q: no numeric uid and gid", spec)
	case uid == 0 || gid == 0:
		return nil, fmt.Errorf("agent: run_as %q is root (uid %d, gid %d)", spec, uid, gid)
	case int(uid) == euid || int(gid) == egid:
		return nil, fmt.Errorf("agent: run_as %q shares the uid or gid the gateway runs as; use another user and group", spec)
	case !filepath.IsAbs(u.HomeDir) || filepath.Clean(u.HomeDir) != u.HomeDir:
		return nil, fmt.Errorf("agent: run_as %q has no clean absolute home folder", spec)
	}
	return &runUser{uid: uint32(uid), gid: uint32(gid), name: u.Username, home: u.HomeDir}, nil
}

// command is the helper's start of the program path with args as this user, in cwd (empty:
// a scratch folder the helper makes and removes). env loses what the helper owns.
func (u *runUser) command(path string, args, env []string, cwd string) (helper string, hargs, henv []string, err error) {
	helper, err = exec.LookPath(runas.Helper)
	if err != nil {
		return "", nil, nil, fmt.Errorf("%w: agents.run_as needs %s on PATH (the claude image has it): %w", ErrNotReady, runas.Helper, err)
	}
	return helper, runas.Argv(runas.Options{User: u.name, Cwd: cwd, HasMCP: u.mcp != "", Program: path, ProgramArg: args}), runas.Filter(env), nil
}

// RefuseWriteFrom is protocol.Options.RefuseWriteFrom for agents.run_as spec: it refuses a
// write whose loopback peer belongs to the run user, or whose owner the kernel does not
// list (it fails closed). The agent's program shares the container's loopback with the
// gateway, which needs no sign-in there, so without this it could call the gateway's API,
// writes included. It returns nil, no guard, when spec is empty, names no usable user (no
// run can start then), or the system cannot say who owns a socket (not Linux).
func RefuseWriteFrom(spec string) func(peer string) bool {
	if spec == "" || runtime.GOOS != "linux" {
		return nil
	}
	u, err := lookupRunUser(spec)
	if err != nil {
		return nil
	}
	return func(peer string) bool {
		uid, ok := peeruid.Of(peer)
		return !ok || uid == u.uid
	}
}
