//go:build !unix && !windows

package lake

import (
	"errors"
	"os"
	"runtime"
)

// tryLock fails with the real cause: this system has no file locking built in.
func tryLock(*os.File) (bool, error) {
	return false, errors.New("lake: file locking is not supported on " + runtime.GOOS)
}

func unlock(*os.File) error { return nil }
