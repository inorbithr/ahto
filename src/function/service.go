package function

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/pb"
	functionv1 "github.com/inorbithr/ahto/src/pb/ahto/function/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the server's backend name in the gateway: its tools are function_<method>.
const Name = "function"

// MaxRuns is how many runs the server keeps per function, newest first.
const MaxRuns = 50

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
}

// repo is the id of a call's repository, through Repos; "" stays "".
func (s *Server) resolve(ctx context.Context, repository, commit string) (string, string, error) {
	if repository == "" && commit != "" {
		return "", "", status.Errorf(codes.InvalidArgument, "commit %s needs the repository it is a commit of", commit)
	}
	if repository == "" || s.opts.Resolve == nil {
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
	// public is public mode (SetPublic): Call runs built-ins only.
	public atomic.Bool

	builtinCache *batchCache

	// add makes Add and Remove one at a time, so the folders and the map agree.
	add sync.Mutex
	mu  sync.RWMutex
	fns map[string]*entry
	// changed is closed, and replaced, each time a function is added, replaced or removed
	// or records a run, and when the server closes; mu guards it and closed.
	changed chan struct{}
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
	cache := NewMemoryCache()
	rt, err := New(Options{Blobs: opts.Blobs, SQL: opts.SQL, Cache: cache, CompileDir: opts.CompileDir})
	if err != nil {
		return nil, err
	}
	s := &Server{opts: opts, rt: rt, cache: cache, builtinCache: newBatchCache(256), fns: map[string]*entry{}, changed: make(chan struct{})}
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
	dirs, err := os.ReadDir(s.opts.Dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.opts.Logger.Warn().Err(err).Msg("function: cannot read the functions folder")
		}
		return
	}
	for _, d := range dirs {
		if !d.IsDir() || !nameRE.MatchString(d.Name()) {
			continue
		}
		dir := filepath.Join(s.opts.Dir, d.Name())
		fn, err := s.rt.Load(ctx, dir)
		if err == nil && fn.Manifest.Name != d.Name() {
			err = errors.Join(fmt.Errorf("function: %s holds the function %s", dir, fn.Manifest.Name), fn.Close(ctx))
		}
		if err != nil {
			s.opts.Logger.Warn().Err(err).Str("function", d.Name()).Msg("function: not loaded")
			continue
		}
		if b := s.builtinNamed(d.Name()); b {
			s.opts.Logger.Warn().Str("function", d.Name()).Msg("function: not loaded; a built-in has the name")
			_ = fn.Close(ctx)
			continue
		}
		added := time.Now()
		if st, err := os.Stat(filepath.Join(dir, ManifestFile)); err == nil {
			added = st.ModTime()
		}
		s.mu.Lock()
		s.fns[d.Name()] = &entry{fn: fn, added: added, runs: s.runLog(d.Name())}
		s.notify()
		s.mu.Unlock()
	}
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

// Add adds a function from a local folder or an upload.
func (s *Server) Add(ctx context.Context, req *functionv1.AddRequest) (*functionv1.AddResponse, error) {
	var manifest, module []byte
	switch src := req.GetSource().(type) {
	case *functionv1.AddRequest_Folder:
		if !s.allowLocal.Load() {
			return nil, status.Error(codes.PermissionDenied, "adding a function from a folder on the server is off while the gateway accepts remote clients (protocol.allow_remote); upload it")
		}
		var err error
		if manifest, module, err = readFolder(src.Folder); err != nil {
			return nil, err
		}
	case *functionv1.AddRequest_Upload:
		manifest, module = src.Upload.GetManifest(), src.Upload.GetModule()
	default:
		return nil, status.Error(codes.InvalidArgument, "give a folder or an upload")
	}
	if len(module) > MaxModuleBytes {
		return nil, status.Errorf(codes.InvalidArgument, "the module is %d bytes, more than %d", len(module), MaxModuleBytes)
	}
	m, err := ParseManifest(manifest)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if s.builtinNamed(m.Name) {
		return nil, status.Errorf(codes.AlreadyExists, "%q is a built-in function; give yours another name", m.Name)
	}
	fn, err := s.rt.Compile(ctx, m, module)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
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

// readFolder reads a function's manifest and module from a folder on this machine.
func readFolder(raw string) (manifest, module []byte, err error) {
	dir, err := config.LocalFolder(raw)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	defer func() { _ = root.Close() }()
	if manifest, err = root.ReadFile(ManifestFile); err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	m, err := ParseManifest(manifest)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, err.Error())
	}
	st, err := root.Stat(path.Clean(m.Module))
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
	gone := dst + ".old-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := os.Rename(dst, gone); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(gone, dst)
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
	repo, commit, err := s.resolve(ctx, req.GetRepository(), req.GetCommitOid())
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
		return nil, status.Error(codes.PermissionDenied, "a wasm function runs code someone added, which public mode does not allow; built-ins run")
	}
	input := req.GetInput()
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

	e.use.RLock()
	fn := e.fn
	args, err := checkArgs(fn.Manifest.Name, fn.Manifest.Params, req.GetArgs())
	if err != nil {
		e.use.RUnlock()
		return nil, err
	}
	started := time.Now()
	resp, err := s.rt.Run(ctx, fn, &functionv1.RunRequest{
		Repository: req.GetRepository(), CommitOid: req.GetCommitOid(), Args: args, Input: input,
	})
	took := time.Since(started)
	e.use.RUnlock()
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
	s.record(e, run)
	out.Run = run
	return out, nil
}

// record gives a run of e its id, keeps it and wakes every WatchRuns. A run that cannot be
// written is still kept in memory, and the next one writes the file again.
func (s *Server) record(e *entry, run *functionv1.FunctionRun) {
	if err := e.runs.add(run); err != nil {
		s.opts.Logger.Warn().Err(err).Str("function", run.GetFunction()).Msg("function: the run is not written")
	}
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
		changed, closed, e := s.changed, s.closed, s.fns[req.GetName()]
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
func (s *Server) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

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
		out[i] = &functionv1.OutputColumn{Name: c.Name, Type: functionv1.ColumnType(c.Type)}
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
