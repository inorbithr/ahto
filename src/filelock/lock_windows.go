//go:build windows

package filelock

import (
	"os"

	"golang.org/x/sys/windows"
)

// The locked byte sits far past any data, so reading or writing the holder's pid in the
// file is not blocked by the lock.
const lockOffsetHigh = 0x7FFFFFFF

// tryLock takes an exclusive LockFileEx lock on f without blocking; busy says another
// holder has it.
func tryLock(f *os.File) (busy bool, err error) {
	ol := &windows.Overlapped{OffsetHigh: lockOffsetHigh}
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
	return err == windows.ERROR_LOCK_VIOLATION, err
}

// Unlock releases the lock; closing the file releases it too.
func Unlock(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{OffsetHigh: lockOffsetHigh})
}
