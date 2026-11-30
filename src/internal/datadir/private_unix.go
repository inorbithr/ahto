//go:build unix

package datadir

import (
	"io/fs"
	"os"
	"syscall"
)

const modesHold = true

// ownedByMe says whether this process's user owns the file fi describes.
func ownedByMe(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
