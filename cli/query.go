package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/source"
)

// QueryCommand returns the "query" command group (atlas/rfc/0004, Query engine).
func QueryCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "query",
		Usage:    "run SQL over the lake and list its tables",
		Category: "Ask the lake",
		Commands: []*ucli.Command{
			{
				Name: "sql", Usage: "run SQL over a view per lake table", ArgsUsage: "<SQL>",
				Description: "Reads the lake files on this machine. With --gateway or --remote the statement goes to a running gateway instead, under the caller's own rights, and sees the views it serves, such as the run views.",
				Flags:       gatewayQueryFlags(), Action: querySQL,
			},
			{
				Name: "file", Usage: "run every statement of a SQL file and print the last result", ArgsUsage: "<file.sql>",
				Description: "With --gateway or --remote the gateway takes one SELECT or WITH statement.",
				Flags:       gatewayQueryFlags(), Action: queryFile,
			},
			{
				Name: "explain", Usage: "run SQL and print DuckDB's profile of it", Description: "The same as EXPLAIN ANALYZE.", ArgsUsage: "<SQL>",
				Flags: []ucli.Flag{outputFlag()}, Action: queryExplain,
			},
			{
				Name: "schema", Usage: "list the columns of every table, or of one", Description: "With their types and what each means.", ArgsUsage: "[table]",
				Flags: []ucli.Flag{outputFlag()}, Action: querySchema,
			},
			{
				Name: "export", Usage: "write the result of SQL to a JSON, CSV, Parquet or Arrow file", Description: "JSON, CSV and Parquet go through DuckDB's COPY; Arrow is an IPC stream file.", ArgsUsage: "<SQL>",
				Flags: []ucli.Flag{
					&ucli.StringFlag{Name: "format", Value: duckdb.FormatParquet, Usage: strings.Join(query.ExportFormats, ", ")},
					&ucli.StringFlag{Name: "out", Required: true, Usage: "the file to write; an existing file is replaced"},
					&ucli.StringFlag{Name: "compression", Usage: "parquet only: " + strings.Join(adapters.ParquetCodecs, ", ") + "; default lake.parquet.compression"},
				},
				Action: queryExport,
			},
			{
				Name: "tables", Usage: "list every table with its files, rows and bytes", Description: "The counts come from the manifest.",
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

// gatewayQueryFlags are the flags of a query that can go to a gateway: the output format
// and the ones that choose the gateway and its limits.
func gatewayQueryFlags() []ucli.Flag {
	return []ucli.Flag{
		outputFlag(),
		gatewayFlag("host:port of a running gateway to send the SQL to instead of reading the lake"),
		&ucli.BoolFlag{Name: "remote", Usage: "send the SQL to the gateway at protocol.listen instead of reading the lake"},
		&ucli.IntFlag{Name: "limit", Usage: "gateway only: the most rows in the answer (the gateway's default is 1000, at most 100000)"},
		&ucli.DurationFlag{Name: "timeout", Usage: "gateway only: how long the query may run (the gateway's default is 10s, at most 60s)"},
	}
}

// viaGatewayQuery reports whether the statement goes to a gateway (--gateway or
// --remote); the flags that only a gateway takes are refused for a local read.
func viaGatewayQuery(cmd *ucli.Command) (bool, error) {
	if cmd.IsSet("limit") && cmd.Int("limit") < 0 {
		return false, errors.New("--limit must not be negative")
	}
	if cmd.IsSet("timeout") && cmd.Duration("timeout") < 0 {
		return false, errors.New("--timeout must not be negative")
	}
	if gatewayDialed(cmd) || cmd.Bool("remote") {
		return true, nil
	}
	if cmd.IsSet("limit") || cmd.IsSet("timeout") {
		return false, errors.New("--limit and --timeout apply to a gateway: add --gateway or --remote")
	}
	return false, nil
}

// gatewayRow turns the JSON values of a gateway row into the Go values a local read
// scans, by the column types: a whole number of an integer column is an integer, a
// DOUBLE stays a float. A gateway that sends no types gets the guess a whole number
// below 1e15 was an integer.
func gatewayRow(row []any, types []string) []any {
	for i, v := range row {
		switch x := v.(type) {
		case float64:
			if len(types) == len(row) {
				if integerType(types[i]) {
					row[i] = int64(x)
				}
			} else if x == math.Trunc(x) && math.Abs(x) < 1e15 {
				row[i] = int64(x)
			}
		case string:
			// An integer beyond 2^53 arrives as a decimal string.
			if len(types) == len(row) && integerType(types[i]) {
				if n, err := strconv.ParseInt(x, 10, 64); err == nil {
					row[i] = n
				} else if u, err := strconv.ParseUint(x, 10, 64); err == nil {
					row[i] = u
				}
			}
		}
	}
	return row
}

// integerType reports whether a DuckDB type name is one of the integer types. HUGEINT is the
// type of a sum of integers; a value of it beyond 64 bits stays the text it came as.
func integerType(t string) bool {
	switch t {
	case "TINYINT", "SMALLINT", "INTEGER", "BIGINT", "UTINYINT", "USMALLINT", "UINTEGER", "UBIGINT", "HUGEINT", "UHUGEINT":
		return true
	}
	return false
}

// withEngine opens every lake for reading (readLakes) and one query engine over them for
// fn.
func withEngine(ctx context.Context, fn func([]*lake.Lake, *query.Engine) error) error {
	ls, err := readLakes(ctx)
	if err != nil {
		return err
	}
	defer closeLakes(ls)
	e, err := query.OpenLakes(ctx, ls)
	if err != nil {
		return err
	}
	defer func() { _ = e.Close() }()
	return fn(ls, e)
}

// runSQL runs q on the lake, or on a gateway when --gateway or --remote says so, and
// prints its last result.
func runSQL(ctx context.Context, cmd *ucli.Command, q string) error {
	remote, err := viaGatewayQuery(cmd)
	if err != nil {
		return err
	}
	if remote {
		return withGateway(ctx, cmd, sourcev1.NewSourceServiceClient, func(ctx context.Context, c sourcev1.SourceServiceClient) error {
			req := &sourcev1.RunQueryRequest{Sql: q, Limit: int32(min(cmd.Int("limit"), math.MaxInt32))} //nolint:gosec // clamped
			if d := cmd.Duration("timeout"); d > 0 {
				req.Timeout = durationpb.New(d)
			}
			resp, err := c.RunQuery(ctx, req)
			if err != nil {
				return err
			}
			rows := make([][]any, len(resp.GetRows()))
			for i, r := range resp.GetRows() {
				rows[i] = gatewayRow(r.AsSlice(), resp.GetTypes())
			}
			if resp.GetTruncated() {
				_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "the gateway cut the answer at %d rows; raise --limit\n", len(rows))
			}
			return printResult(cmd, query.Result{Columns: resp.GetColumns(), Types: resp.GetTypes(), Rows: rows})
		})
	}
	return withEngine(ctx, func(_ []*lake.Lake, e *query.Engine) error {
		endSQL := perf.Span(ctx, "sql")
		res, err := e.SQL(ctx, q)
		endSQL()
		if err != nil {
			return err
		}
		defer perf.Span(ctx, "print")()
		return printResult(cmd, res)
	})
}

// printResult prints the columns and rows of a query, as text, JSON, JSON lines or CSV.
func printResult(cmd *ucli.Command, res query.Result) error {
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
			t.Cells = append(t.Cells, records.Cell(v))
		}
		t.Rows = append(t.Rows, t.Cells[at:len(t.Cells):len(t.Cells)])
	}
	return printRecords(cmd, nil, nil, t)
}

func queryExplain(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New(`query explain needs one SQL statement, quoted`)
	}
	return withEngine(ctx, func(_ []*lake.Lake, e *query.Engine) error {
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

func querySchema(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() > 1 {
		return errors.New("query schema takes at most one table")
	}
	// The lake's own tables are the code's, so with no lake the schema still answers with
	// them (before #870 it needed none); the derived tables come with a lake.
	ls, err := readLakes(ctx)
	if errors.Is(err, lake.ErrNoLake) {
		return printSchema(ctx, cmd, nil, nil, nil)
	}
	if err != nil {
		return err
	}
	closeLakes(ls)
	return withEngine(ctx, func(_ []*lake.Lake, e *query.Engine) error {
		cfg, _ := config.FromContext[Settings](ctx)
		lakeDir := cmp.Or(cfg.Lake.Dir, lake.DefaultDir())
		return printSchema(ctx, cmd, e, e.Derived(), function.ColumnDocsDir(function.Dir(lakeDir)))
	})
}

// printSchema prints the columns of the tables of lake.TableNames(derived), or of the one
// table named, as the workbench's GetSchema lists them (source.WalkTables). e is nil with
// no lake. docs are the functions' column descriptions (function.ColumnDocsDir).
func printSchema(ctx context.Context, cmd *ucli.Command, e *query.Engine, derived []string, docs map[string]map[string]string) error {
	names := lake.TableNames(derived)
	if one := cmd.Args().First(); one != "" {
		if !slices.Contains(names, one) {
			return fmt.Errorf("no table %q; the tables are %s", one, strings.Join(names, ", "))
		}
		names = []string{one}
	}
	tables, err := source.WalkTables(ctx, names, func(ctx context.Context, n string) (lake.TableSchema, error) {
		var cols []lake.Column
		var err error
		if _, ok := lake.Rows[n]; ok {
			cols, err = lake.Columns(n)
		} else {
			cols, err = e.DerivedColumns(ctx, n, docs[n])
		}
		return lake.TableSchema{Name: n, Columns: cols}, err
	})
	if err != nil {
		return err
	}
	out := []columnDoc{}
	t := table{Header: []string{"TABLE", "COLUMN", "TYPE", "DESCRIPTION"}}
	for _, ts := range tables {
		for _, c := range ts.Columns {
			out = append(out, columnDoc{Table: ts.Name, Column: c.Name, Type: c.Type, Description: c.Doc})
			t.Rows = append(t.Rows, []string{ts.Name, c.Name, c.Type, c.Doc})
		}
	}
	return printRecords(cmd, out, nil, t)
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
	return withEngine(ctx, func(ls []*lake.Lake, e *query.Engine) error {
		if format == duckdb.FormatParquet && codec == "" {
			codec = ls[0].Settings().Parquet.Compression
		}
		n, err := e.Export(ctx, cmd.Args().First(), out, format, codec)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.Root().Writer, "wrote %d rows to %s\n", n, out)
		return err
	})
}

func queryTables(ctx context.Context, cmd *ucli.Command) error {
	ls, err := readLakes(ctx)
	if err != nil {
		return err
	}
	defer closeLakes(ls)
	ms := make([]lake.Manifest, len(ls))
	for i, l := range ls {
		ms[i] = l.Current()
	}
	tables := query.Tables(ms...)
	t := table{Header: []string{"TABLE", "FILES", "ROWS", "BYTES"}}
	for _, tb := range tables {
		t.Rows = append(t.Rows, []string{tb.Name, fmt.Sprint(tb.Files), fmt.Sprint(tb.Rows), fmt.Sprint(tb.Bytes)})
	}
	return printRecords(cmd, tables, nil, t)
}
