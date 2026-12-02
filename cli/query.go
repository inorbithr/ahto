package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/query"
)

// QueryCommand returns the "query" command group (atlas/rfc/0004, Query engine).
func QueryCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "query",
		Usage:    "run SQL over the lake and list its tables",
		Category: "Query",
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
	if cmd.String("gateway") != "" || cmd.Bool("remote") {
		return true, nil
	}
	if cmd.IsSet("limit") || cmd.IsSet("timeout") {
		return false, errors.New("--limit and --timeout apply to a gateway: add --gateway or --remote")
	}
	return false, nil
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
			req := &sourcev1.RunQueryRequest{Sql: q, Limit: int32(min(max(cmd.Int("limit"), 0), math.MaxInt32))} //nolint:gosec // clamped
			if d := cmd.Duration("timeout"); d > 0 {
				req.Timeout = durationpb.New(d)
			}
			resp, err := c.RunQuery(ctx, req)
			if err != nil {
				return err
			}
			rows := make([][]any, len(resp.GetRows()))
			for i, r := range resp.GetRows() {
				rows[i] = r.AsSlice()
				for j, v := range rows[i] {
					// A JSON number is a float64; a whole one below 1e15 prints as the integer it
					// was. The answer has no column types, so a larger one stays a float.
					if f, ok := v.(float64); ok && f == math.Trunc(f) && math.Abs(f) < 1e15 {
						rows[i][j] = int64(f)
					}
				}
			}
			if resp.GetTruncated() {
				_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "the gateway cut the answer at %d rows; raise --limit\n", len(rows))
			}
			return printResult(cmd, query.Result{Columns: resp.GetColumns(), Rows: rows})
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
			t.Cells = append(t.Cells, cell(v))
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

func querySchema(_ context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() > 1 {
		return errors.New("query schema takes at most one table")
	}
	tables, err := lake.Schema(cmd.Args().First())
	if err != nil {
		return err
	}
	docs := []columnDoc{}
	t := table{Header: []string{"TABLE", "COLUMN", "TYPE", "DESCRIPTION"}}
	for _, ts := range tables {
		for _, c := range ts.Columns {
			docs = append(docs, columnDoc{Table: ts.Name, Column: c.Name, Type: c.Type, Description: c.Doc})
			t.Rows = append(t.Rows, []string{ts.Name, c.Name, c.Type, c.Doc})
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
