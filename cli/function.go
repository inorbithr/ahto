package cli

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	arrowgo "github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/status"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/protocol/clientidem"
	"github.com/inorbithr/ahto/src/source"
)

// textCellWidth is the widest cell `ahto function call` prints as text; json, jsonl and
// csv print every value whole.
const textCellWidth = 80

// FunctionCommand returns the "function" command: the built-in and wasm functions of
// the function service, listed and called in this process, with no gateway
// (atlas/rfc/0009, D).
func FunctionCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "function",
		Usage:       "list, call, test and start functions over the lake",
		Description: "The built-in functions, and the WebAssembly functions in the functions folder.",
		Category:    "Ask the lake",
		Commands: []*ucli.Command{{
			Name:        "list",
			Usage:       "list the functions, or search them",
			Description: "Words match the name, title, description and tags.",
			ArgsUsage:   "[words...]",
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
			Aliases:   []string{"run"},
			Usage:     "call a function and print its rows; a built-in streams every row",
			ArgsUsage: "<name> [key=value...]",
			Flags: []ucli.Flag{repoFlag(), atFlag(), outputFlag(),
				&ucli.StringSliceFlag{Name: "repos", Usage: "run a built-in at the head of each of these repositories (ids or names, comma separated or repeated) and print one table with a repository column first; not with --repo or --at"},
			},
			Action: func(ctx context.Context, cmd *ucli.Command) error {
				name := cmd.Args().First()
				if name == "" {
					return fmt.Errorf("name the function: ahto function call <name> [key=value...]; `ahto function list` has them")
				}
				args, err := keyValues(cmd.Args().Tail())
				if err != nil {
					return err
				}
				if repos := cmd.StringSlice("repos"); len(repos) > 0 {
					return openBackends(ctx, cmd, name, func(_ *source.Server, fns *function.Server) error {
						out, err := fns.Call(ctx, &functionv1.CallRequest{Name: name, Repository: cmd.String("repo"), CommitOid: cmd.String("at"), Repositories: repos, Args: args})
						if err != nil {
							return plain(err)
						}
						for _, l := range out.GetLogs() {
							_, _ = fmt.Fprintln(cmd.Root().ErrWriter, "log:", l)
						}
						rr, err := responseRows(name, out)
						if err != nil {
							return err
						}
						defer rr.Release()
						return printReader(cmd, rr)
					})
				}
				repo, err := selectRepo(ctx, cmd)
				if err != nil {
					return err
				}
				return openBackends(ctx, cmd, name, func(_ *source.Server, fns *function.Server) error {
					rr, err := callRows(ctx, fns, name, repo, cmd.String("at"), args)
					if err != nil {
						return plain(err)
					}
					defer rr.Release()
					return printReader(cmd, rr)
				})
			},
		}, {
			Name:        "test",
			Usage:       "compile a function, call it once and print what it gave",
			Description: "The function comes from a folder or from --module-url. It prints the rows and the logs, and keeps nothing: no function, no run, no cached output.",
			ArgsUsage:   "[folder] [key=value...]",
			Flags: []ucli.Flag{
				&ucli.StringFlag{Name: "rows", Usage: "a SQL query over the lake whose rows are the input, such as SELECT DISTINCT blob_oid FROM file_versions LIMIT 10"},
				&ucli.StringFlag{Name: "module-url", Usage: "download the module from this https URL instead of reading the folder"},
				&ucli.StringFlag{Name: "sha256", Usage: "with --module-url: the module's hex SHA-256, checked after the download"},
				&ucli.StringFlag{Name: "manifest", Usage: "with --module-url: the function.yaml to send (default: the folder's)"},
				repoFlag(), atFlag(), outputFlag(),
			},
			Action: func(ctx context.Context, cmd *ucli.Command) error {
				return testFunction(ctx, cmd)
			},
		}, {
			Name:        "new",
			Usage:       "start a new function in a folder",
			Description: "The folder gets go.mod, main.go, the logic and its test, and function.yaml. It builds without the ahto source.",
			ArgsUsage:   "<name> [folder]",
			Action: func(_ context.Context, cmd *ucli.Command) error {
				name := cmd.Args().First()
				if name == "" {
					return errors.New("name the function: ahto function new <name> [folder]")
				}
				dir := cmd.Args().Get(1)
				if dir == "" {
					dir = name
				}
				files, err := function.Scaffold(dir, name)
				if err != nil {
					return err
				}
				w := cmd.Root().Writer
				_, _ = fmt.Fprintf(w, "wrote %s: %s\n\nnext:\n", dir, strings.Join(files, ", "))
				_, _ = fmt.Fprintf(w, "  cd %s && go mod tidy && go test ./...\n", dir)
				_, _ = fmt.Fprintf(w, "  GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o %s.wasm .\n", name)
				// One repository's tree, not the whole lake: --repo is the repository
				// read_blob reads from (play retest, 2026-11-29).
				_, _ = fmt.Fprintf(w, "  ahto repo list   # pick a repository id\n")
				_, _ = fmt.Fprintf(w, "  ahto function test . --repo <id> --rows \"SELECT oid AS blob_oid FROM head_files('<id>') WHERE path LIKE '%%.go' LIMIT 10\"\n")
				return nil
			},
		}},
	}
}

// keyValues reads a function's arguments, each key=value.
func keyValues(kvs []string) (map[string]string, error) {
	args := map[string]string{}
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("argument %q is not key=value", kv)
		}
		args[k] = v
	}
	return args, nil
}

// plain is a service error as its message alone; nil stays nil.
func plain(err error) error {
	if err == nil {
		return nil
	}
	if st, ok := status.FromError(err); ok {
		if key, unknown := clientidem.OutcomeKey(err); unknown {
			return fmt.Errorf("%s. To be safe, run it again with --idempotency-key %s (if the gateway restarted, check the result first)", st.Message(), key)
		}
		return errors.New(st.Message())
	}
	return err
}

// testFunction is `ahto function test`: Test of the function service, as the gateway's
// function_test tool calls it.
func testFunction(ctx context.Context, cmd *ucli.Command) error {
	rest := cmd.Args().Slice()
	folder := "."
	if len(rest) > 0 && !strings.Contains(rest[0], "=") {
		folder, rest = rest[0], rest[1:]
	}
	args, err := keyValues(rest)
	if err != nil {
		return err
	}
	req := &functionv1.TestRequest{Args: args, CommitOid: cmd.String("at")}
	if u := cmd.String("module-url"); u != "" {
		mpath := cmd.String("manifest")
		if mpath == "" {
			mpath = filepath.Join(folder, function.ManifestFile)
		}
		manifest, err := os.ReadFile(mpath) //nolint:gosec // the manifest the person names
		if err != nil {
			return err
		}
		req.Source = &functionv1.TestRequest_Fetch{Fetch: &functionv1.Fetch{Manifest: manifest, ModuleUrl: u, ModuleSha256: cmd.String("sha256")}}
	} else {
		abs, err := filepath.Abs(folder)
		if err != nil {
			return err
		}
		req.Source = &functionv1.TestRequest_Folder{Folder: abs}
	}
	if cmd.String("repo") != "" || req.CommitOid != "" {
		if req.Repository, err = selectRepo(ctx, cmd); err != nil {
			return err
		}
	}
	return withBackends(ctx, cmd, func(src *source.Server, fns *function.Server) error {
		if q := cmd.String("rows"); q != "" {
			rr, err := src.FunctionSQL().QueryArrow(ctx, q)
			if err != nil {
				return plain(err)
			}
			var buf bytes.Buffer
			_, err = arrow.WriteIPC(&buf, rr)
			rr.Release()
			if err != nil {
				return err
			}
			req.Input = buf.Bytes()
		}
		out, err := fns.Test(ctx, req)
		if err != nil {
			return plain(err)
		}
		for _, l := range out.GetLogs() {
			_, _ = fmt.Fprintln(cmd.Root().ErrWriter, "log:", l)
		}
		run := out.GetRun()
		_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "%s %s: %d rows in, %d out, %d ms (not kept)\n",
			run.GetFunction(), run.GetStatus(), run.GetRowsIn(), run.GetRowsOut(), run.GetDurationMs())
		rr, err := responseRows(run.GetFunction(), out)
		if err != nil {
			return err
		}
		defer rr.Release()
		return printReader(cmd, rr)
	})
}

// selectRepo returns the id of --repo, or of the only repository the lake has, as
// openScope picks it. The lake is closed again before the function service opens it.
func selectRepo(ctx context.Context, cmd *ucli.Command) (string, error) {
	ls, err := readLakes(ctx)
	if err != nil {
		return "", err
	}
	defer closeLakes(ls)
	c, err := crawl.LoadCatalog(ls...)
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
	return withBackends(ctx, cmd, func(_ *source.Server, fns *function.Server) error { return fn(fns) })
}

// withBackends is withFunctions with the source service too.
func withBackends(ctx context.Context, cmd *ucli.Command, fn func(*source.Server, *function.Server) error) error {
	return openBackends(ctx, cmd, "", fn)
}

// openBackends opens both services and loads the functions folder, unless only is the
// name of a built-in: a built-in runs no module, so compiling the folder's modules would
// only slow the command down.
func openBackends(ctx context.Context, cmd *ucli.Command, only string, fn func(*source.Server, *function.Server) error) error {
	cfg, _ := config.FromContext[Settings](ctx)
	src, fns, closeBack, err := backends(ctx, cmd, cfg)
	if err != nil {
		return err
	}
	defer closeBack()
	fns.AllowLocalFolders(true)
	if only == "" || !fns.IsBuiltin(only) {
		fns.Start(ctx)
	}
	return fn(src, fns)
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
	return responseRows(name, out)
}

// answer is what a Call and a Test answer have in common.
type answer interface {
	GetRows() *functionv1.Batch
	GetError() *functionv1.Error
}

// responseRows is the rows of a wasm function's answer, or its error.
func responseRows(name string, out answer) (array.RecordReader, error) {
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

// recordRow is row i of rec as a column-name map, values copied out of the record's buffers
// (the next batch frees them). printReader's json formats and the self-review adapter share it.
func recordRow(rec arrowgo.RecordBatch, i int) map[string]any {
	fields := rec.Schema().Fields()
	row := make(map[string]any, len(fields))
	for c, f := range fields {
		row[f.Name] = owned(rec.Column(c).GetOneForMarshal(i))
	}
	return row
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
				row := recordRow(rec, i)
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
