//go:build unix

package runas

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// CheckHome refuses a home that is a symlink, is not a folder, is not the run user's, or
// is open to others. It does not follow a link.
func CheckHome(home string, uid uint32) error {
	fi, err := os.Lstat(home)
	if err != nil {
		return fmt.Errorf("run user's home: %w; create it as root (see docs/agents.md)", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("run user's home %s is a symbolic link", home)
	case !fi.IsDir():
		return fmt.Errorf("run user's home %s is not a folder", home)
	case !ok || st.Uid != uid:
		return fmt.Errorf("run user's home %s is not owned by the run user", home)
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("run user's home %s is open to others (mode %#o)", home, fi.Mode().Perm())
	}
	return nil
}
