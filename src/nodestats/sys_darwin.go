//go:build darwin

package nodestats

import (
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// load1m is the one-minute load average from vm.loadavg: three uint32 fixed-point values,
// padding, then the long scale they divide by.
func load1m() *float64 {
	b, err := unix.SysctlRaw("vm.loadavg")
	if err != nil || len(b) < 24 {
		return nil
	}
	scale := binary.NativeEndian.Uint64(b[16:24])
	if scale == 0 {
		return nil
	}
	v := float64(binary.NativeEndian.Uint32(b[0:4])) / float64(scale)
	return &v
}

// machineMemory is hw.memsize. macOS has no figure with the meaning of Linux's
// MemAvailable, so that one is left out.
func machineMemory() (total, avail *uint64) {
	n, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return nil, nil
	}
	return &n, nil
}
