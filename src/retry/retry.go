// Package retry is the one retry loop: a bounded number of tries, a doubling pause between
// them, and a stop when the context ends. src/objstore and src/bundle both use it.
package retry

import (
	"context"
	"time"
)

// Base is the pause before the second try; each later pause doubles.
const Base = 250 * time.Millisecond

// DefaultAttempts is the number of tries when Policy.Attempts is not set.
const DefaultAttempts = 3

// Policy is how often and how patiently to try.
type Policy struct {
	// Attempts is the number of tries; 0 is DefaultAttempts.
	Attempts int
	// Sleep waits between tries; nil is time.Sleep.
	Sleep func(time.Duration)
}

// Do calls fn until it succeeds, says not to retry, the tries run out or ctx ends. fn
// returns whether its error is worth another try. The last error is returned; a context
// that ends between tries returns its own error.
func (p Policy) Do(ctx context.Context, fn func() (retry bool, err error)) error {
	attempts, sleep := p.Attempts, p.Sleep
	if attempts <= 0 {
		attempts = DefaultAttempts
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	var last error
	for try := 0; try < attempts; try++ {
		if try > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			sleep(Base << (try - 1))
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
