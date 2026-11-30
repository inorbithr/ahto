package datadir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// Private makes dir 0700 when it is missing, and refuses it when it is not a folder of
// this user's alone: one another user owns, or one whose group or others have any
// access (mode bits 0o077). A file in a private folder stays private whatever its own
// mode, which matters for files a library makes with the umask's mode, such as a
// DuckDB write-ahead log that is deleted at each checkpoint and made again. On Windows,
// where modes do not hold permissions, it only makes the folder.
func Private(dir string) error {
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		fi, err = os.Stat(dir)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	if !modesHold {
		return nil
	}
	if !ownedByMe(fi) {
		return fmt.Errorf("folder %s belongs to another user; use a folder of your own", dir)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("folder %s is open to others (mode %#o); chmod 700 it or use a private folder", dir, perm)
	}
	return nil
}
