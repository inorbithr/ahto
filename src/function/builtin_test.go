package function

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
)

// poison is an allocator that overwrites a buffer when it is freed, as a C allocator
// that reuses memory would: a string still pointing into a released record reads as
// garbage instead of passing by luck.
type poison struct{ memory.GoAllocator }

func (p *poison) Free(b []byte) {
	for i := range b {
		b[i] = 0xEE
	}
	p.GoAllocator.Free(b)
}

// words is a built-in that answers n rows of "word-<i>", two rows per record, each
// record from the poisoning allocator.
func words() Builtin {
	return Builtin{
		Name: "words", Title: "Words", Description: "numbered words for tests", Category: CategoryQuality, Tags: []string{"test"},
		Params: []Param{
			{Name: "n", Type: ParamInt, Default: "3", Min: 1, Max: 20000},
			{Name: "mode", Type: ParamChoice, Choices: []string{"a", "b"}},
		},
		Columns: []Col{{Name: "word", Type: Text}, {Name: "i", Type: Int}},
		Pure:    true,
		Run: func(_ context.Context, call BuiltinCall) (array.RecordReader, error) {
			alloc := &poison{}
			schema := arrow.NewSchema([]arrow.Field{{Name: "word", Type: arrow.BinaryTypes.String}, {Name: "i", Type: arrow.PrimitiveTypes.Int64}}, nil)
			var recs []arrow.RecordBatch
			for start := 0; start < call.Int("n"); start += 2 {
				b := array.NewRecordBuilder(alloc, schema)
				for i := start; i < min(start+2, call.Int("n")); i++ {
					b.Field(0).(*array.StringBuilder).Append(fmt.Sprintf("word-%d", i))
					b.Field(1).(*array.Int64Builder).Append(int64(i))
				}
				recs = append(recs, b.NewRecordBatch())
				b.Release()
			}
			rr, err := array.NewRecordReader(schema, recs)
			for _, r := range recs {
				r.Release()
			}
			return rr, err
		},
	}
}

func builtinServer(t *testing.T) *Server {
	t.Helper()
	other := words()
	other.Name, other.Category, other.Tags, other.Title = "other", CategorySecurity, nil, "Other things"
	s, err := NewServer(ServerOptions{Dir: t.TempDir(), Builtins: []Builtin{words(), other}, CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	return s
}

func code(err error) codes.Code { return status.Code(err) }

func TestBuiltinList(t *testing.T) {
	ctx := context.Background()
	s := builtinServer(t)
	names := func(req *functionv1.ListRequest) string {
		out, err := s.List(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		var n []string
		for _, f := range out.GetFunctions() {
			n = append(n, f.GetName())
		}
		return strings.Join(n, ",")
	}
	for _, c := range []struct {
		req  *functionv1.ListRequest
		want string
	}{
		{&functionv1.ListRequest{}, "other,words"},
		{&functionv1.ListRequest{Query: "numbered"}, "other,words"},
		{&functionv1.ListRequest{Query: "other things"}, "other"},
		{&functionv1.ListRequest{Category: CategorySecurity}, "other"},
		{&functionv1.ListRequest{Kind: KindBuiltin}, "other,words"},
		{&functionv1.ListRequest{Kind: KindWASM}, ""},
		{&functionv1.ListRequest{Tag: "test"}, "words"},
	} {
		if got := names(c.req); got != c.want {
			t.Errorf("List(%v) = %q, want %q", c.req, got, c.want)
		}
	}
	// A field's facets count what the query and the other fields' filters match, so a
	// chosen field still shows its other values.
	facetsOf := func(req *functionv1.ListRequest) map[string]int32 {
		out, _ := s.List(ctx, req)
		counts := map[string]int32{}
		for _, f := range out.GetFacets() {
			counts[f.GetField()+"="+f.GetValue()] = f.GetCount()
		}
		return counts
	}
	if c := facetsOf(&functionv1.ListRequest{Category: CategorySecurity}); c["category="+CategorySecurity] != 1 || c["category="+CategoryQuality] != 1 || c["kind="+KindBuiltin] != 1 {
		t.Errorf("facets of category security = %v", c)
	}
	// No function is wasm: the kinds still show builtin, and no category or tag is counted.
	if c := facetsOf(&functionv1.ListRequest{Kind: KindWASM}); len(c) != 1 || c["kind="+KindBuiltin] != 2 {
		t.Errorf("facets of kind wasm = %v", c)
	}
}

// TestBuiltinCacheVersion: a pure built-in with a Version is answered from the cache while
// the version holds and computed again when it changes, the way explain_symbol's answers
// follow an advisory sync.
func TestBuiltinCacheVersion(t *testing.T) {
	ctx := context.Background()
	version := "feeds-1"
	b := words()
	b.Version = func(string) string { return version }
	s, err := NewServer(ServerOptions{Dir: t.TempDir(), Builtins: []Builtin{b}, CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	call := func() bool {
		t.Helper()
		out, err := s.Call(ctx, &functionv1.CallRequest{Name: "words", Repository: "r", CommitOid: strings.Repeat("cd", 20), Args: map[string]string{"n": "2"}})
		if err != nil {
			t.Fatal(err)
		}
		return out.GetCached()
	}
	if call() {
		t.Fatal("the first call is cached")
	}
	if !call() {
		t.Fatal("a second call at the same version is not cached")
	}
	version = "feeds-2"
	if call() {
		t.Fatal("a call after the version changed is served from the cache")
	}
	if !call() {
		t.Fatal("a second call at the new version is not cached")
	}
}

func TestBuiltinCall(t *testing.T) {
	ctx := context.Background()
	s := builtinServer(t)
	commit := strings.Repeat("ab", 20)
	call := func(args map[string]string, at string) (*functionv1.CallResponse, error) {
		return s.Call(ctx, &functionv1.CallRequest{Name: "words", Repository: "r", CommitOid: at, Args: args})
	}
	out, err := call(map[string]string{"n": "7"}, commit)
	if err != nil {
		t.Fatal(err)
	}
	// Seven rows over four released records: every string must still read as written.
	col := out.GetRows().GetColumns()[0]
	if len(col.GetStrings()) != 7 {
		t.Fatalf("rows = %d, want 7", len(col.GetStrings()))
	}
	for i, w := range col.GetStrings() {
		if w != "word-"+strconv.Itoa(i) {
			t.Fatalf("row %d = %q: a string kept pointing into a released record", i, w)
		}
	}
	if out.GetCached() {
		t.Error("the first call is cached")
	}
	if again, _ := call(map[string]string{"n": "7"}, commit); !again.GetCached() {
		t.Error("a pure built-in at a full commit is not cached")
	}
	if again, _ := call(map[string]string{"n": "7"}, "main"); again.GetCached() {
		t.Error("a call at a ref is cached")
	}

	// More rows than a Call answers: cut, with a log line, and not cached.
	big, err := call(map[string]string{"n": strconv.Itoa(MaxBuiltinRows + 5)}, commit)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(big.GetRows().GetColumns()[0].GetStrings()); n != MaxBuiltinRows || len(big.GetLogs()) != 1 {
		t.Errorf("rows = %d logs = %v, want %d and one log", n, big.GetLogs(), MaxBuiltinRows)
	}

	for _, c := range []struct {
		name string
		req  *functionv1.CallRequest
		want codes.Code
	}{
		{"no repository", &functionv1.CallRequest{Name: "words"}, codes.InvalidArgument},
		{"unknown arg", &functionv1.CallRequest{Name: "words", Repository: "r", Args: map[string]string{"x": "1"}}, codes.InvalidArgument},
		{"not a number", &functionv1.CallRequest{Name: "words", Repository: "r", Args: map[string]string{"n": "many"}}, codes.InvalidArgument},
		{"out of bounds", &functionv1.CallRequest{Name: "words", Repository: "r", Args: map[string]string{"n": "0"}}, codes.InvalidArgument},
		{"not a choice", &functionv1.CallRequest{Name: "words", Repository: "r", Args: map[string]string{"mode": "c"}}, codes.InvalidArgument},
		{"rows given", &functionv1.CallRequest{Name: "words", Repository: "r", Input: []byte("a")}, codes.InvalidArgument},
		{"unknown function", &functionv1.CallRequest{Name: "nope", Repository: "r"}, codes.NotFound},
	} {
		if _, err := s.Call(ctx, c.req); code(err) != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
	}
}

func TestBuiltinGuards(t *testing.T) {
	ctx := context.Background()
	s := builtinServer(t)
	if _, err := s.Remove(ctx, &functionv1.RemoveRequest{Name: "words"}); code(err) != codes.FailedPrecondition {
		t.Errorf("Remove of a built-in: %v", err)
	}
	// A request that names no function says so, not `no function ""`.
	if _, err := s.ListRuns(ctx, &functionv1.ListRunsRequest{}); code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "give the function's name") {
		t.Errorf("ListRuns with no name: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(exampleTC, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m := bytes.Replace(data, []byte("name: todo_count"), []byte("name: words"), 1)
	_, err = s.Add(ctx, &functionv1.AddRequest{Source: &functionv1.AddRequest_Upload{Upload: &functionv1.Upload{Manifest: m, Module: []byte("\x00asm")}}})
	if code(err) != codes.AlreadyExists {
		t.Errorf("Add under a built-in's name: %v", err)
	}
	if _, err := NewServer(ServerOptions{Dir: t.TempDir(), Builtins: []Builtin{words(), words()}}); err == nil {
		t.Error("two built-ins of one name are taken")
	}
}

// A public gateway calls built-ins and refuses a wasm function, which runs code someone
// added; outside public mode the wasm function runs.
func TestPublicCall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := builtinServer(t)
	m, err := os.ReadFile(filepath.Join(exampleTC, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	add := &functionv1.AddRequest{Source: &functionv1.AddRequest_Upload{Upload: &functionv1.Upload{Manifest: m, Module: module(t, exampleTC)}}}
	if _, err := s.Add(ctx, add); err != nil {
		t.Fatal(err)
	}
	wasm := &functionv1.CallRequest{Name: "todo_count", Input: input(t, "a")}
	s.SetPublic(true)
	if out, err := s.Call(ctx, &functionv1.CallRequest{Name: "words", Repository: "r"}); err != nil || out.GetRows().GetRows() != 3 {
		t.Errorf("built-in in public mode: %v %v", out, err)
	}
	if _, err := s.Call(ctx, wasm); code(err) != codes.PermissionDenied {
		t.Errorf("wasm in public mode: %v, want PermissionDenied", err)
	}
	s.SetPublic(false)
	if _, err := s.Call(ctx, wasm); err != nil {
		t.Errorf("wasm outside public mode: %v", err)
	}
	// A wasm Call's args go through the built-ins' check: todo_count declares no params.
	if _, err := s.Call(ctx, &functionv1.CallRequest{Name: "todo_count", Input: input(t, "a"), Args: map[string]string{"x": "1"}}); code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "takes no arg") {
		t.Errorf("wasm with an unknown arg: %v, want InvalidArgument", err)
	}
	// A wrong arg is answered before a missing repository: it names the args it takes.
	if _, err := s.Call(ctx, &functionv1.CallRequest{Name: "words", Args: map[string]string{"x": "1"}}); code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "takes no arg") {
		t.Errorf("a built-in with a wrong arg and no repository: %v, want the unknown-arg message", err)
	}
	got, err := s.Get(ctx, &functionv1.GetRequest{Name: "todo_count"})
	if f := got.GetFunction(); err != nil || f.GetCategory() != CategoryQuality || !strings.Contains(f.GetTitle(), "example") || f.GetDescription() == "" || !slices.Contains(f.GetTags(), "wasm") {
		t.Errorf("Get says what the manifest says: %v %v", f, err)
	}
	// A built-in is held to the same definition check as a manifest.
	bad := words()
	bad.Category = "fun"
	if _, err := NewServer(ServerOptions{Dir: t.TempDir(), Builtins: []Builtin{bad}}); err == nil || !strings.Contains(err.Error(), `category "fun"`) {
		t.Errorf("a built-in with an unknown category: %v", err)
	}
}

func TestBuiltinArrowRoute(t *testing.T) {
	s := builtinServer(t)
	get := func(method, target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.arrow(w, httptest.NewRequestWithContext(context.Background(), method, target, nil))
		return w
	}
	// Past MaxBuiltinRows: the route streams every row.
	n := MaxBuiltinRows + 3
	w := get(http.MethodGet, "/words?repository=r&n="+strconv.Itoa(n))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != ahtoarrow.ContentType {
		t.Fatalf("status %d type %q: %s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	rr, err := ahtoarrow.ReadIPC(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer rr.Release()
	rows := 0
	for rr.Next() {
		rec := rr.RecordBatch()
		col := rec.Column(0).(*array.String)
		for i := range col.Len() {
			if col.Value(i) != "word-"+strconv.Itoa(rows) {
				t.Fatalf("row %d = %q", rows, col.Value(i))
			}
			rows++
		}
	}
	if rows != n {
		t.Errorf("rows = %d, want %d", rows, n)
	}
	runs, _ := s.ListRuns(context.Background(), &functionv1.ListRunsRequest{Name: "words"})
	if len(runs.GetRuns()) != 1 || runs.GetRuns()[0].GetRowsOut() != int64(n) {
		t.Errorf("runs = %v, want one run of %d rows", runs.GetRuns(), n)
	}

	for _, c := range []struct {
		method, target string
		want           int
	}{
		{http.MethodPost, "/words?repository=r", http.StatusMethodNotAllowed},
		{http.MethodGet, "/nope?repository=r", http.StatusNotFound},
		{http.MethodGet, "/words", http.StatusBadRequest},
		{http.MethodGet, "/words?repository=r&n=x", http.StatusBadRequest},
		{http.MethodGet, "/a/b", http.StatusNotFound},
	} {
		if w := get(c.method, c.target); w.Code != c.want {
			t.Errorf("%s %s = %d, want %d: %s", c.method, c.target, w.Code, c.want, w.Body.String())
		}
	}
}

// TestRunLogWritesBehind: a run is kept in memory at once and written to the file later,
// once for a burst; flush writes what waits, and remove cancels a write that waits.
func TestRunLogWritesBehind(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), RunsDir, "f.json")
	l := &runLog{path: path}
	for range 3 {
		l.add(&functionv1.FunctionRun{})
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("add wrote the file at once: %v", err)
	}
	if err := l.flush(); err != nil {
		t.Fatal(err)
	}
	kept, err := openRunLog(filepath.Dir(filepath.Dir(path)), "f")
	if err != nil || len(kept.runs) != 3 || kept.seq != 3 {
		t.Fatalf("after flush the file keeps %d runs to id %d (%v), want 3 to 3", len(kept.runs), kept.seq, err)
	}

	// Without a flush the waiting write lands by itself.
	l.add(&functionv1.FunctionRun{})
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if kept, _ = openRunLog(filepath.Dir(filepath.Dir(path)), "f"); kept.seq == 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the waiting write never landed: the file keeps id %d, want 4", kept.seq)
		}
	}

	l.add(&functionv1.FunctionRun{})
	if err := l.remove(); err != nil {
		t.Fatal(err)
	}
	if err := l.flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a write that waited brought back the file of a removed log: %v", err)
	}
}

// TestRunsKeptDuringClose: a call still running when Close starts keeps its run. Close
// does not wait for built-ins, so the run is added after the last flush and must be
// written at once, not by a timer the process may not outlive.
func TestRunsKeptDuringClose(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	entered, release := make(chan struct{}), make(chan struct{})
	slow := words()
	slow.Name, slow.Pure = "slow", false
	run := slow.Run
	slow.Run = func(ctx context.Context, call BuiltinCall) (array.RecordReader, error) {
		close(entered)
		<-release
		return run(ctx, call)
	}
	s, err := NewServer(ServerOptions{Dir: dir, Builtins: []Builtin{slow}, CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	s.Start(ctx)
	done := make(chan error)
	go func() {
		_, err := s.Call(ctx, &functionv1.CallRequest{Name: "slow", Repository: "r"})
		done <- err
	}()
	<-entered
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	kept, err := openRunLog(dir, "slow")
	if err != nil || len(kept.runs) != 1 {
		t.Fatalf("right after the call the file keeps %d runs (%v), want 1", len(kept.runs), err)
	}
}

// TestRunsOutlastRestart: a server over the same folder lists the runs the last one kept,
// with ids that count per function and go on after the restart, across a replace; Remove
// forgets them.
func TestRunsOutlastRestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	open := func() *Server {
		s, err := NewServer(ServerOptions{Dir: dir, Builtins: []Builtin{words()}, CompileDir: compileDir})
		if err != nil {
			t.Fatal(err)
		}
		s.Start(ctx)
		return s
	}
	ids := func(s *Server, name string) []string {
		t.Helper()
		resp, err := s.ListRuns(ctx, &functionv1.ListRunsRequest{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range resp.GetRuns() {
			out = append(out, r.GetId())
		}
		return out
	}
	m, err := os.ReadFile(filepath.Join(exampleTC, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	add := &functionv1.AddRequest{Source: &functionv1.AddRequest_Upload{Upload: &functionv1.Upload{Manifest: m, Module: module(t, exampleTC)}}}
	wasm := &functionv1.CallRequest{Name: "todo_count", Input: input(t, "a")}

	s := open()
	if _, err := s.Add(ctx, add); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.Call(ctx, &functionv1.CallRequest{Name: "words", Repository: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Call(ctx, wasm); err != nil {
		t.Fatal(err)
	}
	if got := ids(s, "words"); !slices.Equal(got, []string{"2", "1"}) {
		t.Errorf("words runs = %v, want [2 1]", got)
	}
	if got := ids(s, "todo_count"); !slices.Equal(got, []string{"1"}) {
		t.Errorf("todo_count runs = %v, want [1]: ids count per function", got)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}

	s = open()
	if got := ids(s, "words"); !slices.Equal(got, []string{"2", "1"}) {
		t.Errorf("words runs after a restart = %v, want [2 1]", got)
	}
	if got := ids(s, "todo_count"); !slices.Equal(got, []string{"1"}) {
		t.Errorf("todo_count runs after a restart = %v, want [1]", got)
	}
	if r, err := s.GetRun(ctx, &functionv1.GetRunRequest{Name: "words", Id: "1"}); err != nil || r.GetRun().GetRowsOut() != 3 {
		t.Errorf("GetRun words 1 after a restart: %v %v", r, err)
	}
	out, err := s.Call(ctx, &functionv1.CallRequest{Name: "words", Repository: "r"})
	if err != nil || out.GetRun().GetId() != "3" {
		t.Errorf("the first run after a restart: %v %v, want id 3", out.GetRun(), err)
	}
	add.Replace = true
	if _, err := s.Add(ctx, add); err != nil {
		t.Fatal(err)
	}
	if out, err := s.Call(ctx, wasm); err != nil || out.GetRun().GetId() != "2" {
		t.Errorf("the first run after a replace: %v %v, want id 2", out.GetRun(), err)
	}
	if got := ids(s, "todo_count"); !slices.Equal(got, []string{"2", "1"}) {
		t.Errorf("todo_count runs after a replace = %v, want [2 1]", got)
	}
	if _, err := s.Remove(ctx, &functionv1.RemoveRequest{Name: "todo_count"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, RunsDir, "todo_count.json")); !os.IsNotExist(err) {
		t.Errorf("the runs of a removed function are still kept: %v", err)
	}
	add.Replace = false
	if _, err := s.Add(ctx, add); err != nil {
		t.Fatal(err)
	}
	if got := ids(s, "todo_count"); len(got) != 0 {
		t.Errorf("a function added again after a remove has runs %v", got)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// A file that does not read leaves the function with no runs, and the next run writes it.
	if err := os.WriteFile(filepath.Join(dir, RunsDir, "words.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer func() { _ = s.Close(ctx) }()
	if got := ids(s, "words"); len(got) != 0 {
		t.Errorf("words runs from a broken file = %v", got)
	}
	if out, err := s.Call(ctx, &functionv1.CallRequest{Name: "words", Repository: "r"}); err != nil || out.GetRun().GetId() != "1" {
		t.Errorf("a run after a broken file: %v %v", out.GetRun(), err)
	}
}

// IsBuiltin names only the built-ins, so the CLI can skip loading the functions folder
// (and compiling its modules) when a call needs none of it.
func TestIsBuiltin(t *testing.T) {
	s := builtinServer(t)
	for name, want := range map[string]bool{"other": true, "nope": false, "": false} {
		if got := s.IsBuiltin(name); got != want {
			t.Errorf("IsBuiltin(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestWasmColumnDescriptions: a wasm function's column descriptions reach the function
// listing (Get) and the descriptions ColumnDocs hands the query schema.
func TestWasmColumnDescriptions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := builtinServer(t)
	m, err := os.ReadFile(filepath.Join(exampleTC, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m = []byte(strings.Replace(string(m), "todos: int32", "todos: { type: int32, description: TODO comments in the blob }", 1))
	add := &functionv1.AddRequest{Source: &functionv1.AddRequest_Upload{Upload: &functionv1.Upload{Manifest: m, Module: module(t, exampleTC)}}}
	if _, err := s.Add(ctx, add); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, &functionv1.GetRequest{Name: "todo_count"})
	if err != nil {
		t.Fatal(err)
	}
	desc := map[string]string{}
	for _, c := range got.GetFunction().GetOutputColumns() {
		desc[c.GetName()] = c.GetDescription()
	}
	if desc["todos"] != "TODO comments in the blob" || desc["fixmes"] != "" {
		t.Errorf("Get output column descriptions = %v", desc)
	}
	if docs := s.ColumnDocs(); docs["fn_todo_count"]["todos"] != "TODO comments in the blob" || len(docs["fn_todo_count"]) != 1 {
		t.Errorf("ColumnDocs = %v", docs)
	}
}
