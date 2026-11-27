package cli

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/apache/arrow-go/v18/arrow/array"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/lake"
	functionv1 "github.com/inorbithr/ahto/src/pb/ahto/function/v1"
)

// textCellWidth is the widest cell `ahto function call` prints as text; json, jsonl and
// csv print every value whole.
const textCellWidth = 80

// FunctionCommand returns the "function" command: the built-in and wasm functions of
// the function service, listed and called in this process, with no gateway
// (atlas/rfc/0009, D).
func FunctionCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "function",
		Usage: "list and call functions: the built-ins over the lake and the wasm functions in the functions folder",
		Commands: []*ucli.Command{{
			Name:      "list",
			Usage:     "the functions, searched by words in the name, title, description and tags",
			ArgsUsage: "[words...]",
			Flags: []ucli.Flag{
				&ucli.StringFlag{Name: "category", Usage: "only this category, such as security or observability"},
				&ucli.StringFlag{Name: "kind", Usage: "only this kind: builtin or wasm"},
				&ucli.StringFlag{Name: "tag", Usage: "only functions with this tag"},
				outputFlag(),
			},
			Action: func(ctx context.Context, cmd *ucli.Command) error {
				return withFunctions(ctx, cmd, func(fns *function.Server) error {
					out, err := fns.List(ctx, &functionv1.ListRequest{
						Query: strings.Join(cmd.Args().Slice(), " "), Category: cmd.String("category"),
						Kind: cmd.String("kind"), Tag: cmd.String("tag"),
					})
					if err != nil {
						return err
					}
					t := table{Header: []string{"NAME", "KIND", "CATEGORY", "TITLE", "PARAMS"}}
					for _, f := range out.GetFunctions() {
						params := make([]string, 0, len(f.GetParams()))
						for _, p := range f.GetParams() {
							params = append(params, p.GetName())
						}
						t.Rows = append(t.Rows, []string{f.GetName(), f.GetKind(), f.GetCategory(), clip(f.GetTitle(), 60), strings.Join(params, ",")})
					}
					return printRecords(cmd, out.GetFunctions(), out, t)
				})
			},
		}, {
			Name:      "call",
			Usage:     "call a function and print its rows; a built-in streams every row",
			ArgsUsage: "<name> [key=value...]",
			Flags:     []ucli.Flag{repoFlag(), atFlag(), outputFlag()},
			Action: func(ctx context.Context, cmd *ucli.Command) error {
				name := cmd.Args().First()
				if name == "" {
					return fmt.Errorf("name the function: ahto function call <name> [key=value...]; `ahto function list` has them")
				}
				args := map[string]string{}
				for _, kv := range cmd.Args().Tail() {
					k, v, ok := strings.Cut(kv, "=")
					if !ok || k == "" {
						return fmt.Errorf("argument %q is not key=value", kv)
					}
					args[k] = v
				}
				repo, err := selectRepo(ctx, cmd)
				if err != nil {
					return err
				}
				return withFunctions(ctx, cmd, func(fns *function.Server) error {
					rr, err := callRows(ctx, fns, name, repo, cmd.String("at"), args)
					if err != nil {
						if st, ok := status.FromError(err); ok {
							return errors.New(st.Message())
						}
						return err
					}
					defer rr.Release()
					return printReader(cmd, rr)
				})
			},
		}},
	}
}

// selectRepo returns the id of --repo, or of the only repository the lake has, as
// openScope picks it. The lake is closed again before the function service opens it.
func selectRepo(ctx context.Context, cmd *ucli.Command) (string, error) {
	l, err := openLake(ctx, lake.Read)
	if err != nil {
		return "", err
	}
	defer func() { _ = l.Close() }()
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return "", err
	}
	row, err := c.Select(cmd.String("repo"), "--repo")
	if err != nil {
		return "", err
	}
	return row.RepoID, nil
}

// withFunctions opens the function service over the lake, as the gateway does, and
// loads the wasm functions of the functions folder.
func withFunctions(ctx context.Context, cmd *ucli.Command, fn func(*function.Server) error) error {
	cfg, _ := config.FromContext[Settings](ctx)
	_, fns, closeBack, err := backends(ctx, cmd, cfg)
	if err != nil {
		return err
	}
	defer closeBack()
	fns.AllowLocalFolders(true)
	fns.Start(ctx)
	return fn(fns)
}

// callRows runs a function and returns its rows as one reader: a built-in through
// Stream (every row), a wasm function through Call and its Arrow batch.
func callRows(ctx context.Context, fns *function.Server, name, repo, at string, args map[string]string) (array.RecordReader, error) {
	got, err := fns.Get(ctx, &functionv1.GetRequest{Name: name})
	if err != nil {
		return nil, err
	}
	if got.GetFunction().GetKind() == "builtin" {
		return fns.Stream(ctx, name, repo, at, args)
	}
	out, err := fns.Call(ctx, &functionv1.CallRequest{Name: name, Repository: repo, CommitOid: at, Args: args})
	if err != nil {
		return nil, err
	}
	if e := out.GetError(); e != nil {
		return nil, fmt.Errorf("%s: %s", name, e.GetMessage())
	}
	ipc, err := function.BatchToIPC(out.GetRows())
	if err != nil {
		return nil, err
	}
	return arrow.ReadIPC(bytes.NewReader(ipc))
}

// owned copies a string or bytes value out of a record's buffer, which the next batch
// frees; json keeps every row until the end.
func owned(v any) any {
	switch x := v.(type) {
	case string:
		return strings.Clone(x)
	case []byte:
		return bytes.Clone(x)
	}
	return v
}

// printReader prints every row of rr in the format of --output: text as aligned
// columns with long cells clipped, csv and jsonl one row at a time, json as one array.
func printReader(cmd *ucli.Command, rr array.RecordReader) error {
	w := cmd.Root().Writer
	fields := rr.Schema().Fields()
	header := make([]string, len(fields))
	for i, f := range fields {
		header[i] = f.Name
	}
	format := cmd.String("output")
	var (
		cw  *csv.Writer
		enc = json.NewEncoder(w)
		t   = table{Header: header}
		all = []map[string]any{}
	)
	if format == "csv" {
		cw = csv.NewWriter(w)
		_ = cw.Write(header)
	}
	for rr.Next() {
		rec := rr.RecordBatch()
		for i := range int(rec.NumRows()) {
			switch format {
			case "json", "jsonl":
				row := make(map[string]any, len(fields))
				for c, f := range fields {
					row[f.Name] = owned(rec.Column(c).GetOneForMarshal(i))
				}
				if format == "json" {
					all = append(all, row)
				} else if err := enc.Encode(row); err != nil {
					return err
				}
			default:
				row := make([]string, len(fields))
				for c := range fields {
					if col := rec.Column(c); !col.IsNull(i) {
						// ValueStr of a string points into the record's buffer, which the
						// next batch frees: text keeps rows until the end, so copy.
						row[c] = strings.Clone(col.ValueStr(i))
					}
					if format != "csv" {
						row[c] = clip(row[c], textCellWidth)
					}
				}
				if format == "csv" {
					_ = cw.Write(row)
				} else {
					t.Rows = append(t.Rows, row)
				}
			}
		}
	}
	if err := rr.Err(); err != nil {
		return err
	}
	switch format {
	case "csv":
		cw.Flush()
		return cw.Error()
	case "json":
		out, err := json.MarshalIndent(all, "", "  ")
		if err != nil {
			return err
		}
		_, err = w.Write(append(out, '\n'))
		return err
	case "jsonl":
		return nil
	default:
		return writeTable(w, t)
	}
}
