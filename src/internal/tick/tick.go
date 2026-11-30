// Package tick runs a job on a ticker until its context ends. It is the one loop the
// stores' upkeep shares: the run table's lease expiry and its pruning, and the debug
// store's pruning.
package tick

import (
	"context"
	"time"
)

// Every calls fn every interval until ctx ends. The calls run one at a time on the
// caller's goroutine: a call that outlasts the interval delays the next one, never
// overlaps it. No call starts once ctx has ended.
func Every(ctx context.Context, every time.Duration, fn func(context.Context)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if ctx.Err() != nil {
				return
			}
			fn(ctx)
		}
	}
}
