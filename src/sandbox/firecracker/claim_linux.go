//go:build linux

package firecracker

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// idLockFile is where providers on one host claim their uid ranges: each holds a write
// lock on the bytes UIDBase to UIDBase+MaxSandboxes, so two ranges that overlap cannot
// both be held. It lives on /run, a tmpfs, and is empty. Tests replace it.
var idLockFile = "/run/ahto-sandbox.ids"

// idFiles are the host's user, group and subordinate id files. Tests replace them.
var idFiles = struct{ passwd, group, subuid, subgid string }{"/etc/passwd", "/etc/group", "/etc/subuid", "/etc/subgid"}

// lockCgroup makes the parent cgroup dir when it is missing and takes an exclusive lock
// on it, so no second provider sweeps or fills it while this one runs.
func lockCgroup(dir string) (*os.File, error) {
	return lockDir(dir, 0o755, "provider uses cgroup") // cgroupfs directories are 0755
}

// lockDir makes dir with mode when it is missing, opens it without following a symlink
// and takes an exclusive lock on it, checking that the locked directory is still the
// one at dir (stillAt). holder says, in the error, who else may hold it.
func lockDir(dir string, mode fs.FileMode, holder string) (*os.File, error) {
	if err := os.MkdirAll(dir, mode); err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil { //nolint:gosec // a file descriptor fits an int
		_ = f.Close()
		return nil, fmt.Errorf("firecracker: another %s %s: %w", holder, dir, err)
	}
	if err := stillAt(f, dir); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := stillAt(f, dir); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// lockIDs claims the ids base to base+n-1 for this provider in the shared lock file. The
// lock is an open file description lock, so it holds per open file, also within one
// process, and goes with the file when it is closed.
func lockIDs(path string, base, n int) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600) //nolint:gosec // a fixed root-owned path on /run
	if err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	lk := unix.Flock_t{Type: unix.F_WRLCK, Whence: 0, Start: int64(base), Len: int64(n)}
	if err := unix.FcntlFlock(f.Fd(), unix.F_OFD_SETLK, &lk); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EACCES) {
			return nil, fmt.Errorf("firecracker: uids %d to %d overlap another provider's range", base, base+n-1)
		}
		return nil, fmt.Errorf("firecracker: lock %s: %w", path, err)
	}
	return f, nil
}

// idsFree refuses the ids base to base+n-1 when any is a user or group of the host or
// falls in a subordinate id range: a jail running as that id could touch what the user
// owns.
func idsFree(base, n int) error {
	end := base + n // exclusive
	for _, f := range []struct {
		path string
		sub  bool
	}{{idFiles.passwd, false}, {idFiles.group, false}, {idFiles.subuid, true}, {idFiles.subgid, true}} {
		rs, err := idRanges(f.path, f.sub)
		if err != nil {
			return err
		}
		for _, r := range rs {
			if r.start < end && base < r.start+r.count {
				return fmt.Errorf("firecracker: uids %d to %d overlap %s of %s in %s", base, end-1, r.what(), r.name, f.path)
			}
		}
	}
	return nil
}

type idRange struct {
	name         string
	start, count int
}

func (r idRange) what() string {
	if r.count == 1 {
		return "id " + strconv.Itoa(r.start)
	}
	return fmt.Sprintf("ids %d to %d", r.start, r.start+r.count-1)
}

// idRanges reads the ids in an /etc/passwd or /etc/group style file (the id is the third
// field), or the ranges in an /etc/subuid style file (name:start:count). A missing file
// holds none.
func idRanges(path string, sub bool) ([]idRange, error) {
	f, err := os.Open(path) //nolint:gosec // a fixed system file
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	defer func() { _ = f.Close() }()
	var out []idRange
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		r := idRange{name: fields[0], count: 1}
		var err error
		switch {
		case sub && len(fields) == 3:
			r.start, err = strconv.Atoi(fields[1])
			if err == nil {
				r.count, err = strconv.Atoi(fields[2])
			}
		case !sub && len(fields) >= 3:
			r.start, err = strconv.Atoi(fields[2])
		default:
			continue
		}
		if err != nil || r.start < 0 || r.count < 1 {
			continue // a line that names no id
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("firecracker: read %s: %w", path, err)
	}
	return out, nil
}
