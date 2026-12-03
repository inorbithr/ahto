// Package tick runs a job on a ticker until its context ends or a stop channel closes. It is
// the one loop the stores' upkeep, the identity mirror, the agent run leases and heartbeats and
// the authority group share.
package tick

import (
	"context"
	"time"
)

// Sleep waits d, or returns ctx's error as soon as ctx is done. It is the one ctx-aware sleep.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Every calls fn every interval until ctx ends. The calls run one at a time on the
// caller's goroutine: a call that outlasts the interval delays the next one, never
// overlaps it. No call starts once ctx has ended.
func Every(ctx context.Context, every time.Duration, fn func(context.Context)) {
	Until(ctx, every, nil, func(ctx context.Context) bool { fn(ctx); return true })
}

// Until is Every that also ends when stop is closed (a nil stop never ends it) or when fn
// returns false. The first call comes one interval after the start, never at once.
func Until(ctx context.Context, every time.Duration, stop <-chan struct{}, fn func(context.Context) bool) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-t.C:
			// A tick queued while stop closed must not run fn once more.
			select {
			case <-stop:
				return
			default:
			}
			if ctx.Err() != nil {
				return
			}
			if !fn(ctx) {
				return
			}
		}
	}
}
