//go:build unix

package history

import (
	"os"
	"syscall"
)

// ownedByRoot says whether fi is owned by uid 0.
func ownedByRoot(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}
