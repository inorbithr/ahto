//go:build !windows

package sandbox

import "golang.org/x/sys/unix"

// kernelName is the kernel's name and release, "Linux 6.8.0-1" or "Darwin 25.1.0".
func kernelName() string {
	var u unix.Utsname
	if unix.Uname(&u) != nil {
		return ""
	}
	return unix.ByteSliceToString(u.Sysname[:]) + " " + unix.ByteSliceToString(u.Release[:])
}
