//go:build duckdb_arrow

package duckdb

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/apache/arrow-go/v18/arrow/array"
	driver "github.com/duckdb/duckdb-go/v2"
)

// ArrowBuilt says whether this build has DuckDB's Arrow interface: true when it is built
// with -tags=duckdb_arrow.
const ArrowBuilt = true

// Arrow is DuckDB's Arrow interface on one connection of the pool, for a caller that
// wants several queries or a view of its own record batches on the same connection:
// QueryContext returns record batches, RegisterView makes a reader a view that SQL on
// this connection can read. It holds the connection until Close. An Arrow handle is used
// by one goroutine.
type Arrow struct {
	*driver.Arrow
	conn *sql.Conn
}

// Arrow takes a connection for DuckDB's Arrow interface.
func (db *DB) Arrow(ctx context.Context) (*Arrow, error) {
	a, conn, err := hold(ctx, db, driver.NewArrowFromConn)
	if err != nil {
		return nil, err
	}
	return &Arrow{Arrow: a, conn: conn}, nil
}

// Conn is the connection the handle holds, for plain SQL next to the Arrow calls, such
// as a query that reads a view from RegisterView.
func (a *Arrow) Conn() *sql.Conn { return a.conn }

// Close gives the connection back to the pool. Readers from QueryContext are released
// first.
func (a *Arrow) Close() error { return a.conn.Close() }

// QueryArrow runs a query and returns its result as Arrow record batches, read from
// DuckDB as they are made. A batch is valid until the next Next: copy what must outlive
// it. The reader holds one connection of the pool; its last Release gives it back.
func (db *DB) QueryArrow(ctx context.Context, query string, args ...any) (array.RecordReader, error) {
	a, err := db.Arrow(ctx)
	if err != nil {
		return nil, err
	}
	r, err := a.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errors.Join(err, a.Close())
	}
	h := &heldReader{RecordReader: r, conn: a.conn}
	h.refs.Store(1)
	return h, nil
}

// heldReader is a record reader that holds a connection. It counts Retain and Release
// itself, so the driver's reader is released once and the connection given back after it.
type heldReader struct {
	array.RecordReader
	conn *sql.Conn
	refs atomic.Int64
	once sync.Once
}

func (h *heldReader) Retain() { h.refs.Add(1) }

func (h *heldReader) Release() {
	if h.refs.Add(-1) != 0 {
		return
	}
	h.once.Do(func() {
		h.RecordReader.Release()
		_ = h.conn.Close()
	})
}

// views names the views ImportArrow registers, so two imports never share one.
var views atomic.Uint64

// ImportArrow writes every batch of r into a table and returns the number of rows. A
// missing table is made from the reader's schema; an existing one gets the rows by column
// name. It reads the stream once, in one transaction, so a failure writes nothing. Schema
// is empty for the default schema. The caller still owns r and releases it.
func (db *DB) ImportArrow(ctx context.Context, schema, table string, r array.RecordReader) (n int64, err error) {
	a, err := db.Arrow(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, a.Close()) }()

	exists, err := tableExists(ctx, a.conn, schema, table)
	if err != nil {
		return 0, err
	}
	view := "ahto_arrow_import_" + strconv.FormatUint(views.Add(1), 10)
	release, err := a.RegisterView(r, view)
	if err != nil {
		return 0, err
	}
	defer release()
	// The view is a temporary one of this connection; it goes before the connection
	// goes back to the pool.
	defer func() { err = errors.Join(err, run(ctx, a.conn, "DROP VIEW IF EXISTS "+quoteName(view))) }()

	tx, err := a.conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	// gosec G202 sees a concatenation: the table and view names are quoted by quoteName,
	// so no text of a caller reaches the statement unquoted.
	stmt := "INSERT INTO " + tableName(schema, table) + " BY NAME SELECT * FROM " + quoteName(view) //nolint:gosec // see above
	if !exists {
		stmt = "CREATE TABLE " + tableName(schema, table) + " AS SELECT * FROM " + quoteName(view) //nolint:gosec // see above
	}
	res, err := tx.ExecContext(ctx, stmt)
	if err != nil {
		return 0, err
	}
	if n, err = res.RowsAffected(); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// tableExists says whether a table is in the current database; schema is empty for the
// current schema.
func tableExists(ctx context.Context, conn *sql.Conn, schema, table string) (bool, error) {
	var n int
	err := conn.QueryRowContext(ctx, `SELECT count(*) FROM duckdb_tables()
		WHERE database_name = current_database()
		AND schema_name = coalesce(nullif(?, ''), current_schema())
		AND table_name = ?`, schema, table).Scan(&n)
	return n > 0, err
}
