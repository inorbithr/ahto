//go:build unix

package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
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
