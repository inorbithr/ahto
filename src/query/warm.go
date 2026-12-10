package query

import (
	"context"
	"errors"
	"sync"
	"time"
)

// WarmObserver is told how long one step of the warm-up took for one repository: step is
// "graph", "chain", "head_reach" or "rust", name the repository's display name. The server
// logs it (source.warmHeads), so the cost of each head step is visible after a restart.
type WarmObserver func(step, name string, took time.Duration)

// SetWarmObserver sets the observer of the warm-up steps; call it before the warm-up starts.
func (e *Engine) SetWarmObserver(f WarmObserver) { e.warmObs = f }

// SetWarmParallel sets how many repositories the warm-up steps (WarmHeads, WarmRust) take at
// once; below 2 they go one after another, as before. Call it before the warm-up starts.
func (e *Engine) SetWarmParallel(n int) { e.warmPar = max(1, n) }

// nameOf is the display name of a repository id Repo was called for, else the id.
func (e *Engine) nameOf(id string) string {
	if n, ok := e.names.Load(id); ok {
		return n.(string)
	}
	return id
}

// observe reports one finished step to the observer, if there is one.
func (e *Engine) observe(step, name string, start time.Time) {
	if e.warmObs != nil {
		e.warmObs(step, name, time.Since(start))
	}
}

// WarmEach is the loop every warm-up shares: it calls fn on each item of items in order, keeps
// each error and goes on to the next item (one repository's fault is that repository's own,
// #817, #827), and stops at once when ctx ends, returning the context's error. An error fn
// returns while ctx is done is dropped: it is the shutdown, not a fault. Otherwise the kept
// errors come back joined, nil when there are none. An item that has nothing to warm returns
// nil from fn. Items are repositories or their ids.
func WarmEach[T any](ctx context.Context, items []T, fn func(T) error) error {
	return WarmEachN(ctx, items, 1, fn)
}

// WarmEachN is WarmEach with at most limit items in flight at once (limit below 2 is the
// plain loop: in order, one at a time). The kept errors come back joined in item order.
func WarmEachN[T any](ctx context.Context, items []T, limit int, fn func(T) error) error {
	errs := make([]error, len(items))
	if limit < 2 {
		for i, it := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := fn(it); err != nil && ctx.Err() == nil {
				errs[i] = err
			}
		}
	} else {
		var wg sync.WaitGroup
		sem := make(chan struct{}, limit)
	loop:
		for i, it := range items {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				break loop
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				if ctx.Err() != nil {
					return
				}
				if err := fn(it); err != nil && ctx.Err() == nil {
					errs[i] = err
				}
			}()
		}
		wg.Wait()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(errs...)
}
