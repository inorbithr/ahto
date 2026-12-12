// Package retry is the one retry loop: a bounded number of tries, a doubling pause between
// them, and a stop when the context ends. src/objstore and src/bundle both use it, and
// Rename (rename.go) builds on it.
package retry

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/inorbithr/ahto/src/internal/tick"
)

// Base is the pause before the second try; each later pause doubles.
const Base = 250 * time.Millisecond

// Max caps one pause, so a long run of tries never waits unreasonably.
const Max = 5 * time.Second

// DefaultAttempts is the number of tries when Policy.Attempts is not set.
const DefaultAttempts = 3

// Policy is how often and how patiently to try.
type Policy struct {
	// Attempts is the number of tries; 0 is DefaultAttempts.
	Attempts int
	// Jitter makes each pause a random time between half of it and all of it, so clients
	// that failed together do not all come back together. Off keeps the pauses exact.
	Jitter bool
	// Sleep replaces the wait between tries (tests); nil waits on a timer that ends with ctx.
	Sleep func(time.Duration)
}

// Do calls fn until it succeeds, says not to retry, the tries run out or ctx ends. fn
// returns whether its error is worth another try. The last error is returned; a context
// that ends between tries returns its own error.
func (p Policy) Do(ctx context.Context, fn func() (retry bool, err error)) error {
	attempts := p.Attempts
	if attempts <= 0 {
		attempts = DefaultAttempts
	}
	var last error
	for try := 0; try < attempts; try++ {
		if try > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := p.wait(ctx, p.pause(try)); err != nil {
				return err
			}
		}
		again, err := fn()
		if err == nil {
			return nil
		}
		if last = err; !again || ctx.Err() != nil {
			break
		}
	}
	return last
}

// pause is the wait before try number try (the second try is 1): Base doubled each time and
// capped at Max, with the shift guarded so a large count cannot overflow.
func pause(try int) time.Duration {
	if try < 1 {
		return 0
	}
	if try-1 >= 6 { // Base<<6 is already past Max
		return Max
	}
	return min(Base<<(try-1), Max)
}

// pause is the wait before try number try, jittered when Jitter is set.
func (p Policy) pause(try int) time.Duration {
	d := pause(try)
	if p.Jitter && d > 1 {
		d = d/2 + rand.N(d/2+1) //nolint:gosec // spreading retries needs no secure random
	}
	return d
}

func (p Policy) wait(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		p.Sleep(d)
		return ctx.Err()
	}
	return tick.Sleep(ctx, d)
}
