// Package records prints records as an aligned text table, csv, json or jsonl, the
// output formats of every ahto command (atlas/rfc/0004, Output). It imports only the
// standard library, so the small `ahto` front binary prints `files` with the same code
// as the engine (atlas/studies/0008).
package records

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"time"
	"unicode/utf8"
)

// Formats are the output formats, the first the default.
var Formats = []string{"text", "json", "jsonl", "csv"}

// Table is records as a header and rows of cells, for text and csv.
type Table struct {
	Header []string
	Rows   [][]string
	Cells  []string // the rows' backing array when built with Add
	// HeaderStyle, when set, wraps each header cell after the columns are padded, so a
	// terminal can show the header dim without the escape codes changing the alignment.
	// nil prints the header as it is.
	HeaderStyle func(string) string
}

// NewTable returns a table for about n rows of header's columns, whose rows Add puts in
// one backing array instead of one slice per row.
func NewTable(n int, header ...string) Table {
	return Table{Header: header, Rows: make([][]string, 0, n), Cells: make([]string, 0, n*len(header))}
}

// Add appends one row, copying cells into the table's backing array.
func (t *Table) Add(cells ...string) {
	at := len(t.Cells)
	t.Cells = append(t.Cells, cells...)
	t.Rows = append(t.Rows, t.Cells[at:len(t.Cells):len(t.Cells)])
}

// WriteTable writes t aligned in columns, as text/tabwriter does with a padding of two
// spaces: every cell but the last of a row is padded to its column's widest cell, counted
// in runes. It writes through one buffer, so a table is a few writes, not one per cell.
func WriteTable(w io.Writer, t Table) error {
	var widths []int
	measure := func(row []string) {
		for i, c := range row[:max(len(row)-1, 0)] {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	measure(t.Header)
	for _, row := range t.Rows {
		measure(row)
	}
	bw := bufio.NewWriterSize(w, 64<<10)
	write := func(row []string) {
		for i, c := range row {
			_, _ = bw.WriteString(c)
			if i < len(row)-1 {
				for n := widths[i] + 2 - utf8.RuneCountInString(c); n > 0; n-- {
					_ = bw.WriteByte(' ')
				}
			}
		}
		_ = bw.WriteByte('\n')
	}
	if t.HeaderStyle == nil {
		write(t.Header)
	} else { // a terminal's header: styled cells, padded by their plain width
		for i, c := range t.Header {
			_, _ = bw.WriteString(t.HeaderStyle(c))
			if i < len(t.Header)-1 {
				for n := widths[i] + 2 - utf8.RuneCountInString(c); n > 0; n-- {
					_ = bw.WriteByte(' ')
				}
			}
		}
		_ = bw.WriteByte('\n')
	}
	for _, row := range t.Rows {
		write(row)
	}
	return bw.Flush()
}

// Write prints records in format: text and csv from t, json as doc (records when doc is
// nil), jsonl one element of records (a slice) per line.
func Write(w io.Writer, format string, records any, doc any, t Table) error {
	switch format {
	case "json":
		if doc == nil {
			doc = records
		}
		out, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		_, err = w.Write(append(out, '\n'))
		return err
	case "jsonl":
		bw := bufio.NewWriterSize(w, 64<<10)
		enc := json.NewEncoder(bw)
		v := reflect.ValueOf(records)
		for i := range v.Len() {
			if err := enc.Encode(v.Index(i).Interface()); err != nil {
				return err
			}
		}
		return bw.Flush()
	case "csv":
		cw := csv.NewWriter(w) // buffered
		_ = cw.Write(t.Header)
		_ = cw.WriteAll(t.Rows)
		return cw.Error()
	default:
		return WriteTable(w, t)
	}
}

// Text reports whether format is built from a table (text and csv); json and jsonl are
// built from records.
func Text(format string) bool { return format != "json" && format != "jsonl" }

// Dash is s, or "-" when s is empty: an empty cell of a text table.
func Dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Cell is a query value as text, the one formatter of `ahto query` in the full and the
// light build: NULL for nil, bytes as a quoted string, times in UTC as RFC 3339.
func Cell(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case string:
		return x
	case []byte:
		return strconv.Quote(string(x))
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case bool:
		return strconv.FormatBool(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	return fmt.Sprint(v)
}
