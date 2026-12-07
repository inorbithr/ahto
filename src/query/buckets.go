package query

import (
	"context"
	"strconv"

	"github.com/inorbithr/ahto/src/lake"
)

// BytesPerBlob is the memory DuckDB needs for each row of the tables a listing over every
// blob reads in one query, about: the blobs, or the tree_files rows when the lake has more.
// 2500 had no margin. On 2026-12-07 a lake of 420,000 blobs sat at a 256MB limit in one
// query, but a lake of 930,000 blobs with kubernetes and node, read in 16 ranges at 2500,
// still ran out of memory at 256MB (10 of 10) and at 512MB (2 of 11), and the cost follows
// the tree_files rows too. At 5000 a patch passed 512MB 8 of 8.
const BytesPerBlob = 5000

// DefaultBlobsPerBucket is the blobs one range holds when the memory limit is not known.
const DefaultBlobsPerBucket = 100_000

// MaxBlobBuckets is the most ranges a listing is cut into: one per first hex digit.
const MaxBlobBuckets = 16

// BlobRange is a range of blob ids: those from Lo up to, not including, Hi. The zero BlobRange is
// every id.
type BlobRange struct{ Lo, Hi string }

// BucketCount is how many ranges to read blobs in: as few as keep a range within memory
// bytes (the engine's memory_limit, 0 when unknown) at BytesPerBlob a row, for the larger of
// the lake's blobs and tree_files rows, a power of two from 1 to MaxBlobBuckets. A lake that
// fits is read in one query, as a range costs a pass over the tables; a larger one in
// several, so the tables DuckDB builds hold a part of it.
func BucketCount(blobs, treeFiles, memory int64) int {
	rows := max(blobs, treeFiles)
	per := int64(DefaultBlobsPerBucket)
	if memory > 0 {
		per = max(memory/BytesPerBlob, 1)
	}
	n := 1
	for n < MaxBlobBuckets && int64(n)*per < rows {
		n *= 2
	}
	return n
}

// EngineMemory is the memory limit the engine runs with, in bytes, 0 when it cannot say.
func (e *Engine) EngineMemory(ctx context.Context) int64 {
	res, err := e.SQL(ctx, "SELECT current_setting('memory_limit')")
	if err != nil || len(res.Rows) != 1 {
		return 0
	}
	s, _ := res.Rows[0][0].(string)
	n, err := lake.MemoryBytes(s, 0)
	if err != nil {
		return 0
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
