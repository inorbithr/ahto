package query

import (
	"context"
	"errors"
)

// WarmEach is the loop every warm-up shares: it calls fn on each item of items in order, keeps
// each error and goes on to the next item (one repository's fault is that repository's own,
// #817, #827), and stops at once when ctx ends, returning the context's error. An error fn
// returns while ctx is done is dropped: it is the shutdown, not a fault. Otherwise the kept
// errors come back joined, nil when there are none. An item that has nothing to warm returns
// nil from fn. Items are repositories or their ids.
func WarmEach[T any](ctx context.Context, items []T, fn func(T) error) error {
	var errs []error
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(it); err != nil && ctx.Err() == nil {
			errs = append(errs, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(errs...)
}
