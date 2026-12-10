package query_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/query"
)

// A failing item does not stop the others, and its error comes back; a cancel stops the loop.
func TestWarmEach(t *testing.T) {
	bad := errors.New("bad")
	var seen []int
	err := query.WarmEachN(t.Context(), []int{1, 2, 3}, 1, func(i int) error {
		seen = append(seen, i)
		if i == 1 {
			return bad
		}
		return nil
	})
	if !errors.Is(err, bad) || len(seen) != 3 {
		t.Fatalf("err = %v, seen = %v; want the failure and all three items", err, seen)
	}

	ctx, cancel := context.WithCancel(t.Context())
	seen = nil
	err = query.WarmEachN(ctx, []int{1, 2, 3}, 1, func(i int) error {
		seen = append(seen, i)
		cancel()
		return bad
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, bad) || len(seen) != 1 {
		t.Fatalf("err = %v, seen = %v; want the cancel alone after one item", err, seen)
	}
}

// WarmEachN runs at most limit items at once, every item once, and keeps the errors.
func TestWarmEachNBound(t *testing.T) {
	bad := errors.New("bad")
	var now, most, seen atomic.Int32
	err := query.WarmEachN(t.Context(), []int{1, 2, 3, 4, 5, 6, 7, 8}, 3, func(i int) error {
		n := now.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(5 * time.Millisecond)
		now.Add(-1)
		seen.Add(1)
		if i == 5 {
			return bad
		}
		return nil
	})
	if !errors.Is(err, bad) || seen.Load() != 8 || most.Load() > 3 || most.Load() < 2 {
		t.Fatalf("err = %v, seen = %d, most at once = %d; want the failure, 8 items, 2 or 3 at once", err, seen.Load(), most.Load())
	}
}
