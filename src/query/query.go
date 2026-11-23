// Package query runs SQL over a lake (atlas/rfc/0004, Query engine). It opens DuckDB in
// memory through src/adapters/duckdb and creates one view per table over the files the
// current manifest names, never a glob, so a half-written run is never read.
package query

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	driver "github.com/duckdb/duckdb-go/v2"

	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/lake"
)

// repoTables are the tables with a repo_id column; their views hide removed repositories.
var repoTables = []string{
	lake.TableRepositories, lake.TableRemotes, lake.TableCrawlRuns, lake.TableRefUpdates, lake.TableRepoCommits,
}

// Engine is an in-memory DuckDB with a view per lake table.
type Engine struct {
	db  *duckdb.DB
	m   lake.Manifest
	dir string // the lake directory, absolute

	// fp_chain, the first-parent chains of browse.go, made on first use.
	chainSeq  atomic.Int64
	chainOnce sync.Once
	chainErr  error
}

// latest are the tables that keep the history of a row: their view has the latest row
// per key. repositories orders by row_seq; the others by the manifest order of their files
// (a data file name starts with the manifest seq) and the row's place in its file.
var latest = map[string]struct{ key, order string }{
	lake.TableRepositories: {"repo_id", "row_seq DESC"},
	lake.TableRepoCommits:  {"repo_id, commit_oid", ""},
	lake.TableSubmodules:   {"gitmodules_blob_oid, name", ""},
	lake.TableLanguages:    {"language", ""},
}

// macros are the table macros over the views (atlas/rfc/0004, Views). head_files is the
// files of the commit the default branch of a repository's last snapshot points at.
var macros = []string{
	`CREATE MACRO files_at(root) AS TABLE
WITH RECURSIVE walk(tree_oid, prefix) AS (
  SELECT root, ''
  UNION ALL
  SELECT e.target_oid, w.prefix || e.name || '/'
  FROM walk w JOIN tree_entries e ON e.tree_oid = w.tree_oid
  WHERE e.kind = 'tree'
)
SELECT w.prefix || e.name AS path, e.mode, e.kind, e.target_oid AS oid
FROM walk w JOIN tree_entries e ON e.tree_oid = w.tree_oid
WHERE e.kind <> 'tree'`,
	`CREATE MACRO commits_of(repo) AS TABLE
SELECT c.* FROM commits c JOIN repo_commits rc ON rc.commit_oid = c.commit_oid
WHERE rc.repo_id = repo`,
	`CREATE MACRO head_files(repo) AS TABLE
SELECT * FROM files_at((
  SELECT c.tree_oid
  FROM (SELECT snapshot_id FROM crawl_runs WHERE repo_id = repo ORDER BY run_id DESC LIMIT 1) r
  JOIN snapshots s ON s.snapshot_id = r.snapshot_id
  JOIN refs f ON f.snapshot_id = s.snapshot_id AND f.name = s.head_target
  JOIN commits c ON c.commit_oid = coalesce(f.peeled_oid, f.target_oid)
))`,
}

// Open reads the lake's current manifest and creates the views and macros. A table with
// no files has an empty view with its columns.
func Open(ctx context.Context, l *lake.Lake) (*Engine, error) {
	return open(ctx, l, false, "")
}

// open is Open. With raw, each view has every row of its files: removed repositories are
// not hidden and the latest tables keep their history, as storage gc needs. spill, when
// set, is where DuckDB spills what does not fit in memory.
func open(ctx context.Context, l *lake.Lake, raw bool, spill string) (*Engine, error) {
	dir, err := filepath.Abs(l.Dir())
	if err != nil {
		return nil, err
	}
	var s duckdb.Settings
	s.SetDefaults()
	s.TempDirectory = spill
	db, err := duckdb.Open(ctx, s)
	if err != nil {
		return nil, err
	}
	e := &Engine{db: db, m: l.Current(), dir: dir}
	var removed []string
	for id, st := range e.m.Repos {
		if st.Removed && !raw {
			removed = append(removed, duckdb.QuoteText(id))
		}
	}
	slices.Sort(removed)
	stmts := make([]string, 0, len(lake.Tables)+len(macros))
	for _, t := range lake.Tables {
		stmt, err := view(t, dir, e.m.Files(t), removed, raw)
		if err != nil {
			_ = db.Close()
			return nil, err
		}
		stmts = append(stmts, stmt)
	}
	for _, stmt := range append(stmts, macros...) {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("query: %s: %w", strings.SplitN(stmt, " AS", 2)[0], err)
		}
	}
	return e, nil
}

// view is the CREATE VIEW statement of table t over files.
func view(t, dir string, files []string, removed []string, raw bool) (string, error) {
	if len(files) == 0 {
		cols, err := lake.Columns(t)
		if err != nil {
			return "", err
		}
		sel := make([]string, len(cols))
		for i, c := range cols {
			sel[i] = fmt.Sprintf("CAST(NULL AS %s) AS %s", c.Type, duckdb.QuoteName(c.Name))
		}
		return fmt.Sprintf("CREATE VIEW %s AS SELECT %s WHERE false", duckdb.QuoteName(t), strings.Join(sel, ", ")), nil
	}
	src := readParquet(dir, files, false)
	sel := "*"
	lt, isLatest := latest[t]
	isLatest = isLatest && !raw
	if isLatest && lt.order == "" {
		src = readParquet(dir, files, true)
		sel, lt.order = "* EXCLUDE (filename, file_row_number)", "filename DESC, file_row_number DESC"
	}
	stmt := fmt.Sprintf("CREATE VIEW %s AS SELECT %s FROM %s", duckdb.QuoteName(t), sel, src)
	if len(removed) > 0 && slices.Contains(repoTables, t) {
		stmt += " WHERE repo_id NOT IN (" + strings.Join(removed, ", ") + ")"
	}
	if isLatest {
		stmt += fmt.Sprintf(" QUALIFY row_number() OVER (PARTITION BY %s ORDER BY %s) = 1", lt.key, lt.order)
	}
	return stmt, nil
}

// readParquet is the read_parquet call over files, paths relative to the lake directory
// dir. With place, each row also has its file's path (filename) and its place in that
// file (file_row_number).
func readParquet(dir string, files []string, place bool) string {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = duckdb.QuoteText(filepath.Join(dir, filepath.FromSlash(f)))
	}
	opts := ""
	if place {
		opts = ", filename = true, file_row_number = true"
	}
	return fmt.Sprintf("read_parquet([%s], union_by_name = true%s)", strings.Join(paths, ", "), opts)
}

// Close closes the database.
func (e *Engine) Close() error { return e.db.Close() }

// Result is the columns and rows of a query. Each cell is a value as database/sql scans
// it into any.
type Result struct {
	Columns []string
	Rows    [][]any
}

// SQL runs q with its ? parameters bound to args and returns every row. q may hold several
// statements separated by semicolons: DuckDB runs them in order on one connection, and
// the result is the last one's.
func (e *Engine) SQL(ctx context.Context, q string, args ...any) (Result, error) {
	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = rows.Close() }()
	return collect(rows)
}

// Operator is one node of a query profile, depth first from the root.
type Operator struct {
	Depth int    `json:"depth"`
	Name  string `json:"name"`
	// Rows is the rows the operator produced, -1 when DuckDB does not say.
	Rows int64 `json:"rows"`
	// Seconds is the time spent in the operator.
	Seconds float64 `json:"seconds"`
	// Metrics are every metric DuckDB reported for the node.
	Metrics map[string]string `json:"metrics"`
}

// Explain runs q to the end, as EXPLAIN ANALYZE does, and returns DuckDB's profile of it:
// the root, which holds the query's totals, then each operator, depth first. DuckDB keeps
// no profile of a query it answers from Parquet metadata alone, such as a bare count(*).
func (e *Engine) Explain(ctx context.Context, q string, args ...any) ([]Operator, error) {
	info, err := e.db.Profile(ctx, q, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no profiling information") {
			return nil, fmt.Errorf("query: DuckDB kept no profile of this query; it may be answered from file metadata alone: %w", err)
		}
		return nil, err
	}
	// The root's children are the operator tree and groups of query metrics (time, memory,
	// IO, planner); an operator has a type.
	root := Operator{Name: "QUERY", Rows: -1, Metrics: map[string]string{}}
	var ops []driver.ProfilingInfo
	for _, c := range info.Children {
		if _, ok := c.Metrics["type"]; ok {
			ops = append(ops, c)
			continue
		}
		maps.Copy(root.Metrics, c.Metrics)
	}
	maps.Copy(root.Metrics, info.Metrics)
	root.Seconds = metricFloat(root.Metrics, "total_time", "latency")
	if r, err := strconv.ParseInt(root.Metrics["rows_returned"], 10, 64); err == nil {
		root.Rows = r
	}
	out := []Operator{root}
	var walk func(n driver.ProfilingInfo, depth int)
	walk = func(n driver.ProfilingInfo, depth int) {
		op := Operator{Depth: depth, Name: n.Metrics["type"], Rows: -1, Metrics: n.Metrics}
		if name := n.Metrics["name"]; name != "" {
			op.Name = name
		}
		if r, err := strconv.ParseInt(n.Metrics["intermediate_rows"], 10, 64); err == nil {
			op.Rows = r
		}
		op.Seconds = metricFloat(n.Metrics, "timing", "operator_timing")
		out = append(out, op)
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	for _, o := range ops {
		walk(o, 1)
	}
	return out, nil
}

// metricFloat is the first of keys in m that is a number, 0 when none is.
func metricFloat(m map[string]string, keys ...string) float64 {
	for _, k := range keys {
		if f, err := strconv.ParseFloat(m[k], 64); err == nil {
			return f
		}
	}
	return 0
}

// Export writes the result of q to path in one of duckdb.ExportFormats through DuckDB's
// COPY and returns the number of rows. compression is one of adapters.ParquetCodecs, for
// parquet only.
func (e *Engine) Export(ctx context.Context, q, path, format, compression string) (int64, error) {
	return e.db.Export(ctx, q, path, format, duckdb.ParquetOptions{Compression: compression})
}

func collect(rows *sql.Rows) (Result, error) {
	cols, err := rows.Columns()
	if err != nil {
		return Result{}, err
	}
	res := Result{Columns: cols}
	for rows.Next() {
		cells := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range cells {
			ptrs[i] = &cells[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return Result{}, err
		}
		res.Rows = append(res.Rows, cells)
	}
	return res, rows.Err()
}

// Table is a lake table as query tables prints it, counted from the manifest.
type Table struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
	Rows  int64  `json:"rows"`
	Bytes int64  `json:"bytes"`
}

// Tables returns every table of the schema with its file, row and byte counts.
func Tables(m lake.Manifest) []Table {
	out := make([]Table, 0, len(lake.Tables))
	for _, name := range lake.Tables {
		t := Table{Name: name, Files: len(m.Tables[name]), Rows: m.Rows(name)}
		for _, f := range m.Tables[name] {
			t.Bytes += f.Bytes
		}
		out = append(out, t)
	}
	return out
}
