package function

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/sys"
	"google.golang.org/protobuf/proto"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	ahtoarrow "github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/internal/digest"
)

// Run runs fn over the rows of req.Input, an Arrow IPC stream with at least the input
// columns of the manifest, in batches of limits.batch_rows. For on_blob and on_commit
// each row is keyed by its id column: rows the cache holds do not run, and every new
// row's output is cached. Other triggers are one input, keyed by a digest of the request.
//
// A function that fails (a trap, the deadline, memory, a bad output, an error it returns)
// gives a response with Error set and no output; outputs of batches that finished before
// stay cached. The error return is for the caller's context ending or a broken host.
func (r *Runtime) Run(ctx context.Context, fn *Function, req *functionv1.RunRequest) (*functionv1.RunResponse, error) {
	m := fn.Manifest
	logs := &logBuffer{}
	resp := &functionv1.RunResponse{}
	fail := func(e *functionv1.Error) (*functionv1.RunResponse, error) {
		resp.Error, resp.Logs = e, logs.flush()
		return resp, nil
	}

	recs, err := readInput(req.GetInput())
	defer func() {
		for _, rec := range recs {
			rec.Release()
		}
	}()
	if err != nil {
		return fail(&functionv1.Error{Code: CodeBadInput, Message: err.Error()})
	}
	fields := map[arrow.RecordBatch][]int{}
	var rows []rowRef
	for _, rec := range recs {
		idx := make([]int, len(m.Input.Columns))
		for j, c := range m.Input.Columns {
			at := rec.Schema().FieldIndices(c.Name)
			if len(at) == 0 {
				return fail(&functionv1.Error{Code: CodeBadInput, Message: "the input has no column " + c.Name})
			}
			if got := columnType(rec.Schema().Field(at[0]).Type); got != functionv1.ColumnType(c.Type) {
				return fail(&functionv1.Error{Code: CodeBadInput, Message: fmt.Sprintf("input column %s is %s, the manifest says %s", c.Name, typeName(got), typeName(functionv1.ColumnType(c.Type)))})
			}
			idx[j] = at[0]
		}
		fields[rec] = idx
		for i := range int(rec.NumRows()) {
			rows = append(rows, rowRef{rec, i})
		}
	}

	tmpl := &functionv1.RunRequest{
		Function: m.Name, Version: fn.Version, Trigger: m.TriggerOf(),
		Repository: req.GetRepository(), CommitOid: req.GetCommitOid(), Args: req.GetArgs(),
	}
	schema := outputSchema(m)
	var pieces []arrow.RecordBatch
	defer func() {
		for _, p := range pieces {
			p.Release()
		}
	}()
	ran := false
	unsettled := map[string]bool{}

	if m.IDColumn() == "" {
		key := Key{Function: m.Name, Version: fn.Version, Input: requestDigest(tmpl, req.GetInput())}
		rec, ok, err := r.cacheGet(ctx, fn, key)
		if err != nil {
			return nil, err
		}
		if !ok {
			ran = true
			var outs []arrow.RecordBatch
			for start := 0; start == 0 || start < len(rows); start += m.Limits.BatchRows {
				chunk := rows[start:min(start+m.Limits.BatchRows, len(rows))]
				out, ferr, err := r.runBatch(ctx, fn, tmpl, toBatch(chunk, m.Input.Columns.Names(), fields), logs, unsettled)
				if err != nil || ferr != nil {
					release(outs)
					if err != nil {
						return nil, err
					}
					return fail(ferr)
				}
				outs = append(outs, toRecord(schema, out, identity(int(out.GetRows()))))
			}
			rec = concat(schema, outs)
			release(outs)
			// When a blob could not be read the answer may change, so it is not cached.
			if len(unsettled) == 0 {
				if err := r.cachePut(ctx, fn, key, rec); err != nil {
					rec.Release()
					return nil, err
				}
			}
		}
		pieces = append(pieces, rec)
	} else {
		at := slices.Index(m.Input.Columns.Names(), m.IDColumn())
		args := argsDigest(req.GetArgs())
		var order []string // the distinct ids in input order
		ids := make([]string, len(rows))
		first := map[string]rowRef{}
		for i, row := range rows {
			id, ok := idOf(row.rec.Column(fields[row.rec][at]), row.row)
			if !ok {
				return fail(&functionv1.Error{Code: CodeBadInput, Message: m.IDColumn() + " must be a non-null string"})
			}
			ids[i] = id
			if _, seen := first[id]; !seen {
				first[id] = row
				order = append(order, id)
			}
		}
		got := map[string]arrow.RecordBatch{}
		defer func() {
			for _, rec := range got {
				rec.Release()
			}
		}()
		var missing []string
		for _, id := range order {
			rec, ok, err := r.cacheGet(ctx, fn, Key{Function: m.Name, Version: fn.Version, Repo: req.GetRepository(), Input: id, Args: args})
			if err != nil {
				return nil, err
			}
			if ok {
				got[id] = rec
			} else {
				missing = append(missing, id)
			}
		}
		for start := 0; start < len(missing); start += m.Limits.BatchRows {
			ran = true
			batch := missing[start:min(start+m.Limits.BatchRows, len(missing))]
			chunk := make([]rowRef, len(batch))
			for i, id := range batch {
				chunk[i] = first[id]
			}
			out, ferr, err := r.runBatch(ctx, fn, tmpl, toBatch(chunk, m.Input.Columns.Names(), fields), logs, unsettled)
			if err != nil {
				return nil, err
			}
			if ferr != nil {
				return fail(ferr)
			}
			// Group the output rows by input id, in the batch's order, so each id's rows
			// are one slice of the record.
			byID := map[string][]int{}
			for _, id := range batch {
				byID[id] = nil
			}
			outIDs := out.GetColumns()[m.Output.Columns.Index(m.IDColumn())]
			for i, id := range outIDs.GetStrings() {
				if _, ok := byID[id]; !ok || (len(outIDs.GetNulls()) > 0 && outIDs.GetNulls()[i]) {
					return fail(&functionv1.Error{Code: CodeBadOutput, Message: fmt.Sprintf("output row %d has %s %q, which is not in its batch", i, m.IDColumn(), id), InputId: id})
				}
				byID[id] = append(byID[id], i)
			}
			perm := make([]int, 0, out.GetRows())
			for _, id := range batch {
				perm = append(perm, byID[id]...)
			}
			rec := toRecord(schema, out, perm)
			off := int64(0)
			for _, id := range batch {
				n := int64(len(byID[id]))
				got[id] = rec.NewSlice(off, off+n)
				off += n
				if unsettled[id] {
					continue // its blob could not be read: run it again next time
				}
				if err := r.cachePut(ctx, fn, Key{Function: m.Name, Version: fn.Version, Repo: req.GetRepository(), Input: id, Args: args}, got[id]); err != nil {
					rec.Release()
					return nil, err
				}
			}
			rec.Release()
		}
		// Each input row gets its id's rows, so an id twice in the input is twice in the output.
		for _, id := range ids {
			pieces = append(pieces, got[id])
			got[id].Retain()
		}
	}

	out := concat(schema, pieces)
	defer out.Release()
	rr, err := array.NewRecordReader(schema, []arrow.RecordBatch{out})
	if err != nil {
		return nil, err
	}
	defer rr.Release()
	var buf bytes.Buffer
	if _, err := ahtoarrow.WriteIPC(&buf, rr); err != nil {
		return nil, err
	}
	resp.Output, resp.Cached, resp.Logs = buf.Bytes(), !ran, logs.flush()
	return resp, nil
}

func (r *Runtime) cacheGet(ctx context.Context, fn *Function, k Key) (arrow.RecordBatch, bool, error) {
	if r.opts.Cache == nil || fn.dry {
		return nil, false, nil
	}
	rec, ok, err := r.opts.Cache.Get(ctx, k)
	if err != nil {
		return nil, false, fmt.Errorf("function: cache: %w", err)
	}
	return rec, ok, nil
}

func (r *Runtime) cachePut(ctx context.Context, fn *Function, k Key, rec arrow.RecordBatch) error {
	if r.opts.Cache == nil || fn.dry {
		return nil
	}
	if err := r.opts.Cache.Put(ctx, k, rec); err != nil {
		return fmt.Errorf("function: cache: %w", err)
	}
	return nil
}

// runBatch runs the module once over one batch, in a fresh instance. A failure of the
// function is the *functionv1.Error; the error is for the caller's context ending.
// runBatch runs one batch. It adds to unsettled the inputs whose blob could not be read for
// a reason that may change, so the caller does not cache them.
func (r *Runtime) runBatch(ctx context.Context, fn *Function, tmpl *functionv1.RunRequest, rows *functionv1.Batch, logs *logBuffer, unsettled map[string]bool) (*functionv1.Batch, *functionv1.Error, error) {
	req := proto.Clone(tmpl).(*functionv1.RunRequest) //nolint:forcetypeassert // a clone has the type it was given
	req.Rows = rows
	in, err := proto.Marshal(req)
	if err != nil {
		return nil, nil, err
	}
	m := fn.Manifest
	bctx, cancel := context.WithTimeout(ctx, m.Limits.DeadlinePerBatch)
	defer cancel()
	c := &call{r: r, fn: fn, logs: logs, repo: tmpl.GetRepository(), unsettled: unsettled}
	bctx = context.WithValue(bctx, callKey{}, c)

	cfg := wazero.NewModuleConfig().
		WithName("").
		WithStartFunctions("_initialize").
		WithStdout(logs).
		WithStderr(logs).
		WithRandSource(rand.NewChaCha8(sha256.Sum256([]byte(fn.Version))))
	// No WithSysWalltime, WithSysNanotime or WithFS*: the clocks are wazero's fake ones,
	// which start at a fixed time, and the module sees no files.
	mod, err := fn.rt.InstantiateModule(bctx, fn.compiled, cfg)
	if err != nil {
		e, err := classify(ctx, bctx, err, nil, m, logs)
		return nil, e, err
	}
	defer func() { _ = mod.Close(context.WithoutCancel(ctx)) }()

	c.alloc = mod.ExportedFunction("ahto_alloc")
	res, err := c.alloc.Call(bctx, uint64(len(in)))
	if err != nil {
		e, err := classify(ctx, bctx, err, mod, m, logs)
		return nil, e, err
	}
	ptr := uint32(res[0]) //nolint:gosec // an i32 result
	if !mod.Memory().Write(ptr, in) {
		return nil, &functionv1.Error{Code: CodeTrap, Message: fmt.Sprintf("ahto_alloc returned %d, outside the module's memory", ptr)}, nil
	}
	res, err = mod.ExportedFunction("ahto_run").Call(bctx, uint64(ptr), uint64(len(in)))
	if err != nil {
		e, err := classify(ctx, bctx, err, mod, m, logs)
		return nil, e, err
	}
	if c.failed != nil {
		return nil, c.failed, nil
	}
	b, ok := mod.Memory().Read(uint32(res[0]>>32), uint32(res[0])) //nolint:gosec // the packed halves are i32
	if !ok {
		return nil, &functionv1.Error{Code: CodeBadOutput, Message: "ahto_run returned bytes outside the module's memory"}, nil
	}
	var resp functionv1.RunResponse
	if err := proto.Unmarshal(b, &resp); err != nil {
		return nil, &functionv1.Error{Code: CodeBadOutput, Message: "the response is not a RunResponse: " + err.Error()}, nil
	}
	if e := resp.GetError(); e != nil {
		if e.GetCode() == "" {
			e.Code = "function"
		}
		return nil, e, nil
	}
	out := resp.GetRows()
	if out == nil {
		out = &functionv1.Batch{}
	}
	if err := checkOutput(m, out); err != nil {
		return nil, &functionv1.Error{Code: CodeBadOutput, Message: "the output does not match the manifest: " + err.Error()}, nil
	}
	return out, nil, nil
}

// classify turns a failed call into the function's error code, or a Go error when the
// caller's context ended.
func classify(ctx, bctx context.Context, err error, mod api.Module, m *Manifest, logs *logBuffer) (*functionv1.Error, error) {
	if ctx.Err() != nil {
		return nil, fmt.Errorf("function %s: %w", m.Name, context.Cause(ctx))
	}
	var exit *sys.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == sys.ExitCodeDeadlineExceeded,
		errors.Is(bctx.Err(), context.DeadlineExceeded):
		return &functionv1.Error{Code: CodeDeadlineExceeded, Message: fmt.Sprintf("a batch ran over %s", m.Limits.DeadlinePerBatch)}, nil
	case logs.mentions("out of memory"), nearLimit(mod, m):
		return &functionv1.Error{Code: CodeOutOfMemory, Message: fmt.Sprintf("the module ran out of its %d bytes of memory: %v", m.Limits.Memory, err)}, nil
	}
	return &functionv1.Error{Code: CodeTrap, Message: err.Error()}, nil
}

// nearLimit says whether a module's memory is within 1 MiB of its limit, which is how a
// trap from a failed memory.grow looks to the host.
func nearLimit(mod api.Module, m *Manifest) bool {
	if mod == nil || mod.Memory() == nil {
		return false
	}
	return int64(mod.Memory().Size())+1<<20 > int64(m.Limits.Memory)
}

// readInput reads an Arrow IPC stream into records, each retained.
func readInput(input []byte) ([]arrow.RecordBatch, error) {
	if len(input) == 0 {
		return nil, nil
	}
	rr, err := ahtoarrow.ReadIPC(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	defer rr.Release()
	var recs []arrow.RecordBatch
	for rr.Next() {
		rec := rr.RecordBatch()
		rec.Retain()
		recs = append(recs, rec)
	}
	return recs, rr.Err()
}

// idOf returns row i of a string column.
func idOf(a arrow.Array, i int) (string, bool) {
	s, ok := a.(array.StringLike)
	if !ok || a.IsNull(i) {
		return "", false
	}
	return s.Value(i), true
}

// argsDigest keys a row-keyed run's args, which can change its output; "" for none, the
// derive stage's case.
func argsDigest(args map[string]string) string {
	if len(args) == 0 {
		return ""
	}
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(&functionv1.RunRequest{Args: args})
	return digest.Tagged(digest.Full, b)
}

// requestDigest is the input id of a run that is not keyed by rows.
func requestDigest(tmpl *functionv1.RunRequest, input []byte) string {
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(tmpl)
	return digest.Tagged(digest.Full, b, input)
}

// concat joins records of one schema into one.
func concat(schema *arrow.Schema, recs []arrow.RecordBatch) arrow.RecordBatch {
	if len(recs) == 1 {
		recs[0].Retain()
		return recs[0]
	}
	if len(recs) == 0 {
		b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
		defer b.Release()
		return b.NewRecordBatch()
	}
	cols := make([]arrow.Array, schema.NumFields())
	var n int64
	for _, rec := range recs {
		n += rec.NumRows()
	}
	parts := make([]arrow.Array, len(recs))
	for j := range cols {
		for i, rec := range recs {
			parts[i] = rec.Column(j)
		}
		a, err := array.Concatenate(parts, memory.DefaultAllocator)
		if err != nil {
			panic(err) // the records share the schema, so this cannot fail
		}
		cols[j] = a
	}
	rec := array.NewRecordBatch(schema, cols, n)
	release2(cols)
	return rec
}

func release(recs []arrow.RecordBatch) {
	for _, r := range recs {
		r.Release()
	}
}

func release2(as []arrow.Array) {
	for _, a := range as {
		a.Release()
	}
}

func identity(n int) []int {
	s := make([]int, n)
	for i := range s {
		s[i] = i
	}
	return s
}
