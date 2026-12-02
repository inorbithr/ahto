package source

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/sysmem"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// A query a client sends runs in a process of its own: a child of the same binary, the
// query worker, with an operating-system cap on its memory (where the system has one),
// its CPU time and its wall time, so a query that runs away is stopped by the kernel or
// by a kill and the gateway lives on (atlas/rfc/0004, Client SQL; atlas/studies/0038).
// The parent has already admitted the call (admitQuery: the places, the timeout); it
// starts the worker, hands it the lake settings and the SQL on its standard input, and
// reads the messages of the answer from its standard output, the same StreamQueryResponse
// messages a stream sends, so every cell is converted as it is in process. The worker
// opens the lake itself, read-only, and checks the SQL itself (readOnly, the shadow,
// LockDown), exactly as the engine of the gateway does.
//
// What stays in process: the built-in tools and every internal query, a client query that
// reads a run view (the live run store is the gateway's), the Arrow answers, and any
// process that did not call EnableQueryWorkers (a test binary, a library user), where the
// worker would be a copy of the wrong program.

// WorkerArg is the one argument of the query worker: `ahto <WorkerArg>`. A program that
// wants its client queries isolated calls RunQueryWorker first thing in main with its
// arguments.
const WorkerArg = "__query-worker"

// workers is whether this program can start a query worker: RunQueryWorker saw it is not
// one itself.
var workers atomic.Bool

// RunQueryWorker is the first thing main of a program that starts query workers does:
// when args are those of a worker (WorkerArg) it runs the worker on standard input and
// output and returns true, and the program exits; otherwise it marks the program as one
// that can start workers and returns false.
func RunQueryWorker(args []string) bool {
	if len(args) != 2 || args[1] != WorkerArg {
		workers.Store(true)
		return false
	}
	if err := runWorker(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ahto: query worker:", err)
		os.Exit(1)
	}
	return true
}

// workerRequest is what the parent hands the worker.
type workerRequest struct {
	Settings lake.Settings
	Salt     string // the email salt of the parent, so the hashes are the same
	SQL      string
	Rows     int
	Chunk    int
	Public   bool
	Timeout  time.Duration
	Caps     caps
}

// caps are the operating-system caps of one worker.
type caps struct {
	// CPU is the CPU time the worker may use (RLIMIT_CPU, whole seconds), the kernel's
	// backstop when the worker cannot be killed in time.
	CPU time.Duration
	// Memory is the address space the worker may map, in bytes (RLIMIT_AS; Linux only,
	// macOS does not enforce it); 0 sets none.
	Memory uint64
}

// workerFrame is one message from the worker: a StreamQueryResponse, or the status the
// query ended with.
type workerFrame struct {
	Msg []byte
	Err []byte
}

// memoryHeadroom is the address space a worker needs beyond the memory DuckDB may take:
// the Go runtime, thread stacks and the allocator's per-thread arenas, which are mapped
// and not used.
const memoryHeadroom = 4 << 30

// workerCaps are the memory DuckDB may take in a worker (the memory_limit, "" to leave it
// to DuckDB) and the caps of its process for a query that may run for timeout. The memory
// is the share of lake.limits.query_memory one worker gets: in public mode the share
// divides between the query places, so all workers together stay within it. A package
// variable so a test can tighten it.
var workerCaps = func(l lake.Limits, public bool, timeout time.Duration, cpus int) (string, caps) {
	// DuckDB runs a query on every core, so its CPU time is about its wall time times the
	// cores; the cap is a backstop beyond the wall kill.
	c := caps{CPU: (timeout+time.Second-1)/time.Second*time.Second*time.Duration(cpus) + 5*time.Second}
	n, err := lake.MemoryBytes(l.QueryMemory, sysmem.Total())
	if l.QueryMemory == "" || err != nil || n <= 0 {
		return l.QueryMemory, c
	}
	if public {
		n /= int64(max(cmp.Or(l.QueryRunning, lake.DefaultQueryRunning), 1))
	}
	c.Memory = uint64(n)*3/2 + memoryHeadroom
	return fmt.Sprintf("%dKiB", max(n/1024, 1)), c
}

// isolates is whether the client SQL sql runs in a worker: this program can start one,
// engine reads a lake, and sql reads no run view. An error is the one Select gives for
// SQL that is not one read-only SELECT, which the caller answers without starting a
// process.
func (s *Server) isolates(ctx context.Context, engine *query.Engine, sql string) (bool, error) {
	if !workers.Load() || !engine.HasLake() || !workerSupported {
		return false, nil
	}
	runs, err := engine.ReadsRuns(ctx, sql)
	return !runs, err
}

// runIsolated is RunQuery's answer from a worker.
func (s *Server) runIsolated(ctx context.Context, sql string, rows int) (*sourcev1.RunQueryResponse, error) {
	out := &sourcev1.RunQueryResponse{}
	err := s.streamIsolated(ctx, sql, rows, 5000, func(m *sourcev1.StreamQueryResponse) error {
		if len(m.Columns) > 0 {
			out.Columns, out.Types = m.Columns, m.Types
		}
		out.Rows = append(out.Rows, m.Rows...)
		out.Truncated = m.Truncated
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out.Rows == nil {
		out.Rows = []*structpb.ListValue{}
	}
	return out, nil
}

// streamIsolated runs sql in a worker and calls send with each message of its answer.
// ctx is the admitted context of the call: when it ends, the worker is killed. The
// error it returns is final (a gRPC status), except the one send gives.
func (s *Server) streamIsolated(ctx context.Context, sql string, rows, chunk int, send func(*sourcev1.StreamQueryResponse) error) error {
	timeout := time.Minute
	if d, ok := ctx.Deadline(); ok {
		timeout = max(time.Until(d), time.Millisecond)
	}
	public := s.public.Load()
	set := s.settings
	memory, c := workerCaps(set.Limits, public, timeout, runtimeCPUs())
	set.Limits.QueryMemory = memory
	req := workerRequest{Settings: set, Salt: query.EmailSalt(), SQL: sql, Rows: rows, Chunk: chunk, Public: public, Timeout: timeout, Caps: c}
	var in bytes.Buffer
	if err := gob.NewEncoder(&in).Encode(req); err != nil {
		return grpcstatus.Errorf(codes.Internal, "the query could not be handed to its process: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return grpcstatus.Errorf(codes.Internal, "the query could not start its process: %v", err)
	}
	cmd := workerCommand(ctx, exe, childenv.Build(os.Environ(), []string{"PATH", "TMPDIR", "LANG", "LC_*"}))
	cmd.Stdin = &in
	var tail tailBuffer
	cmd.Stderr = &tail
	out, err := cmd.StdoutPipe()
	if err != nil {
		return grpcstatus.Errorf(codes.Internal, "the query could not start its process: %v", err)
	}
	if err := cmd.Start(); err != nil {
		return grpcstatus.Errorf(codes.Internal, "the query could not start its process: %v", err)
	}
	var sendErr, final error
	var done bool
	dec := gob.NewDecoder(bufio.NewReader(out))
	for {
		var f workerFrame
		if err := dec.Decode(&f); err != nil {
			break // the worker ended; Wait says how
		}
		if f.Err != nil {
			var st status.Status
			if err := proto.Unmarshal(f.Err, &st); err == nil {
				final = grpcstatus.FromProto(&st).Err()
			}
			break
		}
		m := &sourcev1.StreamQueryResponse{}
		if err := proto.Unmarshal(f.Msg, m); err != nil {
			break
		}
		if sendErr = send(m); sendErr != nil {
			break
		}
		if done = m.Done; done {
			break
		}
	}
	_, _ = io.Copy(io.Discard, out)
	waitErr := cmd.Wait()
	switch {
	case sendErr != nil:
		return sendErr
	case ctx.Err() != nil:
		return s.queryError(ctx, ctx.Err())
	case final != nil:
		return final
	case done:
		return nil
	}
	// The worker ended with no answer: the kernel or a crash stopped it.
	msg := exitMessage(cmd.ProcessState, waitErr, c)
	s.logger.Warn().Str("cause", msg).Str("stderr", tail.String()).Msg("source: a query worker ended without an answer")
	return grpcstatus.Error(codes.ResourceExhausted, msg)
}

// tailBuffer keeps the last bytes written to it.
type tailBuffer struct{ b []byte }

const tailBytes = 2048

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > tailBytes {
		t.b = t.b[len(t.b)-tailBytes:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return strings.TrimSpace(string(t.b)) }

// runWorker is the query worker: it reads one workerRequest from in, runs its SQL as
// StreamQuery runs it in process, and writes the messages of the answer to out.
func runWorker(in io.Reader, out io.Writer) error {
	var req workerRequest
	if err := gob.NewDecoder(in).Decode(&req); err != nil {
		return err
	}
	if err := applyCaps(req.Caps); err != nil {
		return err
	}
	query.SetEmailSalt(req.Salt)
	ctx, cancel := context.WithTimeout(context.Background(), req.Timeout)
	defer cancel()
	w := bufio.NewWriter(out)
	enc := gob.NewEncoder(w)
	fail := func(err error) error {
		b, merr := proto.Marshal(grpcstatus.Convert(err).Proto())
		if merr != nil {
			return merr
		}
		if err := enc.Encode(workerFrame{Err: b}); err != nil {
			return err
		}
		return w.Flush()
	}
	ls, err := lake.OpenAll(ctx, req.Settings)
	if err != nil {
		return fail(grpcstatus.Errorf(codes.Unavailable, "the lake is not readable: %v", err))
	}
	defer func() {
		for _, l := range ls {
			_ = l.Close()
		}
	}()
	engine, err := query.OpenLakes(ctx, ls)
	if err == nil {
		err = engine.LockDown(ctx)
	}
	if err != nil {
		return fail(grpcstatus.Errorf(codes.Unavailable, "the query engine did not open: %v", err))
	}
	defer func() { _ = engine.Close() }()
	err = streamSelect(ctx, engine, req.SQL, req.Rows, req.Chunk, func(m *sourcev1.StreamQueryResponse) error {
		b, err := proto.Marshal(m)
		if err != nil {
			return err
		}
		if err := enc.Encode(workerFrame{Msg: b}); err != nil {
			return err
		}
		return w.Flush()
	}, ctx.Err)
	var sent sendError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &sent):
		return sent.err
	case outOfMemory(err):
		return fail(grpcstatus.Error(codes.ResourceExhausted, "the query needs more memory than its cap allows (lake.limits.query_memory)"))
	}
	return fail(queryStatus(ctx, req.Public, err))
}

// outOfMemory is whether err is DuckDB's, or the allocator's, answer to a worker that hit
// its memory cap.
func outOfMemory(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "out of memory")
}
