package query

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/buildhealth"
	"github.com/inorbithr/ahto/src/lake"
)

// Storage maintenance over the lake (atlas/rfc/0004, Compaction and gc): compaction and
// gc rewrite a table's files through DuckDB's COPY, sorted by the table's key, and
// publish a manifest that replaces the old file list. VerifySeen checks the seen indexes
// against the tables.

// sortKeys are the columns each table is sorted by when it is rewritten. Rows with equal
// keys keep their order (file, then place in the file), so the latest tables still pick
// the same row: a later row stays later.
var sortKeys = map[string]string{
	lake.TableRepositories:  "repo_id, row_seq",
	lake.TableRemotes:       "repo_id, remote_id",
	lake.TableCrawlRuns:     "run_id",
	lake.TableSnapshots:     "snapshot_id",
	lake.TableRefs:          "snapshot_id, name",
	lake.TableRefUpdates:    "run_id, name",
	lake.TableCommits:       "commit_oid",
	lake.TableCommitParents: "commit_oid, idx",
	lake.TableRepoCommits:   "repo_id, commit_oid",
	lake.TableTags:          "tag_oid",
	lake.TableTrees:         "tree_oid",
	lake.TableTreeEntries:   "tree_oid",
	lake.TableBlobs:         "blob_oid",
	lake.TableChanges:       "commit_oid",
	lake.TableFileVersions:  "path, path_raw, blob_oid, mode",
	lake.TableSubmodules:    "gitmodules_blob_oid, name",
	lake.TableLanguages:     "language",
	lake.TableBlobContents:  "blob_oid",
	lake.TableTreeFiles:     "tree_oid, path, path_raw",
	lake.TablePathChanges:   "path, path_raw, commit_oid",
	lake.TableAuthorLogins:  "repo_id, author_email",
}

// Compaction defaults: a table with more files than CompactMinFiles is compacted into
// files of about CompactFileBytes.
const (
	CompactMinFiles  = 64
	CompactReadFiles = 16 // the limit of small files of a table every question opens (CompactSmall)
	CompactFileBytes = 512 << 20
)

// Rewritten is a table that compaction or gc rewrote.
type Rewritten struct {
	Table       string `json:"table"`
	FilesBefore int    `json:"files_before"`
	FilesAfter  int    `json:"files_after"`
	RowsBefore  int64  `json:"rows_before"`
	RowsAfter   int64  `json:"rows_after"`
	BytesBefore int64  `json:"bytes_before"`
	BytesAfter  int64  `json:"bytes_after"`
	// Took is how long Compact and CompactSmall read and wrote the table's rows; the publish, one for all
	// tables, is not in it.
	Took time.Duration `json:"-"`
}

// maintenance is one storage run: a lake run to stage the new files in and a raw engine
// (every row of every file) that spills into the run's directory.
type maintenance struct {
	l *lake.Lake
	r *lake.Run
	e *Engine
	m lake.Manifest
}

func begin(ctx context.Context, l *lake.Lake) (*maintenance, error) {
	r, err := l.Begin(ctx)
	if err != nil {
		return nil, err
	}
	mt, err := onRun(ctx, l, r)
	if err != nil {
		return nil, errors.Join(err, r.Abort())
	}
	return mt, nil
}

// onRun is a maintenance that stages its files in run r, which its caller publishes or
// aborts; the caller closes mt.e.
func onRun(ctx context.Context, l *lake.Lake, r *lake.Run) (*maintenance, error) {
	dir, err := filepath.Abs(l.Dir())
	if err != nil {
		return nil, err
	}
	e, err := open(ctx, l, true, filepath.Join(dir, filepath.FromSlash(r.Dir()), "spill"), stageMemory(l))
	if err != nil {
		return nil, err
	}
	return &maintenance{l: l, r: r, e: e, m: l.Current()}, nil
}

// finish publishes c, or aborts the run when err is set.
func (mt *maintenance) finish(ctx context.Context, c lake.ManifestChange, err error) error {
	err = errors.Join(err, mt.e.Close())
	if err != nil {
		return errors.Join(err, mt.r.Abort())
	}
	if err := mt.r.Publish(ctx, c); err != nil {
		return errors.Join(err, mt.r.Abort())
	}
	return nil
}

// rewrite stages the rows of table t that keep (a condition on the table aliased t, empty
// for all rows) holds, sorted by the table's key, as files of about fileBytes, and checks
// that the staged files hold that many rows in that order. It returns the number of rows.
func (mt *maintenance) rewrite(ctx context.Context, t string, of []lake.File, keep string, fileBytes int64) (int64, error) {
	if len(of) == 0 {
		return 0, nil
	}
	files := make([]string, len(of))
	var rows, bytes int64
	for i, f := range of {
		files[i] = f.Path
		rows += f.Rows
		bytes += f.Bytes
	}
	return mt.exportSorted(ctx, t, "rewrite-"+t, sortedSource{
		from: readParquet(mt.e.dir, files, true), cols: "* EXCLUDE (filename, file_row_number)",
		keep: keep, tie: ", filename, file_row_number", rows: rows, bytes: bytes,
	}, fileBytes)
}

// sortedSource is what exportSorted sorts: the rows of from (a table expression with the
// columns of the table), keeping those where keep holds (a condition on the table aliased
// t; empty for all), as the select list cols. Rows with equal keys are ordered by tie,
// which is empty or begins with a comma. rows and bytes are the size of from, its rows
// and its parquet bytes, as far as they are known (0 when not).
type sortedSource struct {
	from, cols, keep, tie string
	rows, bytes           int64
}

// SortBytesPerRow is the memory DuckDB needs to sort a row and write it as parquet, about,
// as a multiple of the row's bytes in the table's compressed files (#1165).
const SortBytesPerRow = 10

// exportSorted stages the rows of src sorted by the key of table t, into the run's
// directory dir (dir-1, dir-2 and so on when there are ranges), as files of about
// fileBytes, and checks them. A table too big to sort within the engine's memory is cut
// into ranges of the first sort column, each sorted, written and checked alone; the
// ranges in order are in the key's order, and every row of one value of that column is in
// one range, which orders them by the rest of the key. It returns the number of rows.
func (mt *maintenance) exportSorted(ctx context.Context, t, dir string, src sortedSource, fileBytes int64) (int64, error) {
	key, ok := sortKeys[t]
	if !ok {
		return 0, fmt.Errorf("query: table %s has no sort key", t)
	}
	first, _, _ := strings.Cut(key, ",")
	cuts, err := mt.sortCuts(ctx, first, src)
	if err != nil {
		return 0, err
	}
	// Range i holds the values from cuts[i-1] up to, not including, cuts[i]; the last one
	// also holds the NULLs, which sort after every value.
	todo := make([]valueRange, len(cuts)+1)
	for i := range todo {
		if i > 0 {
			todo[i].lo = &cuts[i-1]
		}
		if i < len(cuts) {
			todo[i].hi = &cuts[i]
		}
	}
	var total int64
	files := 0
	for len(todo) > 0 {
		r := todo[0]
		todo = todo[1:]
		q := fmt.Sprintf("SELECT %s FROM %s AS t%s ORDER BY %s%s", src.cols, src.from, whereOf(first, src.keep, r), key, src.tie)
		name := dir
		if len(cuts) > 0 || files > 0 {
			files++
			name = fmt.Sprintf("%s-%d", dir, files)
		} else {
			files++
		}
		n, err := mt.export(ctx, t, name, q, fileBytes)
		if err != nil {
			// The estimate of SortBytesPerRow was too low for this range (a table whose rows
			// compress well, #1330): cut the range in two at its middle and sort each half,
			// instead of failing the compaction for the rest of the run.
			// Only the COPY is retried: after the check its files are in the run.
			if !buildhealth.IsOutOfMemory(err) || strings.Contains(err.Error(), ": checking ") || r.depth >= maxSplitDepth {
				return 0, err
			}
			mid, merr := mt.midCut(ctx, first, src, r)
			if merr != nil || mid == "" {
				return 0, err
			}
			sum := sha256.Sum256([]byte(mid))
			log.Info().Str("table", t).Int("depth", r.depth+1).Str("cut", hex.EncodeToString(sum[:4])).Msg("query: a range ran out of memory and is cut in two")
			_ = os.RemoveAll(filepath.Join(mt.e.dir, filepath.FromSlash(path.Join(mt.r.Dir(), name))))
			left, right := valueRange{lo: r.lo, hi: &mid, depth: r.depth + 1}, valueRange{lo: &mid, hi: r.hi, depth: r.depth + 1}
			todo = append([]valueRange{left, right}, todo...)
			continue
		}
		total += n
	}
	return total, nil
}

// valueRange is the rows whose first sort column is at least lo (nil: any) and below hi
// (nil: any, and NULL); depth counts the times it was cut in two.
type valueRange struct {
	lo, hi *string
	depth  int
}

// maxSplitDepth is the most times a range is cut in two after it ran out of memory.
const maxSplitDepth = 10

// whereOf is the WHERE clause of the rows of range r of the first sort column, which
// keep (empty for all) also holds for.
func whereOf(first, keep string, r valueRange) string {
	var conds []string
	if keep != "" {
		conds = append(conds, "("+keep+")")
	}
	switch {
	case r.lo != nil && r.hi == nil:
		conds = append(conds, fmt.Sprintf("(%s >= %s OR %s IS NULL)", first, duckdb.QuoteText(*r.lo), first))
	case r.lo != nil:
		conds = append(conds, first+" >= "+duckdb.QuoteText(*r.lo), first+" < "+duckdb.QuoteText(*r.hi))
	case r.hi != nil:
		conds = append(conds, first+" < "+duckdb.QuoteText(*r.hi))
	}
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(conds, " AND ")
}

// midCut is a value that cuts range r into two, "" when it cannot be cut: the middle of a
// sample of the range's values, above its lowest value, as a range holds every row of one.
func (mt *maintenance) midCut(ctx context.Context, first string, src sortedSource, r valueRange) (string, error) {
	vals, err := mt.sampleValues(ctx, first, src, r)
	if err != nil || len(vals) == 0 {
		return "", err
	}
	vals = slices.Compact(vals)
	if r.lo != nil {
		vals = slices.DeleteFunc(vals, func(v string) bool { return v <= *r.lo })
	} else if len(vals) > 0 {
		vals = vals[1:] // above the lowest, so the left half is not empty
	}
	if len(vals) == 0 {
		return "", nil
	}
	return vals[len(vals)/2], nil
}

// sampleValues is a sorted sample of the non-NULL values of column first in range r of
// src; nil when they are not text.
func (mt *maintenance) sampleValues(ctx context.Context, first string, src sortedSource, r valueRange) ([]string, error) {
	where := strings.Replace(whereOf(first, src.keep, r), " WHERE ", " WHERE "+first+" IS NOT NULL AND ", 1)
	if where == "" {
		where = " WHERE " + first + " IS NOT NULL"
	}
	res, err := mt.e.SQL(ctx, fmt.Sprintf("SELECT %[1]s FROM (SELECT %[1]s FROM %[2]s AS t%[3]s) USING SAMPLE reservoir(%[4]d ROWS) ORDER BY 1",
		first, src.from, where, sortSample))
	if err != nil {
		return nil, fmt.Errorf("query: sampling %s: %w", first, err)
	}
	vals := make([]string, 0, len(res.Rows))
	for _, row := range res.Rows {
		v, ok := row[0].(string)
		if !ok {
			return nil, nil
		}
		vals = append(vals, v)
	}
	return vals, nil
}

// sortCuts are the values of column first that cut the rows of src into ranges that each
// fit the engine's memory to sort, at SortBytesPerRow of each row's compressed bytes (a
// range has at least minRangeRows rows): none when src fits one sort, its size is unknown
// or its first column is not text. A range holds every row of a value, so a value with
// more rows than a range makes a range of its own. The cuts come from a sample of the
// column, so the ranges are of about, not exactly, the same size.
func (mt *maintenance) sortCuts(ctx context.Context, first string, src sortedSource) ([]string, error) {
	if src.rows <= 0 || src.bytes <= 0 {
		return nil, nil
	}
	rowsPer := compactRangeRows
	if rowsPer <= 0 {
		mem := mt.e.EngineMemory(ctx)
		if mem <= 0 {
			return nil, nil
		}
		rowsPer = max(mem/(max(src.bytes/src.rows, 1)*SortBytesPerRow), minRangeRows)
	}
	n := min((src.rows+rowsPer-1)/rowsPer, maxSortRanges)
	if n <= 1 {
		return nil, nil
	}
	vals, err := mt.sampleValues(ctx, first, src, valueRange{})
	if err != nil {
		return nil, err
	}
	var cuts []string
	for i := 1; i < int(n) && len(vals) > 0; i++ {
		if c := vals[len(vals)*i/int(n)]; len(cuts) == 0 || c > cuts[len(cuts)-1] {
			cuts = append(cuts, c)
		}
	}
	return cuts, nil
}

// compactRangeRows is the rows of one range of a sort; 0 derives it from the engine's
// memory. A test sets it.
var compactRangeRows int64

const (
	// minRangeRows is the fewest rows of a range, so a small memory limit does not cut a
	// table into thousands of passes.
	minRangeRows = 250_000
	// maxSortRanges is the most ranges of one sort, each a pass over the table's files.
	maxSortRanges = 64
	// sortSample is the rows sampled to place the cuts.
	sortSample = 100_000
)

// export stages the rows of q, which come sorted by the sort key of table t, into the
// run's directory dir as files of about fileBytes (0: the lake's default), adds them to
// t, and checks that they hold that many rows in that order. It returns the number of rows.
func (mt *maintenance) export(ctx context.Context, t, dir, q string, fileBytes int64) (int64, error) {
	key, ok := sortKeys[t]
	if !ok {
		return 0, fmt.Errorf("query: table %s has no sort key", t)
	}
	n, staged, err := mt.stage(ctx, t, dir, q, fileBytes)
	if err != nil || len(staged) == 0 {
		return n, err
	}
	vals := make([]string, len(staged))
	for i, name := range staged {
		vals[i] = fmt.Sprintf("(%s, %d)", duckdb.QuoteText(filepath.Join(mt.e.dir, filepath.FromSlash(name))), i)
	}
	// The staged files, read in publish order, are sorted by the key: each row's place
	// equals its place in the sort. NULLs sort last in both.
	check := fmt.Sprintf(`WITH f(filename, fi) AS (VALUES %s)
SELECT count(*), count(*) FILTER (WHERE pos <> want) FROM (
  SELECT row_number() OVER (ORDER BY fi, file_row_number) AS pos,
         row_number() OVER (ORDER BY %s, fi, file_row_number) AS want
  FROM %s JOIN f USING (filename))`, strings.Join(vals, ", "), key, readParquet(mt.e.dir, staged, true))
	var rows, unsorted int64
	if err := mt.e.db.QueryRowContext(ctx, check).Scan(&rows, &unsorted); err != nil {
		return 0, fmt.Errorf("query: checking %s: %w", t, err)
	}
	if rows != n || unsorted != 0 {
		return 0, fmt.Errorf("query: rewriting %s: the files hold %d rows, %d out of order; COPY wrote %d", t, rows, unsorted, n)
	}
	return n, nil
}

// stage writes the rows of q, in q's order, into the run's directory dir as files of
// about fileBytes (0: the lake's default) and adds them to table t. It returns the number
// of rows and the staged files, in publish order.
func (mt *maintenance) stage(ctx context.Context, t, dir, q string, fileBytes int64) (int64, []string, error) {
	out := path.Join(mt.r.Dir(), dir)
	outAbs := filepath.Join(mt.e.dir, filepath.FromSlash(out))
	p := mt.l.Settings().Parquet
	o := duckdb.ParquetOptions{
		Compression:   p.Compression,
		RowGroupSize:  int(p.RowGroup(t)),
		FileSizeBytes: fileBytes,
		KVMetadata: map[string]string{
			"ahto.table": t, "ahto.schema_version": strconv.Itoa(lake.SchemaVersion), "ahto.run_id": mt.r.ID(),
		},
	}
	if o.RowGroupSize > 0 && p.MaxFileRows > 0 {
		o.RowGroupsPerFile = int(max(1, p.MaxFileRows/int64(o.RowGroupSize)))
	}
	n, err := mt.e.db.ExportParquet(ctx, q, outAbs, o)
	if err != nil {
		return 0, nil, fmt.Errorf("query: rewriting %s: %w", t, err)
	}
	staged, err := dataFiles(outAbs)
	if err != nil {
		return 0, nil, fmt.Errorf("query: rewriting %s: %w", t, err)
	}
	for i, name := range staged {
		staged[i] = path.Join(out, name)
		if err := mt.r.AddFile(t, staged[i]); err != nil {
			return 0, nil, err
		}
	}
	if len(staged) == 0 && n != 0 {
		return 0, nil, fmt.Errorf("query: rewriting %s wrote %d rows and no file", t, n)
	}
	return n, staged, nil
}

// dataFiles lists the data_<n>.parquet files COPY wrote to dir, in the order of n.
func dataFiles(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type numbered struct {
		n    int
		name string
	}
	var fs []numbered
	for _, e := range ents {
		s, ok := strings.CutPrefix(e.Name(), "data_")
		s, ok2 := strings.CutSuffix(s, ".parquet")
		n, err := strconv.Atoi(s)
		if !ok || !ok2 || err != nil {
			return nil, fmt.Errorf("%s is not a file COPY writes", e.Name())
		}
		fs = append(fs, numbered{n, e.Name()})
	}
	slices.SortFunc(fs, func(a, b numbered) int { return a.n - b.n })
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.name
	}
	return out, nil
}

// result fills what a rewritten table looks like after the publish.
func result(before, after lake.Manifest, t string) Rewritten {
	sum := func(m lake.Manifest) (n int, b int64) {
		for _, f := range m.Tables[t] {
			n++
			b += f.Bytes
		}
		return n, b
	}
	w := Rewritten{Table: t, RowsBefore: before.Rows(t), RowsAfter: after.Rows(t)}
	w.FilesBefore, w.BytesBefore = sum(before)
	w.FilesAfter, w.BytesAfter = sum(after)
	return w
}

// Compact rewrites tables into sorted files of about fileBytes (0 is CompactFileBytes) and
// publishes a manifest that replaces their old files; the rows and their content stay the
// same. With no tables named, it compacts the tables with more than minFiles files. The
// lake must be open for writing. The old files stay until recovery deletes them.
func Compact(ctx context.Context, l *lake.Lake, tables []string, minFiles int, fileBytes int64) ([]Rewritten, error) {
	m := l.Current()
	if fileBytes <= 0 {
		fileBytes = CompactFileBytes
	}
	for _, t := range tables {
		if !slices.Contains(lake.Tables, t) {
			return nil, fmt.Errorf("query: %s is not a lake table", t)
		}
	}
	if len(tables) == 0 {
		for _, t := range lake.Tables {
			if len(m.Files(t)) > minFiles {
				tables = append(tables, t)
			}
		}
	}
	files := map[string][]lake.File{}
	for _, t := range tables {
		files[t] = m.Tables[t]
	}
	return putTogether(ctx, l, files, fileBytes)
}

// CompactSmall puts the small files of the tables together, sorted, into new files; a table's files
// of small bytes and more stay as they are. It is Compact for a lake that grows by a small file at
// a time: what it reads and writes is the small files only.
//
// It is due when a table has more than CompactMinFiles small files, or one of headTables, which
// every question about a symbol opens, more than CompactReadFiles. Then every table with more than
// CompactReadFiles goes in the same manifest: an answer is not kept over a merge (SameSince), so
// one for all of them costs less than one for each.
func CompactSmall(ctx context.Context, l *lake.Lake, small int64) ([]Rewritten, error) {
	files := map[string][]lake.File{}
	due := false
	for _, t := range lake.Tables {
		var under []lake.File
		for _, f := range l.Current().Tables[t] {
			if f.Bytes < small {
				under = append(under, f)
			}
		}
		if len(under) > CompactReadFiles {
			files[t] = under
			due = due || len(under) > CompactMinFiles || slices.Contains(headTables, t)
		}
	}
	if !due {
		return nil, nil
	}
	return putTogether(ctx, l, files, CompactFileBytes)
}

// putTogether replaces files, by table, with sorted files of about fileBytes that hold the same rows.
func putTogether(ctx context.Context, l *lake.Lake, files map[string][]lake.File, fileBytes int64) ([]Rewritten, error) {
	m := l.Current()
	var tables []string
	drop := map[string][]string{}
	for _, t := range lake.Tables {
		if len(files[t]) == 0 {
			continue
		}
		tables = append(tables, t)
		for _, f := range files[t] {
			drop[t] = append(drop[t], f.Path)
		}
	}
	if len(tables) == 0 {
		return nil, nil
	}
	mt, err := begin(ctx, l)
	if err != nil {
		return nil, err
	}
	// A panic in a rewrite closes the engine and aborts the run before it goes on, so it
	// leaks neither (#1330).
	defer func() {
		if p := recover(); p != nil {
			_ = mt.finish(ctx, lake.ManifestChange{}, fmt.Errorf("query: compacting panicked: %v", p))
			panic(p)
		}
	}()
	took := make([]time.Duration, len(tables))
	for i, t := range tables {
		start := time.Now()
		var n, want int64
		for _, f := range files[t] {
			want += f.Rows
		}
		if n, err = mt.rewrite(ctx, t, files[t], "", fileBytes); err != nil {
			break
		}
		if n != want {
			err = fmt.Errorf("query: compacting %s wrote %d rows, the manifest has %d", t, n, want)
			break
		}
		took[i] = time.Since(start)
	}
	if err := mt.finish(ctx, lake.ManifestChange{Drop: drop}, err); err != nil {
		return nil, err
	}
	after := l.Current()
	out := make([]Rewritten, len(tables))
	for i, t := range tables {
		out[i] = result(m, after, t)
		out[i].Took = took[i]
	}
	return out, nil
}

// Collected is what GC took out of the lake.
type Collected struct {
	// Repos are the removed repositories the manifest forgot.
	Repos []string `json:"repos"`
	// Dropped counts the snapshots and objects no other repository reaches, by kind.
	Dropped map[string]int64 `json:"dropped"`
	// Tables are the tables that lost rows.
	Tables []Rewritten `json:"tables"`
}

// gcSets are the sets GC computes per group of repositories, in order; {R} is the group's
// temporary table of repo_id and last_snapshot. Each set has one column, oid.
var gcSets = []struct{ name, sql string }{
	{"snapshots", `SELECT snapshot_id AS oid FROM crawl_runs WHERE repo_id IN (SELECT repo_id FROM {R})
UNION SELECT last_snapshot FROM {R} WHERE last_snapshot <> ''`},
	{"pointed", `SELECT target_oid AS oid FROM refs WHERE snapshot_id IN (SELECT oid FROM {R}_snapshots)
UNION SELECT peeled_oid FROM refs WHERE snapshot_id IN (SELECT oid FROM {R}_snapshots) AND peeled_oid IS NOT NULL`},
	{"tags", `WITH RECURSIVE w(oid) AS (
  SELECT tag_oid FROM tags WHERE tag_oid IN (SELECT oid FROM {R}_pointed)
  UNION
  SELECT g.target_oid FROM w JOIN tags g ON g.tag_oid = w.oid WHERE g.target_type = 'tag'
) SELECT oid FROM w WHERE oid IN (SELECT tag_oid FROM tags)`},
	{"objects", `SELECT oid FROM {R}_pointed UNION SELECT target_oid FROM tags WHERE tag_oid IN (SELECT oid FROM {R}_tags)`},
	{"commits", `SELECT commit_oid AS oid FROM repo_commits WHERE repo_id IN (SELECT repo_id FROM {R})
UNION SELECT commit_oid FROM commits WHERE commit_oid IN (SELECT oid FROM {R}_objects)`},
	{"trees", `WITH RECURSIVE w(oid) AS (
  SELECT oid FROM (
    SELECT tree_oid AS oid FROM commits WHERE commit_oid IN (SELECT oid FROM {R}_commits)
    UNION SELECT tree_oid FROM trees WHERE tree_oid IN (SELECT oid FROM {R}_objects))
  UNION
  SELECT e.target_oid FROM w JOIN tree_entries e ON e.tree_oid = w.oid WHERE e.kind = 'tree'
) SELECT oid FROM w`},
	{"blobs", `SELECT target_oid AS oid FROM tree_entries
WHERE tree_oid IN (SELECT oid FROM {R}_trees) AND kind NOT IN ('tree', 'gitlink')
UNION SELECT blob_oid FROM blobs WHERE blob_oid IN (SELECT oid FROM {R}_objects)`},
}

// gcKeep is the condition each table's kept rows meet, on the table aliased t.
var gcKeep = map[string]string{
	lake.TableRepositories:  "t.repo_id NOT IN (SELECT repo_id FROM gone)",
	lake.TableRemotes:       "t.repo_id NOT IN (SELECT repo_id FROM gone)",
	lake.TableCrawlRuns:     "t.repo_id NOT IN (SELECT repo_id FROM gone)",
	lake.TableRefUpdates:    "t.repo_id NOT IN (SELECT repo_id FROM gone)",
	lake.TableRepoCommits:   "t.repo_id NOT IN (SELECT repo_id FROM gone)",
	lake.TableAuthorLogins:  "t.repo_id NOT IN (SELECT repo_id FROM gone)",
	lake.TableSnapshots:     "t.snapshot_id NOT IN (SELECT oid FROM drop_snapshots)",
	lake.TableRefs:          "t.snapshot_id NOT IN (SELECT oid FROM drop_snapshots)",
	lake.TableCommits:       "t.commit_oid NOT IN (SELECT oid FROM drop_commits)",
	lake.TableCommitParents: "t.commit_oid NOT IN (SELECT oid FROM drop_commits)",
	lake.TableChanges:       "t.commit_oid NOT IN (SELECT oid FROM drop_commits)",
	lake.TableTags:          "t.tag_oid NOT IN (SELECT oid FROM drop_tags)",
	lake.TableTrees:         "t.tree_oid NOT IN (SELECT oid FROM drop_trees)",
	lake.TableTreeEntries:   "t.tree_oid NOT IN (SELECT oid FROM drop_trees)",
	lake.TableTreeFiles:     "t.tree_oid NOT IN (SELECT oid FROM drop_trees)",
	lake.TablePathChanges:   "t.commit_oid NOT IN (SELECT oid FROM drop_commits)",
	lake.TableBlobs:         "t.blob_oid NOT IN (SELECT oid FROM drop_blobs)",
	lake.TableBlobContents:  "t.blob_oid NOT IN (SELECT oid FROM drop_blobs)",
	lake.TableSubmodules:    "t.gitmodules_blob_oid NOT IN (SELECT oid FROM drop_blobs)",
	// A file version stays while a kept change has it on its new side.
	lake.TableFileVersions: `EXISTS (SELECT 1 FROM changes c
  WHERE c.commit_oid NOT IN (SELECT oid FROM drop_commits) AND c.new_oid = t.blob_oid AND c.new_mode = t.mode
    AND c.path IS NOT DISTINCT FROM t.path AND c.path_raw IS NOT DISTINCT FROM t.path_raw)`,
}

// gcSeen is the dropped set each seen kind loses.
var gcSeen = map[lake.SeenKind]string{
	lake.SeenCommit: "drop_commits", lake.SeenDiffed: "drop_commits", lake.SeenTree: "drop_trees",
	lake.SeenBlob: "drop_blobs", lake.SeenTag: "drop_tags",
	// A derived table's index holds the blobs or commits its function ran over.
	lake.SeenFunction: "(SELECT oid FROM drop_blobs UNION SELECT oid FROM drop_commits)",
}

// gcDerived is the rows a derived table keeps: every one is made by an on_blob function
// (atlas/rfc/0006) and keyed by its blob.
const gcDerived = "(t.blob_oid IS NULL OR t.blob_oid NOT IN (SELECT oid FROM drop_blobs))"

// GC takes out what ahto repo rm left: the rows of the removed repositories, and the
// snapshots and objects they reach that no other repository reaches. Objects no
// repository reaches (a crawl may list dangling ones) stay. It rewrites only the tables
// that lose rows, takes the dropped ids out of the seen indexes and forgets the removed
// repositories, all but their names (lake.Remember). With no removed repository it still
// takes out what a gc of an older ahto left (leftovers). The lake must be open for writing.
func GC(ctx context.Context, l *lake.Lake) (Collected, error) {
	var c Collected
	m := l.Current()
	for _, id := range slices.Sorted(maps.Keys(m.Repos)) {
		if m.Repos[id].Removed {
			c.Repos = append(c.Repos, id)
		}
	}
	if len(c.Repos) == 0 {
		if left, err := leftovers(ctx, l, m); err != nil || !left {
			return c, err
		}
	}
	if err := l.Remember(c.Repos); err != nil {
		return Collected{}, err
	}
	mt, err := begin(ctx, l)
	if err != nil {
		return c, err
	}
	var change lake.ManifestChange
	c.Dropped, change, err = mt.gc(ctx, &c)
	if err := mt.finish(ctx, change, err); err != nil {
		return Collected{}, err
	}
	mt.e.PruneKept(nil) // what a removed repository left beside the lake goes with its rows
	after := l.Current()
	for i := range c.Tables {
		c.Tables[i] = result(m, after, c.Tables[i].Table)
	}
	return c, nil
}

// leftovers reports whether the lake holds rows of a repository it no longer knows, which a
// gc of an older ahto left: rows of deps_shadow under a name no repository has, and rows of
// a derived table whose blob is gone. It reads only those tables, and stages nothing.
func leftovers(ctx context.Context, l *lake.Lake, m lake.Manifest) (left bool, err error) {
	shadow, derived := len(m.Files(lake.TableDepsShadow)) > 0, m.Derived()
	if !shadow && len(derived) == 0 {
		return false, nil
	}
	e, err := open(ctx, l, true, "", stageMemory(l))
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, e.Close()) }()
	mt := &maintenance{l: l, e: e, m: m}
	var checks []string
	if shadow {
		if err := mt.keepNames(ctx, nil); err != nil {
			return false, err
		}
		checks = append(checks, fmt.Sprintf("SELECT 1 FROM %s AS t WHERE NOT (%s)",
			duckdb.QuoteName(lake.TableDepsShadow), gcKeep[lake.TableDepsShadow]))
	}
	for _, t := range derived {
		checks = append(checks, mt.unlisted(t))
	}
	for _, q := range checks {
		if err := e.db.QueryRowContext(ctx, "SELECT EXISTS ("+q+")").Scan(&left); err != nil {
			return false, fmt.Errorf("query: gc: %w", err)
		}
		if left {
			return true, nil
		}
	}
	return false, nil
}

// unlisted selects the blobs that derived table t has rows of and the lake no longer lists.
func (mt *maintenance) unlisted(t string) string {
	return fmt.Sprintf("SELECT blob_oid FROM %s WHERE blob_oid IS NOT NULL EXCEPT SELECT blob_oid FROM blobs",
		readParquet(mt.e.dir, mt.m.Files(t), false))
}

func (mt *maintenance) gc(ctx context.Context, c *Collected) (map[string]int64, lake.ManifestChange, error) {
	change := lake.ManifestChange{Forget: c.Repos}
	exec := func(stmt string) error {
		if _, err := mt.e.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("query: gc: %w", err)
		}
		return nil
	}
	for _, g := range []string{"gone", "live"} {
		if err := exec(fmt.Sprintf("CREATE TEMP TABLE %s(repo_id VARCHAR, last_snapshot VARCHAR)", g)); err != nil {
			return nil, change, err
		}
	}
	for id, st := range mt.m.Repos {
		g := "live"
		if st.Removed {
			g = "gone"
		}
		if err := exec(fmt.Sprintf("INSERT INTO %s VALUES (%s, %s)", g, duckdb.QuoteText(id), duckdb.QuoteText(st.LastSnapshot))); err != nil {
			return nil, change, err
		}
	}
	dropped := map[string]int64{}
	for _, s := range gcSets {
		for _, g := range []string{"gone", "live"} {
			q := strings.ReplaceAll(s.sql, "{R}", g)
			if err := exec(fmt.Sprintf("CREATE TEMP TABLE %s_%s AS %s", g, s.name, q)); err != nil {
				return nil, change, err
			}
		}
		if err := exec(fmt.Sprintf("CREATE TEMP TABLE drop_%s AS SELECT oid FROM gone_%s EXCEPT SELECT oid FROM live_%s", s.name, s.name, s.name)); err != nil {
			return nil, change, err
		}
		if s.name == "pointed" || s.name == "objects" {
			continue
		}
		var n int64
		if err := mt.e.db.QueryRowContext(ctx, "SELECT count(*) FROM drop_"+s.name).Scan(&n); err != nil {
			return nil, change, err
		}
		dropped[s.name] = n
	}

	if err := mt.keepNames(ctx, c.Repos); err != nil {
		return nil, change, err
	}
	// A derived row whose blob the lake no longer lists (an earlier gc left it) goes too,
	// with its id in the seen index, so a later crawl runs the function again.
	for _, t := range mt.m.Derived() {
		if err := exec(fmt.Sprintf("INSERT INTO drop_blobs (%s) EXCEPT SELECT oid FROM drop_blobs", mt.unlisted(t))); err != nil {
			return nil, change, err
		}
	}
	// The file versions that go, for the fileversion seen index.
	if err := exec(fmt.Sprintf("CREATE TEMP TABLE drop_file_versions AS SELECT path, path_raw, blob_oid, mode FROM file_versions AS t WHERE NOT (%s)",
		gcKeep[lake.TableFileVersions])); err != nil {
		return nil, change, err
	}
	for _, t := range lake.Tables {
		keep, ok := gcKeep[t]
		if !ok || len(mt.m.Files(t)) == 0 {
			continue
		}
		var lose int64
		q := fmt.Sprintf("SELECT count(*) FROM %s AS t WHERE NOT (%s)", duckdb.QuoteName(t), keep)
		if err := mt.e.db.QueryRowContext(ctx, q).Scan(&lose); err != nil {
			return nil, change, fmt.Errorf("query: gc: %s: %w", t, err)
		}
		if lose == 0 {
			continue
		}
		n, err := mt.rewrite(ctx, t, mt.m.Tables[t], keep, CompactFileBytes)
		if err != nil {
			return nil, change, err
		}
		if want := mt.m.Rows(t) - lose; n != want {
			return nil, change, fmt.Errorf("query: gc: %s kept %d rows, not %d", t, n, want)
		}
		change.Replace = append(change.Replace, t)
		c.Tables = append(c.Tables, Rewritten{Table: t})
	}
	for _, t := range mt.m.Derived() {
		if err := mt.gcDerivedTable(ctx, t, c, &change); err != nil {
			return nil, change, err
		}
	}
	change.Seen = map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(mt.m.Seen)) {
		out, err := mt.dropSeen(ctx, key)
		if err != nil {
			return nil, change, err
		}
		if out != "" {
			change.Seen[key] = out
		}
	}
	return dropped, change, nil
}

// keepNames fills keep_names with the names of the repositories outside gone, for the
// tables that name a repository so: the column as written and the name ahto shows.
func (mt *maintenance) keepNames(ctx context.Context, gone []string) error {
	rows, err := lake.ReadTable[lake.RepositoryRow](mt.l, lake.TableRepositories)
	if err != nil {
		return fmt.Errorf("query: gc: %w", err)
	}
	if _, err := mt.e.db.ExecContext(ctx, "CREATE TEMP TABLE keep_names(name VARCHAR)"); err != nil {
		return fmt.Errorf("query: gc: %w", err)
	}
	for _, r := range rows {
		if slices.Contains(gone, r.RepoID) {
			continue
		}
		if _, err := mt.e.db.ExecContext(ctx, fmt.Sprintf("INSERT INTO keep_names VALUES (%s), (%s)",
			duckdb.QuoteText(r.DisplayName), duckdb.QuoteText(lake.DisplayName(r.DisplayName, r.IdentityKey)))); err != nil {
			return fmt.Errorf("query: gc: %w", err)
		}
	}
	return nil
}

// gcDerivedTable stages the derived table t without the rows of the blobs GC drops, in the
// order they have: a derived table has no sort key.
func (mt *maintenance) gcDerivedTable(ctx context.Context, t string, c *Collected, change *lake.ManifestChange) error {
	from := readParquet(mt.e.dir, mt.m.Files(t), false)
	var lose int64
	q := fmt.Sprintf("SELECT count(*) FROM %s AS t WHERE NOT (%s)", from, gcDerived)
	if err := mt.e.db.QueryRowContext(ctx, q).Scan(&lose); err != nil {
		return fmt.Errorf("query: gc: %s: %w", t, err)
	}
	if lose == 0 {
		return nil
	}
	n, _, err := mt.stage(ctx, t, "rewrite-"+t, fmt.Sprintf("SELECT * FROM %s AS t WHERE %s", from, gcDerived), CompactFileBytes)
	if err != nil {
		return err
	}
	if want := mt.m.Rows(t) - lose; n != want {
		return fmt.Errorf("query: gc: %s kept %d rows, not %d", t, n, want)
	}
	change.Replace = append(change.Replace, t)
	c.Tables = append(c.Tables, Rewritten{Table: t})
	return nil
}

// dropSeen stages the seen index key without the ids GC dropped, or returns "" when it
// loses none.
func (mt *maintenance) dropSeen(ctx context.Context, key string) (string, error) {
	kind, hashLen, ok := lake.ParseSeenKey(key)
	if !ok {
		return "", fmt.Errorf("query: gc: seen key %q is not valid", key)
	}
	var gone [][]byte
	if kind == lake.SeenFileVersion {
		ids, err := mt.fileVersionIDs(ctx, "drop_file_versions", hashLen)
		if err != nil {
			return "", err
		}
		gone = ids
	} else {
		ids, errp := mt.ids(ctx, fmt.Sprintf("SELECT oid FROM %s WHERE length(oid) = %d ORDER BY 1", gcSeen[kind], 2*hashLen))
		for id := range ids {
			gone = append(gone, bytes.Clone(id))
		}
		if *errp != nil {
			return "", *errp
		}
	}
	if len(gone) == 0 {
		return "", nil
	}
	root := mt.l.Store().Root()
	old, err := lake.OpenSeen(root, mt.m.Seen[key])
	if err != nil {
		return "", err
	}
	defer func() { _ = old.Close() }()
	kept := func(yield func([]byte) bool) {
		i := 0
		for id := range old.All() {
			for i < len(gone) && bytes.Compare(gone[i], id) < 0 {
				i++
			}
			if i < len(gone) && bytes.Equal(gone[i], id) {
				continue
			}
			if !yield(id) {
				return
			}
		}
	}
	out, err := mt.r.Seen(key)
	if err != nil {
		return "", err
	}
	if err := lake.WriteSeen(root, kind, hashLen, kept, out); err != nil {
		return "", err
	}
	return out, nil
}

// ids runs q, whose one column is a hex object id, and yields each id decoded. The error,
// if any, is set once the sequence ends.
func (mt *maintenance) ids(ctx context.Context, q string) (iter.Seq[[]byte], *error) {
	return mt.e.ids(ctx, q)
}

func (e *Engine) ids(ctx context.Context, q string) (iter.Seq[[]byte], *error) {
	var err error
	return func(yield func([]byte) bool) {
		rows, qerr := e.db.QueryContext(ctx, q)
		if qerr != nil {
			err = qerr
			return
		}
		defer func() { _ = rows.Close() }()
		var s string
		var b []byte
		for rows.Next() {
			if err = rows.Scan(&s); err != nil {
				return
			}
			if b, err = hex.AppendDecode(b[:0], []byte(s)); err != nil {
				err = fmt.Errorf("id %q: %w", s, err)
				return
			}
			if !yield(b) {
				return
			}
		}
		err = rows.Err()
	}, &err
}

// fileVersionIDs returns the sorted, unique seen ids of hashLen bytes of the file
// versions in table (columns path, path_raw, blob_oid, mode).
func (mt *maintenance) fileVersionIDs(ctx context.Context, table string, hashLen int) ([][]byte, error) {
	return mt.e.fileVersionIDs(ctx, table, hashLen)
}

func (e *Engine) fileVersionIDs(ctx context.Context, table string, hashLen int) ([][]byte, error) {
	q := fmt.Sprintf("SELECT coalesce(path_raw, encode(path)), blob_oid, mode FROM %s WHERE length(blob_oid) = %d", table, 2*hashLen)
	rows, err := e.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][]byte
	for rows.Next() {
		var p []byte
		var blob, mode string
		if err := rows.Scan(&p, &blob, &mode); err != nil {
			return nil, err
		}
		out = append(out, lake.FileVersionID(p, blob, mode, hashLen))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(out, bytes.Compare)
	return slices.CompactFunc(out, bytes.Equal), nil
}

// seenSources are the ids a seen kind must hold exactly, by kind; diffed is checked apart.
var seenSources = map[lake.SeenKind]string{
	lake.SeenCommit: "SELECT DISTINCT commit_oid FROM commits",
	lake.SeenTree:   "SELECT DISTINCT tree_oid FROM trees",
	lake.SeenBlob:   "SELECT DISTINCT blob_oid FROM blobs",
	lake.SeenTag:    "SELECT DISTINCT tag_oid FROM tags",
}

// VerifySeen checks each seen index against the tables, over every row of every file:
// the commit, tree, blob and tag indexes hold exactly the ids of their table, the
// fileversion index exactly the hashes of the file_versions keys, and the diffed index
// every commit that has changes and only commits of the lake. It returns the problems.
func VerifySeen(ctx context.Context, l *lake.Lake) ([]string, error) {
	e, err := open(ctx, l, true, "", stageMemory(l))
	if err != nil {
		return nil, err
	}
	defer func() { _ = e.Close() }()
	var problems []string
	for _, format := range []struct {
		name    string
		hashLen int
	}{{"sha1", 20}, {"sha256", 32}} {
		for _, k := range lake.SeenKinds {
			p, err := e.verifySeen(ctx, l, k.Kind, lake.SeenKey(k.Name, format.name), format.hashLen)
			if err != nil {
				return nil, err
			}
			problems = append(problems, p...)
		}
	}
	return problems, nil
}

func (e *Engine) verifySeen(ctx context.Context, l *lake.Lake, kind lake.SeenKind, key string, hashLen int) ([]string, error) {
	var seen iter.Seq[[]byte] = func(func([]byte) bool) {}
	if name, ok := e.m.Seen[key]; ok {
		s, err := lake.OpenSeen(l.Store().Root(), name)
		if err != nil {
			return []string{fmt.Sprintf("%s: %v", key, err)}, nil
		}
		defer func() { _ = s.Close() }()
		seen = s.All()
	}
	sorted := func(q string) string {
		col := strings.Fields(q)[2]
		return fmt.Sprintf("%s WHERE length(%s) = %d ORDER BY 1", q, col, 2*hashLen)
	}
	report := func(what string, onlySeen, onlyTable int64, wantSeen, wantTable bool) []string {
		var p []string
		if wantSeen && onlySeen > 0 {
			p = append(p, fmt.Sprintf("%s: %d ids are not in %s", key, onlySeen, what))
		}
		if wantTable && onlyTable > 0 {
			p = append(p, fmt.Sprintf("%s: %d ids of %s are not in the index", key, onlyTable, what))
		}
		return p
	}
	switch kind {
	case lake.SeenFileVersion:
		ids, err := e.fileVersionIDs(ctx, lake.TableFileVersions, hashLen)
		if err != nil {
			return nil, err
		}
		s, t := compareIDs(seen, slices.Values(ids))
		return report("file_versions", s, t, true, true), nil
	case lake.SeenDiffed:
		var p []string
		for _, src := range []struct {
			what, q             string
			wantSeen, wantTable bool
		}{
			{"commits", seenSources[lake.SeenCommit], true, false},
			{"changes", "SELECT DISTINCT commit_oid FROM changes", false, true},
		} {
			ids, errp := e.ids(ctx, sorted(src.q))
			s, t := compareIDs(seen, ids)
			if *errp != nil {
				return nil, *errp
			}
			p = append(p, report(src.what, s, t, src.wantSeen, src.wantTable)...)
		}
		return p, nil
	default:
		src := seenSources[kind]
		ids, errp := e.ids(ctx, sorted(src))
		s, t := compareIDs(seen, ids)
		if *errp != nil {
			return nil, *errp
		}
		return report(strings.Fields(src)[4], s, t, true, true), nil
	}
}

// compareIDs walks two sorted, unique id sequences and counts the ids only a has and
// only b has.
func compareIDs(a, b iter.Seq[[]byte]) (onlyA, onlyB int64) {
	next, stop := iter.Pull(a)
	defer stop()
	x, ok := next()
	for y := range b {
		for ok && bytes.Compare(x, y) < 0 {
			onlyA++
			x, ok = next()
		}
		if ok && bytes.Equal(x, y) {
			x, ok = next()
			continue
		}
		onlyB++
	}
	for ok {
		onlyA++
		_, ok = next()
	}
	return onlyA, onlyB
}
