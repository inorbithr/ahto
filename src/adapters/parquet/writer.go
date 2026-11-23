package parquet

import (
	"errors"
	"os"
	"path"

	pq "github.com/parquet-go/parquet-go"
)

// Writer streams rows of type T into one file of a store. Rows go to disk a row group
// at a time, so memory stays bounded however many rows are written. The file appears
// under its name only at Close; until then it is name+".tmp".
//
//	w, err := parquet.Create[Order](store, "orders/2026-11.parquet")
//	_, err = w.Write(batch...)
//	err = w.Close()
type Writer[T any] struct {
	root      *os.Root
	name, tmp string
	f         *os.File
	w         *pq.GenericWriter[T]
	rows      int64
	done      bool
}

// Option changes how a Writer writes its file.
type Option func(*[]pq.WriterOption)

// KeyValue adds key=value to the file's key/value metadata.
func KeyValue(key, value string) Option {
	return func(o *[]pq.WriterOption) { *o = append(*o, pq.KeyValueMetadata(key, value)) }
}

// RowsPerGroup overrides the store's max_rows_per_group for this file.
func RowsPerGroup(n int64) Option {
	return func(o *[]pq.WriterOption) { *o = append(*o, pq.MaxRowsPerRowGroup(n)) }
}

// Create starts the file name in the store, writing to name+".tmp" until Close. A name
// that leaves the store's directory is refused.
func Create[T any](s *Store, name string, opts ...Option) (*Writer[T], error) {
	if dir := path.Dir(name); dir != "." {
		if err := s.root.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
	}
	tmp := name + ".tmp"
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return nil, err
	}
	wo := []pq.WriterOption{
		pq.Compression(codecs[s.settings.Compression]),
		pq.MaxRowsPerRowGroup(s.settings.MaxRowsPerGroup),
	}
	for _, o := range opts {
		o(&wo)
	}
	return &Writer[T]{root: s.root, name: name, tmp: tmp, f: f, w: pq.NewGenericWriter[T](f, wo...)}, nil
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

// Rows is the number of rows written so far.
func (w *Writer[T]) Rows() int64 { return w.rows }

// Name is the name the file gets at Close.
func (w *Writer[T]) Name() string { return w.name }

// Close writes the footer, syncs the file and renames it to its name. On an error the
// temporary file is removed.
func (w *Writer[T]) Close() (err error) {
	if w.done {
		return errors.New("parquet: writer already closed")
	}
	w.done = true
	defer func() {
		if err != nil {
			_ = w.f.Close()
			_ = w.root.Remove(w.tmp)
		}
	}()
	if err = w.w.Close(); err != nil {
		return err
	}
	if err = w.f.Sync(); err != nil {
		return err
	}
	if err = w.f.Close(); err != nil {
		return err
	}
	return w.root.Rename(w.tmp, w.name)
}

// Abort drops the file: the temporary file is closed and removed, and nothing appears
// under the name. Abort after Close does nothing.
func (w *Writer[T]) Abort() error {
	if w.done {
		return nil
	}
	w.done = true
	cerr := w.f.Close()
	if err := w.root.Remove(w.tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return cerr
}
