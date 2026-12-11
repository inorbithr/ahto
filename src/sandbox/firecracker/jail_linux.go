//go:build linux

package firecracker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/sandbox"
)

// cgroupRoot is where cgroup v2 is mounted.
var cgroupRoot = "/sys/fs/cgroup" // tests replace it

// trustedPath resolves p and checks that only root could have put what it names there:
// the target and every directory on the way belong to root and give no one else write
// access. A directory others may write is accepted only when it is not the target and
// has the sticky bit (like /tmp), since then no one else can rename or remove root's
// entry in it. The provider runs as root and runs or boots what Config names, so a
// path a user can change would let that user run code as root. dir says whether the
// target must be a directory or a regular file. The caller uses the resolved path.
func trustedPath(p string, dir bool) (string, error) { return trustedPathFor(p, dir, 0) }

// TrustedPath is trustedPath for the commands that run the host: `ahto sandbox host` checks
// its own executable with it, since that process keeps root for its whole life.
func TrustedPath(p string, dir bool) (string, error) { return trustedPath(p, dir) }

// trustedPathFor is trustedPath accepting owner as well as root; tests pass their own
// uid.
func trustedPathFor(p string, dir bool, owner uint32) (string, error) {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("firecracker: %w", err)
	}
	if !filepath.IsAbs(real) {
		return "", fmt.Errorf("firecracker: %s does not resolve to an absolute path", p)
	}
	cur := "/"
	parts := strings.Split(strings.TrimPrefix(real, "/"), "/")
	if real == "/" {
		parts = nil
	}
	for i := 0; i <= len(parts); i++ {
		if i > 0 {
			cur = filepath.Join(cur, parts[i-1])
		}
		last := i == len(parts)
		var st unix.Stat_t
		if err := unix.Lstat(cur, &st); err != nil {
			return "", fmt.Errorf("firecracker: %s: %w", cur, err)
		}
		kind := st.Mode & unix.S_IFMT
		switch {
		case st.Uid != 0 && st.Uid != owner:
			return "", fmt.Errorf("firecracker: %s (for %s) belongs to uid %d, not root", cur, p, st.Uid)
		case kind == unix.S_IFLNK:
			return "", fmt.Errorf("firecracker: %s (for %s) became a symlink", cur, p)
		case !last && kind != unix.S_IFDIR:
			return "", fmt.Errorf("firecracker: %s (for %s) is not a directory", cur, p)
		case st.Mode&0o022 != 0 && (last || st.Mode&unix.S_ISVTX == 0):
			return "", fmt.Errorf("firecracker: %s (for %s) is writable by others (mode %#o)", cur, p, st.Mode&0o7777)
		case last && dir && kind != unix.S_IFDIR:
			return "", fmt.Errorf("firecracker: %s is not a directory", p)
		case last && !dir && kind != unix.S_IFREG:
			return "", fmt.Errorf("firecracker: %s is not a regular file", p)
		}
	}
	return real, nil
}

// devicesAllowed refuses a base directory on a file system mounted nodev, such as a
// tmpfs /tmp on many distributions: the jailer makes /dev/kvm in each jail, and
// Firecracker cannot open it there.
func devicesAllowed(dir string) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return fmt.Errorf("firecracker: %s: %w", dir, err)
	}
	if st.Flags&unix.ST_NODEV != 0 {
		return fmt.Errorf("firecracker: %s is on a file system mounted nodev; the jails need device files (choose a BaseDir elsewhere)", dir)
	}
	return nil
}

// placeImage puts the trusted image src at dst in a jail, read-only for the jail's
// user. A root-owned image that everyone may read and no one else may write is hard
// linked; anything else, or an image on another file system, is copied as root with
// mode 0444.
func placeImage(src, dst string) error {
	var st unix.Stat_t
	if err := unix.Stat(src, &st); err != nil {
		return fmt.Errorf("firecracker: %s: %w", src, err)
	}
	if st.Uid == 0 && st.Mode&unix.S_IFMT == unix.S_IFREG && st.Mode&0o022 == 0 && st.Mode&0o004 != 0 {
		err := os.Link(src, dst)
		if err == nil {
			return nil
		}
		if !errors.Is(err, unix.EXDEV) && !errors.Is(err, unix.EPERM) {
			return fmt.Errorf("firecracker: link %s: %w", src, err)
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	defer func() { _ = in.Close() }()
	return writeNew(dst, in, 0o444)
}

// makeWork makes the jail's work disk at path: a file of mib MiB formatted ext4 with
// its root owned by sandbox.GuestUser, then given to the jail's uid and gid with mode 0600. The
// jail directory is root's while this runs, so the file the formatter writes is the
// one made here.
func makeWork(ctx context.Context, mkfs, path string, mib, uid int) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("firecracker: work disk: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(int64(mib) << 20); err != nil {
		return fmt.Errorf("firecracker: work disk: %w", err)
	}
	owner := strconv.Itoa(sandbox.GuestUser)
	cmd := exec.CommandContext(ctx, mkfs, "-q", "-F", "-m", "0", "-E", "root_owner="+owner+":"+owner, path) //nolint:gosec // mkfs passed trustedPath; the arguments are ours
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("firecracker: format the work disk: %w: %s", err, words.Clip(strings.TrimSpace(string(out)), 300))
	}
	if err := f.Chown(uid, uid); err != nil {
		return fmt.Errorf("firecracker: work disk: %w", err)
	}
	return f.Chmod(0o600)
}

// jail is one sandbox's place on the host.
type jail struct {
	id      string
	uid     int    // also the gid
	dir     string // <base>/<exec name>/<id>, removed whole on Destroy
	root    string // dir/root, the chroot
	cgroup  string // the cgroup the jailer makes
	workMiB int
	machine machine
}

// jailerCmd is the command that starts Firecracker in j. The jailer gets an empty
// environment and new network, IPC and UTS namespaces: it makes the pid and mount
// namespaces itself, but leaves Firecracker in the network namespace it was started in,
// and the host's network namespace would let a VMM that the guest took over reach the
// host's sockets and every network the host can.
func (p *Provider) jailerCmd(ctx context.Context, j jail) *exec.Cmd {
	uid := strconv.Itoa(j.uid)
	args := []string{
		"--id", j.id,
		"--exec-file", p.h.firecracker,
		"--uid", uid, "--gid", uid,
		"--chroot-base-dir", p.h.base,
		"--cgroup-version", "2",
		"--parent-cgroup", p.cfg.ParentCgroup,
		"--cgroup", "memory.max=" + strconv.FormatInt(guestLimitMiB(j.machine.MemMiB)<<20, 10),
		"--cgroup", "cpu.max=" + strconv.Itoa(j.machine.VCPU*100000) + " 100000",
		"--cgroup", "pids.max=" + strconv.Itoa(jailPIDs),
		"--resource-limit", "fsize=" + strconv.FormatInt(int64(j.workMiB)<<20, 10),
		"--resource-limit", "no-file=1024",
		"--new-pid-ns",
		"--",
		"--api-sock", jailAPI,
		"--level", "Warning",
	}
	cmd := exec.CommandContext(ctx, p.h.jailer, args...) //nolint:gosec // the jailer passed trustedPath; the arguments are ours
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWNET | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS,
		Setsid:     true,
	}
	return cmd
}

// jailWait bounds how long jailPID waits for the VMM to exec; jailStep is the pause
// between two looks.
var (
	jailWait = 2 * time.Second // tests shorten it
	jailStep = 5 * time.Millisecond
)

// procRoot is where /proc is mounted.
var procRoot = "/proc" // tests replace it

// jailPID waits for the one process in the jail's cgroup to be the jail's Firecracker and
// returns its pid. With --new-pid-ns the jailer forks a child and exits, so for a moment
// after it has exited the cgroup holds the child still as the jailer (root, or not yet
// exec'd); only a process whose executable is exe, the Firecracker binary inside the
// chroot, has the ids the check reads. It polls while the process is not that binary and
// is refused at once when the process runs a file that is neither the jailer (jailer is its
// path) nor exe, when the binary runs with an id, gid or group other than the jail's
// uid (also its gid), when the cgroup holds two or more processes, or when ctx or jailWait
// ends first. Nothing is handed on before the check has passed.
func jailPID(ctx context.Context, cgroup string, uid int, exe, jailer string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, jailWait)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("firecracker: the jail check did not start: %w", context.Cause(ctx))
	}
	var (
		pid  int
		err  error
		last = "no process"
	)
	step := func(context.Context) bool {
		var done bool
		pid, last, done, err = jailLook(cgroup, uid, exe, jailer)
		return !done
	}
	if step(ctx) {
		tick.Until(ctx, jailStep, nil, step)
	}
	switch {
	case err != nil:
		return 0, err
	case pid == 0:
		return 0, fmt.Errorf("firecracker: the jailed process never became the jail's firecracker (last seen: %s)", last)
	}
	return pid, nil
}

// jailLook reads the cgroup once. done is true when the answer is final: pid with a nil
// error passed, or err refuses. Otherwise last says what was seen, and the caller looks again.
func jailLook(cgroup string, uid int, exe, jailer string) (pid int, last string, done bool, err error) {
	pids, err := cgroupPIDs(cgroup)
	if err != nil {
		return 0, "", true, err
	}
	switch len(pids) {
	case 0:
		return 0, "no process", false, nil
	case 1:
	default:
		return 0, "", true, fmt.Errorf("firecracker: the jail's cgroup holds %d processes, not one", len(pids))
	}
	pid = pids[0]
	last, isVMM := procExe(pid, exe)
	if !isVMM {
		// Only the jailer's own file (before it execs) or the jail's Firecracker may run in the
		// cgroup. Any other readable executable is refused at once, not waited for.
		if j, ok := procSame(pid, jailer); ok && !j {
			return 0, last, true, fmt.Errorf("firecracker: the jailed process runs neither the jailer nor the jail's firecracker (%s)", last)
		}
		return 0, last, false, nil
	}
	st, err := procStatus(pid)
	if err != nil {
		return 0, last, true, err
	}
	for _, c := range []struct {
		name string
		ids  []int
	}{{"uids", st.uids}, {"gids", st.gids}} {
		for _, id := range c.ids {
			if id != uid {
				return 0, last, true, fmt.Errorf("firecracker: the jailed process runs as %s %v, not %d (%s)", c.name, c.ids, uid, last)
			}
		}
	}
	for _, g := range st.groups {
		if g != uid {
			return 0, last, true, fmt.Errorf("firecracker: the jailed process has supplementary groups %v, not only %d (%s)", st.groups, uid, last)
		}
	}
	return pid, last, true, nil
}

// procExe says what pid executes and whether that is the file exe. The file is compared by
// identity (device and inode of what /proc/<pid>/exe opens), not by the path the kernel
// reports, which a process in its own mount namespace sees differently.
func procExe(pid int, exe string) (seen string, same bool) {
	link := filepath.Join(procRoot, strconv.Itoa(pid), "exe")
	seen, err := os.Readlink(link)
	if err != nil {
		return "exe unreadable: " + err.Error(), false
	}
	same, _ = procSame(pid, exe)
	return "exe " + seen, same
}

// procSame says whether pid executes the file path, by device and inode; known is false when
// either file cannot be read, so the caller must not read "not the same" from it.
func procSame(pid int, path string) (same, known bool) {
	a, err := os.Stat(filepath.Join(procRoot, strconv.Itoa(pid), "exe"))
	if err != nil {
		return false, false
	}
	b, err := os.Stat(path)
	if err != nil {
		return false, false
	}
	return os.SameFile(a, b), true
}

// cgroupPIDs lists the processes in a cgroup.
func cgroupPIDs(dir string) ([]int, error) {
	b, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	var pids []int
	for _, f := range strings.Fields(string(b)) {
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil, fmt.Errorf("firecracker: cgroup.procs holds %q", f)
		}
		pids = append(pids, n)
	}
	return pids, nil
}

// procIDs are the ids of one process.
type procIDs struct {
	uids, gids []int // real, effective, saved and file-system
	groups     []int // supplementary
}

// procStatus reads the ids of pid from /proc/<pid>/status.
func procStatus(pid int) (procIDs, error) {
	f, err := os.Open(filepath.Join(procRoot, strconv.Itoa(pid), "status"))
	if err != nil {
		return procIDs{}, fmt.Errorf("firecracker: %w", err)
	}
	defer func() { _ = f.Close() }()
	var st procIDs
	var haveU, haveG, haveGroups bool
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := s.Text()
		var dst *[]int
		var four bool
		switch {
		case strings.HasPrefix(line, "Uid:"):
			dst, four, haveU = &st.uids, true, true
		case strings.HasPrefix(line, "Gid:"):
			dst, four, haveG = &st.gids, true, true
		case strings.HasPrefix(line, "Groups:"):
			dst, haveGroups = &st.groups, true
		default:
			continue
		}
		_, rest, _ := strings.Cut(line, ":")
		for _, f := range strings.Fields(rest) {
			n, err := strconv.Atoi(f)
			if err != nil {
				return procIDs{}, fmt.Errorf("firecracker: pid %d: bad %s line", pid, strings.SplitN(line, ":", 2)[0])
			}
			*dst = append(*dst, n)
		}
		if four && len(*dst) != 4 {
			return procIDs{}, fmt.Errorf("firecracker: pid %d: bad %s line", pid, strings.SplitN(line, ":", 2)[0])
		}
	}
	if !haveU || !haveG || !haveGroups {
		return procIDs{}, fmt.Errorf("firecracker: pid %d has no Uid, Gid or Groups line", pid)
	}
	return st, nil
}
