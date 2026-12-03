// Package retry is the one retry loop: a bounded number of tries, a doubling pause between
// them, and a stop when the context ends. src/objstore and src/bundle both use it.
package retry

import (
	"context"
	"time"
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
			if err := p.wait(ctx, pause(try)); err != nil {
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

func (p Policy) wait(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		p.Sleep(d)
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
