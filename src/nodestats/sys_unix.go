//go:build unix

package nodestats

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// cpuSeconds is the user and system time this process has used, nil when the system does
// not say.
func cpuSeconds() *float64 {
	var ru unix.Rusage
	if unix.Getrusage(unix.RUSAGE_SELF, &ru) != nil {
		return nil
	}
	s := float64(ru.Utime.Nano()+ru.Stime.Nano()) / 1e9
	return &s
}

// peakRSS is the most resident memory this process has had: Getrusage counts it in bytes
// on macOS and in KiB elsewhere.
func peakRSS() *uint64 {
	var ru unix.Rusage
	if unix.Getrusage(unix.RUSAGE_SELF, &ru) != nil || ru.Maxrss <= 0 {
		return nil
	}
	n := uint64(ru.Maxrss)
	if runtime.GOOS != "darwin" {
		n <<= 10
	}
	return &n
}

// filesystem is the size and the free space (to an unprivileged user) of the filesystem
// that holds dir.
func filesystem(dir string) (total, free *uint64) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return nil, nil
	}
	bs := uint64(st.Bsize) //nolint:gosec // a block size is positive
	t, f := st.Blocks*bs, st.Bavail*bs
	return &t, &f
}
