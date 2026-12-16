//go:build linux

package identity

import (
	"io/fs"
	"syscall"
)

// changed is the time the file's inode last changed, in nanoseconds; 0 when unknown.
func changed(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Ctim.Sec)*1e9 + int64(st.Ctim.Nsec) //nolint:unconvert // the field type differs by platform
	}
	return 0
}
