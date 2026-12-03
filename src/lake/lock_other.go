//go:build !unix

package lake

import (
	"context"
	"errors"
	"os"
	"time"
)

// lock is not built for this system: ahto's release targets are all unix.
func lock(context.Context, *os.File, time.Duration) error {
	return errors.New("lake: writing a lake needs flock, which this system lacks")
}

func unlock(*os.File) error { return nil }

func markHolder(*os.File) {}

// LockFile is not built for this system.
func LockFile(ctx context.Context, f *os.File, wait time.Duration) error { return lock(ctx, f, wait) }
