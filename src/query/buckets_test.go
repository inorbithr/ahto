package query

import (
	"slices"
	"testing"
)

func TestBucketCount(t *testing.T) {
	for blobs, want := range map[int64]int{0: 1, 9_000: 1, 100_000: 1, 100_001: 2, 250_000: 4, 420_510: 8, 800_000: 8, 800_001: 16, 5_000_000: 16, 1 << 40: 16} {
		if got := BucketCount(blobs); got != want {
			t.Errorf("BucketCount(%d) = %d, want %d", blobs, got, want)
		}
	}
}

func TestBlobBuckets(t *testing.T) {
	if b := BlobBuckets(1); len(b) != 1 || b[0].SQL("x") != "true" {
		t.Errorf("one bucket: %v", b)
	}
	for _, n := range []int{2, 4, 8, 16} {
		bs := BlobBuckets(n)
		if len(bs) != n || bs[0].Lo != "0" || bs[n-1].Hi != "g" {
			t.Fatalf("%d buckets: %v", n, bs)
		}
		for i := 1; i < n; i++ {
			if bs[i-1].Hi != bs[i].Lo { // no gap, no overlap, in order
				t.Errorf("%d buckets: %v then %v", n, bs[i-1], bs[i])
			}
		}
		// Every hex digit is in exactly one range.
		for _, d := range "0123456789abcdef" {
			var in []int
			for i, b := range bs {
				if string(d) >= b.Lo && string(d) < b.Hi {
					in = append(in, i)
				}
			}
			if len(in) != 1 {
				t.Errorf("%d buckets: digit %c in ranges %v", n, d, in)
			}
		}
	}
	if !slices.Equal([]string{BlobBuckets(4)[1].Lo, BlobBuckets(4)[1].Hi}, []string{"4", "8"}) {
		t.Errorf("4 buckets: %v", BlobBuckets(4))
	}
}
