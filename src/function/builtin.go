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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	functionv1 "github.com/0x19/ahto/src/pb/ahto/function/v1"
)

// Kinds of function, as FunctionInfo.kind says them.
const (
	KindWASM    = "wasm"
	KindBuiltin = "builtin"
)

// Categories of the built-in functions.
const (
	CategoryObservability = "observability"
	CategorySecurity      = "security"
	CategoryQuality       = "quality"
	CategoryDependencies  = "dependencies"
	CategoryHistory       = "history"
)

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
	Float = functionv1.ColumnType_COLUMN_TYPE_FLOAT64
	Bool  = functionv1.ColumnType_COLUMN_TYPE_BOOLEAN
)

// MaxBuiltinRows is the most rows a Call of a built-in answers. The Arrow route streams
// every row.
const MaxBuiltinRows = DefaultQueryRowLimit

// Param is one named argument of a built-in.
type Param struct {
	Name        string
	Type        string
	Description string
	Default     string
	Required    bool
	Choices     []string
	// Min and Max bound an int; zero means no bound.
	Min, Max int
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
	// call at a full commit id is cached. An answer that reads advisories is not pure.
	Pure bool
	// Run answers the rows. The caller releases the reader.
	Run func(ctx context.Context, call BuiltinCall) (array.RecordReader, error)
}

var commitRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// check fills the defaults of call's args and checks them against b's params.
func (b *Builtin) check(repository, commit string, args map[string]string) (BuiltinCall, error) {
	call := BuiltinCall{Repository: repository, Commit: commit, Args: map[string]string{}}
	if repository == "" {
		return call, status.Errorf(codes.InvalidArgument, "%s needs a repository", b.Name)
	}
	for k := range args {
		if !slices.ContainsFunc(b.Params, func(p Param) bool { return p.Name == k }) {
			return call, status.Errorf(codes.InvalidArgument, "%s takes no arg %q; it takes %s", b.Name, k, b.paramNames())
		}
	}
	for _, p := range b.Params {
		v, ok := args[p.Name]
		v = strings.TrimSpace(v)
		if !ok || v == "" {
			if p.Required {
				return call, status.Errorf(codes.InvalidArgument, "%s needs the arg %q", b.Name, p.Name)
			}
			v = p.Default
		}
		switch p.Type {
		case ParamInt:
			if v == "" {
				break
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				return call, status.Errorf(codes.InvalidArgument, "%s: %s is a whole number, not %q", b.Name, p.Name, v)
			}
			if (p.Min != 0 || p.Max != 0) && (n < p.Min || n > p.Max) {
				return call, status.Errorf(codes.InvalidArgument, "%s: %s is from %d to %d", b.Name, p.Name, p.Min, p.Max)
			}
		case ParamChoice:
			if v != "" && !slices.Contains(p.Choices, v) {
				return call, status.Errorf(codes.InvalidArgument, "%s: %s is one of %s", b.Name, p.Name, strings.Join(p.Choices, ", "))
			}
		case ParamPath:
			v = strings.Trim(v, "/")
		}
		call.Args[p.Name] = v
	}
	return call, nil
}

func (b *Builtin) paramNames() string {
	if len(b.Params) == 0 {
		return "none"
	}
	names := make([]string, len(b.Params))
	for i, p := range b.Params {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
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
	call, err := e.builtin.check(repository, commit, args)
	if err != nil {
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
	} else {
		s.builtinCache.put(key, b)
	}
	out.Run = s.builtinRun(e, call, started, b.GetRows(), nil, false)
	out.Run.Logs = out.Logs
	s.record(e, out.Run)
	return out, nil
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
		Id: strconv.FormatUint(s.seq.Add(1), 10), Function: e.builtin.Name, Version: KindBuiltin, Status: "ok",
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
		r.once.Do(func() { r.done(r.rows, r.RecordReader.Err()) })
	}
	r.RecordReader.Release()
}

// batchCache keeps the answers of pure built-ins, the oldest out first.
type batchCache struct {
	mu    sync.Mutex
	max   int
	order []string
	m     map[string]*functionv1.Batch
}

func newBatchCache(max int) *batchCache {
	return &batchCache{max: max, m: map[string]*functionv1.Batch{}}
}

func (c *batchCache) get(key string) (*functionv1.Batch, bool) {
	if key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.m[key]
	return b, ok
}

func (c *batchCache) put(key string, b *functionv1.Batch) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[key]; ok {
		return
	}
	if len(c.order) == c.max {
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
	c.order = append(c.order, key)
	c.m[key] = b
}

// builtinInfo is what Get says of a built-in.
func builtinInfo(b *Builtin) *functionv1.FunctionInfo {
	out := &functionv1.FunctionInfo{
		Name: b.Name, Version: KindBuiltin, Kind: KindBuiltin, Category: b.Category, Tags: b.Tags,
		Title: b.Title, Description: b.Description, Trigger: functionv1.Trigger_TRIGGER_CALL,
	}
	for _, p := range b.Params {
		out.Params = append(out.Params, &functionv1.Param{
			Name: p.Name, Type: p.Type, Description: p.Description, Default: p.Default, Required: p.Required, Choices: p.Choices,
		})
	}
	for _, c := range b.Columns {
		out.OutputColumns = append(out.OutputColumns, &functionv1.OutputColumn{Name: c.Name, Type: c.Type, Description: c.Description})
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

// facets counts the categories, kinds and tags of fns.
func facets(fns []*functionv1.FunctionInfo) []*functionv1.Facet {
	counts := map[[2]string]int32{}
	for _, f := range fns {
		if f.GetCategory() != "" {
			counts[[2]string{"category", f.GetCategory()}]++
		}
		counts[[2]string{"kind", f.GetKind()}]++
		for _, t := range f.GetTags() {
			counts[[2]string{"tag", t}]++
		}
	}
	out := make([]*functionv1.Facet, 0, len(counts))
	for k, n := range counts {
		out = append(out, &functionv1.Facet{Field: k[0], Value: k[1], Count: n})
	}
	slices.SortFunc(out, func(a, b *functionv1.Facet) int {
		if c := compare(a.GetField(), b.GetField()); c != 0 {
			return c
		}
		if a.GetCount() != b.GetCount() {
			return int(b.GetCount() - a.GetCount())
		}
		return compare(a.GetValue(), b.GetValue())
	})
	return out
}
