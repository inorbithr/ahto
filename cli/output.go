package cli

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"text/tabwriter"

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
}

// writeTable writes t aligned in columns.
func writeTable(w io.Writer, t table) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, row := range append([][]string{t.header}, t.rows...) {
		for i, c := range row {
			if i > 0 {
				_, _ = io.WriteString(tw, "\t")
			}
			_, _ = io.WriteString(tw, c)
		}
		_, _ = io.WriteString(tw, "\n")
	}
	return tw.Flush()
}

// printRecords prints records in the format of the command's --output flag: text and
// csv from t, json as doc (records when doc is nil), jsonl one element of records per
// line.
func printRecords(cmd *ucli.Command, records any, doc any, t table) error {
	w := cmd.Root().Writer
	switch cmd.String("output") {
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
		enc := json.NewEncoder(w)
		v := reflect.ValueOf(records)
		for i := range v.Len() {
			if err := enc.Encode(v.Index(i).Interface()); err != nil {
				return err
			}
		}
		return nil
	case "csv":
		cw := csv.NewWriter(w)
		_ = cw.Write(t.header)
		_ = cw.WriteAll(t.rows)
		return cw.Error()
	default:
		return writeTable(w, t)
	}
}
