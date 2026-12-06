package agenttap

import (
	"slices"
	"time"
)

// Percentiles returns the 50th, 95th and 99th percentiles of ds by nearest rank: the
// smallest value that at least p percent of ds are at or below. It sorts ds in place and
// does not allocate. An empty ds gives zeros.
func Percentiles(ds []time.Duration) (p50, p95, p99 time.Duration) {
	if len(ds) == 0 {
		return 0, 0, 0
	}
	slices.Sort(ds)
	return ds[Rank(len(ds), 50)], ds[Rank(len(ds), 95)], ds[Rank(len(ds), 99)]
}

// Rank is the index of the nearest-rank p-th percentile in n sorted values:
// ceil(p*n/100)-1, and 0 for n 0.
func Rank(n, p int) int {
	return max((p*n+99)/100-1, 0)
}
