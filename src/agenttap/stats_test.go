package agenttap

import (
	"math/rand/v2"
	"testing"
	"time"
)

func TestPercentiles(t *testing.T) {
	ms := func(ns ...int) []time.Duration {
		out := make([]time.Duration, len(ns))
		for i, n := range ns {
			out[i] = time.Duration(n) * time.Millisecond
		}
		return out
	}
	if a, b, c := Percentiles(nil); a != 0 || b != 0 || c != 0 {
		t.Error("empty")
	}
	if a, b, c := Percentiles(ms(7)); a != 7*time.Millisecond || b != a || c != a {
		t.Error("one")
	}
	// 1..100 shuffled: the p-th percentile by nearest rank is p.
	ds := make([]time.Duration, 100)
	for i := range ds {
		ds[i] = time.Duration(i+1) * time.Millisecond
	}
	rand.Shuffle(len(ds), func(i, j int) { ds[i], ds[j] = ds[j], ds[i] })
	if a, b, c := Percentiles(ds); a != 50*time.Millisecond || b != 95*time.Millisecond || c != 99*time.Millisecond {
		t.Errorf("1..100: %v %v %v", a, b, c)
	}
	// Ten values: p50 is the 5th, p95 and p99 the 10th.
	if a, b, c := Percentiles(ms(10, 9, 8, 7, 6, 5, 4, 3, 2, 1)); a != 5*time.Millisecond || b != 10*time.Millisecond || c != 10*time.Millisecond {
		t.Errorf("1..10: %v %v %v", a, b, c)
	}
}

// The median of n values by nearest rank is the ceil(n/2)-th.
func TestRankMedian(t *testing.T) {
	for n, want := range []int{0, 0, 0, 1, 1, 2, 2} {
		if got := Rank(n, 50); got != want {
			t.Errorf("Rank(%d, 50) = %d, want %d", n, got, want)
		}
	}
}

func BenchmarkPercentiles(b *testing.B) {
	src := make([]time.Duration, 1024)
	for i := range src {
		src[i] = time.Duration(rand.Int64N(int64(time.Second)))
	}
	ds := make([]time.Duration, len(src))
	b.ReportAllocs()
	for b.Loop() {
		copy(ds, src)
		Percentiles(ds)
	}
}
