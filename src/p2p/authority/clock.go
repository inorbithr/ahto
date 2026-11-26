//go:build linux || darwin

package authority

import (
	"math"
	"time"

	"golang.org/x/sys/unix"
)

// Boottime is the time since boot, sleep included (CLOCK_BOOTTIME on Linux, CLOCK_MONOTONIC
// on Darwin, which is mach_continuous_time). Go's own monotonic clock stops while a laptop
// sleeps, so a lease timed by it would outlive the sleep. A clock that fails reads as the
// end of time, so no lease holds.
func Boottime() time.Duration {
	var ts unix.Timespec
	if unix.ClockGettime(bootClock, &ts) != nil {
		return math.MaxInt64
	}
	return time.Duration(ts.Nano())
}
