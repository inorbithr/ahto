package parse

import (
	"testing"
	"time"
)

// TimeFitsSize fails the test when four times the size takes much more than four times as long: what
// looks through everything again for each item takes about sixteen times as long. took answers the
// OwnTime of what it runs: on the clock, a short run finds a quiet moment on a busy machine and a long
// one does not, which looks like a bend. Neighbours still slow the caches, so both sizes are
// timed in turn, the shortest of each counts, and a busy machine gets more rounds.
func TimeFitsSize(t *testing.T, n int, took func(n int) time.Duration) {
	t.Helper()
	small, large := took(n), took(4*n)
	for range 7 {
		if large <= 9*small {
			break
		}
		small, large = min(small, took(n)), min(large, took(4*n))
	}
	t.Logf("%s, and %s for four times the size", small, large)
	if large > 9*small {
		t.Errorf("four times the size took %.1f times as long (%s, %s)", float64(large)/float64(small), small, large)
	}
}
