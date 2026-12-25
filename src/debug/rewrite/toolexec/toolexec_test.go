package toolexec

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
)

const appPkg = "./src/debug/rewrite/toolexec/testdata/app"

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// gobuild runs go build in root and answers its output. -buildvcs=false: the go tool
// stamps the main package with git's revision and dirty flag, and that stamp is part of
// the compile's cache key. A neighbour writing a file in the checkout between two builds
// flipped the flag and made the "second build is a cache hit" check compile again (#1168).
func gobuild(t *testing.T, root string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"build", "-buildvcs=false", "-tags=duckdb_arrow"}, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), env...)
	return mustRun(t, cmd)
}

// mustRun runs cmd and fails the test with what a CI log needs to read the failure: the
// command line, the directory, the exit code and the combined output (the go tool's and
// the wrapper's stderr).
func mustRun(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	out, err := cmd.CombinedOutput()
	if err != nil {
		code := -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		t.Fatalf("command %q in %s: %v (exit %d)\n%s", cmd.Args, cmd.Dir, err, code, out)
	}
	return string(out)
}

// receiver serves one probe on work.go and keeps the hits it is sent.
type receiver struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits []map[string]string
	// files are the probed files; empty means the testdata app's work.go.
	files []string
}

func newReceiver(t *testing.T, line int, files ...string) *receiver {
	r := &receiver{files: files}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/v1/probes":
			files := r.files
			if len(files) == 0 {
				files = []string{"toolexec/testdata/app/work.go"}
			}
			var probes []map[string]any
			for i, f := range files {
				probes = append(probes, map[string]any{
					"id": fmt.Sprintf("p%d", i), "file": f, "line": line, "kind": "snapshot",
					"max_hits": 100, "expire_time": "2999-01-01T00:00:00Z",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"probes": probes})
		case "/v1/logs":
			b, _ := io.ReadAll(q.Body)
			var req logspb.LogsData
			if proto.Unmarshal(b, &req) != nil {
				http.Error(w, "bad", 400)
				return
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			for _, rl := range req.ResourceLogs {
				for _, sl := range rl.ScopeLogs {
					for _, rec := range sl.LogRecords {
						h := map[string]string{}
						for _, kv := range rec.Attributes {
							h[kv.Key] = kv.Value.String()
						}
						r.hits = append(r.hits, h)
					}
				}
			}
			w.WriteHeader(200)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// compileLines keeps the lines of a go build -x log that run the compiler, the part that
// says which package was built again. The full log is thousands of lines.
func compileLines(out string) string {
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "/compile ") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

func workLine(t *testing.T) int {
	b, err := os.ReadFile("testdata/app/work.go")
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "total += i") {
			return i + 1
		}
	}
	t.Fatal("no line")
	return 0
}

func runApp(t *testing.T, bin string, r *receiver) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin)
	cmd.Env = append(os.Environ(), "AHTO_TEST_ENDPOINT="+r.srv.URL)
	return strings.TrimSpace(mustRun(t, cmd))
}

// The wrapper builds an app whose probe fires on the line it was set on, with the
// variables in scope; the plain build of the same source has no sites; -trimpath changes
// nothing; vet still passes; and a second build is a cache hit.
func TestBuildWithWrapper(t *testing.T) {
	if testing.Short() {
		t.Skip("builds with the go tool")
	}
	root := moduleRoot(t)
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "probebuild")
	gobuild(t, root, nil, "-o", wrapper, "./entrypoint/probebuild")
	env := []string{"AHTO_PROBE_PACKAGES=github.com/inorbithr/ahto/src/debug/rewrite/toolexec/testdata"}
	line := workLine(t)

	for _, trim := range []bool{false, true} {
		flags := []string{"-toolexec", wrapper, "-o", filepath.Join(dir, "app")}
		if trim {
			flags = append(flags, "-trimpath")
		}
		gobuild(t, root, env, append(flags, appPkg)...)
		r := newReceiver(t, line)
		if got := runApp(t, filepath.Join(dir, "app"), r); got != "6" {
			t.Fatalf("trim=%v: Work(4) = %q", trim, got)
		}
		if len(r.hits) != 4 {
			t.Fatalf("trim=%v: %d hits, want 4: %v", trim, len(r.hits), r.hits)
		}
		for _, v := range []string{"var.n", "var.i", "var.total"} {
			if _, ok := r.hits[0][v]; !ok {
				t.Errorf("trim=%v: no %s in %v", trim, v, r.hits[0])
			}
		}
	}

	gobuild(t, root, nil, "-o", filepath.Join(dir, "plain"), appPkg)
	r := newReceiver(t, line)
	if got := runApp(t, filepath.Join(dir, "plain"), r); got != "6" || len(r.hits) != 0 {
		t.Fatalf("plain build: %q, %d hits", got, len(r.hits))
	}

	// vet runs with the wrapper too and passes.
	cmd := exec.CommandContext(t.Context(), "go", "vet", "-tags=duckdb_arrow", "-toolexec", wrapper, appPkg)
	cmd.Dir, cmd.Env = root, append(os.Environ(), env...)
	mustRun(t, cmd)

	// Same inputs, same cache keys: the second build runs no compile.
	out := gobuild(t, root, env, "-toolexec", wrapper, "-x", "-o", filepath.Join(dir, "app2"), appPkg)
	if strings.Contains(out, "/compile ") {
		t.Errorf("second build compiled again (%d compile lines):\n%s", strings.Count(out, "/compile "), compileLines(out))
	}
}

// TestBuildWithoutPackageList builds with no AHTO_PROBE_PACKAGES, the default the command
// documents ("the whole main module"): the standard library is not rewritten, so the build
// passes, and the module's own code still carries the probe sites (#762).
func TestBuildWithoutPackageList(t *testing.T) {
	if testing.Short() {
		t.Skip("builds with the go tool")
	}
	root := moduleRoot(t)
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "probebuild")
	gobuild(t, root, nil, "-o", wrapper, "./entrypoint/probebuild")
	gobuild(t, root, []string{"AHTO_PROBE_PACKAGES="}, "-toolexec", wrapper, "-o", filepath.Join(dir, "app"), appPkg)
	r := newReceiver(t, workLine(t))
	if got := runApp(t, filepath.Join(dir, "app"), r); got != "6" {
		t.Fatalf("Work(4) = %q", got)
	}
	if len(r.hits) != 4 {
		t.Fatalf("%d hits, want 4: %v", len(r.hits), r.hits)
	}
}

func TestSelected(t *testing.T) {
	root := moduleRoot(t)
	f := []string{filepath.Join(root, "src/debug/rewrite/toolexec/testdata/app/main.go")}
	for _, tc := range []struct {
		c    Config
		want bool
	}{
		{Config{}, true},
		{Config{Packages: []string{"github.com/inorbithr/ahto/src/debug"}}, true},
		{Config{Packages: []string{"github.com/inorbithr/ahto/src/other"}}, false},
	} {
		if got, _ := Selected(tc.c, f); got != tc.want {
			t.Errorf("%+v: %v", tc.c, got)
		}
	}
	if got, _ := Selected(Config{}, []string{"/usr/local/go/src/fmt/print.go"}); got {
		t.Error("the standard library is selected")
	}
	// A "module std" or "module cmd" go.mod above the package (the toolchain's own) is
	// never selected.
	for _, mod := range []string{"std", "cmd"} {
		goroot := t.TempDir()
		if err := os.MkdirAll(filepath.Join(goroot, "src/fmt"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(goroot, "src/go.mod"), []byte("module "+mod+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, _ := Selected(Config{}, []string{filepath.Join(goroot, "src/fmt/print.go")}); got {
			t.Errorf("a module %s package is selected", mod)
		}
	}
	if got := trimmed("/a/b=>mod@v1;/c=>x", "/a/b/f.go"); got != "mod@v1/f.go" {
		t.Error(got)
	}
}

// TestBuildSitesAndPublish makes a build's site table apart from the build and sends it to
// a receiver: the line the probe test arms is in the table, named as -trimpath names it.
func TestBuildSitesAndPublish(t *testing.T) {
	if testing.Short() {
		t.Skip("lists with the go tool")
	}
	root := moduleRoot(t)
	c := Config{Packages: []string{"github.com/inorbithr/ahto/src/debug/rewrite/toolexec/testdata"}}
	sites, err := BuildSites(t.Context(), c, root, []string{appPkg}, true)
	if err != nil {
		t.Fatal(err)
	}
	line := workLine(t)
	found := false
	for _, s := range sites {
		if s.File == "github.com/inorbithr/ahto/src/debug/rewrite/toolexec/testdata/app/work.go" && s.Line == line && s.Func == "Work" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no site on work.go line %d in %v", line, sites)
	}
	var got struct {
		Service, Version, Revision string
		Reset                      bool
		Sites                      []json.RawMessage
	}
	var total int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/v1/sites" || json.NewDecoder(q.Body).Decode(&got) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
		}
		total += len(got.Sites)
	}))
	defer srv.Close()
	if err := Publish(t.Context(), srv.URL, "shop", "v1", "a1b2", sites); err != nil {
		t.Fatal(err)
	}
	if got.Service != "shop" || got.Version != "v1" || got.Revision != "a1b2" || !got.Reset || total != len(sites) {
		t.Fatalf("received %+v", got)
	}
}

// TestBuildWithReplace builds an app whose go.mod pulls a second module in with a local
// replace, with an empty package list. The app's own code is rewritten; the replaced module
// is not, though go compiles it in its own directory where it looks like a main module (#784).
func TestBuildWithReplace(t *testing.T) {
	if testing.Short() {
		t.Skip("builds with the go tool")
	}
	root := moduleRoot(t)
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "probebuild")
	gobuild(t, root, nil, "-o", wrapper, "./entrypoint/probebuild")

	work, err := os.ReadFile("testdata/app/work.go")
	if err != nil {
		t.Fatal(err)
	}
	mainSrc, err := os.ReadFile("testdata/app/main.go")
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(dir, "app")
	writeFile(t, app, "go.mod", "module example.com/app\n\ngo 1.27\n\nrequire (\n\tgithub.com/inorbithr/ahto v0.0.0\n\texample.com/dep v0.0.0\n)\n\nreplace (\n\tgithub.com/inorbithr/ahto => "+root+"\n\texample.com/dep => ../dep\n)\n")
	writeFile(t, app, "work.go", string(work))
	mainSrc2 := strings.Replace(string(mainSrc), "fmt.Println(Work(4))", "fmt.Println(Work(4) + dep.Work(3))", 1)
	mainSrc2 = strings.Replace(mainSrc2, `"github.com/inorbithr/ahto/sdk/go/probe"`, "\"example.com/dep\"\n\t\"github.com/inorbithr/ahto/sdk/go/probe\"", 1)
	writeFile(t, app, "main.go", mainSrc2)
	writeFile(t, dir, "dep/go.mod", "module example.com/dep\n\ngo 1.27\n")
	writeFile(t, dir, "dep/dwork.go", strings.Replace(string(work), "package main", "package dep", 1))

	tidy := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	tidy.Dir = app
	mustRun(t, tidy)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-tags=duckdb_arrow", "-toolexec", wrapper, "-o", filepath.Join(dir, "bin"), ".")
	cmd.Dir, cmd.Env = app, append(os.Environ(), "AHTO_PROBE_PACKAGES=")
	mustRun(t, cmd)
	r := newReceiver(t, workLine(t), "work.go", "dwork.go")
	// Work(4) = 6 and dep.Work(3) = 3.
	if got := runApp(t, filepath.Join(dir, "bin"), r); got != "9" {
		t.Fatalf("result %q", got)
	}
	if len(r.hits) != 4 {
		t.Fatalf("%d hits, want 4 from the app and none from the replaced module: %v", len(r.hits), r.hits)
	}
}
