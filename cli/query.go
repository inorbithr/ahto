package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/adapters"
	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/lake"
	"github.com/0x19/ahto/src/perf"
	"github.com/0x19/ahto/src/query"
)

// QueryCommand returns the "query" command group (atlas/rfc/0004, Query engine).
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
				Name: "file", Usage: "run every statement of a SQL file and print the last result", ArgsUsage: "<file.sql>",
				Flags: []ucli.Flag{outputFlag()}, Action: queryFile,
			},
			{
				Name: "explain", Usage: "run SQL and print DuckDB's profile of it, as EXPLAIN ANALYZE", ArgsUsage: "<SQL>",
				Flags: []ucli.Flag{outputFlag()}, Action: queryExplain,
			},
			{
				Name: "schema", Usage: "the columns of each table, or of one, with their types and descriptions", ArgsUsage: "[table]",
				Flags: []ucli.Flag{outputFlag()}, Action: querySchema,
			},
			{
				Name: "export", Usage: "write the result of SQL to a JSON, CSV or Parquet file through DuckDB's COPY, or to an Arrow IPC stream file", ArgsUsage: "<SQL>",
				Flags: []ucli.Flag{
					&ucli.StringFlag{Name: "format", Value: duckdb.FormatParquet, Usage: strings.Join(query.ExportFormats, ", ")},
					&ucli.StringFlag{Name: "out", Required: true, Usage: "the file to write; an existing file is replaced"},
					&ucli.StringFlag{Name: "compression", Usage: "parquet only: " + strings.Join(adapters.ParquetCodecs, ", ") + "; default lake.parquet.compression"},
				},
				Action: queryExport,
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
	return runSQL(ctx, cmd, cmd.Args().First())
}

func queryFile(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New("query file needs one SQL file")
	}
	b, err := os.ReadFile(cmd.Args().First())
	if err != nil {
		return err
	}
	return runSQL(ctx, cmd, string(b))
}

// withEngine opens the lake for reading and a query engine over it for fn.
func withEngine(ctx context.Context, fn func(*lake.Lake, *query.Engine) error) error {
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
	return fn(l, e)
}

// runSQL runs q and prints its last result.
func runSQL(ctx context.Context, cmd *ucli.Command, q string) error {
	return withEngine(ctx, func(_ *lake.Lake, e *query.Engine) error {
		endSQL := perf.Span(ctx, "sql")
		res, err := e.SQL(ctx, q)
		endSQL()
		if err != nil {
			return err
		}
		defer perf.Span(ctx, "print")()
		if !textOutput(cmd) {
			records := make([]map[string]any, len(res.Rows))
			for r, row := range res.Rows {
				rec := make(map[string]any, len(row))
				for i, v := range row {
					rec[res.Columns[i]] = v
				}
				records[r] = rec
			}
			return printRecords(cmd, records, nil, table{})
		}
		t := newTable(len(res.Rows), res.Columns...)
		for _, row := range res.Rows {
			at := len(t.Cells)
			for _, v := range row {
				t.Cells = append(t.Cells, cell(v))
			}
			t.Rows = append(t.Rows, t.Cells[at:len(t.Cells):len(t.Cells)])
		}
		return printRecords(cmd, nil, nil, t)
	})
}

func queryExplain(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New(`query explain needs one SQL statement, quoted`)
	}
	return withEngine(ctx, func(_ *lake.Lake, e *query.Engine) error {
		ops, err := e.Explain(ctx, cmd.Args().First())
		if err != nil {
			return err
		}
		t := table{Header: []string{"OPERATOR", "ROWS", "SECONDS"}}
		for _, op := range ops {
			rows := "-"
			if op.Rows >= 0 {
				rows = fmt.Sprint(op.Rows)
			}
			t.Rows = append(t.Rows, []string{strings.Repeat("  ", op.Depth) + op.Name, rows, strconv.FormatFloat(op.Seconds, 'f', 6, 64)})
		}
		return printRecords(cmd, ops, nil, t)
	})
}

// columnDoc is a column as query schema prints it.
type columnDoc struct {
	Table       string `json:"table"`
	Column      string `json:"column"`
	Type        string `json:"type"`
	Description string `json:"description"`
}

func querySchema(_ context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() > 1 {
		return errors.New("query schema takes at most one table")
	}
	tables := lake.Tables
	if name := cmd.Args().First(); name != "" {
		if !slices.Contains(lake.Tables, name) {
			return fmt.Errorf("no table %q; the tables are %s", name, strings.Join(lake.Tables, ", "))
		}
		tables = []string{name}
	}
	docs := []columnDoc{}
	t := table{Header: []string{"TABLE", "COLUMN", "TYPE", "DESCRIPTION"}}
	for _, name := range tables {
		cols, err := lake.Columns(name)
		if err != nil {
			return err
		}
		for _, c := range cols {
			docs = append(docs, columnDoc{Table: name, Column: c.Name, Type: c.Type, Description: c.Doc})
			t.Rows = append(t.Rows, []string{name, c.Name, c.Type, c.Doc})
		}
	}
	return printRecords(cmd, docs, nil, t)
}

func queryExport(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New(`query export needs one SQL statement, quoted, for example: ahto query export --format csv --out commits.csv "SELECT * FROM commits"`)
	}
	format, codec := cmd.String("format"), cmd.String("compression")
	if format != duckdb.FormatParquet && codec != "" {
		return fmt.Errorf("--compression is for --format parquet, not %s", format)
	}
	out, err := filepath.Abs(cmd.String("out"))
	if err != nil {
		return err
	}
	return withEngine(ctx, func(l *lake.Lake, e *query.Engine) error {
		if format == duckdb.FormatParquet && codec == "" {
			codec = l.Settings().Parquet.Compression
		}
		n, err := e.Export(ctx, cmd.Args().First(), out, format, codec)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.Root().Writer, "wrote %d rows to %s\n", n, out)
		return err
	})
}

// cell is a value as text: NULL for nil, bytes as a quoted string, times in RFC 3339.
func cell(v any) string {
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

func queryTables(ctx context.Context, cmd *ucli.Command) error {
	l, err := openLake(ctx, lake.Read)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	tables := query.Tables(l.Current())
	t := table{Header: []string{"TABLE", "FILES", "ROWS", "BYTES"}}
	for _, tb := range tables {
		t.Rows = append(t.Rows, []string{tb.Name, fmt.Sprint(tb.Files), fmt.Sprint(tb.Rows), fmt.Sprint(tb.Bytes)})
	}
	return printRecords(cmd, tables, nil, t)
}
