//go:build !linux && !darwin

package parse

import "time"

// OwnTime is the time on the clock: this system has no clock of a thread here.
func OwnTime(f func()) time.Duration {
	t0 := time.Now()
	f()
	return time.Since(t0)
}
