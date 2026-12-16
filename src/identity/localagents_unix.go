//go:build unix

package identity

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedByUs says whether the file belongs to the user this process runs as.
func ownedByUs(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
