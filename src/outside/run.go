package outside

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/function/wasmbuild"
	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/outside/rules"
)

// Where the rules are, in the repository.
const (
	modulePackage  = "./src/outside/module"
	manifestPath   = "src/outside/module/function.yaml"
	gateScriptPath = "scripts/gate-files.sh"
)

// The most the module may have, whatever its manifest says.
const (
	maxMemory   = 1 << 30
	maxDeadline = 2 * time.Minute
)

var gateList = regexp.MustCompile(`(?m)^gate='([^'\n]+)'$`)

// verdict is what the rules found; texts says why they did not read the texts, "" when
// they did.
type verdict struct {
	findings []rules.Finding
	texts    string
}

// judge builds the module of the rules and runs it on the files. why says what failed, in
// words of ours only.
func judge(ctx context.Context, repo gitRepo, o Options, main, title string, files []rules.File, mainPaths map[string]entry) (found verdict, why string) {
	dir := o.Root
	if !o.LocalRules {
		tmp, err := os.MkdirTemp("", "ahto-outside-rules")
		if err != nil {
			return verdict{}, "no temporary folder for the rules"
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		if err := export(ctx, repo, main, mainPaths, tmp); err != nil {
			return verdict{}, "the rules could not be read from main's commit"
		}
		dir = tmp
	}
	script, err := os.ReadFile(filepath.Join(dir, gateScriptPath)) //nolint:gosec // our folder
	gate := gateList.FindAllSubmatch(script, -1)
	if err != nil || len(gate) != 1 {
		return verdict{}, "the list of check files could not be read from " + gateScriptPath
	}
	yaml, err := os.ReadFile(filepath.Join(dir, manifestPath)) //nolint:gosec // our folder
	if err != nil {
		return verdict{}, "main has no rules yet: there is no " + manifestPath
	}
	m, err := function.ParseManifest(yaml)
	if err != nil || m.Trigger != "on_call" {
		return verdict{}, "the rules' manifest is not one of a function called once"
	}
	if len(m.Grants) > 0 {
		return verdict{}, "the rules ask for a grant, so they are not run"
	}
	m.Limits.Memory = min(m.Limits.Memory, maxMemory)
	m.Limits.DeadlinePerBatch = min(m.Limits.DeadlinePerBatch, maxDeadline)
	wasm, err := build(ctx, dir)
	if err != nil {
		return verdict{}, "the rules did not build: it takes Go of the version go.mod names and its modules in the module cache (`go mod download`)"
	}
	found.findings, why = run(ctx, m, wasm, string(gate[0][1]), title, files, mainPaths)
	if why == "" || !slices.ContainsFunc(files, func(f rules.File) bool { return !f.Unread }) {
		return found, why
	}
	// The rules may fail on a text; what the paths and modes say does not take one.
	bare := slices.Clone(files)
	for i := range bare {
		bare[i].Unread, bare[i].Old, bare[i].New = true, nil, nil
	}
	paths, failed := run(ctx, m, wasm, string(gate[0][1]), title, bare, mainPaths)
	if failed != "" {
		return verdict{}, why
	}
	return verdict{paths, why}, ""
}

// export writes what the module is built from, as the commit has it, into dir: nothing the
// checkout holds beside it takes part.
func export(ctx context.Context, repo gitRepo, commit string, tree map[string]entry, dir string) error {
	var paths, ids []string
	for p, e := range tree {
		wanted := p == "go.mod" || p == "go.sum" || p == gateScriptPath || p == manifestPath ||
			((strings.HasPrefix(p, "src/") || strings.HasPrefix(p, "third_party/") || strings.HasPrefix(p, "sdk/")) &&
				(strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "/go.mod")))
		if wanted && (e.Mode == "100644" || e.Mode == "100755") {
			if !filepath.IsLocal(p) {
				return errors.New("a path leaves the folder")
			}
			paths, ids = append(paths, p), append(ids, e.SHA)
		}
	}
	blobs, err := repo.blobs(ctx, ids)
	if err != nil {
		return err
	}
	for i, p := range paths {
		to := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(to, blobs[ids[i]], 0o600); err != nil {
			return err
		}
	}
	return nil
}

// build builds the module with a Go environment of our own: nothing of the caller's
// GOFLAGS, go.work or `go env` shapes it, and nothing is downloaded.
func build(ctx context.Context, dir string) ([]byte, error) {
	found, err := exec.LookPath("go")
	if err != nil {
		return nil, err
	}
	env := slices.DeleteFunc(childenv.Tools(os.Environ()), func(kv string) bool {
		return strings.HasPrefix(kv, "GO") || strings.HasPrefix(kv, "CGO_") || strings.HasPrefix(kv, "GIT_")
	})
	ask := exec.CommandContext(ctx, found, "env", "GOROOT", "GOMODCACHE", "GOCACHE") //nolint:gosec // the go on PATH
	ask.Dir = os.TempDir()
	ask.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=")
	out, err := ask.Output()
	if err != nil {
		return nil, err
	}
	at := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")), "\n")
	if len(at) != 3 {
		return nil, errors.New("go env answered something else")
	}
	env = append(env, "GOMODCACHE="+at[1], "GOCACHE="+at[2], "GOWORK=off", "GOENV=off", "GOFLAGS=-mod=readonly",
		"GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
	return wasmbuild.Module(ctx, filepath.Join(at[0], "bin", "go"), dir, modulePackage, env)
}

// run runs the module once on all the files and reads its answer.
func run(ctx context.Context, m *function.Manifest, wasm []byte, gate, title string, files []rules.File, mainPaths map[string]entry) ([]rules.Finding, string) {
	const failed = "the rules did not run to an answer"
	rt, err := function.New(function.Options{})
	if err != nil {
		return nil, failed
	}
	defer func() { _ = rt.Close(context.WithoutCancel(ctx)) }()
	fn, err := rt.Compile(ctx, m, wasm)
	if err != nil {
		return nil, failed
	}
	input, err := toInput(files)
	if err != nil {
		return nil, failed
	}
	var names []string
	for p, e := range mainPaths {
		if e.Type != "tree" {
			names = append(names, p)
		}
	}
	slices.Sort(names)
	resp, err := rt.Run(ctx, fn, &functionv1.RunRequest{Input: input, Args: map[string]string{"gate": gate, "title": title, "main": strings.Join(names, "\n")}})
	if err != nil || resp.GetError() != nil {
		return nil, failed
	}
	return answer(resp.GetOutput(), len(files))
}

func toInput(files []rules.File) ([]byte, error) {
	text := []string{"path", "previous", "status", "old_mode", "new_mode", "unread"}
	fields := make([]arrow.Field, 0, len(text)+2)
	for _, n := range text {
		fields = append(fields, arrow.Field{Name: n, Type: arrow.BinaryTypes.String})
	}
	fields = append(fields, arrow.Field{Name: "old", Type: arrow.BinaryTypes.Binary}, arrow.Field{Name: "new", Type: arrow.BinaryTypes.Binary})
	b := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(fields, nil))
	defer b.Release()
	for _, f := range files {
		unread := ""
		if f.Unread {
			unread = "unread"
		}
		for i, v := range []string{f.Path, f.Previous, f.Status, f.OldMode, f.NewMode, unread} {
			b.Field(i).(*array.StringBuilder).Append(v) //nolint:forcetypeassert // the schema above
		}
		for i, v := range [][]byte{f.Old, f.New} {
			bin := b.Field(len(text) + i).(*array.BinaryBuilder) //nolint:forcetypeassert // the schema above
			bin.Append(v)
		}
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	r, err := array.NewRecordReader(rec.Schema(), []arrow.RecordBatch{rec})
	if err != nil {
		return nil, err
	}
	defer r.Release()
	var out bytes.Buffer
	_, err = ahtoarrow.WriteIPC(&out, r)
	return out.Bytes(), err
}

// answer takes the module's one row apart. Anything else than what was asked is not an
// answer: the rows it read, and findings that point into the files with a known level.
func answer(output []byte, files int) ([]rules.Finding, string) {
	const nonsense = "the rules answered something that is not an answer"
	r, err := ahtoarrow.ReadIPC(bytes.NewReader(output))
	if err != nil {
		return nil, nonsense
	}
	defer r.Release()
	var rows []string
	for r.Next() {
		rec := r.RecordBatch()
		col, ok := rec.Column(0).(*array.String)
		if !ok {
			return nil, nonsense
		}
		for i := range col.Len() {
			rows = append(rows, strings.Clone(col.Value(i)))
		}
	}
	var a struct {
		Files    int             `json:"files"`
		Findings []rules.Finding `json:"findings"`
	}
	if r.Err() != nil || len(rows) != 1 || json.Unmarshal([]byte(rows[0]), &a) != nil || a.Files != files {
		return nil, nonsense
	}
	for _, f := range a.Findings {
		if f.File < 0 || f.File >= files || f.Line < 0 || (f.Level != rules.Look && f.Level != rules.Stop) {
			return nil, nonsense
		}
	}
	return a.Findings, ""
}
