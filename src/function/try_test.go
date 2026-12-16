package function

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// TestTryLeavesNothing: Test runs a module once and keeps nothing (no function, no run,
// no cached output), and a folder needs the local switch, as Add's does.
func TestTryLeavesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := &blobs{m: map[string][]byte{"a": []byte("// TODO x"), "b": []byte("// FIXME y")}}
	s, err := NewServer(ServerOptions{Dir: t.TempDir(), Blobs: b, CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close(ctx) }()
	m, err := os.ReadFile(filepath.Join(exampleTC, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	mod := module(t, exampleTC)
	upload := &functionv1.Upload{Manifest: m, Module: mod}
	try := func() *functionv1.TestResponse {
		t.Helper()
		out, err := s.Test(ctx, &functionv1.TestRequest{Source: &functionv1.TestRequest_Upload{Upload: upload}, Input: input(t, "a", "b")})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	names := func() []string {
		l, err := s.List(ctx, &functionv1.ListRequest{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range l.GetFunctions() {
			out = append(out, f.GetName())
		}
		return out
	}

	out := try()
	if run := out.GetRun(); run.GetId() != "" || run.GetStatus() != "ok" || run.GetRowsIn() != 2 || out.GetCached() {
		t.Errorf("a test run: %v cached %v, want no id, ok, 2 rows in", run, out.GetCached())
	}
	if got := batchRows(t, out.GetRows()); len(got) != 2 {
		t.Errorf("a test run's rows: %v", got)
	}
	if slices.Contains(names(), "todo_count") || s.cache.Len() != 0 {
		t.Errorf("a test left the function %v or %d cached outputs", names(), s.cache.Len())
	}

	// Added, the same module runs, records and caches; a test after it still does neither.
	if _, err := s.Add(ctx, &functionv1.AddRequest{Source: &functionv1.AddRequest_Upload{Upload: upload}}); err != nil {
		t.Fatal(err)
	}
	call := &functionv1.CallRequest{Name: "todo_count", Input: input(t, "a", "b")}
	if out, err := s.Call(ctx, call); err != nil || out.GetCached() || out.GetRun().GetId() != "1" {
		t.Fatalf("the first call: %v %v", out.GetRun(), err)
	}
	cached := s.cache.Len()
	if out := try(); out.GetCached() || out.GetRun().GetId() != "" {
		t.Errorf("a test after a call read the cache: %v", out.GetRun())
	}
	if out, err := s.Call(ctx, call); err != nil || !out.GetCached() || out.GetRun().GetId() != "2" {
		t.Errorf("the second call: %v %v, want cached, id 2", out.GetRun(), err)
	}
	runs, _ := s.ListRuns(ctx, &functionv1.ListRunsRequest{Name: "todo_count"})
	if len(runs.GetRuns()) != 2 || s.cache.Len() != cached {
		t.Errorf("runs %d (want 2), cache %d (want %d)", len(runs.GetRuns()), s.cache.Len(), cached)
	}

	// A folder: refused until local folders are allowed.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), m, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "todo_count.wasm"), mod, 0o600); err != nil {
		t.Fatal(err)
	}
	folder := &functionv1.TestRequest{Source: &functionv1.TestRequest_Folder{Folder: dir}, Input: input(t, "a")}
	_, ferr := s.Test(ctx, folder)
	if code(ferr) != codes.PermissionDenied {
		t.Errorf("a folder with local folders off: %v, want PermissionDenied", ferr)
	}
	reason := ""
	for _, d := range status.Convert(ferr).Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			reason = info.GetReason()
		}
	}
	if reason != protocol.ReasonFolderOnRemote {
		t.Errorf("folder refusal reason %q, want %s", reason, protocol.ReasonFolderOnRemote)
	}
	s.AllowLocalFolders(true)
	if out, err := s.Test(ctx, folder); err != nil || out.GetRun().GetRowsIn() != 1 {
		t.Errorf("a folder with local folders on: %v %v", out.GetRun(), err)
	}
	// With local_roots set to a different folder, the same folder is now outside the
	// boundary and refused; naming its own root lets it through again (studies/0036 #2).
	s.SetLocalRoots([]string{t.TempDir()})
	if _, err := s.Test(ctx, folder); code(err) != codes.InvalidArgument {
		t.Errorf("a folder outside local_roots: %v, want InvalidArgument", err)
	}
	s.SetLocalRoots([]string{dir})
	if out, err := s.Test(ctx, folder); err != nil || out.GetRun().GetRowsIn() != 1 {
		t.Errorf("a folder within local_roots: %v %v", out.GetRun(), err)
	}
	s.SetLocalRoots(nil)
	if _, err := s.Test(ctx, &functionv1.TestRequest{}); code(err) != codes.InvalidArgument {
		t.Errorf("no source: %v, want InvalidArgument", err)
	}
	s.SetPublic(true)
	if _, err := s.Test(ctx, folder); code(err) != codes.PermissionDenied {
		t.Errorf("a test in public mode: %v, want PermissionDenied", err)
	}
}

// TestFetch: a module from a URL, checked by its SHA-256, over https (http only while
// local), within the size cap.
func TestFetch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m, err := os.ReadFile(filepath.Join(exampleTC, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	mod := module(t, exampleTC)
	sum := sha256.Sum256(mod)
	mux := http.NewServeMux()
	mux.HandleFunc("/m.wasm", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(mod) })
	var elsewhere string // another host's address, set once its server is up
	mux.HandleFunc("/away.wasm", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere+"/m.wasm", http.StatusFound)
	})
	mux.HandleFunc("/same.wasm", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/m.wasm", http.StatusFound) })
	mux.HandleFunc("/loop.wasm", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop.wasm", http.StatusFound) })
	mux.HandleFunc("/big.wasm", func(w http.ResponseWriter, _ *http.Request) {
		chunk := make([]byte, 1<<20)
		for range MaxModuleBytes>>20 + 1 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	tlsSrv := httptest.NewTLSServer(mux)
	defer tlsSrv.Close()
	plainSrv := httptest.NewServer(mux)
	defer plainSrv.Close()
	elsewhere = plainSrv.URL

	s, err := NewServer(ServerOptions{Dir: t.TempDir(), HTTPClient: tlsSrv.Client(), CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close(ctx) }()
	fetch := func(url, sha string) *functionv1.Fetch {
		return &functionv1.Fetch{Manifest: m, ModuleUrl: url, ModuleSha256: sha}
	}
	try := func(f *functionv1.Fetch) error {
		_, err := s.Test(ctx, &functionv1.TestRequest{Source: &functionv1.TestRequest_Fetch{Fetch: f}, Input: input(t, "a")})
		return err
	}

	if err := try(fetch(tlsSrv.URL+"/m.wasm", hex.EncodeToString(sum[:]))); err != nil {
		t.Errorf("https with the right sha: %v", err)
	}
	if err := try(fetch(tlsSrv.URL+"/m.wasm", "")); err != nil {
		t.Errorf("https with no sha: %v", err)
	}
	if err := try(fetch(tlsSrv.URL+"/same.wasm", "")); err != nil {
		t.Errorf("a redirect within the host: %v", err)
	}
	for name, c := range map[string]struct {
		f    *functionv1.Fetch
		code codes.Code
		msg  string
	}{
		"wrong sha": {fetch(tlsSrv.URL+"/m.wasm", strings.Repeat("0", 64)), codes.InvalidArgument, "SHA-256 is"},
		"bad sha":   {fetch(tlsSrv.URL+"/m.wasm", "abc"), codes.InvalidArgument, "not a hex SHA-256"},
		// The guard that stays under source.write (atlas/rfc/0047): a fetch follows no redirect to another host.
		"redirect away": {fetch(tlsSrv.URL+"/away.wasm", ""), codes.FailedPrecondition, "another host"},
		"redirect loop": {fetch(tlsSrv.URL+"/loop.wasm", ""), codes.Unavailable, "stopped after 10 redirects"},
		"not found":     {fetch(tlsSrv.URL+"/none.wasm", ""), codes.FailedPrecondition, "404"},
		"too big":       {fetch(tlsSrv.URL+"/big.wasm", ""), codes.InvalidArgument, "more than"},
		"http, remote":  {fetch(plainSrv.URL+"/m.wasm", ""), codes.InvalidArgument, "must be https"},
		"not a URL":     {fetch("m.wasm", ""), codes.InvalidArgument, "not a URL"},
		"file scheme":   {fetch("file:///etc/passwd", ""), codes.InvalidArgument, ""},
		"no manifest":   {&functionv1.Fetch{ModuleUrl: tlsSrv.URL + "/m.wasm"}, codes.InvalidArgument, ""},
		"unreachable":   {fetch("https://127.0.0.1:1/m.wasm", ""), codes.Unavailable, ""},
		"user in a URL": {fetch("https://u:secret@127.0.0.1:1/m.wasm", ""), codes.Unavailable, ""},
	} {
		err := try(c.f)
		if code(err) != c.code || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: %v, want %v with %q", name, err, c.code, c.msg)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the error shows the URL's password: %v", name, err)
		}
	}

	// Add takes a fetch too, and http works once local folders are allowed.
	s.AllowLocalFolders(true)
	plain := &functionv1.AddRequest{Source: &functionv1.AddRequest_Fetch{Fetch: fetch(plainSrv.URL+"/m.wasm", hex.EncodeToString(sum[:]))}}
	s.opts.HTTPClient = plainSrv.Client()
	got, err := s.Add(ctx, plain)
	if err != nil || got.GetFunction().GetName() != "todo_count" {
		t.Fatalf("Add from a fetch: %v %v", got, err)
	}
	if out, err := s.Call(ctx, &functionv1.CallRequest{Name: "todo_count", Input: input(t, "a")}); err != nil || out.GetRun().GetId() != "1" {
		t.Errorf("a call of the fetched function: %v %v", out.GetRun(), err)
	}
}

// TestScaffold: `ahto function new` writes a folder that passes its own test, builds for
// wasip1 without the ahto module, and runs through Test.
func TestScaffold(t *testing.T) {
	t.Parallel()
	if _, err := Scaffold(t.TempDir(), "Bad-Name"); err == nil {
		t.Error("a bad name was scaffolded")
	}
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Scaffold(full, "line_count"); err == nil {
		t.Error("a folder that is not empty was scaffolded into")
	}
	dir := filepath.Join(t.TempDir(), "line_count")
	files, err := Scaffold(dir, "line_count")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"go.mod", "main.go", "lines.go", "lines_test.go", ManifestFile, "guest/guest.go", "guest/abi_wasip1.go"} {
		if !slices.Contains(files, want) {
			t.Errorf("scaffold wrote %v, missing %s", files, want)
		}
	}
	if testing.Short() {
		t.Skip("building the scaffold runs go")
	}
	gomod, _ := os.ReadFile(filepath.Join(dir, "go.mod")) //nolint:gosec // the test's own file
	if strings.Contains(string(gomod), "inorbithr") {
		t.Errorf("the scaffold's go.mod names the ahto module:\n%s", gomod)
	}
	// The module cache has protobuf (ahto needs it), so no network: GOPROXY=off.
	goCmd := func(env []string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "go", args...) //nolint:gosec // the test's own build
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), "GOPROXY=off", "GOFLAGS=-mod=mod", "GOWORK=off"), env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
	goCmd(nil, "mod", "tidy")
	goCmd(nil, "test", "./...")
	goCmd([]string{"GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0"}, "build", "-buildmode=c-shared", "-o", "line_count.wasm", ".")

	ctx := context.Background()
	b := &blobs{m: map[string][]byte{"a": []byte("one\ntwo\nthree\n"), "b": []byte("x")}}
	s, err := NewServer(ServerOptions{Dir: t.TempDir(), Blobs: b, CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close(ctx) }()
	s.AllowLocalFolders(true)
	out, err := s.Test(ctx, &functionv1.TestRequest{Source: &functionv1.TestRequest_Folder{Folder: dir}, Input: input(t, "a", "b", "missing")})
	if err != nil || out.GetError() != nil {
		t.Fatalf("Test of the scaffold: %v %v", out, err)
	}
	got := batchRows(t, out.GetRows())
	if want := []string{"blob_oid=a lines=3", "blob_oid=b lines=1"}; !slices.Equal(got, want) {
		t.Errorf("scaffold rows = %v, want %v (logs %v)", got, want, out.GetLogs())
	}
}

// batchRows is rows of a CallResponse's batch.
func batchRows(tb testing.TB, b *functionv1.Batch) []string {
	tb.Helper()
	ipc, err := BatchToIPC(b)
	if err != nil {
		tb.Fatal(err)
	}
	return rows(tb, ipc)
}
