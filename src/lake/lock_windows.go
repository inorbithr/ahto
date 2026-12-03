//go:build windows

package lake

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// The lock is one byte far past the end of the file, so the process id markHolder writes at
// the start stays readable by a waiting writer (a locked range blocks other handles' reads).
const lockOffsetHigh = 1 << 8 // byte 1<<40

func lockRange(f *os.File) (windows.Handle, *windows.Overlapped) {
	return windows.Handle(f.Fd()), &windows.Overlapped{OffsetHigh: lockOffsetHigh}
}

// tryLock takes an exclusive LockFileEx lock on f without waiting; false means another
// process holds it.
func tryLock(f *os.File) (bool, error) {
	h, ol := lockRange(f)
	err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

// unlock releases the lock; closing the file releases it too.
func unlock(f *os.File) error {
	h, ol := lockRange(f)
	return windows.UnlockFileEx(h, 0, 1, 0, ol)
}
