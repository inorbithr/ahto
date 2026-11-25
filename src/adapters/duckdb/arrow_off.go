//go:build !duckdb_arrow

package duckdb

import (
	"context"
	"database/sql"

	"github.com/apache/arrow-go/v18/arrow/array"
)

// ArrowBuilt says whether this build has DuckDB's Arrow interface: true when it is built
// with -tags=duckdb_arrow.
const ArrowBuilt = false

// Arrow is DuckDB's Arrow interface on one connection. This build has none; build with
// -tags=duckdb_arrow for it.
type Arrow struct{}

// Close does nothing in this build.
func (a *Arrow) Close() error { return nil }

// Conn is nil in this build.
func (a *Arrow) Conn() *sql.Conn { return nil }

// QueryContext returns ErrArrowNotBuilt in this build.
func (a *Arrow) QueryContext(context.Context, string, ...any) (array.RecordReader, error) {
	return nil, ErrArrowNotBuilt
}

// RegisterView returns ErrArrowNotBuilt in this build.
func (a *Arrow) RegisterView(array.RecordReader, string) (func(), error) {
	return nil, ErrArrowNotBuilt
}

// Arrow returns ErrArrowNotBuilt in this build.
func (db *DB) Arrow(context.Context) (*Arrow, error) { return nil, ErrArrowNotBuilt }

// QueryArrow returns ErrArrowNotBuilt in this build.
func (db *DB) QueryArrow(context.Context, string, ...any) (array.RecordReader, error) {
	return nil, ErrArrowNotBuilt
}

// ImportArrow returns ErrArrowNotBuilt in this build.
func (db *DB) ImportArrow(context.Context, string, string, array.RecordReader) (int64, error) {
	return 0, ErrArrowNotBuilt
}
