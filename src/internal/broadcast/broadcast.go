// Package broadcast wakes every waiter when something changes: a watcher takes C,
// reads what it watches, and waits on C; a writer calls Notify after each change.
package broadcast

import "sync"

// Signal is a channel that is closed on each Notify, and made anew by the next C. The zero value is
// ready to use. A watcher that takes C before it reads never misses a change: a change
// after the read closes the channel it holds.
type Signal struct {
	mu sync.Mutex
	ch chan struct{}
}

// C is closed at the next Notify.
func (s *Signal) C() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch == nil {
		s.ch = make(chan struct{})
	}
	return s.ch
}

// Notify wakes everyone waiting on C.
func (s *Signal) Notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch != nil {
		close(s.ch)
		s.ch = nil // the next C makes a new one, so a Notify nobody waits for costs nothing
	}
}
