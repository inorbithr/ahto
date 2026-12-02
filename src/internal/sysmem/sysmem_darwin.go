//go:build darwin

package sysmem

import "golang.org/x/sys/unix"

// Machine is hw.memsize. macOS has no figure with the meaning of Linux's
// MemAvailable, so that one is left out.
func Machine() (total, avail *uint64) {
	n, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return nil, nil
	}
	return &n, nil
}
