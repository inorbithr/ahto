//go:build linux

package runas

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// Env is what the helper runs in. Main fills it from the process; tests replace the parts
// that need root.
type Env struct {
	ConfigFile string
	ConfigUid  uint32                           // who must own ConfigFile: root
	Uid, Gid   int                              // the helper's own user, which the run user must not be
	Environ    []string                         // the gateway's environment
	Lookup     func(string) (*user.User, error) // the user database
	Switch     func(uid, gid uint32) error      // become the run user, for good
	Lock       func() error                     // give up what the helper held (capabilities), once switched
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	MCP        *os.File // the MCP config pipe (MCPFd), read when --mcp-fd is given
}

// Default is the Env of the real process.
func Default() Env {
	return Env{ConfigFile: ConfigFile, Uid: os.Getuid(), Gid: os.Getgid(), Environ: os.Environ(),
		Lookup: user.Lookup, Switch: switchUser, Lock: dropPrivileges,
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, MCP: os.NewFile(MCPFd, "mcp-config")}
}

type request struct {
	user, cwd string
	mcp       bool
	prog      string
	args      []string
}

func parse(args []string) (r request, err error) {
	for len(args) > 0 {
		switch a := args[0]; a {
		case "--user", "--cwd":
			if len(args) < 2 {
				return r, fmt.Errorf("%s needs a value", a)
			}
			if a == "--user" {
				r.user = args[1]
			} else {
				r.cwd = args[1]
			}
			args = args[2:]
		case "--mcp-fd":
			r.mcp, args = true, args[1:]
		case "--":
			if len(args) < 2 {
				return r, errors.New("no program")
			}
			r.prog, r.args = args[1], args[2:]
			if !filepath.IsAbs(r.prog) {
				return r, errors.New("the program must be an absolute path")
			}
			if r.user == "" {
				return r, errors.New("--user is required")
			}
			return r, nil
		default:
			return r, fmt.Errorf("unknown argument %q", a)
		}
	}
	return r, errors.New("no program")
}

// Exit codes: the program's own, or these.
const (
	exitRefused = 125 // the helper refused the request; the program did not run
	exitNoStart = 126 // the program could not be started
)

// Run does one run and returns the exit code. It refuses, with a message on Stderr and
// without running the program, every request that is not for the one configured user.
func Run(args []string, e Env) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(e.Stderr, "ahto-runas: "+format+"\n", a...)
		return exitRefused
	}
	r, err := parse(args)
	if err != nil {
		return fail("%v", err)
	}
	u, err := e.target(r.user)
	if err != nil {
		return fail("%v", err)
	}
	if err := CheckHome(u.home, u.uid); err != nil {
		return fail("%v", err)
	}
	if err := e.Switch(u.uid, u.gid); err != nil {
		return fail("switching to %s: %v", r.user, err)
	}
	if err := e.Lock(); err != nil {
		return fail("giving up privileges: %v", err)
	}
	// Now the run user, and checked again: nothing before the switch is trusted.
	if err := CheckHome(u.home, u.uid); err != nil {
		return fail("%v", err)
	}
	var mcp []byte
	if r.mcp {
		if e.MCP == nil {
			return fail("--mcp-fd without a descriptor")
		}
		if mcp, err = io.ReadAll(io.LimitReader(e.MCP, 1<<20)); err != nil {
			return fail("reading the MCP config: %v", err)
		}
		_ = e.MCP.Close()
	}
	sc, err := newScratch(filepath.Join(u.home, "runs"))
	if err != nil {
		return fail("scratch folder: %v", err)
	}
	defer sc.remove()
	cwd := r.cwd
	if cwd == "" {
		cwd = filepath.Join(sc.dir, "work")
		if err := os.Mkdir(cwd, 0o700); err != nil {
			return fail("%v", err)
		}
	}
	if err := os.Mkdir(filepath.Join(sc.dir, "tmp"), 0o700); err != nil {
		return fail("%v", err)
	}
	progArgs := append([]string(nil), r.args...)
	if r.mcp {
		f := filepath.Join(sc.dir, "mcp.json")
		if err := os.WriteFile(f, mcp, 0o600); err != nil {
			return fail("%v", err)
		}
		for i, a := range progArgs {
			if a == MCPConfig {
				progArgs[i] = f
			}
		}
	}
	cmd := exec.Command(r.prog, progArgs...) //nolint:gosec // G204: the program the gateway chose, run as the unprivileged run user
	cmd.Dir, cmd.Env = cwd, runEnv(e.Environ, u, filepath.Join(sc.dir, "tmp"))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = e.Stdin, e.Stdout, e.Stderr
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(sig)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(e.Stderr, "ahto-runas: starting %s: %v\n", r.prog, err)
		return exitNoStart
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case s := <-sig:
			_ = cmd.Process.Signal(s)
		case err := <-done:
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					return 128 + int(ws.Signal())
				}
				return ee.ExitCode()
			}
			if err != nil {
				return exitNoStart
			}
			return 0
		}
	}
}

// target is the run user for name, or why not. name must be the one the config file
// names; uid 0 and gid 0 and the helper's own user and group are refused, so the helper
// can never hand out more than a separate account that holds nothing.
type target struct {
	uid, gid uint32
	name     string
	home     string
}

func (e Env) target(name string) (*target, error) {
	want, err := readConfig(e.ConfigFile, e.ConfigUid)
	if err != nil {
		return nil, err
	}
	if name != want {
		return nil, fmt.Errorf("user %q is not the configured run user", name)
	}
	u, err := e.Lookup(name)
	if err != nil {
		return nil, err
	}
	uid, uerr := strconv.ParseUint(u.Uid, 10, 32)
	gid, gerr := strconv.ParseUint(u.Gid, 10, 32)
	switch {
	case uerr != nil || gerr != nil:
		return nil, fmt.Errorf("user %q has no numeric uid and gid", name)
	case uid == 0 || gid == 0:
		return nil, fmt.Errorf("user %q is root (uid %d, gid %d)", name, uid, gid)
	case int(uid) == e.Uid || int(gid) == e.Gid:
		return nil, fmt.Errorf("user %q shares the helper's own uid or gid", name)
	case !filepath.IsAbs(u.HomeDir) || filepath.Clean(u.HomeDir) != u.HomeDir:
		return nil, fmt.Errorf("user %q has no clean absolute home", name)
	}
	return &target{uid: uint32(uid), gid: uint32(gid), name: name, home: u.HomeDir}, nil
}

// readConfig reads the run user's name from path, which must be a regular file owned by
// owner (root) that nobody else can write.
func readConfig(path string, owner uint32) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("no run user configured: %w", err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() || st.Uid != owner || fi.Mode().Perm()&0o022 != 0 {
		return "", fmt.Errorf("%s must be a regular file owned by uid %d and not writable by others", path, owner)
	}
	b, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return "", err
	}
	name := string(b)
	for len(name) > 0 && (name[len(name)-1] == '\n' || name[len(name)-1] == ' ') {
		name = name[:len(name)-1]
	}
	if name == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return name, nil
}

// runEnv is the program's environment: what the gateway passed, minus the Denied
// variables, plus the fixed ones, all of them the run user's own.
func runEnv(gateway []string, u *target, tmp string) []string {
	return append(Filter(gateway), "HOME="+u.home, "USER="+u.name, "LOGNAME="+u.name, "PATH="+FixedPath,
		"TMPDIR="+tmp, "CLAUDE_CONFIG_DIR="+filepath.Join(u.home, ".claude"))
}

// scratch is one run's folder under the run user's home. It is held with a lock so a
// later run can tell a folder whose run is dead (the helper was killed) from a live one.
type scratch struct {
	dir  string
	lock *os.File
}

func newScratch(parent string) (*scratch, error) {
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	sweep(parent)
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	dir := filepath.Join(parent, "r-"+hex.EncodeToString(b))
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	l, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // G304: under the run user's own folder
	if err == nil {
		err = syscall.Flock(int(l.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return &scratch{dir: dir, lock: l}, nil
}

func (s *scratch) remove() {
	_ = os.RemoveAll(s.dir)
	_ = s.lock.Close()
}

// sweep removes the folders of runs that are gone: ones whose lock nobody holds. A folder
// without a lock file yet is a run starting, and is left for a minute.
func sweep(parent string) {
	ents, _ := os.ReadDir(parent)
	for _, e := range ents {
		dir := filepath.Join(parent, e.Name())
		if !e.IsDir() {
			continue
		}
		l, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR, 0) //nolint:gosec // G304: under the run user's own folder
		if err != nil {
			if fi, serr := e.Info(); serr == nil && time.Since(fi.ModTime()) > time.Minute {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		if syscall.Flock(int(l.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			_ = os.RemoveAll(dir)
		}
		_ = l.Close()
	}
}

// switchUser makes the process the run user for good: groups first, then gid, then uid.
// It needs CAP_SETUID and CAP_SETGID, the helper's file capabilities.
func switchUser(uid, gid uint32) error {
	if err := syscall.Setgroups([]int{}); err != nil {
		return err
	}
	if err := syscall.Setgid(int(gid)); err != nil {
		return err
	}
	if err := syscall.Setuid(int(uid)); err != nil {
		return err
	}
	if syscall.Getuid() != int(uid) || syscall.Geteuid() != int(uid) || syscall.Getgid() != int(gid) || syscall.Getegid() != int(gid) {
		return errors.New("the switch did not take")
	}
	return nil
}

// dropPrivileges clears every capability of every thread, so the program, which has the
// helper's uid, finds none to use through the helper, and sets no_new_privs, which the
// program inherits.
func dropPrivileges() error {
	const (
		prSetNoNewPrivs = 38
		prCapAmbient    = 47
		ambientClearAll = 4
		capV3           = 0x20080522
	)
	hdr := struct {
		version uint32
		pid     int32
	}{version: capV3}
	var data [2]struct{ effective, permitted, inheritable uint32 }
	for _, c := range []struct {
		trap uintptr
		a, b uintptr
		c    uintptr
	}{
		{syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0},
		{syscall.SYS_PRCTL, prCapAmbient, ambientClearAll, 0},
		{syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0},
	} {
		if _, _, errno := syscall.AllThreadsSyscall(c.trap, c.a, c.b, c.c); errno != 0 {
			return errno
		}
	}
	return nil
}
