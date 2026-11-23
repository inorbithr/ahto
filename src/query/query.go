// Package query runs SQL over a lake (atlas/rfc/0004, Query engine). It opens DuckDB in
// memory through src/adapters/duckdb and creates one view per table over the files the
// current manifest names, never a glob, so a half-written run is never read.
package query

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/lake"
)

// repoTables are the tables with a repo_id column; their views hide removed repositories.
var repoTables = []string{
	lake.TableRepositories, lake.TableRemotes, lake.TableCrawlRuns, lake.TableRefUpdates, lake.TableRepoCommits,
}

// Engine is an in-memory DuckDB with a view per lake table.
type Engine struct {
	db *duckdb.DB
	m  lake.Manifest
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
	dir, err := filepath.Abs(l.Dir())
	if err != nil {
		return nil, err
	}
	var s duckdb.Settings
	s.SetDefaults()
	db, err := duckdb.Open(ctx, s)
	if err != nil {
		return nil, err
	}
	e := &Engine{db: db, m: l.Current()}
	var removed []string
	for id, st := range e.m.Repos {
		if st.Removed {
			removed = append(removed, duckdb.QuoteText(id))
		}
	}
	slices.Sort(removed)
	stmts := make([]string, 0, len(lake.Tables)+len(macros))
	for _, t := range lake.Tables {
		stmt, err := view(t, dir, e.m.Files(t), removed)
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
func view(t, dir string, files []string, removed []string) (string, error) {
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
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = duckdb.QuoteText(filepath.Join(dir, filepath.FromSlash(f)))
	}
	src := fmt.Sprintf("read_parquet([%s], union_by_name = true)", strings.Join(paths, ", "))
	sel := "*"
	lt, isLatest := latest[t]
	if isLatest && lt.order == "" {
		src = fmt.Sprintf("read_parquet([%s], union_by_name = true, filename = true, file_row_number = true)", strings.Join(paths, ", "))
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

// Close closes the database.
func (e *Engine) Close() error { return e.db.Close() }

// Result is the columns and rows of a query. Each cell is a value as database/sql scans
// it into any.
type Result struct {
	Columns []string
	Rows    [][]any
}

// SQL runs one statement with its ? parameters bound to args and returns every row.
func (e *Engine) SQL(ctx context.Context, q string, args ...any) (Result, error) {
	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = rows.Close() }()
	return collect(rows)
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
