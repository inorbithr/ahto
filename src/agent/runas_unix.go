//go:build unix

package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/inorbithr/ahto/src/internal/datadir"
)

// checkHome is the run before every run as this user: the home (where the CLI keeps its
// sign-in and settings) must already exist, made by the image as root, owned by this user
// and 0700. It is looked at with Lstat and never followed, created, chmod-ed or chown-ed
// by the gateway: a symbolic link, a file, a folder that is not the user's or one open to
// others is refused.
func (u *runUser) checkHome() error {
	fi, err := os.Lstat(u.home)
	if err != nil {
		return fmt.Errorf("%w; make it once as root (docs/agents.md)", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return errors.New("it is a symbolic link")
	case !fi.IsDir():
		return errors.New("it is not a folder")
	case !ok || st.Uid != u.uid:
		return errors.New("it is not owned by the run user")
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("it is open to others (mode %#o)", fi.Mode().Perm())
	}
	return nil
}

// dataOwner is the uid that owns the gateway's data folder, -1 when it cannot be read (the
// folder may not exist yet).
func dataOwner() int {
	d := datadir.Join()
	if d == "" {
		return -1
	}
	fi, err := os.Stat(d)
	if err != nil {
		return -1
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid)
	}
	return -1
}

// chownDir hands the folder at path to this user through an open descriptor: the folder is
// opened with O_DIRECTORY and O_NOFOLLOW, so a link in its place is refused, not followed.
func (u *runUser) chownDir(path string) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Fchown(fd, int(u.uid), int(u.gid)); err != nil {
		return &os.PathError{Op: "fchown", Path: path, Err: err}
	}
	return nil
}
