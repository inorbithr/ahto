package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/lake"
	"github.com/0x19/ahto/src/query"
)

// QueryCommand returns the "query" command group; Phase 1 has sql and tables
// (atlas/rfc/0004, Query engine).
func QueryCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "query",
		Usage: "SQL over the lake",
		Commands: []*ucli.Command{
			{
				Name: "sql", Usage: "run SQL over a view per lake table", ArgsUsage: "<SQL>",
				Flags: []ucli.Flag{outputFlag()}, Action: querySQL,
			},
			{
				Name: "tables", Usage: "each table with its file, row and byte counts from the manifest",
				Flags: []ucli.Flag{outputFlag()}, Action: queryTables,
			},
		},
	}
}

func querySQL(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New(`query sql needs one SQL statement, quoted, for example: ahto query sql "SELECT count(*) FROM commits"`)
	}
	l, err := openLake(ctx, lake.Read)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	e, err := query.Open(ctx, l)
	if err != nil {
		return err
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(ctx, cmd.Args().First())
	if err != nil {
		return err
	}
	t := table{header: res.Columns}
	records := make([]map[string]any, 0, len(res.Rows))
	for _, row := range res.Rows {
		cells := make([]string, len(row))
		rec := make(map[string]any, len(row))
		for i, v := range row {
			cells[i] = cell(v)
			rec[res.Columns[i]] = v
		}
		t.rows = append(t.rows, cells)
		records = append(records, rec)
	}
	return printRecords(cmd, records, nil, t)
}

// cell is a value as text: NULL for nil, bytes as a quoted string, times in RFC 3339.
func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return fmt.Sprintf("%q", x)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	}
	return fmt.Sprint(v)
}

func queryTables(ctx context.Context, cmd *ucli.Command) error {
	l, err := openLake(ctx, lake.Read)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	tables := query.Tables(l.Current())
	t := table{header: []string{"TABLE", "FILES", "ROWS", "BYTES"}}
	for _, tb := range tables {
		t.rows = append(t.rows, []string{tb.Name, fmt.Sprint(tb.Files), fmt.Sprint(tb.Rows), fmt.Sprint(tb.Bytes)})
	}
	return printRecords(cmd, tables, nil, t)
}
