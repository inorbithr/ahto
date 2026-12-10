package function

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/internal/broadcast"
	"github.com/inorbithr/ahto/src/internal/redirect"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/retry"
)

// Name is the server's backend name in the gateway: its tools are function_<method>.
const Name = "function"

// MaxRuns is how many runs the server keeps per function, newest first.
const MaxRuns = 50

// builtinCacheEntries is how many answers the built-in cache keeps; its byte bound
// (ServerOptions.BuiltinCacheBytes) is what usually decides.
const builtinCacheEntries = 4096

// MaxModuleBytes is the largest module Add takes.
const MaxModuleBytes = 64 << 20

// ServerOptions configure a Server.
type ServerOptions struct {
	// Dir keeps one folder per function: Dir/<name>/function.yaml and its module.
	Dir string
	// Blobs and SQL serve the read_blob and query imports, as in Options.
	Blobs BlobReader
	SQL   ahtoarrow.Querier
	// CompileDir keeps compiled modules on disk across processes; "" keeps them in memory.
	CompileDir string
	Logger     zerolog.Logger
	// Builtins are the functions the server ships (builtin.go). Their names are taken: Add
	// refuses them and Remove cannot remove them.
	Builtins []Builtin
	// Resolve resolves a call's repository (an id or a name) to its id and, when the call
	// names one, its commit (a full id, a prefix, a branch, a tag or HEAD) to the full id of
	// a commit of that repository, or answers an error for a repository the lake does not
	// have or a commit that is not the repository's. Call and Stream run and cache by what
	// it answers, so a name and its id share answers, and neither a wrong name nor another
	// repository's commit runs. Nil takes both as given.
	Resolve func(ctx context.Context, repository, commit string) (repo, full string, err error)
	// RepoOf is the repository a built-in call that names none reads, from its path arg
	// (the first of its paths) or, with neither a path nor a diff, its name arg (a symbol):
	// the one repository whose head (or, with a commit, whose commit) has that path or
	// defines that symbol, or "" to leave it unnamed; an error names the repositories that
	// all have it. Nil leaves such a call unnamed (study 0009: agents left the repository
	// out of a third of calls).
	RepoOf func(ctx context.Context, path, name, commit string) (string, error)
	// HTTPClient downloads the module of a fetch (AddRequest.fetch); nil is a client with
	// a two-minute timeout.
	HTTPClient *http.Client
	// BuiltinCacheBytes and WasmCacheBytes bound the memory of the built-in answer cache and
	// the wasm result cache. 0 takes that cache's share of lake's default answer_memory;
	// the entry bound of the built-in cache applies too. A negative number is no byte bound.
	BuiltinCacheBytes, WasmCacheBytes int64
}

// argRepo is the repository a call of the built-in b that names none reads (RepoOf):
// from the call's path arg or the first of its paths, else, when it has no diff, from its
// name arg. "" when b reads no repository or every one, the call has none of these, or no
// one repository has it.
func (s *Server) argRepo(ctx context.Context, b *Builtin, commit string, args map[string]string) (string, error) {
	if s.opts.RepoOf == nil || b.NoRepository || b.OptionalRepository {
		return "", nil
	}
	p := strings.TrimSpace(args["path"])
	if p == "" {
		p, _, _ = strings.Cut(args["paths"], ",")
		p = strings.TrimSpace(p)
	}
	var name string
	if p == "" && strings.TrimSpace(args["diff"]) == "" {
		name = strings.TrimSpace(args["name"])
	}
	if p == "" && name == "" {
		return "", nil
	}
	return s.opts.RepoOf(ctx, strings.TrimPrefix(p, "/"), name, commit)
}

// repo is the id of a call's repository, through Repos; "" stays "".
func (s *Server) resolve(ctx context.Context, repository, commit string) (string, string, error) {
	if repository == "" && commit != "" && s.opts.Resolve == nil {
		return "", "", status.Errorf(codes.InvalidArgument, "commit %s needs the repository it is a commit of", commit)
	}
	// A commit without its repository resolves to the one repository that holds it.
	if (repository == "" && commit == "") || s.opts.Resolve == nil {
		return repository, commit, nil
	}
	id, full, err := s.opts.Resolve(ctx, repository, commit)
	if err != nil {
		if _, ok := status.FromError(err); ok {
			return "", "", err
		}
		return "", "", status.Error(codes.NotFound, err.Error())
	}
	return id, full, nil
}

// Server keeps the functions of Dir, compiled, and serves FunctionService.
type Server struct {
	functionv1.UnimplementedFunctionServiceServer

	opts       ServerOptions
	rt         *Runtime
	cache      *MemoryCache
	allowLocal atomic.Bool
	localRoots atomic.Pointer[[]string]
	// public is public mode (SetPublic): Call runs built-ins only.
	public atomic.Bool

	builtinCache *batchCache

	// add makes Add and Remove one at a time, so the folders and the map agree.
	add sync.Mutex
	mu  sync.RWMutex
	fns map[string]*entry
	// changed is closed, and replaced, each time a function is added, replaced or removed
	// or records a run, and when the server closes; mu guards it and closed.
	changed broadcast.Signal
	closed  bool
}

// entry is a function the server keeps. Calls hold use for reading while they run, so a
// remove or replace closes the module only once they are done.
type entry struct {
	fn *Function
	// builtin is set for a built-in; fn is then nil.
	builtin *Builtin
	added   time.Time
	use     sync.RWMutex
	// runs is the function's last runs; a replace hands it to the new entry.
	runs *runLog
}

// NewServer returns a Server over opts.Dir. Start loads the functions; Close frees them.
func NewServer(opts ServerOptions) (*Server, error) {
	if opts.Dir == "" {
		return nil, errors.New("function: the server needs a folder")
	}
	def := lake.Limits{AnswerMemory: lake.DefaultAnswerMemory}.Answers()
	if opts.BuiltinCacheBytes <= 0 {
		opts.BuiltinCacheBytes = def.Builtin
	}
	if opts.WasmCacheBytes <= 0 {
		opts.WasmCacheBytes = def.Wasm
	}
	cache := NewMemoryCacheBytes(opts.WasmCacheBytes)
	rt, err := New(Options{Blobs: opts.Blobs, SQL: opts.SQL, Cache: cache, CompileDir: opts.CompileDir})
	if err != nil {
		return nil, err
	}
	s := &Server{opts: opts, rt: rt, cache: cache, builtinCache: newBatchCache(builtinCacheEntries, opts.BuiltinCacheBytes), fns: map[string]*entry{}}
	for i := range opts.Builtins {
		b := &opts.Builtins[i]
		if !nameRE.MatchString(b.Name) || s.fns[b.Name] != nil {
			return nil, fmt.Errorf("function: the built-in name %q is not valid or is taken twice", b.Name)
		}
		if err := errors.Join(checkMeta(b.Category, b.Tags, b.Params)...); err != nil {
			return nil, fmt.Errorf("function: the built-in %s: %w", b.Name, err)
		}
		s.fns[b.Name] = &entry{builtin: b, added: time.Now(), runs: s.runLog(b.Name)}
	}
	return s, nil
}

// AllowLocalFolders lets Add take a folder on the server's machine. Turn it off while
// the gateway accepts remote clients: there is no sign-in.
func (s *Server) AllowLocalFolders(on bool) { s.allowLocal.Store(on) }

// SetLocalRoots bounds which folders Add may read a function from (protocol.local_roots).
// Empty (the default) allows any absolute path.
func (s *Server) SetLocalRoots(roots []string) {
	cp := append([]string(nil), roots...)
	s.localRoots.Store(&cp)
}

// localRootsList is the roots a function folder must lie within; empty means any.
func (s *Server) localRootsList() []string {
	if p := s.localRoots.Load(); p != nil {
		return *p
	}
	return nil
}

// SetPublic turns public mode on or off. In public mode Call runs a built-in (kind
// builtin), which reads the lake with the server's own queries, and refuses every other
// kind with PermissionDenied: a wasm module runs code someone added.
func (s *Server) SetPublic(on bool) { s.public.Store(on) }

// Local is the server as a backend of the gateway.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &functionv1.FunctionService_ServiceDesc, Impl: s, Files: files}, nil
}

// Start compiles every function in Dir. A folder that does not load is logged and left
// out; the others still serve.
func (s *Server) Start(ctx context.Context) {
	err := s.rt.LoadDir(ctx, s.opts.Dir, func(name string, fn *Function, err error) {
		if err != nil {
			s.opts.Logger.Warn().Err(err).Str("function", name).Msg("function: not loaded")
			return
		}
		if b := s.builtinNamed(name); b {
			s.opts.Logger.Warn().Str("function", name).Msg("function: not loaded; a built-in has the name")
			_ = fn.Close(ctx)
			return
		}
		added := time.Now()
		if st, err := os.Stat(filepath.Join(s.opts.Dir, name, ManifestFile)); err == nil {
			added = st.ModTime()
		}
		s.mu.Lock()
		s.fns[name] = &entry{fn: fn, added: added, runs: s.runLog(name)}
		s.notify()
		s.mu.Unlock()
	})
	if err != nil {
		s.opts.Logger.Warn().Err(err).Msg("function: cannot read the functions folder")
	}
}

// ColumnDocs are the column descriptions the loaded functions give, by output table then
// column, for the query schema. A column with no description is left out.
func (s *Server) ColumnDocs() map[string]map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ms := make([]*Manifest, 0, len(s.fns))
	for _, e := range s.fns {
		if e.fn != nil {
			ms = append(ms, e.fn.Manifest)
		}
	}
	return columnDocsOf(ms)
}

// ColumnDocsDir is ColumnDocs for the functions folder dir, read from the manifests alone:
// nothing is compiled, so `ahto query schema` describes the fn_ tables as the workbench
// does without starting the function service. A folder that is not a function or whose
// manifest does not parse is left out, as Start leaves out one that does not load.
func ColumnDocsDir(dir string) map[string]map[string]string {
	dirs, _ := os.ReadDir(dir) // a missing folder has no functions
	var ms []*Manifest
	for _, d := range dirs {
		if !d.IsDir() || !nameRE.MatchString(d.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, d.Name(), ManifestFile))
		if err != nil {
			continue
		}
		if m, err := ParseManifest(data); err == nil && m.Name == d.Name() {
			ms = append(ms, m)
		}
	}
	return columnDocsOf(ms)
}

// columnDocsOf is the descriptions of the manifests' output columns by table then column.
func columnDocsOf(ms []*Manifest) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, m := range ms {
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

// Close frees every function and the runtime.
func (s *Server) Close(ctx context.Context) error {
	s.mu.Lock()
	fns := s.fns
	s.fns = map[string]*entry{}
	s.closed = true
	s.notify()
	s.mu.Unlock()
	var errs []error
	for _, e := range fns {
		errs = append(errs, e.runs.close())
		if e.fn == nil {
			continue
		}
		e.use.Lock()
		errs = append(errs, e.fn.Close(ctx))
		e.use.Unlock()
	}
	errs = append(errs, s.rt.Close(ctx))
	s.cache.Close()
	return errors.Join(errs...)
}

// runLog opens the kept runs of the function name. A file that does not read is logged
// and the function starts with no runs.
func (s *Server) runLog(name string) *runLog {
	l, err := openRunLog(s.opts.Dir, name)
	if err != nil {
		s.opts.Logger.Warn().Err(err).Str("function", name).Msg("function: the kept runs do not read")
	}
	l.report = func(err error) {
		s.opts.Logger.Warn().Err(err).Str("function", name).Msg("function: the runs are not written")
	}
	return l
}

// errNoName answers a request that names no function.
var errNoName = status.Error(codes.InvalidArgument, "give the function's name")

func (s *Server) get(name string) (*entry, error) {
	if name == "" {
		return nil, errNoName
	}
	s.mu.RLock()
	e := s.fns[name]
	s.mu.RUnlock()
	if e == nil {
		return nil, status.Errorf(codes.NotFound, "no function %q", name)
	}
	return e, nil
}

// IsBuiltin reports whether name is one of the server's built-ins, which need no Start.
func (s *Server) IsBuiltin(name string) bool { return s.builtinNamed(name) }

// builtinNamed says whether a built-in has the name.
func (s *Server) builtinNamed(name string) bool {
	return slices.ContainsFunc(s.opts.Builtins, func(b Builtin) bool { return b.Name == name })
}

// List lists the functions, by name, that match the request's filters, with the facets
// of those that match its query.
func (s *Server) List(_ context.Context, req *functionv1.ListRequest) (*functionv1.ListResponse, error) {
	s.mu.RLock()
	all := make([]*functionv1.FunctionInfo, 0, len(s.fns))
	for _, e := range s.fns {
		all = append(all, info(e))
	}
	s.mu.RUnlock()
	found := slices.DeleteFunc(all, func(f *functionv1.FunctionInfo) bool { return !matches(f, req.GetQuery()) })
	// keep says whether f passes every filter but the one on field skip.
	keep := func(f *functionv1.FunctionInfo, skip string) bool {
		return (skip == "category" || req.GetCategory() == "" || f.GetCategory() == req.GetCategory()) &&
			(skip == "kind" || req.GetKind() == "" || f.GetKind() == req.GetKind()) &&
			(skip == "tag" || req.GetTag() == "" || slices.Contains(f.GetTags(), req.GetTag()))
	}
	// A field's facets count the functions that pass the other fields' filters, so the
	// counts follow the filters and a chosen field still shows its other values.
	resp := &functionv1.ListResponse{}
	for _, field := range []string{"category", "kind", "tag"} {
		resp.Facets = append(resp.Facets, facets(slices.DeleteFunc(slices.Clone(found), func(f *functionv1.FunctionInfo) bool { return !keep(f, field) }), field)...)
	}
	for _, f := range found {
		if keep(f, "") {
			resp.Functions = append(resp.Functions, f)
		}
	}
	slices.SortFunc(resp.Functions, func(a, b *functionv1.FunctionInfo) int { return compare(a.GetName(), b.GetName()) })
	return resp, nil
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Get gets one function.
func (s *Server) Get(_ context.Context, req *functionv1.GetRequest) (*functionv1.GetResponse, error) {
	e, err := s.get(req.GetName())
	if err != nil {
		return nil, err
	}
	return &functionv1.GetResponse{Function: info(e)}, nil
}

// source is where Add and Test take a function from: one of a folder, an upload or a
// fetch, as their requests' oneof gives it.
type source struct {
	folder *string
	upload *functionv1.Upload
	fetch  *functionv1.Fetch
}

// compile reads the function of src and compiles it. The caller closes fn.
func (s *Server) compile(ctx context.Context, src source) (m *Manifest, manifest, module []byte, fn *Function, err error) {
	switch {
	case src.folder != nil:
		if !s.allowLocal.Load() {
			return nil, nil, nil, nil, protocol.ReasonStatus(codes.PermissionDenied, protocol.ReasonFolderOnRemote, "a function from a folder on the server is off while the gateway accepts remote clients (protocol.allow_remote); upload or fetch it", nil)
		}
		if manifest, module, err = readFolder(*src.folder, s.localRootsList()); err != nil {
			return nil, nil, nil, nil, err
		}
	case src.upload != nil:
		manifest, module = src.upload.GetManifest(), src.upload.GetModule()
	case src.fetch != nil:
		manifest = src.fetch.GetManifest()
		if module, err = s.download(ctx, src.fetch); err != nil {
			return nil, nil, nil, nil, err
		}
	default:
		return nil, nil, nil, nil, status.Error(codes.InvalidArgument, "give a folder, an upload or a fetch")
	}
	if len(module) > MaxModuleBytes {
		return nil, nil, nil, nil, status.Errorf(codes.InvalidArgument, "the module is %d bytes, more than %d", len(module), MaxModuleBytes)
	}
	if m, err = ParseManifest(manifest); err != nil {
		return nil, nil, nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if s.builtinNamed(m.Name) {
		return nil, nil, nil, nil, status.Errorf(codes.AlreadyExists, "%q is a built-in function; give yours another name", m.Name)
	}
	if fn, err = s.rt.Compile(ctx, m, module); err != nil {
		return nil, nil, nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return m, manifest, module, fn, nil
}

// download gets the module of a fetch: https, or http while the server takes no remote
// clients, at most MaxModuleBytes, and the module_sha256 when it is given.
func (s *Server) download(ctx context.Context, f *functionv1.Fetch) ([]byte, error) {
	u, err := url.Parse(f.GetModuleUrl())
	if err != nil || u.Host == "" {
		return nil, status.Errorf(codes.InvalidArgument, "module_url %q is not a URL", f.GetModuleUrl())
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !s.allowLocal.Load()) {
		return nil, status.Error(codes.InvalidArgument, "module_url must be https; http only while the gateway takes no remote clients")
	}
	want := strings.ToLower(f.GetModuleSha256())
	if b, err := hex.DecodeString(want); want != "" && (err != nil || len(b) != sha256.Size) {
		return nil, status.Errorf(codes.InvalidArgument, "module_sha256 %q is not a hex SHA-256", f.GetModuleSha256())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	client := s.opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	// A fetch reaches the host it names and no other: whoever may add a function chooses the
	// address, so a redirect to another host would let a server it controls aim the fetch at
	// one it did not name (atlas/rfc/0047, "What source.write reaches").
	// Host and scheme must match the address given; redirect.Policy holds the host rule and
	// the hop limit, the Scheme hook the exact scheme.
	policy := redirect.Policy{Scheme: func(t *url.URL) error {
		if t.Scheme != u.Scheme {
			return redirect.ErrCrossHost
		}
		return nil
	}}
	c := policy.Client(client)
	if prev := client.CheckRedirect; prev != nil {
		c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
			if err := policy.Check(r, via); err != nil {
				return err
			}
			return prev(r, via)
		}
	}
	resp, err := c.Do(req)
	if errors.Is(err, redirect.ErrCrossHost) {
		return nil, status.Errorf(codes.FailedPrecondition, "downloading the module: %s redirects to another host, which a fetch does not follow; give the final address", u.Redacted())
	}
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "downloading the module: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, status.Errorf(codes.FailedPrecondition, "downloading the module: %s answered %s", u.Redacted(), resp.Status)
	}
	module, err := io.ReadAll(io.LimitReader(resp.Body, MaxModuleBytes+1))
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "downloading the module: %v", err)
	}
	if len(module) > MaxModuleBytes {
		return nil, status.Errorf(codes.InvalidArgument, "the module is more than %d bytes", MaxModuleBytes)
	}
	if sum := sha256.Sum256(module); want != "" && hex.EncodeToString(sum[:]) != want {
		return nil, status.Errorf(codes.InvalidArgument, "the module's SHA-256 is %x, not module_sha256 %s", sum, want)
	}
	return module, nil
}

// Add adds a function from a local folder, an upload or a fetch.
func (s *Server) Add(ctx context.Context, req *functionv1.AddRequest) (*functionv1.AddResponse, error) {
	var src source
	switch x := req.GetSource().(type) {
	case *functionv1.AddRequest_Folder:
		src.folder = &x.Folder
	case *functionv1.AddRequest_Upload:
		src.upload = x.Upload
	case *functionv1.AddRequest_Fetch:
		src.fetch = x.Fetch
	}
	m, manifest, module, fn, err := s.compile(ctx, src)
	if err != nil {
		return nil, err
	}

	s.add.Lock()
	defer s.add.Unlock()
	s.mu.RLock()
	old := s.fns[m.Name]
	s.mu.RUnlock()
	if old != nil && !req.GetReplace() {
		return nil, closing(ctx, fn, codes.AlreadyExists, fmt.Sprintf("a function %q exists; set replace to replace it", m.Name))
	}
	if err := s.write(m, manifest, module); err != nil {
		return nil, closing(ctx, fn, codes.Internal, err.Error())
	}
	e := &entry{fn: fn, added: time.Now()}
	if old != nil {
		e.runs = old.runs
	} else {
		e.runs = s.runLog(m.Name)
	}
	s.mu.Lock()
	s.fns[m.Name] = e
	s.notify()
	s.mu.Unlock()
	if old != nil {
		old.use.Lock() // wait for its calls
		_ = old.fn.Close(context.WithoutCancel(ctx))
		old.use.Unlock()
	}
	return &functionv1.AddResponse{Function: info(e), Replaced: old != nil}, nil
}

// readFolder reads a function's manifest and module from a folder on this machine, within
// roots when roots is non-empty (protocol.local_roots).
func readFolder(raw string, roots []string) (manifest, module []byte, err error) {
	dir, err := config.LocalFolder(raw, roots)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, status.Errorf(codes.InvalidArgument, "no folder %s", raw)
	}
	if err != nil {
		return nil, nil, status.Errorf(codes.InvalidArgument, "cannot open the folder %s", raw)
	}
	defer func() { _ = root.Close() }()
	if manifest, err = root.ReadFile(ManifestFile); errors.Is(err, fs.ErrNotExist) {
		return nil, nil, status.Errorf(codes.InvalidArgument, "no %s in %s", ManifestFile, raw)
	} else if err != nil {
		return nil, nil, status.Errorf(codes.InvalidArgument, "cannot read %s in %s", ManifestFile, raw)
	}
	m, err := ParseManifest(manifest)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	st, err := root.Stat(path.Clean(m.Module))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, status.Errorf(codes.FailedPrecondition, "the module %s is not in %s: build it first (function.yaml says how)", m.Module, raw)
	}
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if st.Size() > MaxModuleBytes {
		return nil, nil, status.Errorf(codes.InvalidArgument, "the module is %d bytes, more than %d", st.Size(), MaxModuleBytes)
	}
	if module, err = root.ReadFile(path.Clean(m.Module)); err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return manifest, module, nil
}

// write puts a function's files in Dir/<name>, replacing what was there in one rename.
func (s *Server) write(m *Manifest, manifest, module []byte) error {
	if err := os.MkdirAll(s.opts.Dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(s.opts.Dir, ".add-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	mod := filepath.Join(tmp, filepath.FromSlash(path.Clean(m.Module)))
	if err := os.MkdirAll(filepath.Dir(mod), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(mod, module, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, ManifestFile), manifest, 0o600); err != nil {
		return err
	}
	dst := filepath.Join(s.opts.Dir, m.Name)
	// context.Background(): a cancel must not cut the swap or its rollback short.
	gone := dst + ".old-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := retry.Rename(context.Background(), dst, gone); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := retry.Rename(context.Background(), tmp, dst); err != nil {
		_ = retry.Rename(context.Background(), gone, dst)
		return err
	}
	return os.RemoveAll(gone)
}

// Remove removes a function and its folder.
func (s *Server) Remove(ctx context.Context, req *functionv1.RemoveRequest) (*functionv1.RemoveResponse, error) {
	s.add.Lock()
	defer s.add.Unlock()
	e, err := s.get(req.GetName())
	if err != nil {
		return nil, err
	}
	if e.builtin != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "%q is a built-in function; it cannot be removed", req.GetName())
	}
	if err := os.RemoveAll(filepath.Join(s.opts.Dir, e.fn.Manifest.Name)); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := e.runs.remove(); err != nil {
		s.opts.Logger.Warn().Err(err).Str("function", e.fn.Manifest.Name).Msg("function: the runs are not removed")
	}
	s.mu.Lock()
	delete(s.fns, e.fn.Manifest.Name)
	s.notify()
	s.mu.Unlock()
	e.use.Lock()
	_ = e.fn.Close(context.WithoutCancel(ctx))
	e.use.Unlock()
	return &functionv1.RemoveResponse{}, nil
}

// Call runs a function over the rows of the request and keeps the run.
func (s *Server) Call(ctx context.Context, req *functionv1.CallRequest) (*functionv1.CallResponse, error) {
	e, err := s.get(req.GetName())
	if err != nil {
		return nil, err
	}
	if len(req.GetRepositories()) > 0 {
		return s.callAcross(ctx, e, req)
	}
	// A built-in reads no commit as HEAD, so it resolves HEAD here: the answer then has a
	// full commit id and is cached like any other. Without it a call at HEAD ran every time,
	// 0.7 to 1.5 s for explain_symbol against about 70 ms at an id (study 0031, G7).
	if e.builtin != nil {
		if err := e.builtin.refuseCommit(req.GetCommitOid()); err != nil {
			return nil, err
		}
	}
	if e.builtin != nil && req.GetRepository() == "" {
		repo, err := s.argRepo(ctx, e.builtin, req.GetCommitOid(), req.GetArgs())
		if err != nil {
			return nil, err
		}
		if repo != "" {
			req = proto.CloneOf(req)
			req.Repository = repo
		}
	}
	rev := req.GetCommitOid()
	if e.builtin != nil && rev == "" && req.GetRepository() != "" {
		rev = "HEAD"
	}
	repo, commit, err := s.resolve(ctx, req.GetRepository(), rev)
	if err != nil {
		return nil, err
	}
	if repo != req.GetRepository() || commit != req.GetCommitOid() {
		req = proto.CloneOf(req)
		req.Repository, req.CommitOid = repo, commit
	}
	if e.builtin != nil {
		return s.callBuiltin(ctx, e, req)
	}
	if s.public.Load() {
		return nil, errPublic
	}
	e.use.RLock()
	out, err := s.exec(ctx, e.fn, req)
	e.use.RUnlock()
	if err != nil {
		return nil, err
	}
	s.record(e, out.GetRun())
	return out, nil
}

// errPublic refuses a wasm function in public mode.
var errPublic = status.Error(codes.PermissionDenied, "a wasm function runs code someone added, which public mode does not allow; built-ins run")

// Test compiles the function of the request, calls it once and closes it. It keeps
// nothing: no function, no run, no cached output.
func (s *Server) Test(ctx context.Context, req *functionv1.TestRequest) (*functionv1.TestResponse, error) {
	if s.public.Load() {
		return nil, errPublic
	}
	var src source
	switch x := req.GetSource().(type) {
	case *functionv1.TestRequest_Folder:
		src.folder = &x.Folder
	case *functionv1.TestRequest_Upload:
		src.upload = x.Upload
	case *functionv1.TestRequest_Fetch:
		src.fetch = x.Fetch
	}
	_, _, _, fn, err := s.compile(ctx, src)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fn.Close(context.WithoutCancel(ctx)) }()
	fn.dry = true
	repo, commit, err := s.resolve(ctx, req.GetRepository(), req.GetCommitOid())
	if err != nil {
		return nil, err
	}
	out, err := s.exec(ctx, fn, &functionv1.CallRequest{
		Name: fn.Manifest.Name, Repository: repo, CommitOid: commit,
		Args: req.GetArgs(), Rows: req.GetRows(), Input: req.GetInput(),
	})
	if err != nil {
		return nil, err
	}
	return &functionv1.TestResponse{Rows: out.GetRows(), Logs: out.GetLogs(), Error: out.GetError(), Cached: out.GetCached(), Run: out.GetRun()}, nil
}

// exec runs the wasm function fn over the rows of req and answers with its run, which the
// caller keeps or not. A call of a kept function holds its entry's use for reading.
func (s *Server) exec(ctx context.Context, fn *Function, req *functionv1.CallRequest) (*functionv1.CallResponse, error) {
	input := req.GetInput()
	var err error
	var rowsIn int64
	switch {
	case req.GetRows() != nil && len(input) > 0:
		return nil, status.Error(codes.InvalidArgument, "give rows or input, not both")
	case req.GetRows() != nil:
		if input, err = BatchToIPC(req.GetRows()); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "rows: %v", err)
		}
		rowsIn = req.GetRows().GetRows()
	case len(input) > 0:
		recs, err := readInput(input)
		for _, r := range recs {
			rowsIn += r.NumRows()
		}
		release(recs)
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "input: %v", err)
		}
	}

	args, err := checkArgs(fn.Manifest.Name, fn.Manifest.Params, req.GetArgs())
	if err != nil {
		return nil, err
	}
	started := time.Now()
	resp, err := s.rt.Run(ctx, fn, &functionv1.RunRequest{
		Repository: req.GetRepository(), CommitOid: req.GetCommitOid(), Args: args, Input: input,
	})
	took := time.Since(started)
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, status.Error(codes.Internal, err.Error())
	}

	out := &functionv1.CallResponse{Logs: resp.GetLogs(), Error: resp.GetError(), Cached: resp.GetCached()}
	if out.Error == nil {
		if out.Rows, err = IPCToBatch(resp.GetOutput()); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
	}
	run := &functionv1.FunctionRun{
		Function: fn.Manifest.Name, Version: fn.Version, Status: "ok",
		Error: out.GetError(), Logs: out.GetLogs(), RowsIn: rowsIn, RowsOut: out.GetRows().GetRows(),
		Cached: out.GetCached(), StartedAt: timestamppb.New(started), DurationMs: took.Milliseconds(),
		Repository: req.GetRepository(),
	}
	if run.Error != nil {
		run.Status = "failed"
	}
	out.Run = run
	return out, nil
}

// record gives a run of e its id, keeps it and wakes every WatchRuns. A run that cannot be
// written is still kept in memory, and the next one writes the file again.
func (s *Server) record(e *entry, run *functionv1.FunctionRun) {
	e.runs.add(run)
	s.mu.Lock()
	if !s.closed {
		s.notify()
	}
	s.mu.Unlock()
}

// ListRuns lists the last runs of a function, newest first.
func (s *Server) ListRuns(_ context.Context, req *functionv1.ListRunsRequest) (*functionv1.ListRunsResponse, error) {
	e, err := s.get(req.GetName())
	if err != nil {
		return nil, err
	}
	return &functionv1.ListRunsResponse{Runs: e.runs.list()}, nil
}

// WatchRuns streams the runs of a function: first those ListRuns lists, then each run as
// it is recorded; all of them again, with reset, when the function is replaced. It ends
// with NOT_FOUND when the function is removed, and without an error when the server closes.
func (s *Server) WatchRuns(req *functionv1.WatchRunsRequest, stream grpc.ServerStreamingServer[functionv1.WatchRunsResponse]) error {
	if req.GetName() == "" {
		return errNoName
	}
	ctx := stream.Context()
	var cur *entry
	var last uint64 // the id of the newest run sent
	for {
		s.mu.RLock()
		changed, closed, e := s.changed.C(), s.closed, s.fns[req.GetName()]
		s.mu.RUnlock()
		switch {
		case closed:
			return nil
		case e == nil:
			return status.Errorf(codes.NotFound, "no function %q", req.GetName())
		}
		runs := e.runs.list()
		msg := &functionv1.WatchRunsResponse{Reset_: e != cur}
		for _, r := range runs {
			if !msg.Reset_ && runSeq(r) <= last {
				break
			}
			msg.Runs = append(msg.Runs, r)
		}
		cur = e
		if len(runs) > 0 {
			last = runSeq(runs[0])
		}
		if msg.Reset_ || len(msg.Runs) > 0 {
			if err := stream.Send(msg); err != nil {
				return err
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil
		}
	}
}

// notify wakes every WatchRuns. s.mu is held for writing.
func (s *Server) notify() { s.changed.Notify() }

// GetRun gets one run of a function.
func (s *Server) GetRun(_ context.Context, req *functionv1.GetRunRequest) (*functionv1.GetRunResponse, error) {
	e, err := s.get(req.GetName())
	if err != nil {
		return nil, err
	}
	for _, r := range e.runs.list() {
		if r.GetId() == req.GetId() {
			return &functionv1.GetRunResponse{Run: r}, nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "no run %q of %s; the server keeps the last %d", req.GetId(), req.GetName(), MaxRuns)
}

// columnInfo is cs as FunctionInfo gives them.
func columnInfo(cs Columns) []*functionv1.OutputColumn {
	out := make([]*functionv1.OutputColumn, len(cs))
	for i, c := range cs {
		out[i] = &functionv1.OutputColumn{Name: c.Name, Type: functionv1.ColumnType(c.Type), Description: c.Description}
	}
	return out
}

// closing closes a function Add compiled but did not keep, and returns the status for
// code and msg. A failed close goes into the message, not around the status, so the
// message stays plain text on every surface.
func closing(ctx context.Context, fn *Function, code codes.Code, msg string) error {
	if err := fn.Close(ctx); err != nil {
		msg += "; closing the compiled module: " + err.Error()
	}
	return status.Error(code, msg)
}

// info is what Get says of a function.
func info(e *entry) *functionv1.FunctionInfo {
	if e.builtin != nil {
		return builtinInfo(e.builtin)
	}
	m := e.fn.Manifest
	return &functionv1.FunctionInfo{
		Kind: KindWASM, Title: cmp.Or(m.Title, m.Name), Description: m.Description, Category: m.Category, Tags: m.Tags,
		Params: paramInfo(m.Params), Name: m.Name, Version: e.fn.Version, Trigger: m.TriggerOf(), Inputs: columnInfo(m.Input.Columns),
		InputColumns: m.Input.Columns.Names(), MatchLanguages: m.Input.Match.Language, MatchPaths: m.Input.Match.Paths,
		MatchMaxBytes: int64(m.Input.Match.MaxBytes), OutputTable: m.Output.Table, OutputColumns: columnInfo(m.Output.Columns),
		Grants: m.Grants, MemoryBytes: int64(m.Limits.Memory), DeadlineMs: m.Limits.DeadlinePerBatch.Milliseconds(),
		BatchRows: int32(m.Limits.BatchRows), ModuleBytes: int64(e.fn.ModuleBytes), //nolint:gosec // batch_rows is checked small
		AddedAt: timestamppb.New(e.added),
	}
}
