package duckdb

import (
	"context"
	"database/sql"
	"errors"

	driver "github.com/duckdb/duckdb-go/v2"
)

// Profile runs query with args to the end and returns DuckDB's profile of it: the tree
// of operators, each with its metrics (time, rows and the like). Profiling is set on one
// connection of the pool for this query only and is off again when Profile returns.
func (db *DB) Profile(ctx context.Context, query string, args ...any) (driver.ProfilingInfo, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return driver.ProfilingInfo{}, err
	}
	defer func() { _ = conn.Close() }()
	if err := run(ctx, conn, "SET enable_profiling = 'no_output'"); err != nil {
		return driver.ProfilingInfo{}, err
	}
	info, err := profile(ctx, conn, query, args)
	// Profiling is turned off even when the context is done, so the connection goes back
	// to the pool as it came.
	off := run(context.WithoutCancel(ctx), conn, "PRAGMA disable_profiling")
	return info, errors.Join(err, off)
}

// profile runs query on conn, reads every row and returns the profile of the run.
func profile(ctx context.Context, conn *sql.Conn, query string, args []any) (driver.ProfilingInfo, error) {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return driver.ProfilingInfo{}, err
	}
	for rows.Next() {
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return driver.ProfilingInfo{}, err
	}
	return driver.GetProfilingInfo(conn)
}
