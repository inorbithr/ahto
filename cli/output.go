package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/protocol/clientidem"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/ui"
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
	if n, _ := cmd.Root().Metadata[notesMeta].(*clientidem.Notes); n.WasReplayed() && cmd.String("output") == "json" {
		doc = markReplayed(recs, doc)
	}
	if r := fancyOut(cmd); r != nil {
		t.HeaderStyle = func(h string) string { return r.Paint(ui.Muted, h) }
	}
	return records.Write(cmd.Writer, cmd.String("output"), recs, doc, t)
}

// outOptions is how fancyOut detects a terminal: the defaults, and a test sets TTY and Env.
var outOptions ui.Options

// fancyOut is a renderer on the command's stdout when it prints text to a terminal that
// takes colour (a terminal, NO_COLOR empty, TERM not dumb: ui.Colors), and nil for a pipe, a
// file, json, jsonl, csv or a test buffer, which keep today's plain bytes.
func fancyOut(cmd *ucli.Command) *ui.Renderer {
	if cmd.String("output") != "text" {
		return nil
	}
	if r := ui.New(cmd.Writer, outOptions); r.Mode() == ui.Fancy {
		return r
	}
	return nil
}

// markReplayed is the json answer with "replayed": true as its first field, when the
// gateway answered a write again for its key (idempotency.go). An answer that is not a
// json object stays as it is; stderr says it was replayed.
func markReplayed(recs, doc any) any {
	if doc == nil {
		doc = recs
	}
	b, err := json.Marshal(doc)
	if err != nil || len(b) < 2 || b[0] != '{' {
		return doc
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(b, &fields) != nil {
		return doc
	}
	if _, has := fields["replayed"]; has {
		return doc // the answer has its own "replayed": a second one would be a duplicate key
	}
	if len(b) == 2 {
		return json.RawMessage(`{"replayed":true}`)
	}
	return json.RawMessage(`{"replayed":true,` + string(b[1:]))
}

// textOutput reports whether the command prints text or csv, the formats built from a
// table; json and jsonl are built from records.
func textOutput(cmd *ucli.Command) bool { return records.Text(cmd.String("output")) }
