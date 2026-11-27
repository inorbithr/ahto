package cli

import (
	"fmt"
	"io"
	"slices"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/records"
)

// outputFlag is -o, --output on every command that prints records (atlas/rfc/0004,
// Output).
func outputFlag() ucli.Flag {
	return &ucli.StringFlag{
		Name: "output", Aliases: []string{"o"}, Value: "text",
		Usage: "text, json, jsonl or csv",
		Validator: func(s string) error {
			if !slices.Contains(records.Formats, s) {
				return fmt.Errorf("--output %q is not one of %v", s, records.Formats)
			}
			return nil
		},
	}
}

// table is records as a header and rows of cells, for text and csv.
type table = records.Table

var newTable = records.NewTable

func writeTable(w io.Writer, t table) error { return records.WriteTable(w, t) }

// printRecords prints records in the format of the command's --output flag: text and
// csv from t, json as doc (records when doc is nil), jsonl one element of records per
// line. Output goes through one buffer.
func printRecords(cmd *ucli.Command, recs any, doc any, t table) error {
	return records.Write(cmd.Root().Writer, cmd.String("output"), recs, doc, t)
}

// textOutput reports whether the command prints text or csv, the formats built from a
// table; json and jsonl are built from records.
func textOutput(cmd *ucli.Command) bool { return records.Text(cmd.String("output")) }
