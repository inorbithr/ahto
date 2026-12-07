package query

import "strconv"

// BlobsPerBucket is how many blobs one range of blob ids holds, about, when a listing over
// every blob of the lake is read a range at a time.
const BlobsPerBucket = 100_000

// MaxBlobBuckets is the most ranges a listing is cut into: one per first hex digit.
const MaxBlobBuckets = 16

// BlobRange is a range of blob ids: those from Lo up to, not including, Hi. The zero BlobRange is
// every id.
type BlobRange struct{ Lo, Hi string }

// BucketCount is how many ranges to read blobs rows in: about one per BlobsPerBucket,
// rounded to a power of two, from 1 to MaxBlobBuckets. A small lake is read in one query
// (a range costs a pass over the tables); a large one in several, so the tables DuckDB
// builds hold a part of it.
func BucketCount(blobs int64) int {
	n := 1
	for n < MaxBlobBuckets && int64(n)*BlobsPerBucket < blobs {
		n *= 2
	}
	return n
}

// BlobBuckets cuts the blob ids into n ranges by their first hex digit, in order, so the
// results of the ranges in order are in blob order. n is a power of two up to
// MaxBlobBuckets; the ids are hex, so every id is in one range.
func BlobBuckets(n int) []BlobRange {
	if n <= 1 {
		return []BlobRange{{}}
	}
	n = min(n, MaxBlobBuckets)
	const digits = "0123456789abcdefg" // g ends the last range
	step := MaxBlobBuckets / n
	out := make([]BlobRange, 0, n)
	for i := 0; i < MaxBlobBuckets; i += step {
		out = append(out, BlobRange{Lo: digits[i : i+1], Hi: digits[i+step : i+step+1]})
	}
	return out
}

// SQL is the condition that keeps the ids of col in the range; "true" for every id.
func (b BlobRange) SQL(col string) string {
	if b.Lo == "" {
		return "true"
	}
	return "(" + col + " >= '" + b.Lo + "' AND " + col + " < '" + b.Hi + "')"
}

// String names the range for an error message.
func (b BlobRange) String() string {
	if b.Lo == "" {
		return "all blobs"
	}
	return "blobs " + strconv.Quote(b.Lo) + " to " + strconv.Quote(b.Hi)
}
