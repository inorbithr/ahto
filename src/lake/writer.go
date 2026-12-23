package lake

import (
	"fmt"
	"iter"
	"strconv"

	"github.com/inorbithr/ahto/src/adapters/parquet"
)

// TableWriter writes one table of a run. A file is created on the first row, so a run
// that writes no rows of a table stages no file for it, and the writer rolls to a new
// file once one has lake.parquet.max_file_rows rows.
type TableWriter[T any] struct {
	lake  *Lake
	run   *Run
	table string
	opts  []parquet.Option
	w     *parquet.Writer[T]
	done  bool
}

// NewTableWriter returns a writer of table for run r. opts go to every file it creates,
// after the table's own metadata.
func NewTableWriter[T any](l *Lake, r *Run, table string, opts ...parquet.Option) *TableWriter[T] {
	return &TableWriter[T]{lake: l, run: r, table: table, opts: opts}
}

// Write appends rows, splitting them across files at lake.parquet.max_file_rows.
func (t *TableWriter[T]) Write(rows ...T) (int, error) {
	limit := t.lake.Settings().Parquet.MaxFileRows
	n := 0
	for len(rows) > 0 {
		if err := t.roll(limit); err != nil {
			return n, err
		}
		k := len(rows)
		if limit > 0 {
			k = int(min(int64(k), limit-t.w.Rows()))
		}
		m, err := t.w.Write(rows[:k]...)
		n += m
		if err != nil {
			return n, err
		}
		rows = rows[k:]
	}
	return n, nil
}

// WriteGroup appends rows that must stay together in one file and in this order, such as
// the syntax nodes of one blob. A full file rolls before the group, never inside it, so a
// file may pass max_file_rows by less than one group.
func (t *TableWriter[T]) WriteGroup(rows ...T) error {
	return t.WriteGroupSeq(func(yield func([]T) bool) { yield(rows) })
}

// WriteGroupSeq is WriteGroup for a group given in chunks, so the caller can make it in
// one small buffer it reuses: each chunk is copied before the next is asked for.
func (t *TableWriter[T]) WriteGroupSeq(chunks iter.Seq[[]T]) error {
	rolled := false
	for rows := range chunks {
		if len(rows) == 0 {
			continue
		}
		if !rolled {
			if err := t.roll(t.lake.Settings().Parquet.MaxFileRows); err != nil {
				return err
			}
			rolled = true
		}
		if _, err := t.w.Write(rows...); err != nil {
			return err
		}
	}
	return nil
}

// roll closes a file that has limit rows and opens a new one when none is open.
func (t *TableWriter[T]) roll(limit int64) error {
	if t.w != nil && limit > 0 && t.w.Rows() >= limit {
		if err := t.w.Close(); err != nil {
			return fmt.Errorf("lake: %s: %w", t.table, err)
		}
		t.w = nil
	}
	if t.w != nil {
		return nil
	}
	name, err := t.run.Table(t.table)
	if err != nil {
		return err
	}
	t.w, err = parquet.Create[T](t.lake.Store(), name, append([]parquet.Option{
		parquet.RowsPerGroup(t.lake.Settings().Parquet.RowGroup(t.table)),
		parquet.KeyValue("ahto.table", t.table),
		parquet.KeyValue("ahto.schema_version", strconv.Itoa(SchemaVersion)),
		parquet.KeyValue("ahto.run_id", t.run.ID())}, t.opts...)...)
	if err != nil {
		return fmt.Errorf("lake: %s: %w", t.table, err)
	}
	return nil
}

// Empty is whether no row was written: a file is opened with its first row.
func (t *TableWriter[T]) Empty() bool { return t.w == nil }

// Close finishes the open file, if any.
func (t *TableWriter[T]) Close() error {
	if t.w == nil || t.done {
		return nil
	}
	t.done = true
	return t.w.Close()
}

// Abort drops the open file, if any.
func (t *TableWriter[T]) Abort() {
	if t.w != nil {
		_ = t.w.Abort()
	}
}
