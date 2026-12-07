package query

import (
	"context"
	"fmt"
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

// BlobRanges is the ranges to read the blobs of the lake in, in blob order: as many as
// BucketCount says for the number of blobs and tree_files rows and the engine's memory limit.
func (e *Engine) BlobRanges(ctx context.Context) ([]BlobRange, error) {
	res, err := e.SQL(ctx, "SELECT (SELECT count(*) FROM blobs), (SELECT count(*) FROM tree_files)")
	if err != nil {
		return nil, err
	}
	blobs, _ := res.Rows[0][0].(int64)
	treeFiles, _ := res.Rows[0][1].(int64)
	return BlobBuckets(BucketCount(blobs, treeFiles, e.EngineMemory(ctx))), nil
}

// EachBlobRange runs the query q gives for each range of BlobRanges in order and hands fn
// the rows one at a time, so the tables DuckDB builds hold a part of the lake and the
// rows of the ranges in order are in blob order when q orders them by blob id. A lake that
// fits is one query.
func (e *Engine) EachBlobRange(ctx context.Context, q func(BlobRange) string, fn func(row []any) error) error {
	ranges, err := e.BlobRanges(ctx)
	if err != nil {
		return err
	}
	return e.EachInRanges(ctx, ranges, q, fn)
}

// EachInRanges is EachBlobRange over the given ranges.
func (e *Engine) EachInRanges(ctx context.Context, ranges []BlobRange, q func(BlobRange) string, fn func(row []any) error) error {
	for _, b := range ranges {
		if err := e.Each(ctx, q(b), nil, fn); err != nil {
			return fmt.Errorf("%s: %w", b, err)
		}
	}
	return nil
}

// FileBlobsSQL is the body of a CTE that lists the regular files of the lake in a range
// of blob ids, one row per file and blob: blob_oid, path, language and is_generated.
// file_versions has the language and whether a scan found the file generated;
// tree_files has the files of the commits file_versions does not cover (a shallow crawl
// writes no file_versions), with no language (NULL) and not generated.
//
// onVersions and onTrees are optional conditions ("" for none) that keep fewer rows of
// each half, in the columns of that table (path and language for file_versions, path for
// tree_files). They are applied inside the half, before the anti-join of the tree_files
// half, so a stage that wants a few kinds of file does not read the rest.
func FileBlobsSQL(bucket BlobRange, onVersions, onTrees string) string {
	cond := func(c string) string {
		if c == "" {
			return ""
		}
		return " AND (" + c + ")"
	}
	return `SELECT blob_oid, path, language, is_generated FROM file_versions
    WHERE mode IN ('100644', '100755') AND ` + bucket.SQL("blob_oid") + cond(onVersions) + `
  UNION ALL
  SELECT oid, path, NULL, false FROM tree_files
    WHERE mode IN ('100644', '100755') AND ` + bucket.SQL("oid") + cond(onTrees) + ` AND oid NOT IN (SELECT blob_oid FROM file_versions WHERE ` + bucket.SQL("blob_oid") + `)`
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
