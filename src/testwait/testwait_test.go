package testwait

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestEventually proves a condition that settles later is waited for, and one that holds
// already returns at once.
func TestEventually(t *testing.T) {
	Eventually(t, "already true", func() bool { return true })

	var flag atomic.Bool
	time.AfterFunc(50*time.Millisecond, func() { flag.Store(true) })
	Eventually(t, "the flag", flag.Load)
}
