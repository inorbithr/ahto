//go:build linux

package confine

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// confineArg0 and confineEnv mark the re-executed copy of this binary that builds the new
// root (init below) and then becomes the grader's command.
const (
	confineArg0 = "ahto-bench-confine"
	confineEnv  = "AHTO_BENCH_CONFINE"
)

// systemDirs are bound read-only into the view; a symlink among them is made again. Nothing
// of /home, /root, /run, /var, /mnt, /media or /opt is in the view.
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32"}

// etcFiles are the only parts of /etc in the view: the loader, the account names, name
// resolution and the certificates.
var etcFiles = []string{
	"ld.so.cache", "ld.so.conf", "ld.so.conf.d", "passwd", "group", "nsswitch.conf", "hosts",
	"resolv.conf", "host.conf", "ssl", "ca-certificates", "ca-certificates.conf", "localtime",
	"alternatives", "os-release",
}

// devNodes are the only devices in the view.
var devNodes = []string{"null", "zero", "full", "random", "urandom", "tty"}

// confineSpec is what the parent hands the re-executed copy.
type confineSpec struct {
	Root string
	RW   []string
	RO   []string
	Argv []string
	Dir  string
}

// Cmd runs cmd in the view v: new user (the caller's uid only, no root), mount, pid,
// IPC and UTS namespaces, and a new network namespace unless open. The new root is a tmpfs
// with the system's folders, the toolchain and the clone and HOME bound into it, a fresh
// /proc, a /dev of six nodes and an empty /tmp; the old root is gone after pivot_root.
// Pathname unix sockets outside the view do not exist there, abstract ones belong to the
// network namespace, and no host process is in the pid namespace. Where the kernel or an
// AppArmor rule forbids this, the command does not start and CheckGraderConfinement says so.
func Cmd(cmd *exec.Cmd, v View, open bool) error {
	spec := confineSpec{Root: v.Root, RW: v.RW, RO: v.RO, Argv: cmd.Args, Dir: cmd.Dir}
	if len(spec.Argv) == 0 || !filepath.IsAbs(spec.Argv[0]) || v.Root == "" {
		return fmt.Errorf("%w: no absolute command or root folder", ErrNoConfinement)
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	flags := uintptr(syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS)
	if !open {
		flags |= syscall.CLONE_NEWNET
	}
	// Not /proc/self/exe: with a new mount namespace the kernel refuses that exec (EACCES).
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoConfinement, err)
	}
	cmd.Path, cmd.Args = exe, []string{confineArg0}
	cmd.Env = append(cmd.Env, confineEnv+"="+string(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  flags,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
		// Only the copy that builds the root has them, and it drops them before the command.
		AmbientCaps: []uintptr{unix.CAP_SYS_ADMIN, unix.CAP_SETPCAP},
	}
	return nil
}

// init is the re-executed copy: it builds the view and replaces itself with the command.
func init() {
	if len(os.Args) == 0 || os.Args[0] != confineArg0 {
		return
	}
	raw := os.Getenv(confineEnv)
	if raw == "" {
		return
	}
	if err := runConfined(raw); err != nil {
		fmt.Fprintln(os.Stderr, "the grader's view:", err)
	}
	os.Exit(126)
}

func runConfined(raw string) error {
	var s confineSpec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return err
	}
	if err := buildRoot(s); err != nil {
		return err
	}
	if err := dropPrivileges(); err != nil {
		return err
	}
	if s.Dir != "" {
		if err := os.Chdir(s.Dir); err != nil {
			return err
		}
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, confineEnv+"=") {
			env = append(env, kv)
		}
	}
	return syscall.Exec(s.Argv[0], s.Argv, env)
}

// mount flags a bind mount must keep when it is remounted read-only (they are locked in a
// user namespace).
const keepFlags = syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOEXEC | syscall.MS_NOATIME | syscall.MS_NODIRATIME | syscall.MS_RELATIME

type bind struct {
	src, dst string
	ro       bool
	file     bool
}

func buildRoot(s confineSpec) error {
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("making the mounts private: %w", err)
	}
	if err := syscall.Mount("tmpfs", s.Root, "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV, "mode=0755,size=256m"); err != nil {
		return fmt.Errorf("mounting the new root: %w", err)
	}
	at := func(p string) string { return filepath.Join(s.Root, p) }
	for _, d := range []string{"/proc", "/dev", "/etc", "/.oldroot"} {
		if err := os.MkdirAll(at(d), 0o755); err != nil { //nolint:gosec // mount points of the new root
			return err
		}
	}
	if err := os.MkdirAll(at("/tmp"), 0o755); err != nil { //nolint:gosec // as above
		return err
	}
	if err := os.Chmod(at("/tmp"), 0o1777); err != nil { //nolint:gosec // the sticky, world-writable /tmp every system has, empty here
		return err
	}
	var binds []bind
	for _, d := range systemDirs {
		fi, err := os.Lstat(d)
		switch {
		case err != nil:
			continue
		case fi.Mode()&os.ModeSymlink != 0:
			t, err := os.Readlink(d)
			if err != nil {
				return err
			}
			if err := os.Symlink(t, at(d)); err != nil {
				return err
			}
		default:
			binds = append(binds, bind{src: d, dst: d, ro: true})
		}
	}
	for _, n := range etcFiles {
		p := "/etc/" + n
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		if t, err := os.Readlink(p); err == nil && !filepath.IsAbs(t) && !strings.Contains(t, "..") {
			if err := os.Symlink(t, at(p)); err != nil { // relative to /etc, inside the view
				return err
			}
			continue
		}
		real, err := filepath.EvalSymlinks(p) // resolv.conf may point into /run
		if err != nil {
			continue
		}
		fi, err := os.Stat(real)
		if err != nil {
			continue
		}
		binds = append(binds, bind{src: real, dst: p, ro: true, file: !fi.IsDir()})
	}
	for _, n := range devNodes {
		binds = append(binds, bind{src: "/dev/" + n, dst: "/dev/" + n, file: true})
	}
	rest := []bind{}
	for _, p := range s.RO {
		rest = append(rest, bind{src: p, dst: p, ro: true})
	}
	for _, p := range s.RW {
		rest = append(rest, bind{src: p, dst: p})
	}
	sort.SliceStable(rest, func(i, j int) bool { return len(rest[i].dst) < len(rest[j].dst) })
	binds = append(binds, rest...)
	for i := range binds { // every mount point first: a read-only parent could not make them
		b := &binds[i]
		fi, err := os.Stat(b.src)
		if err != nil {
			return err
		}
		b.file = !fi.IsDir()
		if b.file {
			if err := os.MkdirAll(filepath.Dir(at(b.dst)), 0o755); err != nil { //nolint:gosec // mount points
				return err
			}
			f, err := os.OpenFile(at(b.dst), os.O_CREATE|os.O_RDONLY, 0o600) //nolint:gosec // a mount point file
			if err != nil {
				return err
			}
			_ = f.Close()
		} else if err := os.MkdirAll(at(b.dst), 0o755); err != nil { //nolint:gosec // mount points
			return err
		}
	}
	for _, b := range binds {
		dst := at(b.dst)
		if err := syscall.Mount(b.src, dst, "", syscall.MS_BIND, ""); err != nil {
			return fmt.Errorf("binding %s: %w", b.src, err)
		}
		if b.ro {
			var st syscall.Statfs_t
			if err := syscall.Statfs(b.src, &st); err != nil {
				return err
			}
			flags := uintptr(syscall.MS_REMOUNT|syscall.MS_BIND|syscall.MS_RDONLY) | uintptr(st.Flags)&keepFlags
			if err := syscall.Mount("", dst, "", flags, ""); err != nil {
				return fmt.Errorf("making %s read-only: %w", b.src, err)
			}
		}
	}
	for _, l := range [][2]string{{"/proc/self/fd", "/dev/fd"}, {"/proc/self/fd/0", "/dev/stdin"}, {"/proc/self/fd/1", "/dev/stdout"}, {"/proc/self/fd/2", "/dev/stderr"}} {
		if err := os.Symlink(l[0], at(l[1])); err != nil {
			return err
		}
	}
	// A /proc of this pid namespace only. The host's would show every process of the user,
	// and /proc/<pid>/root of one of them is the host's files.
	if err := syscall.Mount("proc", at("/proc"), "proc", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("mounting /proc: %w", err)
	}
	if err := syscall.PivotRoot(s.Root, at("/.oldroot")); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	if err := os.Chdir("/"); err != nil {
		return err
	}
	if err := syscall.Unmount("/.oldroot", syscall.MNT_DETACH); err != nil {
		return fmt.Errorf("dropping the old root: %w", err)
	}
	return os.Remove("/.oldroot")
}

// dropPrivileges takes every capability away before the command runs: the bounding set, the
// ambient set and the rest, and no way to get one back through a setuid or file capability.
func dropPrivileges() error {
	for c := 0; c <= 63; c++ {
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(c), 0, 0, 0); err != nil && err != syscall.EINVAL {
			return fmt.Errorf("dropping capability %d: %w", c, err)
		}
	}
	if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil {
		return err
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("clearing the capabilities: %w", err)
	}
	return unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
}
