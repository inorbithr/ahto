package parquet

import (
	"errors"
	"path"

	pq "github.com/parquet-go/parquet-go"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// Writer streams rows of type T into one file of a store. Rows go to disk a row group
// at a time, so memory stays bounded however many rows are written. The file appears
// under its name only at Close; until then it has a temporary name.
//
//	w, err := parquet.Create[Order](store, "orders/2026-11.parquet")
//	_, err = w.Write(batch...)
//	err = w.Close()
type Writer[T any] struct {
	name string
	f    *atomicfile.File
	w    *pq.GenericWriter[T]
	rows int64
	done bool
}

// Option changes how a Writer writes its file.
type Option func(*[]pq.WriterOption)

// KeyValue adds key=value to the file's key/value metadata.
func KeyValue(key, value string) Option {
	return func(o *[]pq.WriterOption) { *o = append(*o, pq.KeyValueMetadata(key, value)) }
}

// Schema writes the file with schema s, for rows that are not structs, such as
// map[string]any rows of a table whose columns are known only at run time.
func Schema(s *pq.Schema) Option {
	return func(o *[]pq.WriterOption) { *o = append(*o, s) }
}

// RowsPerGroup overrides the store's max_rows_per_group for this file.
func RowsPerGroup(n int64) Option {
	return func(o *[]pq.WriterOption) { *o = append(*o, pq.MaxRowsPerRowGroup(n)) }
}

// NoBounds writes no smallest and largest value of the columns, which stand in the footer in full and not compressed: for
// columns that can hold a large text.
func NoBounds(columns ...string) Option {
	return func(o *[]pq.WriterOption) {
		for _, c := range columns {
			*o = append(*o, pq.SkipPageBounds(c))
		}
	}
}

// Create starts the file name in the store, writing to a temporary name until Close. A name
// that leaves the store's directory is refused.
func Create[T any](s *Store, name string, opts ...Option) (*Writer[T], error) {
	if dir := path.Dir(name); dir != "." {
		if err := s.root.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
	}
	f, err := atomicfile.CreateShared(s.root, name)
	if err != nil {
		return nil, err
	}
	wo := []pq.WriterOption{
		pq.Compression(codecs[s.settings.Compression]),
		pq.MaxRowsPerRowGroup(s.settings.MaxRowsPerGroup),
		// A page header holds its smallest and its largest value twice, in full and not compressed. DuckDB prunes by the
		// bounds of a row group only.
		pq.DataPageStatistics(false),
	}
	for _, o := range opts {
		o(&wo)
	}
	return &Writer[T]{name: name, f: f, w: pq.NewGenericWriter[T](f, wo...)}, nil
}

// Write appends rows. A full row group is flushed to the file as it fills.
func (w *Writer[T]) Write(rows ...T) (int, error) {
	if w.done {
		return 0, errors.New("parquet: write to a closed writer")
	}
	n, err := w.w.Write(rows)
	w.rows += int64(n)
	return n, err
}

// Flush ends the row group in work: its rows go to the file.
func (w *Writer[T]) Flush() error { return w.w.Flush() }

// Rows is the number of rows written so far.
func (w *Writer[T]) Rows() int64 { return w.rows }

// Name is the name the file gets at Close.
func (w *Writer[T]) Name() string { return w.name }

// Close writes the footer and commits the file through atomicfile.File: synced,
// renamed to its name, the directory synced. On an error the temporary file is removed.
func (w *Writer[T]) Close() error {
	if w.done {
		return errors.New("parquet: writer already closed")
	}
	w.done = true
	if err := w.w.Close(); err != nil {
		_ = w.f.Abort()
		return err
	}
	return w.f.Commit()
}

// Abort drops the file: the temporary file is closed and removed, and nothing appears
// under the name. Abort after Close does nothing.
func (w *Writer[T]) Abort() error {
	if w.done {
		return nil
	}
	w.done = true
	return w.f.Abort()
}
