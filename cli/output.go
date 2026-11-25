package cli

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"unicode/utf8"

	ucli "github.com/urfave/cli/v3"
)

// Output formats of a command that prints records (atlas/rfc/0004, Output).
var outputFormats = []string{"text", "json", "jsonl", "csv"}

// outputFlag is -o, --output on every command that prints records.
func outputFlag() ucli.Flag {
	return &ucli.StringFlag{
		Name: "output", Aliases: []string{"o"}, Value: "text",
		Usage: "text, json, jsonl or csv",
		Validator: func(s string) error {
			if !slices.Contains(outputFormats, s) {
				return fmt.Errorf("--output %q is not one of %v", s, outputFormats)
			}
			return nil
		},
	}
}

// table is records as a header and rows of cells, for text and csv.
type table struct {
	header []string
	rows   [][]string
	cells  []string // the rows' backing array when built with add
}

// newTable returns a table for about n rows of header's columns, whose rows add puts in
// one backing array instead of one slice per row.
func newTable(n int, header ...string) table {
	return table{header: header, rows: make([][]string, 0, n), cells: make([]string, 0, n*len(header))}
}

// add appends one row, copying cells into the table's backing array.
func (t *table) add(cells ...string) {
	at := len(t.cells)
	t.cells = append(t.cells, cells...)
	t.rows = append(t.rows, t.cells[at:len(t.cells):len(t.cells)])
}

// writeTable writes t aligned in columns, as text/tabwriter does with a padding of two
// spaces: every cell but the last of a row is padded to its column's widest cell, counted
// in runes. It writes through one buffer, so a table is a few writes, not one per cell.
func writeTable(w io.Writer, t table) error {
	var widths []int
	measure := func(row []string) {
		for i, c := range row[:max(len(row)-1, 0)] {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	measure(t.header)
	for _, row := range t.rows {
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
	write(t.header)
	for _, row := range t.rows {
		write(row)
	}
	return bw.Flush()
}

// printRecords prints records in the format of the command's --output flag: text and
// csv from t, json as doc (records when doc is nil), jsonl one element of records per
// line. Output goes through one buffer.
func printRecords(cmd *ucli.Command, records any, doc any, t table) error {
	return writeRecords(cmd.Root().Writer, cmd.String("output"), records, doc, t)
}

func writeRecords(w io.Writer, format string, records any, doc any, t table) error {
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
		_ = cw.Write(t.header)
		_ = cw.WriteAll(t.rows)
		return cw.Error()
	default:
		return writeTable(w, t)
	}
}

// textOutput reports whether the command prints text or csv, the formats built from a
// table; json and jsonl are built from records.
func textOutput(cmd *ucli.Command) bool {
	o := cmd.String("output")
	return o != "json" && o != "jsonl"
}
