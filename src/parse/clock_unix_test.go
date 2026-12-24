//go:build linux || darwin

package parse

import (
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// OwnTime is the processor time f takes on its thread. What another process or test takes in the
// meantime is not in it, as it would be in the time on the clock.
func OwnTime(f func()) time.Duration {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var from, to unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_THREAD_CPUTIME_ID, &from); err != nil {
		panic(err)
	}
	f()
	if err := unix.ClockGettime(unix.CLOCK_THREAD_CPUTIME_ID, &to); err != nil {
		panic(err)
	}
	return time.Duration(to.Nano() - from.Nano())
}
