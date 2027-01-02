package cli

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/protocol"

	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/function/derive"
	"github.com/inorbithr/ahto/src/function/functiontest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/rs/zerolog"
)

// lakeCLI crawls the history fixture into a new lake and returns a function that runs
// ahto on it and fails the test on an error.
func lakeCLI(t testing.TB) (ahto func(args ...string) string, lakeDir, work string) {
	t.Helper()
	work = historyFixture(t)
	lakeDir = filepath.Join(t.TempDir(), "lake")
	ahto = ahtoOn(t, lakeDir)
	ahto("crawl", "--all-branches", "--tag", "*", work)
	return ahto, lakeDir, work
}

// ahtoOn returns a function that runs ahto on the lake in lakeDir and fails t on an error.
func ahtoOn(t testing.TB, lakeDir string) func(args ...string) string {
	return func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, "", append([]string{"--lake", lakeDir}, args...)...)
		if err != nil {
			t.Fatalf("ahto %s: %v", strings.Join(args, " "), err)
		}
		return out
	}
}

// query file prints the last result of a script; explain prints a profile; schema
// describes every column; an export to JSON, CSV and Parquet reads back as the rows it
// was made from.
func TestQueryFileExplainSchemaExport(t *testing.T) {
	ahto, lakeDir, _ := lakeCLI(t)
	dir := t.TempDir()

	script := filepath.Join(dir, "q.sql")
	body := "CREATE TEMP TABLE c AS SELECT commit_oid FROM commits;\n-- a comment\nSELECT count(*) AS n FROM c;\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(ahto("query", "sql", "-o", "csv", "SELECT count(*) AS n FROM commits"))
	if got := strings.TrimSpace(ahto("query", "file", "-o", "csv", script)); got != want || got == "n\n0" {
		t.Errorf("query file = %q, want %q", got, want)
	}

	var ops []struct {
		Depth int    `json:"depth"`
		Name  string `json:"name"`
		Rows  int64  `json:"rows"`
	}
	if err := json.Unmarshal([]byte(ahto("query", "explain", "-o", "json", "SELECT sum(parent_count) FROM commits")), &ops); err != nil {
		t.Fatal(err)
	}
	scans := 0
	for _, o := range ops[1:] {
		if o.Depth < 1 || o.Name == "" {
			t.Errorf("operator %+v", o)
		}
		if (strings.Contains(o.Name, "SCAN") || strings.Contains(o.Name, "PARQUET")) && o.Rows > 0 {
			scans++
		}
	}
	if len(ops) < 3 || ops[0].Name != "QUERY" || ops[0].Depth != 0 || scans == 0 {
		t.Errorf("explain = %+v", ops)
	}
	if out := ahto("query", "explain", "SELECT * FROM files_at((SELECT tree_oid FROM commits LIMIT 1))"); !strings.Contains(out, "OPERATOR") || !strings.Contains(out, "QUERY") {
		t.Errorf("explain table:\n%s", out)
	}

	var cols []columnDoc
	if err := json.Unmarshal([]byte(ahto("query", "schema", "-o", "json")), &cols); err != nil {
		t.Fatal(err)
	}
	tables := map[string]bool{}
	for _, c := range cols {
		tables[c.Table] = true
		if c.Type == "" || c.Description == "" {
			t.Errorf("column %s.%s has no type or description", c.Table, c.Column)
		}
	}
	if !tables["blob_contents"] || !tables["tree_files"] || !tables["syntax_nodes"] || !tables["advisories"] || !tables["author_logins"] || !tables["package_versions"] || !tables["deps_shadow"] || len(tables) != 37 {
		t.Errorf("schema has %d tables: %v", len(tables), tables)
	}
	if out := ahto("query", "schema", "blob_contents"); !strings.Contains(out, "blob_oid") || !strings.Contains(out, "VARCHAR") || strings.Contains(out, "commit_oid") {
		t.Errorf("schema blob_contents:\n%s", out)
	}
	if out := ahto("query", "tables"); !strings.Contains(out, "blob_contents") {
		t.Errorf("query tables has no blob_contents:\n%s", out)
	}
	// The default scope keeps the text blobs of the baseline tree.
	if tb := manifestRows(t, ahto)["blob_contents"]; tb.Rows == 0 || tb.Files == 0 {
		t.Errorf("query tables: blob_contents %+v", tb)
	}
	if out := ahto("query", "sql", "-o", "json", "SELECT count(*) AS n FROM blob_contents JOIN blobs USING (blob_oid) WHERE is_binary OR NOT utf8_valid"); !strings.Contains(out, `"n": 0`) {
		t.Errorf("blob_contents has binary or non-UTF-8 blobs:\n%s", out)
	}

	// Text with a comma, a quote and a line break, NULLs, integers and booleans.
	const q = `SELECT c.commit_oid, c.parent_count, c.author_name, c.author_ts, c.message, c.encoding, b.is_binary
FROM commits c LEFT JOIN blobs b ON b.blob_oid = c.tree_oid
UNION ALL SELECT 'x', 0, 'a, "b"' || chr(10) || 'c', -1, NULL, 'e', true
ORDER BY 1`
	orig := ahto("query", "sql", "-o", "csv", q)
	if strings.Count(orig, "\n") < 10 {
		t.Fatalf("too few rows to compare:\n%s", orig)
	}
	readers := map[string]string{"json": "read_json('%s')", "csv": "read_csv('%s')", "parquet": "read_parquet('%s')"}
	for format, reader := range readers {
		out := filepath.Join(dir, "export."+format)
		args := []string{"query", "export", "--format", format, "--out", out}
		if format == "parquet" {
			args = append(args, "--compression", "lz4")
		}
		if msg := ahto(append(args, q)...); !strings.Contains(msg, "wrote ") {
			t.Errorf("export %s: %q", format, msg)
		}
		back := ahto("query", "sql", "-o", "csv", "SELECT * FROM "+strings.Replace(reader, "%s", out, 1)+" ORDER BY 1")
		if back != orig {
			t.Errorf("%s export does not round-trip:\n%s\nwant\n%s", format, back, orig)
		}
	}
	// Arrow is no DuckDB reader: read it back with arrow.ReadIPC and compare the ids.
	if duckdb.ArrowBuilt {
		out := filepath.Join(dir, "export.arrow")
		if msg := ahto("query", "export", "--format", "arrow", "--out", out, q); !strings.Contains(msg, "wrote ") {
			t.Errorf("export arrow: %q", msg)
		}
		f, err := os.Open(out) //nolint:gosec // the test's own file
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		r, err := arrow.ReadIPC(f)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Release()
		var ids []string
		for r.Next() {
			col := r.RecordBatch().Column(0)
			for i := range col.Len() {
				ids = append(ids, col.ValueStr(i))
			}
		}
		if want := ahto("query", "sql", "-o", "csv", "SELECT commit_oid FROM ("+q+") ORDER BY 1"); r.Err() != nil ||
			"commit_oid\n"+strings.Join(ids, "\n")+"\n" != want {
			t.Errorf("arrow export: %v\n%q\nwant\n%q", r.Err(), ids, want)
		}
	}

	for _, bad := range [][]string{
		{"query", "file"}, {"query", "file", filepath.Join(dir, "nope.sql")}, {"query", "explain"},
		{"query", "schema", "nope"}, {"query", "export", "--out", filepath.Join(dir, "x"), "SELECT 1", "2"},
		{"query", "export", "--format", "xml", "--out", filepath.Join(dir, "x"), "SELECT 1"},
		{"query", "export", "--format", "csv", "--compression", "zstd", "--out", filepath.Join(dir, "x"), "SELECT 1"},
		{"query", "export", "--format", "arrow", "--compression", "zstd", "--out", filepath.Join(dir, "x"), "SELECT 1"},
		{"query", "export", "--compression", "brotli", "--out", filepath.Join(dir, "x"), "SELECT 1"},
		{"query", "export", "SELECT 1"},
	} {
		if _, err := runCLI(t, "", append([]string{"--lake", lakeDir}, bad...)...); err == nil {
			t.Errorf("ahto %q succeeded", bad)
		}
	}
}

// fakeGatewaySource answers RunQuery as a gateway does: a caller that does not show the
// admin write token is refused with the gateway's own error, and an admin reads the run
// views, which no lake file holds.
type fakeGatewaySource struct {
	sourcev1.UnimplementedSourceServiceServer
	req *sourcev1.RunQueryRequest
	// untyped makes it answer as a gateway of an earlier release does, with no column types.
	untyped bool
}

func (f *fakeGatewaySource) RunQuery(ctx context.Context, req *sourcev1.RunQueryRequest) (*sourcev1.RunQueryResponse, error) {
	if md, _ := metadata.FromIncomingContext(ctx); !slices.Contains(md.Get(protocol.WriteHeader), "admin-token") {
		return nil, status.Error(codes.PermissionDenied, "no grant of yours allows this call")
	}
	f.req = req
	row := func(vs ...any) *structpb.ListValue {
		l, _ := structpb.NewList(vs)
		return l
	}
	resp := &sourcev1.RunQueryResponse{
		Columns: []string{"run_id", "state", "turns", "cost_usd"},
		Types:   []string{"VARCHAR", "VARCHAR", "BIGINT", "DOUBLE"},
		// A BIGINT of 1234567890123456 and a DOUBLE of 1e15 are both JSON numbers.
		Rows: []*structpb.ListValue{
			row("r1", "done", 3, 0.25), row("r2", nil, 1200000, 2),
			row("r3", "big", 1234567890123456, 1e15), row("r4", "huge", "9007199254740993", 1e300),
		},
		Truncated: true,
	}
	if f.untyped {
		resp.Types = nil
	}
	return resp, nil
}

// The sum of an integer column is a HUGEINT. It is printed with all its digits, as a local read prints it.
func TestGatewayRowHugeint(t *testing.T) {
	const most = "170141183460469231731687303715884105727"
	row := gatewayRow([]any{18824615789.0, "9007199254740993", most, 18824615789.0},
		[]string{"HUGEINT", "HUGEINT", "HUGEINT", "DOUBLE"})
	if want := []any{int64(18824615789), int64(9007199254740993), most, 18824615789.0}; !slices.Equal(row, want) {
		t.Errorf("row %#v, want %#v", row, want)
	}
}

// `ahto query sql --gateway` sends the statement to the gateway's RunQuery and prints the
// rows as the local path does, in every output format; the gateway decides who may read:
// a caller without rights gets its error. --limit and --timeout reach the request, and
// without a gateway they are refused.
func TestQuerySQLGateway(t *testing.T) {
	f := &fakeGatewaySource{}
	lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	sourcev1.RegisterSourceServiceServer(s, f)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	addr := lis.Addr().String()
	const sql = "SELECT run_id, state, turns, cost_usd FROM runs"

	admin := "protocol:\n  write_token: admin-token\n"
	out, err := runCLI(t, admin, "query", "sql", "--gateway", addr, "--limit", "5", "--timeout", "3s", "-o", "csv", sql)
	if err != nil {
		t.Fatal(err)
	}
	if want := "run_id,state,turns,cost_usd\nr1,done,3,0.25\nr2,NULL,1200000,2\nr3,big,1234567890123456,1e+15\nr4,huge,9007199254740993,1e+300\n"; out != want {
		t.Errorf("csv:\n%s\nwant:\n%s", out, want)
	}
	if f.req.GetSql() != sql || f.req.GetLimit() != 5 || f.req.GetTimeout().AsDuration() != 3*time.Second {
		t.Errorf("request: %v", f.req)
	}
	out, err = runCLI(t, admin, "query", "sql", "--gateway", addr, "-o", "json", sql)
	if err != nil || !strings.Contains(out, `"run_id": "r1"`) || !strings.Contains(out, `"turns": 1200000`) {
		t.Errorf("json: %q, %v", out, err)
	}
	if out, err = runCLI(t, admin, "query", "sql", "--gateway", addr, sql); err != nil || !strings.Contains(strings.ToLower(out), "run_id") {
		t.Errorf("text: %q, %v", out, err)
	}

	// A gateway that sends no types gets the guess: a whole number below 1e15 is an integer.
	f.untyped = true
	out, err = runCLI(t, admin, "query", "sql", "--gateway", addr, "-o", "csv", sql)
	if want := "run_id,state,turns,cost_usd\nr1,done,3,0.25\nr2,NULL,1200000,2\nr3,big,1.234567890123456e+15,1e+15\nr4,huge,9007199254740993,1e+300\n"; err != nil || out != want {
		t.Errorf("csv without types:\n%s\nwant:\n%s (%v)", out, want, err)
	}
	f.untyped = false

	// A negative limit or timeout is refused, not turned into the default.
	for _, bad := range [][]string{{"--limit", "-1"}, {"--timeout", "-1s"}} {
		if _, err = runCLI(t, admin, append([]string{"query", "sql", "--gateway", addr}, append(bad, sql)...)...); err == nil || !strings.Contains(err.Error(), "must not be negative") {
			t.Errorf("%v: %v", bad, err)
		}
	}

	// A caller without rights is refused with the gateway's error.
	_, err = runCLI(t, "", "--lake", t.TempDir(), "query", "sql", "--gateway", addr, sql)
	if err == nil || !strings.Contains(err.Error(), "no grant of yours allows this call") {
		t.Errorf("a caller without rights: %v", err)
	}

	// Without a gateway the limits have nothing to apply to.
	if _, err = runCLI(t, "", "--lake", t.TempDir(), "query", "sql", "--limit", "5", sql); err == nil || !strings.Contains(err.Error(), "--gateway or --remote") {
		t.Errorf("--limit without a gateway: %v", err)
	}
}

// query schema lists what query tables lists, in the same order: the lake's tables, then
// the derived fn_ tables a function wrote (#870), with the columns DuckDB reads from them.
func TestQuerySchemaListsDerivedTables(t *testing.T) {
	const example = "../examples/functions/todo_count"
	ahto, lakeDir, _ := lakeCLI(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = lakeDir
	l := laketest.OpenWrite(t, s)
	dir := filepath.Join(function.Dir(l.Dir()), "todo_count")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	m, err := os.ReadFile(filepath.Join(example, function.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	// A description beside the short type form, as the workbench test has it (#877).
	m = []byte(strings.Replace(string(m), "todos: int32", "todos: { type: int32, description: TODO comments in the blob }", 1))
	if err := os.WriteFile(filepath.Join(dir, function.ManifestFile), m, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "todo_count.wasm"), functiontest.Module(t, example), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := derive.Run(t.Context(), l, zerolog.Nop(), nil); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()

	var cols []columnDoc
	if err := json.Unmarshal([]byte(ahto("query", "schema", "-o", "json")), &cols); err != nil {
		t.Fatal(err)
	}
	var fromSchema []string
	for _, c := range cols {
		if !slices.Contains(fromSchema, c.Table) {
			fromSchema = append(fromSchema, c.Table)
		}
	}
	var tables []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(ahto("query", "tables", "-o", "json")), &tables); err != nil {
		t.Fatal(err)
	}
	var fromTables []string
	for _, tb := range tables {
		fromTables = append(fromTables, tb.Name)
	}
	if want := lake.TableNames([]string{"fn_todo_count"}); !slices.Equal(fromSchema, want) || !slices.Equal(fromTables, want) {
		t.Errorf("query schema lists %v, query tables %v, want %v", fromSchema, fromTables, want)
	}
	// The column docs are the ones the workbench gets from the loaded functions.
	fns, err := function.NewServer(function.ServerOptions{Dir: function.Dir(lakeDir), CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(context.WithoutCancel(t.Context())) })
	fns.Start(t.Context())
	want := fns.ColumnDocs()["fn_todo_count"]
	got := map[string]string{}
	for _, c := range cols {
		if c.Table == "fn_todo_count" && c.Description != "written by a function of the lake" {
			got[c.Column] = c.Description
		}
	}
	if len(want) != 1 || !maps.Equal(got, want) || got["todos"] != "TODO comments in the blob" {
		t.Errorf("CLI column docs %v, workbench %v", got, want)
	}
	if out := ahto("query", "schema", "fn_todo_count"); !strings.Contains(out, "TODO comments in the blob") || !strings.Contains(out, "written by a function of the lake") {
		t.Errorf("schema fn_todo_count:\n%s", out)
	}
}

// query schema needs no lake (#878): with none it lists the lake's own tables, opens
// nothing and does not fail; a derived table is then no table.
func TestQuerySchemaWithoutLake(t *testing.T) {
	lakeDir := filepath.Join(t.TempDir(), "none")
	out, err := runCLI(t, "", "--lake", lakeDir, "query", "schema", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var cols []columnDoc
	if err := json.Unmarshal([]byte(out), &cols); err != nil {
		t.Fatal(err)
	}
	var tables []string
	for _, c := range cols {
		if !slices.Contains(tables, c.Table) {
			tables = append(tables, c.Table)
		}
	}
	if !slices.Equal(tables, lake.TableNames(nil)) {
		t.Errorf("no lake: schema lists %v, want %v", tables, lake.TableNames(nil))
	}
	if _, err := os.Stat(lakeDir); err == nil {
		t.Error("query schema created a lake")
	}
	if _, err := runCLI(t, "", "--lake", lakeDir, "query", "schema", "fn_todo_count"); err == nil {
		t.Error("no lake: a derived table named, no error")
	}
}
