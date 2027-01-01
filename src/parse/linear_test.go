package parse

import (
	"testing"
	"time"
)

// TimedParse is Parse on the caller's own thread, and the processor time it took. Parse hands a source over parseUntimed to a
// goroutine of its own (parseApart), so the OwnTime of Parse is that of a wait.
func TimedParse(lang string, src []byte, o Options) (r *Result, d time.Duration) {
	d = OwnTime(func() { r = parseTimely(lang, src, o) })
	return r, d
}

// TimeFitsSize fails the test when four times the size takes much more than four times as long: what
// looks through everything again for each item takes about sixteen times as long. took answers the
// TimedParse of what it parses: on the clock, a short run finds a quiet moment on a busy machine and a long
// one does not, which looks like a bend. Neighbours still slow the caches, so both sizes are
// timed in turn, the shortest of each counts, and a busy machine gets more rounds. A time under a
// millisecond is none of a parse: then the clock does not run where the work is done.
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
	if small < time.Millisecond {
		t.Errorf("%s is too short for the work: the time was taken somewhere else", small)
	}
	if large > 9*small {
		t.Errorf("four times the size took %.1f times as long (%s, %s)", float64(large)/float64(small), small, large)
	}
}
