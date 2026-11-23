// Package arrow is the Arrow side of the adapters: two small interfaces a kind
// implements to hand out and take in Arrow record batches, and the Arrow IPC stream
// format to move them over a wire.
//
// A kind that speaks Arrow implements Querier, Importer or both. A caller gets one from
// an open set by name:
//
//	q, err := adapters.As[arrow.Querier](set, "analytics")
//	r, err := q.QueryArrow(ctx, "SELECT * FROM orders WHERE total > ?", 10)
//	defer r.Release()
//	rows, err := arrow.WriteIPC(w, r) // w is a file, a socket or an http.ResponseWriter
//
// The package is pure Go and needs no cgo and no build tag. It lives apart from
// src/adapters so a program that uses no Arrow does not link arrow-go. DuckDB is the kind
// that implements both interfaces today; its methods need -tags=duckdb_arrow and return an
// error that says so without it.
package arrow

import (
	"context"
	"errors"
	"io"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

// ContentType is the media type of an Arrow IPC stream, for an HTTP response that
// carries one.
const ContentType = "application/vnd.apache.arrow.stream"

// Querier runs a query and returns its result as Arrow record batches. The caller
// releases the reader; a kind may hold a connection until it does.
type Querier interface {
	QueryArrow(ctx context.Context, query string, args ...any) (array.RecordReader, error)
}

// Importer writes every batch of a reader into a table, creating the table from the
// reader's schema when it does not exist. It returns the number of rows written. The
// caller still owns the reader and releases it.
type Importer interface {
	ImportArrow(ctx context.Context, schema, table string, r array.RecordReader) (int64, error)
}

// WriteIPC writes every batch of r to w as one Arrow IPC stream and returns the number
// of rows written. It does not release r.
func WriteIPC(w io.Writer, r array.RecordReader) (rows int64, err error) {
	iw := ipc.NewWriter(w, ipc.WithSchema(r.Schema()))
	for r.Next() {
		rec := r.RecordBatch()
		if err := iw.Write(rec); err != nil {
			return rows, errors.Join(err, iw.Close())
		}
		rows += rec.NumRows()
	}
	return rows, errors.Join(r.Err(), iw.Close())
}

// ReadIPC reads an Arrow IPC stream. The schema is read at once, so a stream that does
// not start with one fails here. The caller releases the reader.
func ReadIPC(r io.Reader) (array.RecordReader, error) {
	return ipc.NewReader(r)
}
