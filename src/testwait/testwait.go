// Package testwait holds the one poll-until helper the tests share, for state that settles
// on another goroutine or process.
package testwait

import (
	"testing"
	"time"
)

const (
	timeout  = 10 * time.Second
	interval = 10 * time.Millisecond
)

// Eventually polls ok every 10ms until it holds, and fails the test with "timed out:
// what" if it still does not after 10s. ok is checked once at once, so a condition that
// already holds costs no sleep.
func Eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(timeout); !ok(); time.Sleep(interval) {
		if time.Now().After(end) {
			t.Fatalf("timed out: %s", what)
		}
	}
}
