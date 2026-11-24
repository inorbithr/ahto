package function

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/protobuf/proto"

	ahtoarrow "github.com/0x19/ahto/src/adapters/arrow"
	"github.com/0x19/ahto/src/function/functiontest"
	functionv1 "github.com/0x19/ahto/src/pb/ahto/function/v1"
)

// exampleTC is the example function the tests run.
const exampleTC = "../../examples/functions/todo_count"

// module builds the Go package at pkg into a wasip1 reactor and returns its bytes.
func module(tb testing.TB, pkg string) []byte { tb.Helper(); return functiontest.Module(tb, pkg) }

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
	// Every mistake is reported at once.
	_, err = ParseManifest([]byte("name: Bad\nmodule: m.so\ntrigger: x\noutput: { columns: {} }"))
	if err == nil || strings.Count(err.Error(), "\n") < 3 {
		t.Errorf("all errors at once: %v", err)
	}
}

// TestRun runs real modules: the todo_count example and the probe.
func TestRun(t *testing.T) {
	ctx := context.Background()
	store := &blobs{m: map[string][]byte{
		"a":   []byte("// TODO one\n// TODO two\n// FIXME three\n"),
		"b":   []byte("package b\n"),
		"c":   []byte("TODO FIXME FIXME"),
		"big": bytes.Repeat([]byte("TODO "), 300_000),
	}}
	cache := NewMemoryCache()
	defer cache.Close()
	r, err := New(Options{Blobs: store, Cache: cache, SQL: fakeSQL{}})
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
		if cache.Len() != 5 {
			t.Errorf("cache holds %d inputs, want 5", cache.Len())
		}

		again := run(t, todo, "", "c", "a", "big", "missing", "b", "a")
		if !again.GetCached() || !bytes.Equal(again.GetOutput(), resp.GetOutput()) || store.reads.Load() != 5 {
			t.Errorf("second run: cached %v, same output %v, reads %d", again.GetCached(), bytes.Equal(again.GetOutput(), resp.GetOutput()), store.reads.Load())
		}
		// One new blob runs alone.
		store.m["d"] = []byte("FIXME")
		more := run(t, todo, "", "a", "d")
		if more.GetCached() || store.reads.Load() != 6 || strings.Join(rows(t, more.GetOutput()), ";") != "blob_oid=a todos=2 fixmes=1;blob_oid=d todos=0 fixmes=1" {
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
