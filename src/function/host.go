package function

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"google.golang.org/protobuf/proto"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
)

// The host module a function imports (proto/ahto/function/v1/function.proto, the ABI).
const hostModule = "ahto"

var hostFunctions = map[string]bool{"read_blob": true, "query": true, "log": true}

// MaxLogBytes caps the log of one run.
const MaxLogBytes = 64 << 10

// The error codes of a run and of host calls.
const (
	CodePermissionDenied = "permission_denied"
	CodeDeadlineExceeded = "deadline_exceeded"
	CodeOutOfMemory      = "out_of_memory"
	CodeTrap             = "trap"
	CodeBadOutput        = "bad_output"
	CodeBadInput         = "bad_input"
	CodeNotFound         = "not_found"
	CodeTooLarge         = "too_large"
	CodeUnavailable      = "unavailable"
)

// call is the state of one batch, which the host functions find in their context.
type call struct {
	r    *Runtime
	fn   *Function
	logs *logBuffer
	// repo is the request's repository, for the BlobReader.
	repo string
	// alloc is the module's ahto_alloc, looked up once per instance.
	alloc api.Function
	// unsettled holds the inputs whose read_blob answered not_found or unavailable. Their
	// rows are not cached: the blob may arrive with the next crawl, and a cached miss
	// answered cached: true with no rows and no logs (an MCP retest, 2026-11-27).
	unsettled map[string]bool
	// failed fails the batch whatever the module answers: a query the module cannot read
	// correctly must not end as a run that looks fine without those rows.
	failed *functionv1.Error
}

type callKey struct{}

func instantiateHost(ctx context.Context, rt wazero.Runtime) error {
	i32, i64 := api.ValueTypeI32, api.ValueTypeI64
	_, err := rt.NewHostModuleBuilder(hostModule).
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(readBlob), []api.ValueType{i32, i32}, []api.ValueType{i64}).
		WithParameterNames("ptr", "len").Export("read_blob").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(query), []api.ValueType{i32, i32}, []api.ValueType{i64}).
		WithParameterNames("ptr", "len").Export("query").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(logLine), []api.ValueType{i32, i32}, nil).
		WithParameterNames("ptr", "len").Export("log").
		Instantiate(ctx)
	return err
}

// read reads the bytes a module passed to an import, or panics, which traps the module.
func read(mod api.Module, ptr, n uint64) []byte {
	b, ok := mod.Memory().Read(uint32(ptr), uint32(n)) //nolint:gosec // i32 arguments
	if !ok {
		panic(fmt.Errorf("ahto: %d bytes at %d are outside the module's memory", n, ptr))
	}
	return b
}

// reply writes a host response into memory the module allocates, and returns it packed.
func (c *call) reply(ctx context.Context, mod api.Module, m proto.Message) uint64 {
	b, err := proto.Marshal(m)
	if err != nil {
		panic(err)
	}
	res, err := c.alloc.Call(ctx, uint64(len(b)))
	if err != nil {
		panic(err)
	}
	ptr := uint32(res[0]) //nolint:gosec // an i32 result
	if !mod.Memory().Write(ptr, b) {
		panic(fmt.Errorf("ahto: ahto_alloc returned %d, outside the module's memory", ptr))
	}
	return uint64(ptr)<<32 | uint64(len(b))
}

// Repository is the repository of the run a host import was called in, or "" outside
// one. A BlobReader serving several repositories reads it from its context.
func Repository(ctx context.Context) string {
	if c, _ := ctx.Value(callKey{}).(*call); c != nil {
		return c.repo
	}
	return ""
}

func callOf(ctx context.Context) *call {
	c, _ := ctx.Value(callKey{}).(*call)
	if c == nil {
		panic(errors.New("ahto: host function called outside a run"))
	}
	return c
}

func readBlob(ctx context.Context, mod api.Module, stack []uint64) {
	c := callOf(ctx)
	var req functionv1.ReadBlobRequest
	if err := proto.Unmarshal(read(mod, stack[0], stack[1]), &req); err != nil {
		panic(fmt.Errorf("ahto: read_blob: %w", err))
	}
	resp := &functionv1.ReadBlobResponse{}
	switch {
	case !c.fn.Manifest.Granted(GrantBlobs):
		resp.Error = &functionv1.Error{Code: CodePermissionDenied, Message: "read_blob needs the grant blobs", InputId: req.GetBlobOid()}
	case c.r.opts.Blobs == nil:
		resp.Error = &functionv1.Error{Code: CodeUnavailable, Message: "no blobs here", InputId: req.GetBlobOid()}
	default:
		data, err := c.r.opts.Blobs.ReadBlob(ctx, req.GetBlobOid())
		switch limit := int64(c.fn.Manifest.Input.Match.MaxBytes); {
		case errors.Is(err, ErrNotFound):
			c.unsettled[req.GetBlobOid()] = true
			resp.Error = &functionv1.Error{Code: CodeNotFound, Message: err.Error(), InputId: req.GetBlobOid()}
		case err != nil:
			c.unsettled[req.GetBlobOid()] = true
			resp.Error = &functionv1.Error{Code: CodeUnavailable, Message: err.Error(), InputId: req.GetBlobOid()}
		case limit > 0 && int64(len(data)) > limit:
			resp.Error = &functionv1.Error{Code: CodeTooLarge, Message: fmt.Sprintf("%d bytes, the manifest allows %d", len(data), limit), InputId: req.GetBlobOid()}
		default:
			resp.Data = data
		}
	}
	stack[0] = c.reply(ctx, mod, resp)
}

func query(ctx context.Context, mod api.Module, stack []uint64) {
	c := callOf(ctx)
	var req functionv1.QueryRequest
	if err := proto.Unmarshal(read(mod, stack[0], stack[1]), &req); err != nil {
		panic(fmt.Errorf("ahto: query: %w", err))
	}
	resp := &functionv1.QueryResponse{}
	switch {
	case !c.fn.Manifest.Granted(GrantSQL):
		resp.Error = &functionv1.Error{Code: CodePermissionDenied, Message: "query needs the grant sql"}
	case c.r.opts.SQL == nil:
		resp.Error = &functionv1.Error{Code: CodeUnavailable, Message: "no SQL here"}
	default:
		limit := c.r.opts.QueryRowLimit
		if n := int(req.GetRowLimit()); n > 0 && n < limit {
			limit = n
		}
		rows, err := queryRows(ctx, c.r, req.GetSql(), limit)
		if err != nil {
			resp.Error = &functionv1.Error{Code: CodeUnavailable, Message: err.Error()}
		} else if err := narrowUint64(rows, c.fn.readsUint64); err != nil {
			resp.Error = &functionv1.Error{Code: CodeTooLarge, Message: err.Error()}
			c.failed = resp.GetError()
		} else {
			resp.Rows = rows
		}
	}
	stack[0] = c.reply(ctx, mod, resp)
}

// narrowUint64 rewrites the uint64 columns of b as int64 for a module that does not read
// uint64 columns, which would otherwise see them empty. A value above 2^63-1 has no int64
// form, so it is an error naming the column, never a wrapped number.
func narrowUint64(b *functionv1.Batch, readsUint64 bool) error {
	if readsUint64 {
		return nil
	}
	for _, col := range b.GetColumns() {
		if col.GetType() != functionv1.ColumnType_COLUMN_TYPE_UINT64 {
			continue
		}
		ints := make([]int64, len(col.GetUints()))
		for i, v := range col.GetUints() {
			if v > math.MaxInt64 {
				return fmt.Errorf("column %s holds %d, above 2^63-1, which this module cannot read; rebuild it with the current guest package, which reads uint64 columns", col.GetName(), v)
			}
			ints[i] = int64(v)
		}
		col.Type, col.Ints, col.Uints = functionv1.ColumnType_COLUMN_TYPE_INT64, ints, nil
	}
	return nil
}

// queryRows runs a query and returns at most limit rows in column layout.
func queryRows(ctx context.Context, r *Runtime, sql string, limit int) (*functionv1.Batch, error) {
	rr, err := r.opts.SQL.QueryArrow(ctx, sql)
	if err != nil {
		return nil, err
	}
	defer rr.Release()
	out := &functionv1.Batch{}
	for out.GetRows() < int64(limit) && rr.Next() {
		b := recordToBatch(rr.RecordBatch(), limit-int(out.GetRows()))
		if len(out.GetColumns()) == 0 {
			out.Columns = b.GetColumns()
		} else {
			for i, c := range b.GetColumns() {
				o := out.Columns[i]
				o.Strings, o.Ints, o.Floats = append(o.Strings, c.GetStrings()...), append(o.Ints, c.GetInts()...), append(o.Floats, c.GetFloats()...)
				o.Bools, o.Blobs, o.Uints = append(o.Bools, c.GetBools()...), append(o.Blobs, c.GetBlobs()...), append(o.Uints, c.GetUints()...)
				if len(c.GetNulls()) > 0 || len(o.GetNulls()) > 0 {
					if len(o.GetNulls()) == 0 {
						o.Nulls = make([]bool, out.GetRows())
					}
					nulls := c.GetNulls()
					if len(nulls) == 0 {
						nulls = make([]bool, b.GetRows())
					}
					o.Nulls = append(o.Nulls, nulls...)
				}
			}
		}
		out.Rows += b.GetRows()
	}
	if len(out.GetColumns()) == 0 {
		for _, f := range rr.Schema().Fields() {
			out.Columns = append(out.Columns, &functionv1.Column{Name: f.Name, Type: columnType(f.Type)})
		}
	}
	return out, rr.Err()
}

func logLine(ctx context.Context, mod api.Module, stack []uint64) {
	c := callOf(ctx)
	c.logs.add(string(read(mod, stack[0], stack[1])))
}

// logBuffer keeps the log lines of a run, at most MaxLogBytes, and the module's stdout and
// stderr, which a Go module's runtime writes its panics and fatal errors to.
type logBuffer struct {
	mu      sync.Mutex
	lines   []string
	size    int
	dropped bool
	partial strings.Builder
}

func (l *logBuffer) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.addLocked(line)
}

func (l *logBuffer) addLocked(line string) {
	if l.size+len(line) > MaxLogBytes {
		if !l.dropped {
			l.dropped = true
			l.lines = append(l.lines, "ahto: log cut at 64 KiB")
		}
		return
	}
	l.size += len(line)
	l.lines = append(l.lines, line)
}

// Write takes stdout and stderr, a line at a time.
func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range string(p) {
		if c == '\n' {
			l.addLocked(l.partial.String())
			l.partial.Reset()
			continue
		}
		if l.partial.Len() < MaxLogBytes {
			l.partial.WriteRune(c)
		}
	}
	return len(p), nil
}

// flush ends a partial line and returns every line so far.
func (l *logBuffer) flush() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.partial.Len() > 0 {
		l.addLocked(l.partial.String())
		l.partial.Reset()
	}
	return l.lines
}

// mentions says whether a log line contains s.
func (l *logBuffer) mentions(s string) bool {
	for _, line := range l.flush() {
		if strings.Contains(line, s) {
			return true
		}
	}
	return false
}
