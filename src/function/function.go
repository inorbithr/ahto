// Package function runs functions over the lake (atlas/rfc/0007): WebAssembly modules
// with a manifest, run by wazero in a sandbox with no network, no files and no clock but
// a fixed one, that read rows and blobs and return rows. The contract is
// proto/ahto/function/v1/function.proto; package guest is the Go side of a module.
package function

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/function/guest"
)

// BlobReader reads a blob's bytes for the read_blob import.
type BlobReader interface {
	// ReadBlob returns the bytes of the blob oid, or an error wrapping ErrNotFound.
	ReadBlob(ctx context.Context, oid string) ([]byte, error)
}

// ErrNotFound is what a BlobReader wraps when there is no such blob.
var ErrNotFound = errors.New("not found")

// Options configure a Runtime.
type Options struct {
	// Blobs serves read_blob. Without it read_blob answers unavailable.
	Blobs BlobReader
	// SQL serves query. Without it query answers unavailable.
	SQL ahtoarrow.Querier
	// Cache keeps outputs by (function, version, input id). Without it every run runs.
	Cache Cache
	// QueryRowLimit caps the rows a query import returns. Default 10,000.
	QueryRowLimit int
	// CompileDir keeps compiled modules on disk across processes; "" keeps them in memory.
	CompileDir string
}

// DefaultQueryRowLimit is the default of Options.QueryRowLimit.
const DefaultQueryRowLimit = 10_000

// Runtime compiles and runs functions. It is safe for concurrent use.
type Runtime struct {
	opts  Options
	cache wazero.CompilationCache

	mu sync.Mutex
	// runtimes holds one wazero runtime per memory limit, the unit wazero caps memory by.
	// They share the compilation cache, so a module compiles once.
	runtimes map[uint32]wazero.Runtime
	// closed refuses new compiles; compiling counts the ones running, which Close waits
	// for: wazero panics when its engine closes under a compile.
	closed    bool
	compiling sync.WaitGroup
}

// ErrClosed is the error of Compile after Close.
var ErrClosed = errors.New("function: the runtime is closed")

// New returns a Runtime. Close it when done.
func New(opts Options) (*Runtime, error) {
	if opts.QueryRowLimit <= 0 {
		opts.QueryRowLimit = DefaultQueryRowLimit
	}
	cache := wazero.NewCompilationCache()
	if opts.CompileDir != "" {
		var err error
		if cache, err = wazero.NewCompilationCacheWithDir(opts.CompileDir); err != nil {
			return nil, fmt.Errorf("function: compile cache: %w", err)
		}
	}
	return &Runtime{opts: opts, cache: cache, runtimes: map[uint32]wazero.Runtime{}}, nil
}

// Close waits for the compiles that are running, then frees every compiled module.
func (r *Runtime) Close(ctx context.Context) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.mu.Unlock()
	r.compiling.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	var errs []error
	for k, rt := range r.runtimes {
		errs = append(errs, rt.Close(ctx))
		delete(r.runtimes, k)
	}
	errs = append(errs, r.cache.Close(ctx))
	return errors.Join(errs...)
}

// runtime returns the wazero runtime for a memory limit in pages, making it once, and
// counts a compile until done is called.
func (r *Runtime) runtime(ctx context.Context, pages uint32) (rt wazero.Runtime, done func(), err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, ErrClosed
	}
	rt, err = r.runtimeLocked(ctx, pages)
	if err != nil {
		return nil, nil, err
	}
	r.compiling.Add(1)
	return rt, r.compiling.Done, nil
}

// runtimeLocked is runtime with r.mu held.
func (r *Runtime) runtimeLocked(ctx context.Context, pages uint32) (wazero.Runtime, error) {
	if rt, ok := r.runtimes[pages]; ok {
		return rt, nil
	}
	cfg := wazero.NewRuntimeConfig().
		WithCompilationCache(r.cache).
		WithMemoryLimitPages(pages).
		WithCloseOnContextDone(true)
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	// WASI preview 1 is there for modules that import it. A module only sees what its
	// ModuleConfig gives: no files, no env, no args, a fixed clock and a seeded random
	// source (run.go).
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		return nil, errors.Join(fmt.Errorf("function: wasi: %w", err), rt.Close(ctx))
	}
	if err := instantiateHost(ctx, rt); err != nil {
		return nil, errors.Join(fmt.Errorf("function: host module: %w", err), rt.Close(ctx))
	}
	r.runtimes[pages] = rt
	return rt, nil
}

// Function is a compiled function, ready to run.
type Function struct {
	Manifest *Manifest
	// Version is "sha256:" and the hex SHA-256 of the module.
	Version string
	// ModuleBytes is the size of the module.
	ModuleBytes int

	rt       wazero.Runtime
	compiled wazero.CompiledModule
	wasi     bool
	// readsUint64 is true for a module built from a guest package that reads uint64
	// columns; see readsUint64Export.
	readsUint64 bool
	// dry is a function Test compiled: its runs neither read nor fill the cache.
	dry bool
}

// Load reads dir/function.yaml and its module, and compiles it.
func (r *Runtime) Load(ctx context.Context, dir string) (*Function, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("function: %w", err)
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(ManifestFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("function: no %s in %s", ManifestFile, filepath.Base(dir))
	}
	if err != nil {
		return nil, fmt.Errorf("function: %w", err)
	}
	m, err := ParseManifest(data)
	if err != nil {
		return nil, fmt.Errorf("function %s: %w", dir, err)
	}
	module, err := root.ReadFile(path.Clean(m.Module))
	if err != nil {
		return nil, fmt.Errorf("function %s: %w", m.Name, err)
	}
	return r.Compile(ctx, m, module)
}

// LoadDir loads every function folder of dir, the functions folder (Dir): each is called
// with the folder's name and its function, or the error it did not load with, folder by
// folder in name order. A folder that holds a function of another name does not load.
// A missing dir has no functions; another error reading it is returned.
func (r *Runtime) LoadDir(ctx context.Context, dir string, each func(name string, fn *Function, err error)) error {
	dirs, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() || !nameRE.MatchString(d.Name()) {
			continue
		}
		at := filepath.Join(dir, d.Name())
		fn, err := r.Load(ctx, at)
		if err == nil && fn.Manifest.Name != d.Name() {
			fn, err = nil, errors.Join(fmt.Errorf("function: %s holds the function %s", at, fn.Manifest.Name), fn.Close(ctx))
		}
		each(d.Name(), fn, err)
	}
	return nil
}

// ColumnDocs are the column descriptions the manifests in dir (the functions folder)
// give, by output table then column. A folder that does not parse has none; Load says why.
func ColumnDocs(dir string) map[string]map[string]string {
	out := map[string]map[string]string{}
	dirs, _ := os.ReadDir(dir)
	for _, d := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, d.Name(), ManifestFile))
		if err != nil {
			continue
		}
		m, err := ParseManifest(data)
		if err != nil {
			continue
		}
		docs := map[string]string{}
		for _, c := range m.Output.Columns {
			if c.Description != "" {
				docs[c.Name] = c.Description
			}
		}
		out[m.Output.Table] = docs
	}
	return out
}

// DirName is the functions folder inside the lake directory: one folder per function,
// named for it, holding its function.yaml and module (atlas/rfc/0007).
const DirName = "functions"

// Dir is the functions folder of the lake directory lakeDir.
func Dir(lakeDir string) string { return filepath.Join(lakeDir, DirName) }

// Compile compiles a module for a checked manifest.
func (r *Runtime) Compile(ctx context.Context, m *Manifest, module []byte) (*Function, error) {
	rt, done, err := r.runtime(ctx, m.pages())
	if err != nil {
		return nil, err
	}
	defer done()
	compiled, err := rt.CompileModule(ctx, module)
	if err != nil {
		return nil, fmt.Errorf("function %s: compile: %w", m.Name, err)
	}
	fn := &Function{Manifest: m, Version: Version(module), ModuleBytes: len(module), rt: rt, compiled: compiled}
	exports := compiled.ExportedFunctions()
	for _, want := range [][2]string{{"ahto_alloc", "(i32) -> i32"}, {"ahto_run", "(i32, i32) -> i64"}} {
		def, ok := exports[want[0]]
		if !ok || signature(def) != want[1] {
			return nil, errors.Join(fmt.Errorf("function %s: the module must export %s%s", m.Name, want[0], want[1]), compiled.Close(ctx))
		}
	}
	if def, ok := exports[readsUint64Export]; ok && signature(def) == "() -> i32" {
		fn.readsUint64 = true
	} else {
		for _, c := range append(slices.Clone(m.Input.Columns), m.Output.Columns...) {
			if c.Type == guest.Uint64 {
				return nil, errors.Join(fmt.Errorf("function %s: column %s is uint64, but the module was built with a guest package that does not read uint64 columns; rebuild it with the current one", m.Name, c.Name), compiled.Close(ctx))
			}
		}
	}
	if len(compiled.ExportedMemories()) == 0 {
		return nil, errors.Join(fmt.Errorf("function %s: the module exports no memory", m.Name), compiled.Close(ctx))
	}
	for _, def := range compiled.ImportedFunctions() {
		mod, name, _ := def.Import()
		switch {
		case mod == wasi_snapshot_preview1.ModuleName:
			fn.wasi = true
		case mod == hostModule && hostFunctions[name]:
		default:
			return nil, errors.Join(fmt.Errorf("function %s: the module imports %s.%s, which ahto does not offer", m.Name, mod, name), compiled.Close(ctx))
		}
	}
	return fn, nil
}

// readsUint64Export is the export a module built from the current guest package has.
// An older module skips a uint64 column's values and would read the column as empty, so
// the host gives it uint64 query columns as int64, or an error when a value does not fit.
const readsUint64Export = "ahto_reads_uint64"

// Close frees the compiled module.
func (fn *Function) Close(ctx context.Context) error { return fn.compiled.Close(ctx) }

func signature(def api.FunctionDefinition) string {
	s := "("
	for i, t := range def.ParamTypes() {
		if i > 0 {
			s += ", "
		}
		s += api.ValueTypeName(t)
	}
	s += ") -> "
	for _, t := range def.ResultTypes() {
		s += api.ValueTypeName(t)
	}
	return s
}
