package query

import (
	"slices"
	"testing"
)

func TestBucketCount(t *testing.T) {
	const mb = 1 << 20
	for _, c := range []struct {
		blobs, treeFiles, mem int64
		want                  int
	}{
		{0, 0, 256 * mb, 1}, {9_000, 20_000, 256 * mb, 1}, {50_000, 50_000, 256 * mb, 1}, // 256 MiB holds about 53,000 rows
		{420_510, 420_510, 2048 * mb, 1}, {420_510, 0, 2048 * mb, 1}, {800_000, 800_000, 2048 * mb, 2}, {400_000, 400_000, 4096 * mb, 1},
		{420_510, 0, 256 * mb, 8}, {100_000, 0, 256 * mb, 2}, {100_000, 0, 512 * mb, 1}, {930_000, 930_000, 512 * mb, 16},
		{930_000, 0, 2048 * mb, 4}, {100_000, 6_400_000, 2048 * mb, 16}, {100_000, 6_400_000, 0, 16}, {9_000, 0, 0, 1},
		{1 << 40, 0, 2048 * mb, 16}, {1000, 1000, 1, 16},
	} {
		if got := BucketCount(c.blobs, c.treeFiles, c.mem); got != c.want {
			t.Errorf("BucketCount(%d blobs, %d tree_files, %d MB) = %d, want %d", c.blobs, c.treeFiles, c.mem/mb, got, c.want)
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
