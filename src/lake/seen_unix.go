//go:build unix

package lake

import (
	"os"
	"syscall"
)

// mapFile maps f read-only into memory; the mapping outlives the file descriptor.
func mapFile(f *os.File, size int64) ([]byte, func() error, error) {
	data, err := syscall.Mmap(int(f.Fd()), 0, int(size), syscall.PROT_READ, syscall.MAP_SHARED) //nolint:gosec // a file descriptor and a file size fit an int on 64-bit targets
	if err != nil {
		return nil, nil, err
	}
	return data, func() error { return syscall.Munmap(data) }, nil
}
