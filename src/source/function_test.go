package source

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/function/functiontest"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
)

const todoCount = "../../examples/functions/todo_count"

// call sends a protobuf message as JSON, wants code and decodes a 200 answer into out.
func (f *fixtureServer) call(t *testing.T, method, path string, in, out proto.Message, code int) {
	t.Helper()
	var body []byte
	if in != nil {
		var err error
		if body, err = protojson.Marshal(in); err != nil {
			t.Fatal(err)
		}
	}
	got, answer := f.sendAs(t, method, path, "application/json", body)
	if got != code {
		t.Fatalf("%s %s: %d, want %d: %s", method, path, got, code, answer)
	}
	if code == http.StatusOK && out != nil {
		if err := protojson.Unmarshal(answer, out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, answer)
		}
	}
}

// multipartAdd is an Add as multipart/form-data.
func multipartAdd(t *testing.T, manifest, module []byte, replace string) (string, []byte) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for _, p := range []struct {
		name string
		data []byte
	}{{"manifest", manifest}, {"module", module}, {"replace", []byte(replace)}} {
		if p.data == nil {
			continue
		}
		w, err := mw.CreateFormFile(p.name, p.name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(p.data)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType(), b.Bytes()
}

// customSection is a WebAssembly custom section of n zero bytes: a module with it
// appended still compiles.
func customSection(n int) []byte {
	leb := func(v int) []byte {
		var out []byte
		for {
			c := byte(v & 0x7f)
			if v >>= 7; v != 0 {
				c |= 0x80
			}
			out = append(out, c)
			if v == 0 {
				return out
			}
		}
	}
	name := []byte("pad")
	body := append(append(leb(len(name)), name...), make([]byte, n)...)
	return append(append([]byte{0}, leb(len(body))...), body...)
}

// TestFunctions adds, replaces, calls and removes a function through the REST routes,
// with read_blob reading the crawled repository.
func TestFunctions(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "main.go", "package main\n\n// TODO one\n// TODO two\n// FIXME three\nfunc main() {}\n", "main")
	gittest.Git(t, w, "tag", "v1")
	oid := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD:main.go"))

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	dir := filepath.Join(s.Dir, "functions")
	var fns *function.Server
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		var err error
		fns, err = function.NewServer(function.ServerOptions{Dir: dir, Blobs: src.FunctionBlobs(), SQL: src.FunctionSQL(), Resolve: src.FunctionResolve(), Logger: zerolog.Nop()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fns.Close(t.Context()) })
		local, err := fns.Local()
		if err != nil {
			t.Fatal(err)
		}
		// Compiling a Go module with -race on a busy CI runner took over the 30 s default
		// (2026-11-26).
		local.Timeout = 5 * time.Minute
		return []protocol.Local{local}, fns.Surfaces()
	})
	fns.Start(t.Context())

	manifest, err := os.ReadFile(filepath.Join(todoCount, function.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	module := functiontest.Module(t, todoCount)
	upload := &functionv1.AddRequest{Source: &functionv1.AddRequest_Upload{Upload: &functionv1.Upload{Manifest: manifest, Module: module}}}

	// Add by upload as JSON, then the same name again.
	var added functionv1.AddResponse
	f.call(t, http.MethodPost, "/v1/functions", upload, &added, http.StatusOK)
	if added.GetFunction().GetName() != "todo_count" || added.GetReplaced() || added.GetFunction().GetVersion() != function.Version(module) {
		t.Fatalf("add: %v", &added)
	}
	if in := added.GetFunction().GetInputs(); len(in) != 1 || in[0].GetName() != "blob_oid" || in[0].GetType() != functionv1.ColumnType_COLUMN_TYPE_VARCHAR {
		t.Errorf("typed inputs: %v", in)
	}
	body, err := protojson.Marshal(upload)
	if err != nil {
		t.Fatal(err)
	}
	code, answer := f.sendAs(t, http.MethodPost, "/v1/functions", "application/json", body)
	if code != http.StatusConflict || !strings.Contains(string(answer), `"message":"a function \"todo_count\" exists; set replace to replace it"`) {
		t.Fatalf("add again: %d %s, want 409 with the plain message", code, answer)
	}

	// Replace by multipart, with a module past the gateway's body limit.
	big := append(append([]byte(nil), module...), customSection(protocol.MaxBodyBytes)...)
	ct, body := multipartAdd(t, manifest, big, "true")
	code, answer = f.sendAs(t, http.MethodPost, "/v1/functions", ct, body)
	if code != http.StatusOK {
		t.Fatalf("multipart add: %d %s", code, answer)
	}
	if err := protojson.Unmarshal(answer, &added); err != nil {
		t.Fatal(err)
	}
	if !added.GetReplaced() || added.GetFunction().GetModuleBytes() != int64(len(big)) {
		t.Fatalf("multipart add: %v", &added)
	}
	for _, bad := range [][2][]byte{{manifest, nil}, {[]byte("name: [\n"), module}} {
		ct, body := multipartAdd(t, bad[0], bad[1], "true")
		if code, answer := f.sendAs(t, http.MethodPost, "/v1/functions", ct, body); code != http.StatusBadRequest {
			t.Fatalf("bad multipart add: %d %s", code, answer)
		}
	}

	// Add from a folder: refused until local folders are allowed.
	folder := t.TempDir()
	for name, data := range map[string][]byte{function.ManifestFile: manifest, "todo_count.wasm": module} {
		if err := os.WriteFile(filepath.Join(folder, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fromFolder := &functionv1.AddRequest{Source: &functionv1.AddRequest_Folder{Folder: folder}, Replace: true}
	f.call(t, http.MethodPost, "/v1/functions", fromFolder, nil, http.StatusForbidden)
	fns.AllowLocalFolders(true)
	f.call(t, http.MethodPost, "/v1/functions", fromFolder, &added, http.StatusOK)
	if !added.GetReplaced() || added.GetFunction().GetModuleBytes() != int64(len(module)) {
		t.Fatalf("folder add: %v", &added)
	}

	// List and get.
	var list functionv1.ListResponse
	f.call(t, http.MethodGet, "/v1/functions", nil, &list, http.StatusOK)
	if len(list.GetFunctions()) != 1 || list.GetFunctions()[0].GetOutputTable() != "fn_todo_count" {
		t.Fatalf("list: %v", &list)
	}
	var got functionv1.GetResponse
	f.call(t, http.MethodGet, "/v1/functions/todo_count", nil, &got, http.StatusOK)
	if got.GetFunction().GetTrigger() != functionv1.Trigger_TRIGGER_BLOB || len(got.GetFunction().GetOutputColumns()) != 3 {
		t.Fatalf("get: %v", &got)
	}
	f.call(t, http.MethodGet, "/v1/functions/nope", nil, nil, http.StatusNotFound)

	// Call over the crawled blob, by repository id.
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	if len(repos.GetRepositories()) != 1 {
		t.Fatalf("repositories: %v", &repos)
	}
	rows := &functionv1.Batch{Rows: 1, Columns: []*functionv1.Column{{Name: "blob_oid", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR, Strings: []string{oid}}}}
	var called functionv1.CallResponse
	f.call(t, http.MethodPost, "/v1/functions/todo_count/call",
		&functionv1.CallRequest{Repository: repos.GetRepositories()[0].GetId(), Rows: rows}, &called, http.StatusOK)
	if called.GetError() != nil || called.GetRows().GetRows() != 1 {
		t.Fatalf("call: %v", &called)
	}
	counts := map[string]int64{}
	for _, c := range called.GetRows().GetColumns() {
		if len(c.GetInts()) == 1 {
			counts[c.GetName()] = c.GetInts()[0]
		}
	}
	if counts["todos"] != 2 || counts["fixmes"] != 1 {
		t.Fatalf("call counts %v: %v", counts, &called)
	}
	f.call(t, http.MethodPost, "/v1/functions/todo_count/call",
		&functionv1.CallRequest{Repository: repos.GetRepositories()[0].GetId(), Rows: rows, Input: []byte{1}}, nil, http.StatusBadRequest)

	// todo_count skips a blob the repository does not have and logs why; the repository
	// is named by its name this time.
	missing := proto.CloneOf(rows)
	missing.Columns[0].Strings = []string{strings.Repeat("0", len(oid))}
	f.call(t, http.MethodPost, "/v1/functions/todo_count/call",
		&functionv1.CallRequest{Repository: repos.GetRepositories()[0].GetName(), Rows: missing}, &called, http.StatusOK)
	if called.GetError() != nil || called.GetRows().GetRows() != 0 || len(called.GetLogs()) != 1 ||
		!strings.Contains(called.GetLogs()[0], "not found") {
		t.Fatalf("call of a missing blob: %v", &called)
	}

	// A repository the lake does not have is refused, before and after its rows are
	// cached, so a wrong name neither runs nor reads another repository's answer.
	for _, in := range []*functionv1.Batch{rows, missing} {
		f.call(t, http.MethodPost, "/v1/functions/todo_count/call",
			&functionv1.CallRequest{Repository: "nope", Rows: in}, nil, http.StatusNotFound)
	}

	// The same input again, the repository named by its name, comes from the cache of its
	// id without running the module.
	f.call(t, http.MethodPost, "/v1/functions/todo_count/call",
		&functionv1.CallRequest{Repository: repos.GetRepositories()[0].GetName(), Rows: rows}, &called, http.StatusOK)
	if !called.GetCached() || !called.GetRun().GetCached() || called.GetRows().GetRows() != 1 || counts["todos"] != 2 {
		t.Fatalf("cached call: %v", &called)
	}

	// The runs, newest first.
	var runs functionv1.ListRunsResponse
	f.call(t, http.MethodGet, "/v1/functions/todo_count/runs", nil, &runs, http.StatusOK)
	first := runs.GetRuns()[len(runs.GetRuns())-1]
	if len(runs.GetRuns()) != 3 || runs.GetRuns()[0].GetId() != "3" || first.GetStatus() != "ok" ||
		first.GetRowsIn() != 1 || first.GetRowsOut() != 1 {
		t.Fatalf("runs: %v", &runs)
	}
	var run functionv1.GetRunResponse
	f.call(t, http.MethodGet, "/v1/functions/todo_count/runs/"+first.GetId(), nil, &run, http.StatusOK)
	if !proto.Equal(run.GetRun(), first) {
		t.Fatalf("run: %v", &run)
	}
	f.call(t, http.MethodGet, "/v1/functions/todo_count/runs/999", nil, nil, http.StatusNotFound)

	// WatchRuns sends the runs there are, then each new one, and ends with NOT_FOUND when
	// the function is removed (below); its route is not GetRun's.
	next := f.watchRoute(t, "/v1/functions/todo_count/runs/watch", nil)
	var watched functionv1.WatchRunsResponse
	if name, data := next(&watched); name != "message" || !watched.GetReset_() || len(watched.GetRuns()) != 3 || !proto.Equal(watched.GetRuns()[2], first) {
		t.Fatalf("first watch message: %s %s", name, data)
	}
	f.call(t, http.MethodPost, "/v1/functions/todo_count/call",
		&functionv1.CallRequest{Repository: repos.GetRepositories()[0].GetId(), Rows: rows}, &called, http.StatusOK)
	if name, data := next(&watched); name != "message" || watched.GetReset_() || len(watched.GetRuns()) != 1 ||
		!proto.Equal(watched.GetRuns()[0], called.GetRun()) || called.GetRun().GetId() != "4" {
		t.Fatalf("watch message after a call: %s %s", name, data)
	}

	// A server that starts on the same folder loads the function.
	again, err := function.NewServer(function.ServerOptions{Dir: dir, Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	again.Start(t.Context())
	loaded, err := again.List(t.Context(), &functionv1.ListRequest{})
	if err != nil || len(loaded.GetFunctions()) != 1 || loaded.GetFunctions()[0].GetVersion() != function.Version(module) {
		t.Fatalf("loaded: %v %v", loaded, err)
	}
	if err := again.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Remove.
	f.call(t, http.MethodDelete, "/v1/functions/todo_count", nil, nil, http.StatusOK)
	if name, data := next(nil); name != "error" || !bytes.Contains(data, []byte("not_found")) {
		t.Fatalf("watch after remove: %s %s", name, data)
	}
	f.call(t, http.MethodGet, "/v1/functions/todo_count", nil, nil, http.StatusNotFound)
	f.call(t, http.MethodDelete, "/v1/functions/todo_count", nil, nil, http.StatusNotFound)
	if _, err := os.Stat(filepath.Join(dir, "todo_count")); !os.IsNotExist(err) {
		t.Fatalf("the folder is still there: %v", err)
	}
}

// TestFunctionSQL runs a function's query over the lake.
func TestFunctionSQL(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.txt", "a\n", "a")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveSettings(t, w, s)

	r, err := f.srv.FunctionSQL().QueryArrow(t.Context(), "SELECT 42 AS x")
	if !duckdb.ArrowBuilt {
		if !errors.Is(err, duckdb.ErrArrowNotBuilt) {
			t.Fatalf("without the tag: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	var n int64
	for r.Next() {
		n += r.RecordBatch().NumRows()
	}
	if r.Err() != nil || n != 1 {
		t.Fatalf("rows %d: %v", n, r.Err())
	}
	if _, err := f.srv.FunctionSQL().QueryArrow(t.Context(), "SELECT ?", 1); err == nil {
		t.Fatal("a query with arguments was taken")
	}
}

// TestFunctionResolve checks that a call's commit is one of its repository's: a ref, a
// prefix and a full id of its own resolve to the full id, another repository's commit of
// the same lake is NotFound, for the resolver and for a built-in's Call (an MCP
// retest, 2026-11-27). A wasm call goes through the same resolve before it runs.
func TestFunctionResolve(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.txt", "a\n", "a")
	gittest.Git(t, w, "tag", "v1")
	own := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	other := gittest.Init(t)
	gittest.Commit(t, other, "b.txt", "b\n", "b")
	gittest.Git(t, other, "tag", "v1")
	foreign := strings.TrimSpace(gittest.Git(t, other, "rev-parse", "HEAD"))
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	crawlInto(t, s, other, false)
	f := serveSettings(t, w, s)

	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var repo string
	for _, row := range st.catalog.Repos() {
		if r, ok := st.repos[row.RepoID]; ok {
			if _, err := r.At(t.Context(), own, "commit"); err == nil {
				repo = row.RepoID
			}
		}
	}
	release()
	if repo == "" {
		t.Fatal("no repository has the commit")
	}

	resolve := f.srv.FunctionResolve()
	for _, rev := range []string{own, own[:8], "main", "HEAD"} {
		id, full, err := resolve(t.Context(), repo, rev)
		if err != nil || id != repo || full != own {
			t.Fatalf("%s: %s %s %v", rev, id, full, err)
		}
	}
	if _, full, err := resolve(t.Context(), repo, ""); err != nil || full != "" {
		t.Fatalf("no commit: %q %v", full, err)
	}
	if _, _, err := resolve(t.Context(), repo, foreign); status.Code(err) != codes.NotFound {
		t.Fatalf("another repository's commit: %v", err)
	}

	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: resolve, Builtins: f.srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(t.Context()) })
	if _, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "largest_files", Repository: repo, CommitOid: foreign}); status.Code(err) != codes.NotFound {
		t.Fatalf("call at another repository's commit: %v", err)
	}
	if _, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "largest_files", CommitOid: "0123456789abcdef0123"}); err == nil {
		t.Fatal("a commit no repository holds, without its repository, answered")
	}
	if !duckdb.ArrowBuilt {
		return // a built-in runs over Arrow
	}
	// A built-in's answer is cached at a full commit id only, so a call at main answered
	// from the cache of the full id proves main was resolved to it.
	if got, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "largest_files", Repository: repo, CommitOid: own}); err != nil || got.GetCached() {
		t.Fatalf("call at the full id: %v %v", got, err)
	}
	if got, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "largest_files", Repository: repo, CommitOid: "main"}); err != nil || !got.GetCached() {
		t.Fatalf("call at main: %v %v", got, err)
	}
	// No commit is HEAD: resolved before the cache key, so it is answered from the same entry.
	if got, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "largest_files", Repository: repo}); err != nil || !got.GetCached() {
		t.Fatalf("call with no commit: %v %v", got, err)
	}
	// A commit without its repository reads the one repository that holds it: the same entry.
	if got, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "largest_files", CommitOid: own[:12]}); err != nil || !got.GetCached() || got.GetRun().GetRepository() != repo {
		t.Fatalf("a commit without its repository: %v %v", got, err)
	}

	// One call compares both repositories: each at its head, the repository first. The
	// one asked before is answered from its cache, the other runs.
	var ids []string
	for _, row := range st.catalog.Repos() {
		ids = append(ids, row.RepoID)
	}
	slices.Sort(ids)
	both, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "largest_files", Repositories: ids})
	if err != nil {
		t.Fatal(err)
	}
	cols := both.GetRows().GetColumns()
	if len(cols) < 2 || cols[0].GetName() != "repository" || cols[1].GetName() != "path" {
		t.Fatalf("columns = %v", cols)
	}
	paths := map[string]string{}
	for i, r := range cols[0].GetStrings() {
		paths[r] = cols[1].GetStrings()[i]
	}
	if len(ids) != 2 || len(paths) != 2 || paths[repo] != "a.txt" {
		t.Fatalf("paths by repository = %v, ids %v", paths, ids)
	}
	if both.GetCached() {
		t.Error("cached though one repository had not been asked")
	}
}

// TestNoBuiltinNamesRepository keeps the column a comparison adds free: no built-in
// answers a column named repository.
func TestNoBuiltinNamesRepository(t *testing.T) {
	for _, b := range (&Server{}).Builtins() {
		for _, c := range b.Columns {
			if c.Name == "repository" {
				t.Errorf("%s answers a column named repository", b.Name)
			}
		}
	}
}

// TestBuiltinArgTypes calls hot_files through REST and MCP with its args given as JSON
// numbers and booleans, as agents send them: each reaches the built-in as its text
// (local gateway, 2026-12-01: {"limit":5} was refused before the call ran).
func TestBuiltinArgTypes(t *testing.T) {
	w := gittest.Init(t)
	for _, p := range []string{"a.go", "b.go", "c.go"} {
		gittest.Commit(t, w, p, "package x\n", "add "+p)
	}
	gittest.Git(t, w, "tag", "v1") // the crawl fetches tags too
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: src.FunctionResolve(), Builtins: src.Builtins(), Logger: zerolog.Nop()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fns.Close(t.Context()) })
		local, err := fns.Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, fns.Surfaces()
	})
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.url + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	// rest and viaMCP answer the status (200, or 400 for an error) and the answer's text.
	rest := func(args string) (int, string) {
		code, b := f.sendAs(t, http.MethodPost, "/v1/functions/hot_files/call", "application/json",
			[]byte(`{"repository":"`+repo+`","args":`+args+`}`))
		return code, string(b)
	}
	viaMCP := func(args string) (int, string) {
		var a any
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			t.Fatal(err)
		}
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "function_call",
			Arguments: map[string]any{"name": "hot_files", "repository": repo, "args": a}})
		if err != nil {
			t.Fatal(err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if res.IsError {
			return http.StatusBadRequest, text
		}
		return http.StatusOK, text
	}
	for name, call := range map[string]func(string) (int, string){"REST": rest, "MCP": viaMCP} {
		// An object is refused before the call, naming the key.
		if code, text := call(`{"limit":{"n":1}}`); code != http.StatusBadRequest || !strings.Contains(text, `key \"limit\"`) && !strings.Contains(text, `key "limit"`) {
			t.Errorf("%s limit object: %d %s", name, code, text)
		}
		if !duckdb.ArrowBuilt {
			continue // a built-in runs over Arrow
		}
		// A number: one row of the three files. REST answers a Batch and the whole run; MCP
		// answers the rows as source_run_query does and the run's id.
		code, text := call(`{"limit":1}`)
		if name == "REST" {
			var got functionv1.CallResponse
			if code != http.StatusOK || (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(text), &got) != nil ||
				got.GetError() != nil || got.GetRows().GetRows() != 1 || got.GetRun().GetStatus() != "ok" {
				t.Errorf("%s limit 1: %d %s", name, code, text)
			}
		} else {
			var got struct {
				Columns []string          `json:"columns"`
				Rows    [][]any           `json:"rows"`
				Run     map[string]string `json:"run"`
			}
			if code != http.StatusOK || json.Unmarshal([]byte(text), &got) != nil || len(got.Rows) != 1 ||
				len(got.Rows[0]) != len(got.Columns) || len(got.Run) != 1 || got.Run["id"] == "" {
				t.Errorf("%s limit 1: %d %s", name, code, text)
			}
		}
		// A boolean reaches the built-in as "true", which limit refuses as not a number.
		if _, text := call(`{"limit":true}`); !strings.Contains(text, `not \"true\"`) && !strings.Contains(text, `not "true"`) {
			t.Errorf("%s limit true: %s", name, text)
		}
	}
}
