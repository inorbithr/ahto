//go:build !unix && !windows

package filelock

import (
	"errors"
	"os"
	"runtime"
)

// tryLock fails with the real cause: this system has no file locking built in.
func tryLock(*os.File) (bool, error) {
	return false, errors.New("filelock: file locking is not supported on " + runtime.GOOS)
}

func Unlock(*os.File) error { return nil }
