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
	return rank(ds, 50), rank(ds, 95), rank(ds, 99)
}

// rank is the nearest-rank p-th percentile of sorted ds: ds[ceil(p*n/100)-1].
func rank(ds []time.Duration, p int) time.Duration {
	return ds[max((p*len(ds)+99)/100-1, 0)]
}
