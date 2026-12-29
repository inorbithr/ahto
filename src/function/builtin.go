package function

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/protocol"
)

// Kinds of function, as FunctionInfo.kind says them.
const (
	KindWASM    = "wasm"
	KindBuiltin = "builtin"
)

// Categories of functions, built-in or wasm.
const (
	CategoryObservability = "observability"
	CategorySecurity      = "security"
	CategoryQuality       = "quality"
	CategoryDependencies  = "dependencies"
	CategoryHistory       = "history"
)

// Categories are the categories a function may name.
var Categories = []string{CategoryObservability, CategorySecurity, CategoryQuality, CategoryDependencies, CategoryHistory}

// Param types.
const (
	ParamString = "string"
	ParamInt    = "int"
	ParamPath   = "path"
	ParamChoice = "choice"
)

// Column types, short, for the columns a built-in declares.
const (
	Text  = functionv1.ColumnType_COLUMN_TYPE_VARCHAR
	Int   = functionv1.ColumnType_COLUMN_TYPE_INT64
	Uint  = functionv1.ColumnType_COLUMN_TYPE_UINT64
	Float = functionv1.ColumnType_COLUMN_TYPE_FLOAT64
	Bool  = functionv1.ColumnType_COLUMN_TYPE_BOOLEAN
)

// MaxBuiltinRows is the most rows a Call of a built-in answers. The Arrow route streams
// every row.
const MaxBuiltinRows = DefaultQueryRowLimit

// Param is one named argument of a function: a built-in declares it in Go, a wasm
// function in function.yaml under params. One check serves both (checkArgs).
type Param struct {
	Name        string   `yaml:"name"`
	Type        string   `yaml:"type"` // string, int, path or choice
	Description string   `yaml:"description"`
	Default     string   `yaml:"default"`
	Required    bool     `yaml:"required"`
	Choices     []string `yaml:"choices"`
	// Min and Max bound an int; both zero means no bound.
	Min int `yaml:"min"`
	Max int `yaml:"max"`
}

// Col is one column a built-in answers.
type Col struct {
	Name        string
	Type        functionv1.ColumnType
	Description string
}

// BuiltinCall is what a built-in runs with: the repository, the commit ("" for the head)
// and every param, the defaults filled in.
type BuiltinCall struct {
	Repository string
	Commit     string
	Args       map[string]string
}

// Int is an int param. Call checked it, so it parses.
func (c BuiltinCall) Int(name string) int {
	n, _ := strconv.Atoi(c.Args[name])
	return n
}

// Builtin is a function the server ships: Go code over the lake rather than a module.
// It takes no rows; it reads the repository at the commit itself.
type Builtin struct {
	Name        string
	Title       string
	Description string
	Category    string
	Tags        []string
	Params      []Param
	Columns     []Col
	// Pure says the answer depends only on the repository, the commit and the args, so a
	// call at a full commit id is cached. An answer that reads advisories is pure only
	// with a Version that changes with them.
	Pure bool
	// Version, when set, names the lake data beyond the commit that a pure answer reads,
	// such as the advisory files. It joins the cache key, so a new version is a miss. It is
	// asked with the repository of the call.
	Version func(repository string) string
	// NoRepository says the built-in reads no repository, such as the agent run table, so
	// a call names none.
	NoRepository bool
	// OptionalRepository says the built-in reads every repository, such as repo_summary,
	// unless a call names one (or repositories). It always reads the head, so a call that
	// names a commit is refused (refuseCommit).
	OptionalRepository bool
	// FileText, when set, names the arg of a call that asks for lines of files, "" when the
	// call asks for none. Such a call is refused where the gateway refuses the file rpc.
	FileText func(call BuiltinCall) string
	// Run answers the rows. The caller releases the reader.
	Run func(ctx context.Context, call BuiltinCall) (array.RecordReader, error)
}

var commitRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// refuseCommit refuses the commit a caller sent to a built-in that reads no repository or
// every one: it answers the head. It reads the caller's commit, before resolve fills in
// the head's id, so a call that names only a repository is not refused for it.
func (b *Builtin) refuseCommit(commit string) error {
	if commit != "" && (b.NoRepository || b.OptionalRepository) {
		return status.Errorf(codes.InvalidArgument, "%s reads each repository's head and takes no commit", b.Name)
	}
	return nil
}

// check fills the defaults of call's args and checks them against b's params.
func (b *Builtin) check(repository, commit string, args map[string]string) (BuiltinCall, error) {
	call := BuiltinCall{Repository: repository, Commit: commit, Args: map[string]string{}}
	// The args are checked first: a wrong arg is the more useful answer than a missing
	// repository, since it names the args the function takes.
	var err error
	if call.Args, err = checkArgs(b.Name, b.Params, args); err != nil {
		return call, err
	}
	if repository == "" && !b.NoRepository && !b.OptionalRepository {
		return call, status.Errorf(codes.InvalidArgument, "%s needs a repository", b.Name)
	}
	return call, nil
}

// checkArgs fills the defaults of args and checks them against params, for the function
// fn: a built-in's or a wasm manifest's. An arg no param names is refused.
func checkArgs(fn string, params []Param, args map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k := range args {
		if !slices.ContainsFunc(params, func(p Param) bool { return p.Name == k }) {
			return out, status.Errorf(codes.InvalidArgument, "%s takes no arg %q; it takes %s", fn, k, paramNames(params))
		}
	}
	for _, p := range params {
		v, ok := args[p.Name]
		v = strings.TrimSpace(v)
		if !ok || v == "" {
			if p.Required {
				return out, status.Errorf(codes.InvalidArgument, "%s needs the arg %q", fn, p.Name)
			}
			v = p.Default
		}
		v, err := checkValue(p, v)
		if err != nil {
			return out, status.Errorf(codes.InvalidArgument, "%s: %v", fn, err)
		}
		out[p.Name] = v
	}
	return out, nil
}

// checkValue checks one value of p and returns it as the function gets it.
func checkValue(p Param, v string) (string, error) {
	switch p.Type {
	case ParamInt:
		if v == "" {
			break
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return v, fmt.Errorf("%s is a whole number, not %q", p.Name, v)
		}
		if (p.Min != 0 || p.Max != 0) && (n < p.Min || n > p.Max) {
			return v, fmt.Errorf("%s is from %d to %d", p.Name, p.Min, p.Max)
		}
	case ParamChoice:
		if v != "" && !slices.Contains(p.Choices, v) {
			return v, fmt.Errorf("%s is one of %s", p.Name, strings.Join(p.Choices, ", "))
		}
	case ParamPath:
		v = strings.Trim(v, "/")
	}
	return v, nil
}

// checkMeta checks what a function says of itself, built-in or wasm: its category, its
// tags and its params' definitions. It returns every problem.
func checkMeta(category string, tags []string, params []Param) []error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if category != "" && !slices.Contains(Categories, category) {
		bad("category %q: want %s", category, strings.Join(Categories, ", "))
	}
	if dup := duplicate(tags); dup != "" {
		bad("tags: %s twice", dup)
	}
	names := make([]string, len(params))
	for i, p := range params {
		names[i] = p.Name
		at := fmt.Sprintf("params %q", p.Name)
		if !nameRE.MatchString(p.Name) {
			bad("%s: want lower case letters, digits and _, starting with a letter", at)
		}
		switch p.Type {
		case ParamString, ParamInt, ParamPath:
			if len(p.Choices) > 0 {
				bad("%s: only a choice has choices", at)
			}
		case ParamChoice:
			if len(p.Choices) == 0 {
				bad("%s: a choice needs choices", at)
			}
		default:
			bad("%s: type %q: want string, int, path or choice", at, p.Type)
		}
		if p.Type != ParamInt && (p.Min != 0 || p.Max != 0) {
			bad("%s: only an int has min and max", at)
		} else if p.Min > p.Max {
			bad("%s: min %d is above max %d", at, p.Min, p.Max)
		}
		if p.Required && p.Default != "" {
			bad("%s: a required param has no default", at)
		}
		if p.Default != "" {
			if _, err := checkValue(p, p.Default); err != nil {
				bad("%s: default: %v", at, err)
			}
		}
	}
	if dup := duplicate(names); dup != "" {
		bad("params: %s twice", dup)
	}
	return errs
}

func paramNames(params []Param) string {
	if len(params) == 0 {
		return "none"
	}
	names := make([]string, len(params))
	for i, p := range params {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

// mayRead refuses a call that asks for lines of files where the gateway refuses the file rpc.
func (b *Builtin) mayRead(ctx context.Context, call BuiltinCall) error {
	if b.FileText == nil {
		return nil
	}
	why := protocol.FromGateway(ctx, protocol.MDNoFiles)
	if why == "" {
		return nil
	}
	if part := b.FileText(call); part != "" {
		return status.Errorf(codes.PermissionDenied, "%s answers lines of files, and %s denies source.GetFile (source_get_file) here; ask without it", part, why)
	}
	return nil
}

// cacheKey is the key of a call's answer, "" when it is not cached.
func (b *Builtin) cacheKey(call BuiltinCall) string {
	if !b.Pure || !commitRE.MatchString(call.Commit) {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s\x00%s\x00%s", b.Name, call.Repository, call.Commit)
	for _, k := range slices.Sorted(maps.Keys(call.Args)) {
		fmt.Fprintf(&sb, "\x00%s=%s", k, call.Args[k])
	}
	if b.Version != nil {
		sb.WriteString("\x00v=" + b.Version(call.Repository))
	}
	return sb.String()
}

// Stream runs a built-in by name and returns its reader, every row, for the Arrow route.
// The run is recorded when the reader is released, with the rows it gave.
func (s *Server) Stream(ctx context.Context, name, repository, commit string, args map[string]string) (array.RecordReader, error) {
	e, err := s.get(name)
	if err != nil {
		return nil, err
	}
	if e.builtin == nil {
		return nil, status.Errorf(codes.FailedPrecondition, "%s is a wasm function; call it with Call", name)
	}
	if err = e.builtin.refuseCommit(commit); err != nil {
		return nil, err
	}
	if repository == "" {
		if repository, err = s.argRepo(ctx, e.builtin, commit, args); err != nil {
			return nil, err
		}
	}
	if repository, commit, err = s.resolve(ctx, repository, commit); err != nil {
		return nil, err
	}
	call, err := e.builtin.check(repository, commit, args)
	if err != nil {
		return nil, err
	}
	if err = e.builtin.mayRead(ctx, call); err != nil {
		return nil, err
	}
	started := time.Now()
	rr, err := e.builtin.Run(ctx, call)
	if err != nil {
		s.record(e, s.builtinRun(e, call, started, 0, err, false))
		return nil, builtinError(ctx, err)
	}
	return &countingReader{RecordReader: rr, done: func(rows int64, err error) {
		s.record(e, s.builtinRun(e, call, started, rows, err, false))
	}}, nil
}

// callBuiltin answers a Call of a built-in: at most MaxBuiltinRows rows, cached when the
// built-in is pure and the commit is a full id.
func (s *Server) callBuiltin(ctx context.Context, e *entry, req *functionv1.CallRequest) (*functionv1.CallResponse, error) {
	if req.GetRows() != nil || len(req.GetInput()) > 0 {
		return nil, status.Errorf(codes.InvalidArgument, "%s is a built-in; it reads the lake itself and takes no rows", e.builtin.Name)
	}
	call, err := e.builtin.check(req.GetRepository(), req.GetCommitOid(), req.GetArgs())
	if err != nil {
		return nil, err
	}
	// Before the kept answer: one surface may keep what another must not get.
	if err = e.builtin.mayRead(ctx, call); err != nil {
		return nil, err
	}
	started := time.Now()
	key := e.builtin.cacheKey(call)
	if b, ok := s.builtinCache.get(key); ok {
		run := s.builtinRun(e, call, started, b.GetRows(), nil, true)
		s.record(e, run)
		return &functionv1.CallResponse{Rows: b, Cached: true, Run: run}, nil
	}
	rr, err := e.builtin.Run(ctx, call)
	if err != nil {
		s.record(e, s.builtinRun(e, call, started, 0, err, false))
		return nil, builtinError(ctx, err)
	}
	b, more, err := readBatch(rr, MaxBuiltinRows)
	rr.Release()
	if err != nil {
		s.record(e, s.builtinRun(e, call, started, 0, err, false))
		return nil, builtinError(ctx, err)
	}
	out := &functionv1.CallResponse{Rows: b}
	if more {
		out.Logs = []string{fmt.Sprintf("the answer has more than %d rows; it is cut there. The Arrow route streams every row.", MaxBuiltinRows)}
	} else if key == e.builtin.cacheKey(call) {
		// What the answer is of changed while it was computed: it is given, not kept.
		s.builtinCache.put(key, b)
	}
	out.Run = s.builtinRun(e, call, started, b.GetRows(), nil, false)
	out.Run.Logs = out.Logs
	s.record(e, out.Run)
	return out, nil
}

// MaxRepositories is the most repositories one Call compares.
const MaxRepositories = 50

// acrossWorkers is how many repositories a comparison reads at once.
const acrossWorkers = 4

// callAcross answers a Call that names repositories: the built-in runs once per
// repository, each at its head and through Call, so each run is resolved, cached and
// kept on its own. The answer is one table, a column named repository first, in the
// order given, cut at MaxBuiltinRows.
func (s *Server) callAcross(ctx context.Context, e *entry, req *functionv1.CallRequest) (*functionv1.CallResponse, error) {
	if e.builtin == nil {
		return nil, status.Errorf(codes.InvalidArgument, "%s is a wasm function; repositories compares built-ins only", req.GetName())
	}
	if e.builtin.NoRepository {
		return nil, status.Errorf(codes.InvalidArgument, "%s reads no repository, so there is nothing to compare", e.builtin.Name)
	}
	if req.GetRepository() != "" || req.GetCommitOid() != "" {
		return nil, status.Error(codes.InvalidArgument, "give repositories, or repository and commit_oid, not both")
	}
	var repos []string
	for _, r := range req.GetRepositories() {
		if r = strings.TrimSpace(r); r != "" && !slices.Contains(repos, r) {
			repos = append(repos, r)
		}
	}
	if len(repos) == 0 {
		return nil, status.Error(codes.InvalidArgument, "repositories names no repository")
	}
	if len(repos) > MaxRepositories {
		return nil, status.Errorf(codes.InvalidArgument, "repositories names %d repositories; at most %d", len(repos), MaxRepositories)
	}
	started := time.Now()
	outs := make([]*functionv1.CallResponse, len(repos))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(acrossWorkers)
	for i, repo := range repos {
		g.Go(func() error {
			one := proto.CloneOf(req)
			one.Repositories, one.Repository = nil, repo
			out, err := s.Call(gctx, one)
			if err != nil {
				st, _ := status.FromError(builtinError(gctx, err))
				return status.Errorf(st.Code(), "%s: %s", repo, st.Message())
			}
			outs[i] = out
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	rows, cut, err := mergeAcross(repos, outs, MaxBuiltinRows)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%s: %v", e.builtin.Name, err)
	}
	out := &functionv1.CallResponse{Rows: rows, Cached: true}
	for _, o := range outs {
		out.Cached = out.Cached && o.GetCached()
		out.Logs = append(out.Logs, o.GetLogs()...)
	}
	if cut {
		out.Logs = append(out.Logs, fmt.Sprintf("the answer has more than %d rows; it is cut there. Ask fewer repositories, or each one on its own.", MaxBuiltinRows))
	}
	// Each repository's run is kept by its own Call; this one only sums them.
	out.Run = &functionv1.FunctionRun{
		Function: e.builtin.Name, Version: KindBuiltin, Status: "ok", RowsOut: rows.GetRows(),
		Cached: out.Cached, StartedAt: timestamppb.New(started), DurationMs: time.Since(started).Milliseconds(),
		Logs: out.Logs,
	}
	return out, nil
}

// mergeAcross joins one answer per repository into one Batch, with a repository column
// first holding repos[i] for the rows of outs[i], at most limit rows. Every answer has
// the same columns, because one built-in made them.
func mergeAcross(repos []string, outs []*functionv1.CallResponse, limit int) (*functionv1.Batch, bool, error) {
	out := &functionv1.Batch{}
	repo := &functionv1.Column{Name: "repository", Type: Text}
	var cols []*functionv1.Column
	if len(outs) != len(repos) {
		return nil, false, fmt.Errorf("%d answers for %d repositories", len(outs), len(repos))
	}
	cut := false
	for i, name := range repos {
		b := outs[i].GetRows()
		if cols == nil {
			for _, c := range b.GetColumns() {
				if c.GetName() == "repository" {
					return nil, false, fmt.Errorf("the answer already has a column named repository")
				}
				cols = append(cols, &functionv1.Column{Name: c.GetName(), Type: c.GetType()})
			}
		} else if len(b.GetColumns()) != len(cols) {
			return nil, false, fmt.Errorf("%s answers %d columns, %s %d", name, len(b.GetColumns()), repos[0], len(cols))
		}
		n := int(b.GetRows())
		if room := limit - int(out.Rows); n > room {
			n, cut = room, true
		}
		if n <= 0 {
			continue
		}
		for j, c := range b.GetColumns() {
			if c.GetName() != cols[j].Name || c.GetType() != cols[j].Type {
				return nil, false, fmt.Errorf("%s answers column %d as %s %s, the others as %s %s", name, j, c.GetName(), c.GetType(), cols[j].Name, cols[j].Type)
			}
			appendRows(cols[j], c, int(out.Rows), n)
		}
		for range n {
			repo.Strings = append(repo.Strings, name)
		}
		out.Rows += int64(n)
	}
	out.Columns = append([]*functionv1.Column{repo}, cols...)
	return out, cut, nil
}

// appendRows appends the first n rows of src to dst, which holds have rows already.
func appendRows(dst, src *functionv1.Column, have, n int) {
	switch dst.Type {
	case Text:
		dst.Strings = append(dst.Strings, src.GetStrings()[:n]...)
	case functionv1.ColumnType_COLUMN_TYPE_INT32, Int:
		dst.Ints = append(dst.Ints, src.GetInts()[:n]...)
	case Float:
		dst.Floats = append(dst.Floats, src.GetFloats()[:n]...)
	case Bool:
		dst.Bools = append(dst.Bools, src.GetBools()[:n]...)
	case functionv1.ColumnType_COLUMN_TYPE_BLOB:
		dst.Blobs = append(dst.Blobs, src.GetBlobs()[:n]...)
	}
	// nulls is empty when no row is null, else one entry a row.
	if len(src.GetNulls()) == 0 {
		if dst.Nulls != nil {
			dst.Nulls = append(dst.Nulls, make([]bool, n)...)
		}
		return
	}
	if dst.Nulls == nil {
		dst.Nulls = make([]bool, have, have+n)
	}
	dst.Nulls = append(dst.Nulls, src.GetNulls()[:n]...)
}

// builtinError keeps a status error and the context's own; anything else is Internal.
func builtinError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	return status.Error(codes.Internal, err.Error())
}

func (s *Server) builtinRun(e *entry, call BuiltinCall, started time.Time, rows int64, err error, cached bool) *functionv1.FunctionRun {
	run := &functionv1.FunctionRun{
		Function: e.builtin.Name, Version: KindBuiltin, Status: "ok",
		RowsOut: rows, Cached: cached, StartedAt: timestamppb.New(started), DurationMs: time.Since(started).Milliseconds(),
		Repository: call.Repository,
	}
	if err != nil {
		run.Status = "failed"
		run.Error = &functionv1.Error{Message: err.Error()}
	}
	return run
}

// readBatch reads at most limit rows of rr into one Batch, and says whether there were more.
func readBatch(rr array.RecordReader, limit int) (*functionv1.Batch, bool, error) {
	var recs []arrow.RecordBatch
	defer func() {
		for _, r := range recs {
			r.Release()
		}
	}()
	var rows []rowRef
	more := false
	for rr.Next() {
		rec := rr.RecordBatch()
		rec.Retain()
		recs = append(recs, rec)
		for i := 0; i < int(rec.NumRows()); i++ {
			if len(rows) == limit {
				more = true
				break
			}
			rows = append(rows, rowRef{rec, i})
		}
		if more {
			break
		}
	}
	if err := rr.Err(); err != nil {
		return nil, false, err
	}
	schema := rr.Schema()
	names := make([]string, schema.NumFields())
	idx := make([]int, len(names))
	for i, f := range schema.Fields() {
		names[i], idx[i] = f.Name, i
	}
	fields := make(map[arrow.RecordBatch][]int, len(recs))
	for _, r := range recs {
		fields[r] = idx
	}
	out := toBatch(rows, names, fields)
	if len(rows) == 0 {
		for i, f := range schema.Fields() {
			out.Columns = append(out.Columns, &functionv1.Column{Name: names[i], Type: columnType(f.Type)})
		}
	}
	return out, more, nil
}

// countingReader counts the rows that pass and calls done once, on the last Release.
type countingReader struct {
	array.RecordReader
	rows int64
	once sync.Once
	done func(rows int64, err error)
	refs int64
	mu   sync.Mutex
}

func (r *countingReader) Next() bool {
	if !r.RecordReader.Next() {
		return false
	}
	r.rows += r.RecordReader.RecordBatch().NumRows()
	return true
}

func (r *countingReader) Retain() {
	r.mu.Lock()
	r.refs++
	r.mu.Unlock()
	r.RecordReader.Retain()
}

func (r *countingReader) Release() {
	r.mu.Lock()
	last := r.refs == 0
	r.refs--
	r.mu.Unlock()
	if last {
		r.once.Do(func() { r.done(r.rows, r.Err()) })
	}
	r.RecordReader.Release()
}

// batchCache keeps the answers of pure built-ins, the oldest out first: it reads with
// Peek and adds with AddIfAbsent, so the order is the order of insertion. It is bound by
// entries and by the bytes of the batches (proto.Size).
type batchCache struct{ c *lru.Cache[*functionv1.Batch] }

func newBatchCache(entries int, bytes int64) *batchCache {
	return &batchCache{c: lru.NewWith(lru.Options[*functionv1.Batch]{
		Entries: entries, Bytes: bytes,
		Size: func(b *functionv1.Batch) int64 { return int64(proto.Size(b)) },
	})}
}

func (c *batchCache) get(key string) (*functionv1.Batch, bool) {
	if key == "" {
		return nil, false
	}
	return c.c.Peek(key)
}

func (c *batchCache) put(key string, b *functionv1.Batch) {
	if key == "" {
		return
	}
	c.c.AddIfAbsent(key, b)
}

// builtinInfo is what Get says of a built-in.
func builtinInfo(b *Builtin) *functionv1.FunctionInfo {
	out := &functionv1.FunctionInfo{
		Name: b.Name, Version: KindBuiltin, Kind: KindBuiltin, Category: b.Category, Tags: b.Tags,
		Title: b.Title, Description: b.Description, Trigger: functionv1.Trigger_TRIGGER_CALL,
	}
	out.Params = paramInfo(b.Params)
	for _, c := range b.Columns {
		out.OutputColumns = append(out.OutputColumns, &functionv1.OutputColumn{Name: c.Name, Type: c.Type, Description: c.Description})
	}
	return out
}

// paramInfo is what Get says of params, built-in or wasm.
func paramInfo(params []Param) []*functionv1.Param {
	var out []*functionv1.Param
	for _, p := range params {
		out = append(out, &functionv1.Param{
			Name: p.Name, Type: p.Type, Description: p.Description, Default: p.Default, Required: p.Required, Choices: p.Choices,
		})
	}
	return out
}

// matches says whether f matches every word of query, without case.
func matches(f *functionv1.FunctionInfo, query string) bool {
	hay := strings.ToLower(strings.Join(append([]string{f.GetName(), f.GetTitle(), f.GetDescription(), f.GetCategory()}, f.GetTags()...), " "))
	for _, w := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// facets counts the values of one field (category, kind or tag) over fns, the most
// common first.
func facets(fns []*functionv1.FunctionInfo, field string) []*functionv1.Facet {
	counts := map[string]int32{}
	for _, f := range fns {
		switch {
		case field == "category" && f.GetCategory() != "":
			counts[f.GetCategory()]++
		case field == "kind":
			counts[f.GetKind()]++
		case field == "tag":
			for _, t := range f.GetTags() {
				counts[t]++
			}
		}
	}
	out := make([]*functionv1.Facet, 0, len(counts))
	for v, n := range counts {
		out = append(out, &functionv1.Facet{Field: field, Value: v, Count: n})
	}
	slices.SortFunc(out, func(a, b *functionv1.Facet) int {
		if a.GetCount() != b.GetCount() {
			return int(b.GetCount() - a.GetCount())
		}
		return compare(a.GetValue(), b.GetValue())
	})
	return out
}
