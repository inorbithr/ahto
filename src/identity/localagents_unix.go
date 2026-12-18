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

// fileID is the inode and device of the file: a rename gives a new inode.
func fileID(fi fs.FileInfo) (ino, dev uint64) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino, uint64(st.Dev) //nolint:gosec,unconvert // an identity, not a number
	}
	return 0, 0
}

// ownerCheckKnown says whether ownedByUs reads the owner here.
const ownerCheckKnown = true
