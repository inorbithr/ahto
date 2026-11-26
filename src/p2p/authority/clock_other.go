//go:build !linux && !darwin

package authority

import (
	"math"
	"time"
)

// Boottime has no sleep-counting clock here yet, so it reads as the end of time and no
// lease holds: the authority group fails closed on this platform.
func Boottime() time.Duration { return math.MaxInt64 }
