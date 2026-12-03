//go:build unix

package diskfree

import "golang.org/x/sys/unix"

func usage(dir string) (total, free uint64, ok bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return 0, 0, false
	}
	bs := uint64(st.Bsize) //nolint:gosec // a block size is positive
	return st.Blocks * bs, st.Bavail * bs, true
}
