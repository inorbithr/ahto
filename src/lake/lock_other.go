//go:build !unix && !windows

package lake

import (
	"context"
	"errors"
	"os"
	"time"
)

// lock is not built for this system: ahto's release targets are unix and Windows.
func lock(context.Context, *os.File, time.Duration) error {
	return errors.New("lake: writing a lake needs flock, which this system lacks")
}

func unlock(*os.File) error { return nil }

func markHolder(*os.File) {}
