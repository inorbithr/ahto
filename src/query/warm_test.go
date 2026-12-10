package query_test

import (
	"context"
	"errors"
	"testing"

	"github.com/inorbithr/ahto/src/query"
)

// A failing item does not stop the others, and its error comes back; a cancel stops the loop.
func TestWarmEach(t *testing.T) {
	bad := errors.New("bad")
	var seen []int
	err := query.WarmEach(t.Context(), []int{1, 2, 3}, func(i int) error {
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
	err = query.WarmEach(ctx, []int{1, 2, 3}, func(i int) error {
		seen = append(seen, i)
		cancel()
		return bad
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, bad) || len(seen) != 1 {
		t.Fatalf("err = %v, seen = %v; want the cancel alone after one item", err, seen)
	}
}
