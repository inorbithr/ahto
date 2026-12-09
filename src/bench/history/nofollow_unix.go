//go:build unix

package history

import (
	"io/fs"
	"syscall"
)

// noFollow makes open fail on a symbolic link as the last path component.
const noFollow = syscall.O_NOFOLLOW

// hardLinked says whether the file has more than one name: a hard link the agent made could
// lead to a file outside the clone.
func hardLinked(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
