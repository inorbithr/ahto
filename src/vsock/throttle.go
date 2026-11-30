package vsock

import (
	"sync"
	"time"
)

// throttle lets one log line of a kind through per second and counts the ones it holds
// back, so a guest that opens connections as fast as it can does not flood the host's
// log. The next line that goes through carries the count.
type throttle struct {
	mu      sync.Mutex
	next    time.Time
	dropped int
}

// allow reports whether a line may be written at now and, when it may, how many lines
// were held back since the last one.
func (t *throttle) allow(now time.Time) (ok bool, dropped int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if now.Before(t.next) {
		t.dropped++
		return false, 0
	}
	dropped, t.dropped = t.dropped, 0
	t.next = now.Add(time.Second)
	return true, dropped
}
