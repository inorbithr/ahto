package function

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/function/functiontest"
	"github.com/inorbithr/ahto/src/function/guest"
)

// exampleTC is the example function the tests run.
const exampleTC = "../../examples/functions/todo_count"

// module builds the Go package at pkg into a wasip1 reactor and returns its bytes.
func module(tb testing.TB, pkg string) []byte { tb.Helper(); return functiontest.Module(tb, pkg) }

// compileDir is one wazero compile cache on disk for the package's tests, so a module
// they share compiles once and not once per server: compiling is most of a test's time,
// and about ten times slower under -race (CI ran this package for 160s, 2026-12-01).
var compileDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ahto-compile")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	compileDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

const probeManifest = `
name: probe
module: probe.wasm
trigger: on_blob
input: { columns: [blob_oid] }
output: { columns: { blob_oid: varchar, n: int64 } }
grants: [blobs, sql]
limits: { memory: 32MiB, deadline_per_batch: 2s, batch_rows: 2 }
`

func manifest(tb testing.TB, yaml string, edit func(*Manifest)) *Manifest {
	tb.Helper()
	m, err := ParseManifest([]byte(yaml))
	if err != nil {
		tb.Fatal(err)
	}
	if edit != nil {
		edit(m)
	}
	return m
}

func compile(tb testing.TB, r *Runtime, m *Manifest, pkg string) *Function {
	tb.Helper()
	fn, err := r.Compile(context.Background(), m, module(tb, pkg))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = fn.Close(context.Background()) })
	return fn
}

// blobs is a BlobReader over a map that counts its reads.
type blobs struct {
	m     map[string][]byte
	reads atomic.Int64
}

func (b *blobs) ReadBlob(_ context.Context, oid string) ([]byte, error) {
	b.reads.Add(1)
	data, ok := b.m[oid]
	if !ok {
		return nil, fmt.Errorf("blob %s: %w", oid, ErrNotFound)
	}
	return data, nil
}

// input is an Arrow IPC stream of one blob_oid column.
func input(tb testing.TB, oids ...string) []byte {
	tb.Helper()
	schema := arrow.NewSchema([]arrow.Field{{Name: "blob_oid", Type: arrow.BinaryTypes.String}, {Name: "path", Type: arrow.BinaryTypes.String}}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	for _, oid := range oids {
		b.Field(0).(*array.StringBuilder).Append(oid)
		b.Field(1).(*array.StringBuilder).Append("p/" + oid)
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	rr, err := array.NewRecordReader(schema, []arrow.RecordBatch{rec})
	if err != nil {
		tb.Fatal(err)
	}
	defer rr.Release()
	var buf bytes.Buffer
	if _, err := ahtoarrow.WriteIPC(&buf, rr); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

// rows reads an output IPC stream as text rows, "col=value" joined by spaces.
func rows(tb testing.TB, ipc []byte) []string {
	tb.Helper()
	rr, err := ahtoarrow.ReadIPC(bytes.NewReader(ipc))
	if err != nil {
		tb.Fatal(err)
	}
	defer rr.Release()
	var out []string
	for rr.Next() {
		rec := rr.RecordBatch()
		for i := range int(rec.NumRows()) {
			var parts []string
			for j, col := range rec.Columns() {
				parts = append(parts, rec.ColumnName(j)+"="+col.ValueStr(i))
			}
			out = append(out, strings.Join(parts, " "))
		}
	}
	if err := rr.Err(); err != nil {
		tb.Fatal(err)
	}
	return out
}

func TestManifest(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(exampleTC, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(data)
	if err != nil {
		t.Fatalf("the example: %v", err)
	}
	if m.Input.Match.MaxBytes != 1<<20 || m.Limits.Memory != 64<<20 || m.Limits.DeadlinePerBatch != 5*time.Second || m.Limits.BatchRows != 4096 {
		t.Errorf("limits: %+v %+v", m.Input.Match, m.Limits)
	}
	var cols []string
	for _, c := range m.Output.Columns {
		cols = append(cols, c.Name+":"+c.Type.String())
	}
	if got := strings.Join(cols, ","); got != "blob_oid:varchar,todos:int32,fixmes:int32" {
		t.Errorf("output columns in manifest order: %s", got)
	}
	if m.Output.Table != "fn_todo_count" || m.TriggerOf() != functionv1.Trigger_TRIGGER_BLOB || m.IDColumn() != "blob_oid" || !m.Granted(GrantBlobs) || m.Granted(GrantSQL) {
		t.Errorf("manifest: %+v", m)
	}

	if in := m.Input.Columns; len(in) != 1 || in[0] != (Column{Name: "blob_oid", Type: guest.Varchar}) {
		t.Errorf("a list of input names is varchar: %+v", in)
	}
	typed, err := ParseManifest([]byte("name: sum\nmodule: sum.wasm\ntrigger: on_call\ninput: { columns: { a: int64, b: float64, name: varchar } }\noutput: { columns: { s: float64 } }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(typed.Input.Columns); got != "[{a int64 } {b float64 } {name varchar }]" {
		t.Errorf("typed inputs in manifest order: %s", got)
	}

	min, err := ParseManifest([]byte("name: hello\nmodule: hello.wasm\ntrigger: on_call\noutput: { columns: { greeting: varchar } }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if min.Output.Table != "fn_hello" || min.Limits.Memory != DefaultMemory || min.Limits.DeadlinePerBatch != DefaultDeadline || min.Limits.BatchRows != DefaultBatchRows {
		t.Errorf("defaults: %+v", min)
	}

	for _, tc := range []struct{ yaml, want string }{
		{"name: Bad\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }", "name"},
		{"name: a\nmodule: ../m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }", "module"},
		{"name: a\nmodule: m.so\ntrigger: on_call\noutput: { columns: { a: varchar } }", "module"},
		{"name: a\nmodule: m.wasm\ntrigger: on_push\noutput: { columns: { a: varchar } }", "trigger"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: text } }", "text"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: {} }", "output.columns: none"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { table: todo, columns: { a: varchar } }", "output.table"},
		{"name: a\nmodule: m.wasm\ntrigger: on_blob\ninput: { columns: [path] }\noutput: { columns: { a: varchar } }", "needs blob_oid"},
		{"name: a\nmodule: m.wasm\ntrigger: on_blob\ninput: { columns: [blob_oid] }\noutput: { columns: { blob_oid: int64 } }", "blob_oid: varchar"},
		{"name: a\nmodule: m.wasm\ntrigger: on_blob\ninput: { columns: { blob_oid: int64 } }\noutput: { columns: { blob_oid: varchar } }", "reads blob_oid: varchar"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\ninput: { columns: { a: text } }\noutput: { columns: { a: varchar } }", "input.columns.a"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\ninput: { columns: [a, a] }\noutput: { columns: { a: varchar } }", "a twice"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\ninput: { match: { max_bytes: 10 } }\noutput: { columns: { a: varchar } }", "only an on_blob"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }\ngrants: [network]", "grants"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }\ngrants: [sql, sql]", "twice"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }\nlimits: { memory: 8GiB }", "limits.memory"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }\nlimits: { memory: 12 parsecs }", "12 parsecs"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }\nlimits: { deadline_per_batch: 1h }", "deadline"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }\nlimits: { batch_rows: -1 }", "batch_rows"},
		{"name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }\nnetwork: true", "network"},
	} {
		_, err := ParseManifest([]byte(tc.yaml))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want an error with %q", tc.yaml, err, tc.want)
		}
	}
	if m.Category != CategoryQuality || !strings.Contains(m.Description, "todo_comments") || !strings.Contains(m.Title, "example") {
		t.Errorf("the example says what it is: %q %q %q", m.Title, m.Category, m.Description)
	}

	// params share the built-ins' type and check: a YAML number is a default, and a Call's
	// args are checked and filled by checkArgs.
	withParams, err := ParseManifest([]byte(`name: p
module: p.wasm
trigger: on_call
output: { columns: { a: varchar } }
category: security
tags: [x]
params:
  - { name: limit, type: int, default: 50, min: 1, max: 100, description: the most rows }
  - { name: mode, type: choice, choices: [fast, slow] }
  - { name: dir, type: path }
`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := checkArgs("p", withParams.Params, map[string]string{"dir": "/src/"}); err != nil || got["limit"] != "50" || got["dir"] != "src" || got["mode"] != "" {
		t.Errorf("defaults filled: %v %v", got, err)
	}
	for _, args := range []map[string]string{{"limit": "500"}, {"mode": "medium"}, {"colour": "red"}} {
		if _, err := checkArgs("p", withParams.Params, args); code(err) != codes.InvalidArgument {
			t.Errorf("%v: %v, want InvalidArgument", args, err)
		}
	}
	const head = "name: a\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }\n"
	for _, tc := range []struct{ yaml, want string }{
		{"category: fun", `category "fun"`},
		{"tags: [a, a]", "tags: a twice"},
		{"params: [{ name: n, type: float }]", `type "float"`},
		{"params: [{ name: n, type: choice }]", "needs choices"},
		{"params: [{ name: n, type: string, choices: [a] }]", "only a choice"},
		{"params: [{ name: n, type: string, min: 1 }]", "only an int"},
		{"params: [{ name: n, type: int, min: 9, max: 1 }]", "above max"},
		{"params: [{ name: n, type: int, default: 0, min: 1, max: 9 }]", "default"},
		{"params: [{ name: n, type: int, required: true, default: 2 }]", "required"},
		{"params: [{ name: N, type: int }]", "lower case"},
		{"params: [{ name: n, type: int }, { name: n, type: int }]", "params: n twice"},
		{"params: [{ name: n, type: int, colour: red }]", "colour"},
	} {
		if _, err := ParseManifest([]byte(head + tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want an error with %q", tc.yaml, err, tc.want)
		}
	}

	// Every mistake is reported at once.
	_, err = ParseManifest([]byte("name: Bad\nmodule: m.so\ntrigger: x\noutput: { columns: {} }"))
	if err == nil || strings.Count(err.Error(), "\n") < 3 {
		t.Errorf("all errors at once: %v", err)
	}
	// An unknown field does not hide the check's errors.
	_, err = ParseManifest([]byte("name: Bad\ncolour: red\nmodule: m.wasm\ntrigger: on_call\noutput: { columns: { a: varchar } }"))
	if err == nil || !strings.Contains(err.Error(), "colour") || !strings.Contains(err.Error(), `name "Bad"`) {
		t.Errorf("unknown field and check errors: %v", err)
	}
	// Text that is not YAML answers the YAML error alone.
	if _, err = ParseManifest([]byte("name: [a")); err == nil || strings.Contains(err.Error(), "output.columns") {
		t.Errorf("not YAML: %v", err)
	}
}

// TestRun runs real modules: the todo_count example and the probe.
// TestMatch pins the rule of input.match that the UI mirrors.
func TestMatch(t *testing.T) {
	m := Match{Language: []string{"go", "Rust"}, Paths: []string{"*.go", "src/*/*.rs", "Makefile"}, MaxBytes: 100}
	for _, tc := range []struct {
		path, lang string
		size       int64
		want       bool
	}{
		{"main.go", "go", 10, true},
		{"a/b/c/main.go", "go", 10, true}, // no slash: the base name at any depth
		{"src/x/lib.rs", "rust", 10, true},
		{"src/x/y/lib.rs", "rust", 10, false}, // a slash: the whole path, * stops at /
		{"lib.rs", "rust", 10, false},
		{"tools/Makefile", "go", 10, true},
		{"main.go", "python", 10, false},
		{"main.go", "GO", 10, true},
		{"main.go", "go", 101, false},
		{"main.go", "go", 100, true},
	} {
		if got := m.Matches(tc.path, tc.lang, tc.size); got != tc.want {
			t.Errorf("%s %s %d: %v, want %v", tc.path, tc.lang, tc.size, got, tc.want)
		}
	}
	if !(Match{}).Matches("any/path", "", 1<<40) {
		t.Error("an empty match takes every blob")
	}
}

func TestRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &blobs{m: map[string][]byte{
		"a":   []byte("// TODO one\n// TODO two\n// FIXME three\n"),
		"b":   []byte("package b\n"),
		"c":   []byte("TODO FIXME FIXME"),
		"big": bytes.Repeat([]byte("TODO "), 300_000),
	}}
	cache := NewMemoryCache()
	defer cache.Close()
	r, err := New(Options{Blobs: store, Cache: cache, SQL: fakeSQL{}, CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(ctx) }()
	data, err := os.ReadFile(filepath.Join(exampleTC, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	todo := compile(t, r, manifest(t, string(data), nil), exampleTC)
	// Compiling the probe once here keeps it compiled for every subtest: the probes below
	// share its compiled code (wazero counts references) and only differ in the manifest.
	compile(t, r, manifest(t, probeManifest, nil), "./testdata/probe")
	probe := func(t *testing.T, edit func(*Manifest)) *Function {
		return compile(t, r, manifest(t, probeManifest, edit), "./testdata/probe")
	}
	run := func(t *testing.T, fn *Function, mode string, oids ...string) *functionv1.RunResponse {
		t.Helper()
		resp, err := r.Run(ctx, fn, &functionv1.RunRequest{Input: input(t, oids...), Args: map[string]string{"mode": mode}})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	wantCode := func(t *testing.T, resp *functionv1.RunResponse, code string) {
		t.Helper()
		if resp.GetError().GetCode() != code {
			t.Fatalf("error %v, want code %s; logs %q", resp.GetError(), code, resp.GetLogs())
		}
		if len(resp.GetOutput()) != 0 {
			t.Errorf("a failed run has output")
		}
	}

	t.Run("todo_count end to end, then from the cache", func(t *testing.T) {
		if todo.Version != Version(module(t, exampleTC)) || !strings.HasPrefix(todo.Version, "sha256:") {
			t.Errorf("version %s", todo.Version)
		}
		resp := run(t, todo, "", "c", "a", "big", "missing", "b", "a")
		if resp.GetError() != nil || resp.GetCached() {
			t.Fatalf("error %v cached %v", resp.GetError(), resp.GetCached())
		}
		want := []string{
			"blob_oid=c todos=1 fixmes=2",
			"blob_oid=a todos=2 fixmes=1",
			"blob_oid=b todos=0 fixmes=0",
			"blob_oid=a todos=2 fixmes=1", // an id twice in the input is in the output twice
		}
		if got := rows(t, resp.GetOutput()); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("output\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if logs := strings.Join(resp.GetLogs(), "\n"); !strings.Contains(logs, "skip big") || !strings.Contains(logs, "skip missing") {
			t.Errorf("logs %q", resp.GetLogs())
		}
		if n := store.reads.Load(); n != 5 {
			t.Errorf("%d reads, want 5 (each distinct blob once)", n)
		}
		if cache.Len() != 4 {
			t.Errorf("cache holds %d inputs, want 4 (a blob not found is not cached)", cache.Len())
		}

		// The blob that was not found runs again, with its log line; the rest come from the cache.
		again := run(t, todo, "", "c", "a", "big", "missing", "b", "a")
		if again.GetCached() || !bytes.Equal(again.GetOutput(), resp.GetOutput()) || store.reads.Load() != 6 || !strings.Contains(strings.Join(again.GetLogs(), "\n"), "skip missing") {
			t.Errorf("second run: cached %v, same output %v, reads %d, logs %q", again.GetCached(), bytes.Equal(again.GetOutput(), resp.GetOutput()), store.reads.Load(), again.GetLogs())
		}
		cached := run(t, todo, "", "c", "a", "big", "b")
		if !cached.GetCached() || store.reads.Load() != 6 {
			t.Errorf("settled inputs: cached %v reads %d", cached.GetCached(), store.reads.Load())
		}
		// The missing blob arrives: it is read and answered, not a cached empty answer.
		store.m["missing"] = []byte("TODO")
		found := run(t, todo, "", "missing")
		if found.GetCached() || strings.Join(rows(t, found.GetOutput()), ";") != "blob_oid=missing todos=1 fixmes=0" {
			t.Errorf("found: cached %v rows %q", found.GetCached(), rows(t, found.GetOutput()))
		}
		// One new blob runs alone.
		store.m["d"] = []byte("FIXME")
		more := run(t, todo, "", "a", "d")
		if more.GetCached() || store.reads.Load() != 8 || strings.Join(rows(t, more.GetOutput()), ";") != "blob_oid=a todos=2 fixmes=1;blob_oid=d todos=0 fixmes=1" {
			t.Errorf("new blob: cached %v reads %d rows %q", more.GetCached(), store.reads.Load(), rows(t, more.GetOutput()))
		}
	})

	t.Run("grants", func(t *testing.T) {
		nogrant := compile(t, r, manifest(t, string(data), func(m *Manifest) { m.Grants = nil; m.Name = "todo_nogrant" }), exampleTC)
		resp := run(t, nogrant, "", "a")
		wantCode(t, resp, CodePermissionDenied)
		if resp.GetError().GetInputId() != "a" {
			t.Errorf("input id %q", resp.GetError().GetInputId())
		}
		resp = run(t, probe(t, func(m *Manifest) { m.Grants = []string{GrantBlobs} }), "query", "a")
		wantCode(t, resp, CodePermissionDenied)
		resp = run(t, probe(t, nil), "query", "a")
		if resp.GetError() != nil || rows(t, resp.GetOutput())[0] != "blob_oid=a n=3" {
			t.Errorf("query with the grant: %v %q", resp.GetError(), rows(t, resp.GetOutput()))
		}
	})

	t.Run("limits", func(t *testing.T) {
		loop := probe(t, func(m *Manifest) { m.Limits.DeadlinePerBatch = 200 * time.Millisecond })
		start := time.Now()
		resp := run(t, loop, "loop", "a")
		wantCode(t, resp, CodeDeadlineExceeded)
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("an infinite loop took %s to stop", d)
		}
		resp = run(t, probe(t, func(m *Manifest) { m.Limits.Memory = 16 << 20 }), "alloc", "a")
		wantCode(t, resp, CodeOutOfMemory)

		resp = run(t, probe(t, nil), "log", "a")
		size := 0
		for _, l := range resp.GetLogs() {
			size += len(l)
		}
		if size > MaxLogBytes+100 || resp.GetLogs()[len(resp.GetLogs())-1] != "ahto: log cut at 64 KiB" {
			t.Errorf("log of %d bytes in %d lines", size, len(resp.GetLogs()))
		}
	})

	t.Run("bad output and failures", func(t *testing.T) {
		p := probe(t, nil)
		wantCode(t, run(t, p, "badschema", "a"), CodeBadOutput)
		wantCode(t, run(t, p, "stranger", "a"), CodeBadOutput)
		wantCode(t, run(t, p, "fail", "a"), "custom")
		resp, err := r.Run(ctx, p, &functionv1.RunRequest{Input: []byte("not arrow")})
		if err != nil {
			t.Fatal(err)
		}
		wantCode(t, resp, CodeBadInput)
		ints, err := BatchToIPC(&functionv1.Batch{Rows: 1, Columns: []*functionv1.Column{{Name: "blob_oid", Type: functionv1.ColumnType_COLUMN_TYPE_INT64, Ints: []int64{7}}}})
		if err != nil {
			t.Fatal(err)
		}
		if resp, err = r.Run(ctx, p, &functionv1.RunRequest{Input: ints}); err != nil {
			t.Fatal(err)
		}
		if wantCode(t, resp, CodeBadInput); !strings.Contains(resp.GetError().GetMessage(), "blob_oid is int64, the manifest says varchar") {
			t.Errorf("an input of the wrong type: %v", resp.GetError())
		}
		if _, err := r.Compile(ctx, p.Manifest, []byte("\x00asm\x01\x00\x00\x00")); err == nil || !strings.Contains(err.Error(), "must export ahto_alloc(i32) -> i32") {
			t.Errorf("a module without the exports: %v", err)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := r.Run(canceled, p, &functionv1.RunRequest{Input: input(t, "z")}); !errors.Is(err, context.Canceled) {
			t.Errorf("a canceled caller: %v", err)
		}
	})

	t.Run("determinism", func(t *testing.T) {
		// Another arg per run is another cache key, so both runs run: the clock and the
		// random source they see are the host's.
		p := probe(t, nil)
		var outs [][]byte
		for i := range 2 {
			resp, err := r.Run(ctx, p, &functionv1.RunRequest{Input: input(t, "a", "b", "c"), Args: map[string]string{"mode": "clock", "run": fmt.Sprint(i)}})
			if err != nil || resp.GetError() != nil || resp.GetCached() {
				t.Fatal(err, resp.GetError(), resp.GetCached())
			}
			outs = append(outs, resp.GetOutput())
		}
		if !bytes.Equal(outs[0], outs[1]) {
			t.Errorf("two runs differ:\n%q\n%q", rows(t, outs[0]), rows(t, outs[1]))
		}
	})
}

// fakeSQL answers every query with three rows.
type fakeSQL struct{}

func (fakeSQL) QueryArrow(context.Context, string, ...any) (array.RecordReader, error) {
	schema := arrow.NewSchema([]arrow.Field{{Name: "x", Type: arrow.PrimitiveTypes.Int64}}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	b.Field(0).(*array.Int64Builder).AppendValues([]int64{1, 2, 3}, nil)
	rec := b.NewRecordBatch()
	defer rec.Release()
	return array.NewRecordReader(schema, []arrow.RecordBatch{rec})
}

// TestBatchIPC sends a batch of every column type, with a null, through Arrow IPC and
// back, as Call does with rows.
func TestBatchIPC(t *testing.T) {
	b := &functionv1.Batch{Rows: 2, Columns: []*functionv1.Column{
		{Name: "s", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR, Strings: []string{"a", ""}, Nulls: []bool{false, true}},
		{Name: "i32", Type: functionv1.ColumnType_COLUMN_TYPE_INT32, Ints: []int64{1, -2}},
		{Name: "i64", Type: functionv1.ColumnType_COLUMN_TYPE_INT64, Ints: []int64{1 << 40, 0}},
		{Name: "f", Type: functionv1.ColumnType_COLUMN_TYPE_FLOAT64, Floats: []float64{1.5, -0.25}},
		{Name: "b", Type: functionv1.ColumnType_COLUMN_TYPE_BOOLEAN, Bools: []bool{true, false}},
		{Name: "x", Type: functionv1.ColumnType_COLUMN_TYPE_BLOB, Blobs: [][]byte{{1, 2}, {}}},
	}}
	ipc, err := BatchToIPC(b)
	if err != nil {
		t.Fatal(err)
	}
	got, err := IPCToBatch(ipc)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, b) {
		t.Fatalf("round trip:\n got %v\nwant %v", got, b)
	}

	// A column with fewer values than rows is refused before anything is encoded.
	b.Columns[1].Ints = b.Columns[1].Ints[:1]
	if _, err := BatchToIPC(b); err == nil {
		t.Fatal("a column with a missing value was encoded")
	}
	// No input is no rows.
	if empty, err := IPCToBatch(nil); err != nil || empty.GetRows() != 0 {
		t.Fatalf("empty: %v %v", empty, err)
	}
}

// Close waits for the compiles that are running and refuses new ones; wazero panicked
// when its engine closed under a compile (CI, 2026-11-26).
func TestCloseDuringCompile(t *testing.T) {
	ctx := context.Background()
	r, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	m := manifest(t, probeManifest, nil)
	mod := module(t, "./testdata/probe")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			fn, err := r.Compile(ctx, m, mod)
			if err == nil {
				_ = fn.Close(ctx)
			} else if !errors.Is(err, ErrClosed) {
				t.Error(err)
			}
		})
	}
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if _, err := r.Compile(ctx, m, mod); !errors.Is(err, ErrClosed) {
		t.Fatalf("compile after close: %v, want ErrClosed", err)
	}
	if err := r.Close(ctx); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

// TestManifestColumnDescription: a column is its type alone or a type and a description.
func TestManifestColumnDescription(t *testing.T) {
	m, err := ParseManifest([]byte("name: a\nmodule: a.wasm\ntrigger: on_call\noutput: { columns: { n: int64, s: { type: varchar, description: the name } } }\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := Columns{{Name: "n", Type: guest.Int64}, {Name: "s", Type: guest.Varchar, Description: "the name"}}
	if !slices.Equal(m.Output.Columns, want) {
		t.Errorf("columns = %+v, want %+v", m.Output.Columns, want)
	}
	if _, err := ParseManifest([]byte("name: a\nmodule: a.wasm\ntrigger: on_call\noutput: { columns: { s: { type: varchar, note: x } } }\n")); err == nil || !strings.Contains(err.Error(), "note") {
		t.Errorf("an unknown column field: %v", err)
	}
}

// TestReadFolderMissingManifest: a folder without a function.yaml is named, as the caller
// wrote it, and the error is not the operating system's.
func TestReadFolderMissingManifest(t *testing.T) {
	dir := t.TempDir()
	for raw, want := range map[string]string{dir: "no function.yaml in " + dir, dir + "/nope": "no folder " + dir + "/nope"} {
		_, _, err := readFolder(raw, nil)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "openat") || strings.Contains(err.Error(), "no such file") {
			t.Errorf("readFolder(%q) = %v, want %q", raw, err, want)
		}
	}
}

// TestLoadMissingManifest: Load names the folder it was given, not only its last element.
func TestLoadMissingManifest(t *testing.T) {
	rt, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := rt.Load(context.Background(), dir); err == nil || !strings.Contains(err.Error(), "no function.yaml in "+dir) {
		t.Errorf("Load of an empty folder = %v, want it to name %s", err, dir)
	}
}
