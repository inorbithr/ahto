package tick

import (
	"context"
	"errors"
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

// TestUntil proves the loop ticks at the interval, ends when fn says so, when stop closes
// and when ctx ends, and never calls fn before the first interval.
func TestUntil(t *testing.T) {
	ended := func(t *testing.T, run func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { run(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Until did not end")
		}
	}

	t.Run("ticks at the interval", func(t *testing.T) {
		const every = 20 * time.Millisecond
		start := time.Now()
		var at []time.Duration
		ended(t, func() {
			Until(t.Context(), every, nil, func(context.Context) bool {
				at = append(at, time.Since(start))
				return len(at) < 3
			})
		})
		if len(at) != 3 {
			t.Fatalf("%d calls, want 3", len(at))
		}
		if at[0] < every-5*time.Millisecond {
			t.Errorf("first call after %v, want one interval (%v)", at[0], every)
		}
		if at[2] < 3*every-10*time.Millisecond {
			t.Errorf("third call after %v, want about %v", at[2], 3*every)
		}
	})

	t.Run("stops on the stop channel", func(t *testing.T) {
		stop := make(chan struct{})
		var calls atomic.Int32
		ended(t, func() {
			Until(t.Context(), time.Millisecond, stop, func(context.Context) bool {
				if calls.Add(1) == 2 {
					close(stop)
				}
				return true
			})
		})
		if n := calls.Load(); n != 2 {
			t.Errorf("%d calls, want 2", n)
		}
	})

	t.Run("stops on ctx cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		var calls atomic.Int32
		ended(t, func() {
			Until(ctx, time.Millisecond, nil, func(context.Context) bool {
				if calls.Add(1) == 2 {
					cancel()
				}
				return true
			})
		})
		if n := calls.Load(); n != 2 {
			t.Errorf("%d calls, want 2", n)
		}
	})

	t.Run("no call when stopped before the first tick", func(t *testing.T) {
		stop := make(chan struct{})
		close(stop)
		ended(t, func() {
			Until(t.Context(), time.Hour, stop, func(context.Context) bool {
				t.Error("fn called")
				return true
			})
		})
	})

	t.Run("ends when fn returns false with a stop channel set", func(t *testing.T) {
		stop := make(chan struct{})
		var calls atomic.Int32
		ended(t, func() {
			Until(t.Context(), time.Millisecond, stop, func(context.Context) bool {
				calls.Add(1)
				return false
			})
		})
		if n := calls.Load(); n != 1 {
			t.Errorf("%d calls, want 1", n)
		}
	})
}

// TestUntilNoCallAfterStop proves a tick that was already queued when stop closed does not
// run fn again. The select picks between the ready stop and the ready tick at random, so
// the case repeats until a miss would show.
func TestUntilNoCallAfterStop(t *testing.T) {
	for i := 0; i < 50; i++ {
		stop := make(chan struct{})
		calls := 0
		Until(t.Context(), time.Millisecond, stop, func(context.Context) bool {
			calls++
			if calls > 1 {
				return false
			}
			close(stop)
			time.Sleep(5 * time.Millisecond) // a tick is queued by the time fn returns
			return true
		})
		if calls != 1 {
			t.Fatalf("run %d: %d calls after stop closed, want 1", i, calls)
		}
	}
}

// TestSleep proves the wait ends with the context, returning its error, and otherwise waits.
func TestSleep(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	if err := Sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("Sleep on a cancelled ctx = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Sleep took %v on a cancelled ctx", d)
	}

	ctx, cancel = context.WithCancel(t.Context())
	time.AfterFunc(10*time.Millisecond, cancel)
	if err := Sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("Sleep cancelled mid-wait = %v, want context.Canceled", err)
	}

	if err := Sleep(t.Context(), time.Millisecond); err != nil {
		t.Fatalf("Sleep to the end = %v, want nil", err)
	}
}
