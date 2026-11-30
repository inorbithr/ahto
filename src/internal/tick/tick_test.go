package tick

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// TestEvery proves the job runs on each tick, one call at a time, and stops with ctx.
func TestEvery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var calls, inside atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		Every(ctx, time.Millisecond, func(context.Context) {
			if inside.Add(1) != 1 {
				t.Error("two calls at once")
			}
			time.Sleep(3 * time.Millisecond) // outlasts the interval
			inside.Add(-1)
			if calls.Add(1) == 3 {
				cancel()
			}
		})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Every did not stop with its context")
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("%d calls after the cancel, want 3", n)
	}
}
