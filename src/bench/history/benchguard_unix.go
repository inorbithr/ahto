//go:build unix

package history

import (
	"os"
	"syscall"
)

// ownedOrWritable is why this user owns or may write p ("" when it does neither).
func ownedOrWritable(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) == os.Getuid() {
		return "owned by the running user"
	}
	if syscall.Access(p, 2) == nil { // W_OK
		return "writable by the running user"
	}
	return ""
}
