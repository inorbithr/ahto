//go:build linux

package firecracker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/inorbithr/ahto/src/sandbox"
)

// cgroupRoot is where cgroup v2 is mounted.
const cgroupRoot = "/sys/fs/cgroup"

// jailPIDs is the jail's pids.max: Firecracker's own threads with room to spare. The
// guest's processes live in the guest and do not count.
const jailPIDs = 64

// trustedPath resolves p and checks that only root could have put what it names there:
// the target and every directory on the way belong to root and give no one else write
// access. A directory others may write is accepted only when it is not the target and
// has the sticky bit (like /tmp), since then no one else can rename or remove root's
// entry in it. The provider runs as root and runs or boots what Config names, so a
// path a user can change would let that user run code as root. dir says whether the
// target must be a directory or a regular file. The caller uses the resolved path.
func trustedPath(p string, dir bool) (string, error) { return trustedPathFor(p, dir, 0) }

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
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o444) //nolint:gosec // the jail uid reads the image, never writes it
	if err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("firecracker: copy %s: %w", src, err)
	}
	return out.Close()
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
		return fmt.Errorf("firecracker: format the work disk: %w: %s", err, clip(string(out)))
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
		"--cgroup", "memory.max=" + strconv.Itoa((j.machine.MemMiB+128)<<20),
		"--cgroup", "cpu.max=" + strconv.Itoa(j.machine.VCPU*100000) + " 100000",
		"--cgroup", "pids.max=" + strconv.Itoa(jailPIDs),
		"--resource-limit", "fsize=" + strconv.Itoa(j.workMiB<<20),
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

// jailPID returns the one process in the jail's cgroup and checks that it runs as the
// jail's uid. The jailer has exited by then, so that process is Firecracker.
func jailPID(cgroup string, uid int) (int, error) {
	pids, err := cgroupPIDs(cgroup)
	if err != nil {
		return 0, err
	}
	if len(pids) != 1 {
		return 0, fmt.Errorf("firecracker: the jail's cgroup holds %d processes, not one", len(pids))
	}
	ids, err := procUIDs(pids[0])
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if id != uid {
			return 0, fmt.Errorf("firecracker: the jailed process runs as uids %v, not %d", ids, uid)
		}
	}
	return pids[0], nil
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

// procUIDs returns the real, effective, saved and file-system uids of pid.
func procUIDs(pid int) ([]int, error) {
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if rest, ok := strings.CutPrefix(s.Text(), "Uid:"); ok {
			var ids []int
			for _, f := range strings.Fields(rest) {
				n, err := strconv.Atoi(f)
				if err != nil {
					return nil, fmt.Errorf("firecracker: pid %d: bad Uid line", pid)
				}
				ids = append(ids, n)
			}
			if len(ids) != 4 {
				return nil, fmt.Errorf("firecracker: pid %d: bad Uid line", pid)
			}
			return ids, nil
		}
	}
	return nil, fmt.Errorf("firecracker: pid %d has no Uid line", pid)
}

// populated reports whether a cgroup still holds a process. A cgroup that is gone holds
// none.
func populated(dir string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("firecracker: %w", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "populated "); ok {
			return v != "0", nil
		}
	}
	return false, fmt.Errorf("firecracker: %s/cgroup.events has no populated line", dir)
}

// waitEmpty waits until the cgroup holds no process or ctx ends.
func waitEmpty(ctx context.Context, dir string) error {
	for {
		busy, err := populated(dir)
		if err != nil || !busy {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("firecracker: %s still holds processes: %w", dir, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// killCgroup kills every process in the cgroup, waits for it to empty (at most 10
// seconds, or until ctx ends) and removes it. A cgroup that is gone is fine.
func killCgroup(ctx context.Context, dir string) error {
	err := os.WriteFile(filepath.Join(dir, "cgroup.kill"), []byte("1"), 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("firecracker: kill %s: %w", dir, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := waitEmpty(ctx, dir); err != nil {
		return err
	}
	if err := unix.Rmdir(dir); err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("firecracker: remove %s: %w", dir, err)
	}
	return nil
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}
