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

// Open reads the lake's current manifest and creates the views. A table with no files
// has no view.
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
	for _, t := range lake.Tables {
		files := e.m.Files(t)
		if len(files) == 0 {
			continue
		}
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = duckdb.QuoteText(filepath.Join(dir, filepath.FromSlash(f)))
		}
		stmt := fmt.Sprintf("CREATE VIEW %s AS SELECT * FROM read_parquet([%s], union_by_name = true)",
			duckdb.QuoteName(t), strings.Join(paths, ", "))
		if len(removed) > 0 && slices.Contains(repoTables, t) {
			stmt += " WHERE repo_id NOT IN (" + strings.Join(removed, ", ") + ")"
		}
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("query: view %s: %w", t, err)
		}
	}
	return e, nil
}

// Close closes the database.
func (e *Engine) Close() error { return e.db.Close() }

// Result is the columns and rows of a query. Each cell is a value as database/sql scans
// it into any.
type Result struct {
	Columns []string
	Rows    [][]any
}

// SQL runs one statement and returns every row.
func (e *Engine) SQL(ctx context.Context, q string) (Result, error) {
	rows, err := e.db.QueryContext(ctx, q)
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
