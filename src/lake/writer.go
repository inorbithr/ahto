package lake

import (
	"fmt"
	"iter"
	"strconv"
	"sync/atomic"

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
	group int64        // the rows of a full row group
	rows  int64        // of the row group in work
	text  int64        // that these rows hold
	large int64        // the most text of one of them
	kept  int64        // the first and the last texts of the finished groups, held until the file is closed
	held  atomic.Int64 // text and kept, for Text
	ended bool         // the text of a row group ended it, so the file ends too
	wrote bool
}

// mostGroupText is how many bytes of text a row group holds before it is written out. The writer keeps each group in memory,
// a different text more than once, until it is full. The groups of linux, node, go, ahto, kubernetes and elasticsearch have
// 18.4 MB at most (2026-12-31), so this ends none of them.
var mostGroupText int64 = 24 << 20

// textColumns are the columns of a table that can hold a text as large as a file, a message or a name in one. Their files are in
// the order of the blobs, so the bounds of a name would skip next to nothing.
var textColumns = map[string][]string{
	TableParseStatus:  {"error"},
	TableSymbols:      {"name", "container", "signature", "doc"},
	TableImports:      {"path", "alias", "name"},
	TableSymbolRefs:   {"name", "qualifier", "import_path"},
	TableCalls:        {"callee", "qualifier", "import_path", "receiver_type"},
	TableComments:     {"text", "text_raw"},
	TableSyntaxNodes:  {"name", "name_raw"},
	TableCommits:      {"message", "message_raw", "author_raw", "committer_raw", "extra_headers"},
	TableTags:         {"message", "message_raw", "name_raw", "tagger_raw"},
	TableRefs:         {"name_raw"},
	TableTreeEntries:  {"name_raw"},
	TableBlobContents: {"text"},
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
		m, err := t.write(rows[:k])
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
		if _, err := t.write(rows); err != nil {
			return err
		}
	}
	return nil
}

// write appends rows to the open file, and ends the row group once it holds mostGroupText.
func (t *TableWriter[T]) write(rows []T) (int, error) {
	n, err := t.w.Write(rows...)
	if err != nil || n == 0 {
		return n, err
	}
	t.wrote = true
	if _, ok := any(&rows[0]).(interface{ textBytes() int }); !ok {
		return n, nil
	}
	if t.rows += int64(n); t.group > 0 && t.rows >= t.group {
		t.rows %= t.group // the writer ended the group by its rows
		t.finished()
	}
	for i := range rows[:n] {
		m := int64(any(&rows[i]).(interface{ textBytes() int }).textBytes())
		t.text, t.large = t.text+m, max(t.large, m)
	}
	if t.text >= mostGroupText {
		t.rows, t.ended = 0, true
		t.finished()
		err = t.w.Flush()
	}
	t.held.Store(t.text + t.kept)
	return n, err
}

// finished counts the row group in work as done: of its texts the first and the last stay until the file is closed.
func (t *TableWriter[T]) finished() { t.kept, t.text, t.large = t.kept+2*t.large, 0, 0 }

// Text is about how many bytes of text the open file holds in memory. It may be asked while another goroutine writes.
func (t *TableWriter[T]) Text() int64 { return t.held.Load() }

// End closes the open file, if any; the next row opens a new one.
func (t *TableWriter[T]) End() error {
	if t.w == nil {
		return nil
	}
	w := t.w
	t.w = nil
	t.rows, t.text, t.large, t.kept, t.ended = 0, 0, 0, 0, false
	t.held.Store(0)
	if err := w.Close(); err != nil {
		return fmt.Errorf("lake: %s: %w", t.table, err)
	}
	return nil
}

// roll closes a file that has limit rows, or a row group that its text ended (the writer keeps the first and the last text of
// each column of a group until the file is closed), and opens a new one when none is open.
func (t *TableWriter[T]) roll(limit int64) error {
	if t.w != nil && (limit > 0 && t.w.Rows() >= limit || t.ended) {
		if err := t.End(); err != nil {
			return err
		}
	}
	if t.w != nil {
		return nil
	}
	t.group = t.lake.Settings().Parquet.RowGroup(t.table)
	name, err := t.run.Table(t.table)
	if err != nil {
		return err
	}
	t.w, err = parquet.Create[T](t.lake.Store(), name, append([]parquet.Option{
		parquet.RowsPerGroup(t.group),
		parquet.NoBounds(textColumns[t.table]...),
		parquet.KeyValue("ahto.table", t.table),
		parquet.KeyValue("ahto.schema_version", strconv.Itoa(SchemaVersion)),
		parquet.KeyValue("ahto.run_id", t.run.ID())}, t.opts...)...)
	if err != nil {
		return fmt.Errorf("lake: %s: %w", t.table, err)
	}
	return nil
}

// Empty is whether no row was written: a file is opened with its first row.
func (t *TableWriter[T]) Empty() bool { return !t.wrote }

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
