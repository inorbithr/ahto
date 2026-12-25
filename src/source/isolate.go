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
	"iter"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	arrowgo "github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"

	"github.com/rs/zerolog"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/buildhealth"
	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/sysmem"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/runs"
)

// Every SQL a client can reach runs in a process of its own: a child of the same binary,
// the query worker, with an operating-system cap on its memory (where the system has
// one), its CPU time and its wall time, so a query that runs away is stopped by the kernel
// or by a kill and the gateway lives on (atlas/rfc/0004, Client SQL; atlas/studies/0038).
// That is RunQuery and StreamQuery (the rows as the messages of a stream), the Arrow query
// route and the SQL of a stored function (an Arrow IPC stream), and a query of the run
// views, which gets the rows of the views it names, read by the gateway once it admitted
// the caller. The parent has already admitted the call (admitQuery: the places, the
// timeout); it takes one of the worker slots (at most lake.limits.query_running workers
// run at once, in every mode, so their memory shares add up to lake.limits.query_memory),
// starts the worker, hands it the lake settings and the SQL on its standard input, and
// reads the answer from its standard output. The worker opens the lake itself,
// read-only, and checks the SQL itself (readOnly, the shadow, LockDown), exactly as the
// engine of the gateway does. A worker ends when its parent does.
//
// A worker is warm (issue 840): once it has answered it waits for the next statement with
// the lake it opened still open, and the pool keeps it for the next statement that reads
// the same snapshot (Engine.Snapshot, which changes when a crawl publishes), so a statement
// pays neither the process start nor the opening of the lake. The caps stay the
// statement's: the wall time is the parent's kill, the CPU time is the worker's check of
// the time since the statement began, and the resident memory is the worker's check of its
// high-water mark. A worker that passed a cap, crashed, ran out of time or was released
// before its answer ended is gone and the next statement takes another; one that has
// answered many statements, or used half of what the kernel lets it, retires (Retire).
//
// What is not a worker: the built-in tools over the run table (internal SQL an admin
// reaches only through a fixed query of the gateway, never the client's text), and a
// program that did not call RunQueryWorker (a library user), which runs client SQL in
// process outside public mode; public mode refuses client SQL there (workerOK).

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

// workerMode is the form of a worker's answer.
type workerMode uint8

const (
	modeRows  workerMode = iota // the StreamQueryResponse messages of a stream
	modeArrow                   // an Arrow IPC stream, in frames
)

// workerRequest is what the parent hands the worker.
type workerRequest struct {
	Mode     workerMode
	Settings lake.Settings
	RunsOnly bool               // there is no lake: the engine has the run views alone
	Runs     map[string][][]any // the rows of the run views the SQL names; nil when it reads none
	Salt     string             // the email salt of the parent, so the hashes are the same
	SQL      string
	Rows     int
	Chunk    int
	Public   bool
	Timeout  time.Duration
	Parent   int // the process id of the parent: the worker ends when it is not that any more
	Caps     caps
	// Snapshot is the position of the data the parent's engine reads (query.Engine.Snapshot).
	// A worker keeps its lake open for the statements that name the same one and opens it
	// again for another, so it never reads older data than its parent does. Empty: the
	// lake is opened for this statement alone.
	Snapshot string
	// Idle is how long the worker waits for its next statement before it ends.
	Idle time.Duration

	// fresh makes startWorker use a new process, not a waiting one: the retry of a
	// statement whose warm worker died. Not sent to the worker.
	fresh bool
}

// snapshot is the position a worker's lake must be at for a statement of engine: the lake's
// current manifest, read now (lake.CurrentPosition), so a statement right after a crawl
// never reads the snapshot the gateway still serves. When the lake cannot be probed it is
// the position of the engine.
func (s *Workers) snapshot(engine *query.Engine) string {
	if !engine.HasLake() {
		return engine.Snapshot()
	}
	if pos, ok := lake.CurrentPosition(s.settings); ok {
		return pos
	}
	return engine.Snapshot()
}

// key names the engine this request needs, so a warm worker knows whether the one it
// holds is the right one; "" means it cannot be kept.
func (r workerRequest) key() string {
	if r.RunsOnly {
		return "runs"
	}
	return r.Snapshot
}

func init() {
	// The cells of a run view cross as interface values.
	gob.Register([]any{})
	gob.Register(time.Time{})
}

// caps are the operating-system caps of one worker.
type caps struct {
	// CPU is the CPU time the worker may use (RLIMIT_CPU, whole seconds, and the worker's
	// own check of its CPU time on every unix), so it ends even where the kernel does not
	// enforce the limit.
	CPU time.Duration
	// Memory is the address space the worker may map, in bytes (RLIMIT_AS; Linux only,
	// macOS does not enforce it, see RSS); 0 sets none.
	Memory uint64
	// RSS is the resident memory the worker may use, in bytes, checked by the worker on
	// every unix (the only memory cap that applies on macOS); 0 sets none.
	RSS uint64
	// Life is the CPU time a worker may use over all its statements (RLIMIT_CPU, the
	// kernel's backstop; CPU is then the cap of one statement). 0 sets none: the worker
	// answers one statement, and CPU is the kernel's limit.
	Life time.Duration
}

// What a worker says when it passes a cap by its own check.
const (
	cpuCapMessage    = "the query used more CPU time than its cap allows; its process was stopped"
	memoryCapMessage = "the query needs more memory than its cap allows (lake.limits.query_memory)"
	spillCapMessage  = "the query writes more temporary data to disk than one query may (lake.limits.query_spill, or spill_max or a quarter of the free disk where that is less); name one repository, or select and group by fewer columns"
)

// rssHeadroom is the resident memory a worker may use beyond the memory DuckDB may take:
// the Go runtime, the gob frames and the Arrow buffers.
const rssHeadroom = 1 << 30

// workerFrame is one message from the worker: a StreamQueryResponse (Msg), a piece of an
// Arrow IPC stream (Arrow), the end of an Arrow stream (Done), or the status the query
// ended with (Err).
type workerFrame struct {
	Msg   []byte
	Arrow []byte
	Done  bool
	Err   []byte
	// End closes the answer to one statement (it is on the last frame: the Msg that is Done,
	// the Arrow Done, or the Err); the worker then waits for the next statement. Retire
	// says it will not: the pool must not keep it.
	End    bool
	Retire bool
}

// warmStatements is how many statements one worker answers before it retires, so what a
// long-lived process holds (allocator arenas, DuckDB caches) never grows without end.
const warmStatements = 256

// warmIdle is how long a worker that has answered waits for a statement before it ends,
// so an idle gateway keeps no lake open.
var warmIdle = 5 * time.Minute

// memoryHeadroom is the address space a worker needs beyond the memory DuckDB may take:
// the Go runtime, thread stacks and the allocator's per-thread arenas, which are mapped
// and not used. The worker runs with MALLOC_ARENA_MAX=2, so those arenas do not grow with
// the number of cores.
const memoryHeadroom = 4 << 30

// workerSlots is how many workers run at once: lake.limits.query_running, in every mode.
func workerSlots(l lake.Limits) int { return max(cmp.Or(l.QueryRunning, lake.DefaultQueryRunning), 1) }

// hostMemory is the memory this process may use; a variable so a test can set the host.
var hostMemory = sysmem.Total

// workerCaps are the memory DuckDB may take in a worker (the memory_limit, "" to leave it
// to DuckDB) and the caps of its process for a query that may run for timeout. The memory
// is the share of lake.limits.query_memory one worker gets: the limit (cut with the stage
// share to half of the host, Limits.QueryBytes) divided by the worker slots, so all workers together stay within it. A package variable so a test can
// tighten it.
var workerCaps = func(l lake.Limits, timeout time.Duration, cpus int) (string, caps) {
	// DuckDB runs a query on every core, so its CPU time is about its wall time times the
	// cores; the cap is a backstop beyond the wall kill.
	c := caps{CPU: cpuCap(timeout, cpus)}
	// The worker answers many statements: the kernel stops it at four times the most one
	// statement may use, and it retires at half of that.
	c.Life = 4 * cpuCap(max(timeout, query.MaxSelectTime), cpus)
	n := l.QueryBytes(hostMemory())
	if n <= 0 {
		return l.QueryMemory, c
	}
	n /= int64(workerSlots(l))
	c.Memory = uint64(n)*3/2 + memoryHeadroom
	c.RSS = uint64(n)*3/2 + rssHeadroom
	return fmt.Sprintf("%dKiB", max(n/1024, 1)), c
}

// cpuCap is the CPU time a statement that may run for timeout may use.
func cpuCap(timeout time.Duration, cpus int) time.Duration {
	return (timeout+time.Second-1)/time.Second*time.Second*time.Duration(cpus) + 5*time.Second
}

// workerOK is whether this program can start a worker: it called RunQueryWorker and the
// system has process caps.
func workerOK() bool { return workers.Load() && workerSupported }

// errNoWorker is the answer of a public gateway that cannot start a query worker: a
// client's SQL runs only under the caps of one (isolate.go).
var errNoWorker = grpcstatus.Error(codes.Unavailable, "client SQL needs a query worker, which this program cannot start; it is refused on a public gateway")

// isolates is how the client SQL sql runs: in a worker (this program can start one), and
// whether it reads a run view. An error is the one Select gives for SQL that is not one
// read-only SELECT, which the caller answers without starting a process, or errNoWorker.
func (s *Server) isolates(ctx context.Context, engine *query.Engine, sql string) (isolated, reads bool, err error) {
	if !workerOK() {
		if s.public.Load() {
			return false, false, errNoWorker
		}
		return false, false, nil
	}
	reads, err = engine.ReadsRuns(ctx, sql)
	return err == nil, reads, err
}

// viewNames is, for each run view, the pattern that finds its name in a SQL text.
var viewNames = func() map[string]*regexp.Regexp {
	m := map[string]*regexp.Regexp{}
	for _, v := range runs.Views {
		m[v.Name] = regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(v.Name) + `\b`)
	}
	return m
}()

// runViewRows is the rows of the run views sql names, for a worker, once the caller of ctx
// is admitted to the run table. A view's rows are read by the gateway, which owns the
// table; the worker only sees them.
func (s *Server) runViewRows(ctx context.Context, sql string) (map[string][][]any, error) {
	src, err := s.admitRuns(ctx)
	if err != nil {
		return nil, StatusOf(query.Refusal(err))
	}
	var named []string
	for _, v := range runs.Views {
		if viewNames[v.Name].MatchString(sql) {
			named = append(named, v.Name)
		}
	}
	if len(named) == 0 { // the SQL reads one without its name in the text: give them all
		for _, v := range runs.Views {
			named = append(named, v.Name)
		}
	}
	out := make(map[string][][]any, len(named))
	for _, name := range named {
		seq, err := src.Rows(ctx, name)
		if err != nil {
			return nil, s.queryError(ctx, err)
		}
		rows := [][]any{}
		for row, err := range seq {
			if err != nil {
				return nil, s.queryError(ctx, err)
			}
			rows = append(rows, row)
		}
		out[name] = rows
	}
	return out, nil
}

// workerRows is RunQuery's answer from a worker.
func (s *Server) runIsolated(ctx context.Context, engine *query.Engine, sql string, rows int, reads bool) (*sourcev1.RunQueryResponse, error) {
	out := &sourcev1.RunQueryResponse{}
	err := s.streamIsolated(ctx, engine, sql, rows, 5000, reads, func(m *sourcev1.StreamQueryResponse) error {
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
func (s *Server) streamIsolated(ctx context.Context, engine *query.Engine, sql string, rows, chunk int, reads bool, send func(*sourcev1.StreamQueryResponse) error) error {
	req := workerRequest{Mode: modeRows, SQL: sql, Rows: rows, Chunk: chunk, RunsOnly: !engine.HasLake(), Snapshot: s.workers.snapshot(engine)}
	if reads {
		var err error
		if req.Runs, err = s.runViewRows(ctx, sql); err != nil {
			return err
		}
	}
	p, err := s.workers.startWorker(ctx, req)
	if err != nil {
		return err
	}
	if retry, err := s.drain(ctx, p, send); !retry {
		return err
	}
	// A warm worker died before its first frame and the statement is read-only: run it
	// again on a new process, once.
	req.fresh = true
	if p, err = s.workers.startWorker(ctx, req); err != nil {
		return err
	}
	_, err = s.drain(ctx, p, send)
	return err
}

// drain sends the messages of p's answer and ends p. retry says p was a warm worker that
// died before its first frame while ctx is live: the caller may run the statement again.
func (s *Server) drain(ctx context.Context, p *workerProc, send func(*sourcev1.StreamQueryResponse) error) (retry bool, _ error) {
	defer p.close()
	var sendErr error
	var done bool
	for {
		f, err := p.next()
		if err != nil {
			break // the worker ended; close says how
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
	p.close()
	switch {
	case sendErr != nil:
		return false, sendErr
	case ctx.Err() != nil:
		return false, s.queryError(ctx, ctx.Err())
	case p.final != nil:
		return false, p.final
	case done:
		return false, nil
	}
	return p.retryable(), p.noAnswer()
}

// Workers is the pool of query workers of one program: the slots (lake.limits.query_running)
// and the spare workers started ahead of the next queries. The workbench (Server) and the
// query service (src/queryservice) each hold one, so a query of either runs under the same
// caps of time and memory.
type Workers struct {
	settings lake.Settings
	public   *atomic.Bool // public mode of the program (Server.public)
	logger   zerolog.Logger
	// places holds one token for each query worker running, in every mode.
	places chan struct{}
	// spare holds query workers started ahead of the next queries (takeSpare); spareWake
	// closes when the fill under way adds one or ends.
	spareMu      sync.Mutex
	spare        []*spareWorker
	spareWake    chan struct{}
	spareFilling bool
	spareFailed  bool
	spareOff     bool
}

// NewWorkers is the pool for queries run under set. public tells whether the program is a
// public gateway (nil: it is not).
func NewWorkers(set lake.Settings, public *atomic.Bool, logger zerolog.Logger) *Workers {
	if public == nil {
		public = new(atomic.Bool)
	}
	return &Workers{settings: set, public: public, logger: logger, places: make(chan struct{}, workerSlots(set.Limits))}
}

// SelectArrow is engine.SelectArrow, run in a worker where the program has them (see
// selectArrow), for the query service. Releasing the reader ends the worker.
func (s *Workers) SelectArrow(ctx context.Context, engine *query.Engine, sql string, rows int) (array.RecordReader, error) {
	return s.selectArrow(ctx, engine, sql, rows)
}

// Schema is the Arrow schema of sql (engine.SelectArrow of one row), run in a worker like
// SelectArrow. It reads the answer to its end before it releases it, so the worker goes back
// to the pool warm; a reader released unread would kill it (the schema listing of the query
// service asks it once per table).
func (s *Workers) Schema(ctx context.Context, engine *query.Engine, sql string) (*arrowgo.Schema, error) {
	rr, err := s.selectArrow(ctx, engine, sql, 1)
	if err != nil {
		return nil, err
	}
	defer rr.Release()
	for rr.Next() {
	}
	if err := rr.Err(); err != nil {
		return nil, err
	}
	return rr.Schema(), nil
}

// Close ends the spare workers for good.
func (s *Workers) Close() { s.closeSpare() }

// arrowIsolated runs sql in a worker and answers its rows as Arrow. Releasing the reader
// kills the worker if it still runs and gives its slot back. An error is a gRPC status.
func (s *Workers) arrowIsolated(ctx context.Context, engine *query.Engine, sql string, rows int) (array.RecordReader, error) {
	req := workerRequest{Mode: modeArrow, SQL: sql, Rows: rows, RunsOnly: !engine.HasLake(), Snapshot: s.snapshot(engine)}
	p, err := s.startWorker(ctx, req)
	if err != nil {
		return nil, err
	}
	rr, err := arrow.ReadIPC(&frameReader{p: p})
	if err != nil && ctx.Err() == nil && p.final == nil && p.retryable() {
		// A warm worker died before its first frame: run the statement again on a new process, once.
		p.close()
		req.fresh = true
		if p, err = s.startWorker(ctx, req); err != nil {
			return nil, err
		}
		rr, err = arrow.ReadIPC(&frameReader{p: p})
	}
	if err != nil {
		p.close()
		switch {
		case ctx.Err() != nil:
			return nil, queryStatus(ctx, s.public.Load(), ctx.Err())
		case p.final != nil:
			return nil, p.final
		}
		return nil, p.noAnswer()
	}
	return &workerReader{RecordReader: rr, p: p}, nil
}

// selectArrow is engine.SelectArrow, run in a worker where the program has them. The
// error is a gRPC status from a worker, or the engine's own error in process; queryError
// makes either one a status.
func (s *Workers) selectArrow(ctx context.Context, engine *query.Engine, sql string, rows int) (array.RecordReader, error) {
	// Without Arrow nothing runs, so there is nothing to cap: the engine only validates and
	// answers ErrArrowNotBuilt, as it did before the worker.
	if !duckdb.ArrowBuilt || !workerOK() {
		if s.public.Load() && duckdb.ArrowBuilt {
			return nil, errNoWorker
		}
		return engine.SelectArrow(ctx, sql, rows)
	}
	return s.arrowIsolated(ctx, engine, sql, rows)
}

// workerReader is the Arrow answer of a worker: its end is the worker's.
type workerReader struct {
	array.RecordReader
	p   *workerProc
	eof bool // the consumer read the stream to its end
}

func (r *workerReader) Next() bool {
	ok := r.RecordReader.Next()
	r.eof = !ok
	return ok
}

func (r *workerReader) Err() error {
	if err := r.RecordReader.Err(); err != nil {
		if r.p.final != nil {
			return r.p.final
		}
		return err
	}
	return nil
}

func (r *workerReader) Release() {
	if r.eof && r.RecordReader.Err() == nil {
		r.p.settle() // the IPC reader stops at the end marker: read the frame that ends the answer
	}
	r.RecordReader.Release()
	r.p.close()
}

// frameReader is the Arrow IPC stream a worker sends in its frames.
type frameReader struct {
	p   *workerProc
	buf []byte
}

func (r *frameReader) Read(b []byte) (int, error) {
	for len(r.buf) == 0 {
		f, err := r.p.next()
		if err != nil {
			if r.p.final == nil {
				return 0, io.ErrUnexpectedEOF
			}
			return 0, r.p.final
		}
		if f.Done {
			return 0, io.EOF
		}
		r.buf = f.Arrow
	}
	n := copy(b, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// workerProc is one running worker.
type workerProc struct {
	s      *Workers
	cmd    *exec.Cmd
	cancel context.CancelFunc
	out    io.ReadCloser
	dec    *gob.Decoder
	tail   *tailBuffer
	caps   caps
	slot   func()
	once   sync.Once
	waited error
	final  error // the status the worker ended its query with
	// w is the worker, stop ends the kill that ctx would give it; ended and retire are the
	// End frame it sent (next), and key is what it holds open.
	w      *spareWorker
	stop   func() bool
	key    string
	ended  bool
	retire bool
	// reused is that the worker had answered a statement before (it was warm); got that
	// it has sent a frame for this one.
	reused, got bool
}

// diedWarm is whether the worker was a warm one that ended before it sent any frame of
// this statement: the statement did not start, so it may run again on a new process. A
// worker that sent a frame, or a new one, never qualifies: the second try is the last, and
// a cap that a new process hits is the answer.
func (p *workerProc) diedWarm() bool { return p.reused && !p.got }

// retryable is diedWarm and the death was not the kernel's CPU cap: a worker stopped for the
// CPU it used would use it again, so that statement is not run twice. It waits for p.
func (p *workerProc) retryable() bool {
	if !p.diedWarm() {
		return false
	}
	p.close()
	return exitMessage(p.cmd.ProcessState, p.waited, p.caps, p.tail.sawOutOfMemory()) != cpuCapMessage
}

// startWorker takes a worker slot (waiting at most lake.limits.query_wait, else errBusy)
// and starts a worker for req under the caps of its timeout: the deadline of ctx, or
// query.MaxSelectTime when it has none. ctx ending kills the worker. close ends it.
func (s *Workers) startWorker(ctx context.Context, req workerRequest) (*workerProc, error) {
	l := s.settings.Limits
	if err := takePlace(ctx, s.places, l.QueryWait); err != nil {
		return nil, err
	}
	slot := sync.OnceFunc(func() { <-s.places })
	timeout := query.MaxSelectTime
	cancel := context.CancelFunc(func() {})
	if d, ok := ctx.Deadline(); ok {
		timeout = max(time.Until(d), time.Millisecond)
		ctx, cancel = context.WithCancel(ctx)
	} else {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	}
	fail := func(format string, err error) (*workerProc, error) {
		cancel()
		slot()
		// A deadline or cancel that came while the process was being made is the client's timeout,
		// not a fault of ours (a 50ms timeout on a busy host ends before exec returns).
		code := codes.Internal
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			code = grpcstatus.FromContextError(err).Code()
		}
		return nil, grpcstatus.Errorf(code, format, err)
	}
	set := s.settings
	memory, c := workerCaps(set.Limits, timeout, runtimeCPUs())
	set.Limits = set.Limits.ForClientQuery()
	set.Limits.QueryMemory = memory
	req.Settings, req.Salt, req.Public, req.Timeout, req.Parent, req.Caps, req.Idle = set, query.EmailSalt(), s.public.Load(), timeout, os.Getpid(), c, warmIdle
	p := &workerProc{s: s, cancel: cancel, caps: c, slot: slot, key: req.key()}
	var w *spareWorker
	fresh := req.fresh
	if !fresh {
		w = s.takeSpare(ctx, p.key)
	}
	for {
		if w == nil {
			// No spare could be had: start one for this query.
			if err := ctx.Err(); err != nil {
				return fail("the query could not start its process: %v", err)
			}
			var err error
			if w, err = newSpare(); err != nil {
				return fail("the query could not start its process: %v", err)
			}
			fresh = true
		}
		// The worker dies with ctx.
		stop := context.AfterFunc(ctx, w.kill)
		err := w.enc.Encode(req)
		if err == nil {
			p.w, p.stop, p.reused = w, stop, w.warm
			p.cmd, p.out, p.tail, p.dec = w.cmd, w.out, w.tail, w.dec
			return p, nil
		}
		stop()
		w.discard()
		if ctx.Err() != nil {
			return fail("the query could not start its process: %v", ctx.Err())
		}
		if fresh {
			return fail("the query could not be handed to its process: %v", err)
		}
		// The spare had ended (killed from outside): start one for this query.
		w = nil
	}
}

// workerEnv is the environment of a worker: only what it needs of the parent's.
func workerEnv() []string {
	return childenv.Build(os.Environ(), []string{"PATH", "TMPDIR", "LANG", "LC_*"}, "MALLOC_ARENA_MAX=2")
}

// spareWorker is a worker started before its query: it has loaded the program and waits
// for its request on standard input. Starting a process costs the gateway more the more
// memory it holds (on macOS a fork copies the page tables: 35 ms on a fresh gateway, over
// 130 ms on a warm one), so the next query takes the spare and does not wait for it.
type spareWorker struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  io.ReadCloser
	tail *tailBuffer
	kill context.CancelFunc
	// enc and dec are the request and the answer streams, kept over every statement of the
	// worker (a gob stream sends each type once).
	enc *gob.Encoder
	dec *gob.Decoder
	// warm says it has answered a statement; key is the engine it holds open (workerRequest.key)
	// and idleAt when it was given back.
	warm   bool
	key    string
	idleAt time.Time
}

// newSpare starts a worker that waits for its request on standard input: a spare, or the
// worker of a query no spare was ready for. Only kill ends it before its request.
func newSpare() (*spareWorker, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, kill := context.WithCancel(context.Background())
	w := &spareWorker{cmd: workerCommand(ctx, exe, workerEnv()), tail: &tailBuffer{}, kill: kill}
	w.cmd.Stderr = w.tail
	if w.in, err = w.cmd.StdinPipe(); err == nil {
		if w.out, err = w.cmd.StdoutPipe(); err == nil {
			err = w.cmd.Start()
		}
	}
	if err != nil {
		kill()
		return nil, err
	}
	w.enc = gob.NewEncoder(w.in)
	w.dec = gob.NewDecoder(bufio.NewReaderSize(w.out, 64<<10))
	return w, nil
}

// discard kills a spare and waits for it.
func (w *spareWorker) discard() {
	w.kill()
	_ = w.in.Close()
	_ = w.cmd.Wait()
}

// spares is how many spare workers wait. Two keep a spare ready for back-to-back calls and
// for the parallel calls of one agent turn; each costs an idle process (about 65 MB).
const spares = 2

// takeSpare is a worker for a statement that needs the engine key (workerRequest.key), or
// nil when none could be had, and starts the next spares in the background. It prefers a
// warm worker that holds that engine, then one that has not answered, then any. When none
// waits but one is starting, it waits for it (until ctx ends): that one started earlier
// than a fresh one would.
func (s *Workers) takeSpare(ctx context.Context, key string) *spareWorker {
	for {
		s.spareMu.Lock()
		s.dropIdle()
		var w *spareWorker
		pick := -1
		for i, c := range s.spare {
			switch {
			case c.warm && c.key == key:
				pick = i
			case pick < 0 || (!c.warm && (!s.spare[pick].warm || s.spare[pick].key != key)):
				pick = i
			}
		}
		if pick >= 0 {
			w = s.spare[pick]
			s.spare = slices.Delete(s.spare, pick, pick+1)
		}
		filling, wake := s.spareFilling, s.spareWake
		// A warm worker that was taken leaves the others as they were; only a pool that a
		// fresh spare or nothing was taken from needs more.
		if need := w == nil || !w.warm || len(s.spare) == 0; need && !s.spareOff && !filling {
			s.spareFilling, s.spareFailed, filling = true, false, true
			s.spareWake = make(chan struct{})
			wake = s.spareWake
			go s.fillSpare(wake)
		}
		s.spareMu.Unlock()
		if w != nil || !filling {
			return w
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return nil
		}
		s.spareMu.Lock()
		failed := s.spareFailed
		s.spareMu.Unlock()
		if failed {
			return nil
		}
	}
}

// dropIdle ends the warm workers that have waited almost as long as they wait for
// themselves (they end then), so a statement never meets one that is ending. The caller
// holds spareMu.
func (s *Workers) dropIdle() {
	s.spare = slices.DeleteFunc(s.spare, func(w *spareWorker) bool {
		if w.warm && time.Since(w.idleAt) > warmIdle-10*time.Second {
			go w.discard()
			return true
		}
		return false
	})
}

// release gives back a worker that answered its statement in full and is not retiring, to
// wait warm for the next one holding key. Beyond spares the oldest that has not answered
// goes first, else the oldest.
func (s *Workers) release(w *spareWorker, key string) {
	w.warm, w.key, w.idleAt = true, key, time.Now()
	s.spareMu.Lock()
	if s.spareOff {
		s.spareMu.Unlock()
		w.discard()
		return
	}
	s.spare = append(s.spare, w)
	var out *spareWorker
	if len(s.spare) > spares {
		i := max(slices.IndexFunc(s.spare, func(c *spareWorker) bool { return !c.warm }), 0)
		out = s.spare[i]
		s.spare = slices.Delete(s.spare, i, i+1)
	}
	s.spareMu.Unlock()
	if out != nil {
		go out.discard()
	}
}

// fillSpare starts spare workers until spares wait, then closes wake. It stops at the
// first that does not start, or when the server closed.
func (s *Workers) fillSpare(wake chan struct{}) {
	for {
		w, err := newSpare()
		if err != nil {
			s.logger.Warn().Err(err).Msg("source: a spare query worker did not start")
		}
		s.spareMu.Lock()
		keep := w != nil && !s.spareOff && len(s.spare) < spares
		if keep {
			s.spare = append(s.spare, w)
		}
		done := !keep || len(s.spare) >= spares
		if done {
			s.spareFilling = false
			s.spareFailed = w == nil
			close(wake)
		} else if s.spareWake == wake {
			// Wake those waiting for this one; the next fill gets its own channel.
			s.spareWake = make(chan struct{})
			close(wake)
			wake = s.spareWake
		}
		s.spareMu.Unlock()
		if w != nil && !keep {
			w.discard()
		}
		if done {
			return
		}
	}
}

// closeSpare ends the spare workers for good (Close).
func (s *Workers) closeSpare() {
	s.spareMu.Lock()
	s.spareOff = true
	ws := s.spare
	s.spare = nil
	s.spareMu.Unlock()
	for _, w := range ws {
		w.discard()
	}
}

// next is the next frame of the answer. An error says the worker sent no more: it ended,
// or sent the status its query ended with, which is then p.final.
func (p *workerProc) next() (workerFrame, error) {
	var f workerFrame
	if err := p.dec.Decode(&f); err != nil {
		return f, err
	}
	p.got = true
	p.ended, p.retire = f.End, f.Retire
	if f.Err != nil {
		var st status.Status
		if err := proto.Unmarshal(f.Err, &st); err != nil {
			return f, err
		}
		p.final = grpcstatus.FromProto(&st).Err()
		return f, p.final
	}
	return f, nil
}

// close kills the worker if it still runs, waits for it and gives its slot back. It may
// be called again.
func (p *workerProc) close() {
	p.once.Do(func() {
		// A worker that sent the end of its answer, and is not retiring, waits for the next
		// statement: it is given back unless the wall kill already fired.
		if p.ended && !p.retire && p.w != nil && p.stop() {
			p.cancel()
			p.s.release(p.w, p.key)
			p.slot()
			return
		}
		p.cancel()
		_, _ = io.Copy(io.Discard, p.out)
		p.waited = p.cmd.Wait()
		p.slot()
	})
}

// settle reads frames up to the one that ends the answer, for a consumer that read the
// answer to its end but not the frame after it.
func (p *workerProc) settle() {
	for !p.ended {
		if _, err := p.next(); err != nil {
			return
		}
	}
}

// noAnswer is the error of a worker that ended with no answer: the kernel or a crash
// stopped it.
func (p *workerProc) noAnswer() error {
	msg := exitMessage(p.cmd.ProcessState, p.waited, p.caps, p.tail.sawOutOfMemory())
	// The worker's own end: its exit code (-1 when a signal ended it) and the state text
	// ("exit status 2", "signal: killed"), so a worker that exited with a code is named (issue 1334).
	ev := p.s.logger.Warn().Str("cause", msg).Str("stderr", p.tail.String())
	if ps := p.cmd.ProcessState; ps != nil {
		ev = ev.Int("exit_code", ps.ExitCode()).Str("state", ps.String())
	}
	ev.Msg("source: a query worker ended without an answer")
	return grpcstatus.Error(codes.ResourceExhausted, msg)
}

// tailBuffer keeps the last bytes written to it.
type tailBuffer struct {
	b []byte
	// memory is whether any write said the process could not get memory. A Go fatal error
	// prints that line first and a long goroutine dump after it, which pushes it out of the
	// tail, so it is noted when written.
	memory bool
}

const tailBytes = 2048

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if !t.memory {
		t.memory = outOfMemoryText(string(t.b))
	}
	if len(t.b) > tailBytes {
		t.b = t.b[len(t.b)-tailBytes:]
	}
	return len(p), nil
}

// sawOutOfMemory is whether a write said the process could not get memory; a nil buffer says no.
func (t *tailBuffer) sawOutOfMemory() bool { return t != nil && t.memory }

func (t *tailBuffer) String() string { return strings.TrimSpace(string(t.b)) }

// staticRuns is the run views a worker got from its parent.
type staticRuns map[string][][]any

func (r staticRuns) Rows(_ context.Context, view string) (iter.Seq2[[]any, error], error) {
	rows, ok := r[view]
	if !ok {
		return nil, fmt.Errorf("the run view %q was not handed to the query's process", view)
	}
	return func(yield func([]any, error) bool) {
		for _, row := range rows {
			if !yield(row, nil) {
				return
			}
		}
	}, nil
}

// frameOut writes the frames of a worker's answer, one at a time: the query and the
// watch of its CPU time both answer.
type frameOut struct {
	mu    sync.Mutex
	w     *bufio.Writer
	enc   *gob.Encoder
	err   error // the first failure to write: the parent is gone
	watch *capWatch
	// count is the statements begun; ended and retire say the last frame of the statement
	// went out and whether it told the parent to retire.
	count         int
	ended, retire bool
	mustRetire    atomic.Bool // a cap or an error that makes the worker unfit for another statement
}

// begin starts the next statement's answer.
func (o *frameOut) begin() {
	o.mu.Lock()
	o.count++
	o.ended = false
	o.mu.Unlock()
}

// answered is whether the statement's answer ended with its End frame, and the worker is
// to wait for the next statement.
func (o *frameOut) answered() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.ended && !o.retire && o.err == nil
}

func (o *frameOut) send(f workerFrame) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if f.Done || f.Err != nil {
		f.End = true
	}
	if f.End {
		f.Retire = o.mustRetire.Load() || o.watch == nil || o.watch.end(o.count)
		o.ended, o.retire = true, f.Retire
	}
	if o.err == nil {
		if o.err = o.enc.Encode(f); o.err == nil {
			o.err = o.w.Flush()
		}
	}
	return o.err
}

// fail ends the answer with the status of err.
func (o *frameOut) fail(err error) error {
	b, merr := proto.Marshal(grpcstatus.Convert(err).Proto())
	if merr != nil {
		return merr
	}
	return o.send(workerFrame{Err: b})
}

// Write is an Arrow IPC stream in frames.
func (o *frameOut) Write(p []byte) (int, error) {
	if err := o.send(workerFrame{Arrow: bytes.Clone(p)}); err != nil {
		return 0, err
	}
	return len(p), nil
}

// runWorker is the query worker: it reads workerRequests from in, one statement each, runs
// the SQL as the gateway runs it in process, and writes each answer to out. It ends when
// in does, when it retires, or when a cap stops it.
func runWorker(in io.Reader, out io.Writer) error {
	dec := gob.NewDecoder(in)
	fo := &frameOut{w: bufio.NewWriter(out)}
	fo.enc = gob.NewEncoder(fo.w)
	var held heldEngine
	defer held.close()
	for {
		var req workerRequest
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil // the parent closed the worker
			}
			return err
		}
		if fo.watch == nil {
			if err := applyCaps(req.Caps); err != nil {
				return err
			}
			query.SetEmailSalt(req.Salt)
			fo.watch = newCapWatch(req.Parent, func(reason string) {
				fo.mustRetire.Store(true)
				_ = fo.fail(grpcstatus.Error(codes.ResourceExhausted, reason))
				exitNote(1, reason) // the parent logs this tail
				os.Exit(1)
			})
		}
		fo.watch.begin(req.Caps, req.Idle)
		fo.begin()
		answerStatement(req, &held, fo)
		if !fo.answered() {
			return nil
		}
	}
}

// heldEngine is the engine a warm worker keeps open between statements, and the key of the
// snapshot it reads.
type heldEngine struct {
	key    string
	ls     []*lake.Lake
	engine *query.Engine
}

func (h *heldEngine) close() {
	if h.engine != nil {
		_ = h.engine.Close()
	}
	for _, l := range h.ls {
		_ = l.Close()
	}
	*h = heldEngine{}
}

// open is the engine for req: the held one when it reads the same snapshot, else a new one
// (and the held one is closed first). An error is a gRPC status.
func (h *heldEngine) open(ctx context.Context, req workerRequest) (*query.Engine, error) {
	key := req.key()
	if h.engine != nil && key != "" && h.key == key {
		return h.engine, nil
	}
	h.close()
	var err error
	if req.RunsOnly {
		h.engine, err = openLocked(ctx, func() (*query.Engine, error) { return query.OpenRuns(ctx, req.Settings) })
	} else {
		if h.ls, err = lake.OpenAll(ctx, req.Settings); err != nil {
			h.close()
			return nil, grpcstatus.Errorf(codes.Unavailable, "the lake is not readable: %v", err)
		}
		h.engine, err = openLocked(ctx, func() (*query.Engine, error) { return query.OpenLakes(ctx, h.ls) })
	}
	if err != nil {
		h.close()
		return nil, grpcstatus.Errorf(codes.Unavailable, "the query engine did not open: %v", err)
	}
	h.key = key
	return h.engine, nil
}

// answerStatement runs one statement and writes its answer, ending with the End frame (a
// statement that did not end its answer ends the worker).
func answerStatement(req workerRequest, held *heldEngine, fo *frameOut) {
	ctx, cancel := context.WithTimeout(context.Background(), req.Timeout)
	defer cancel()
	engine, err := held.open(ctx, req)
	if err != nil {
		fo.mustRetire.Store(true)
		_ = fo.fail(err)
		return
	}
	if req.key() == "" {
		defer held.close() // nothing says what it reads: it is not kept
	}
	if req.Runs != nil {
		ctx = query.WithRuns(ctx, func(context.Context) (query.RunSource, error) { return staticRuns(req.Runs), nil })
	}
	switch req.Mode {
	case modeArrow:
		err = answerArrow(ctx, engine, req, fo)
	default:
		err = streamSelect(ctx, engine, req.SQL, req.Rows, req.Chunk, func(m *sourcev1.StreamQueryResponse) error {
			b, err := proto.Marshal(m)
			if err != nil {
				return err
			}
			return fo.send(workerFrame{Msg: b, End: m.Done})
		}, ctx.Err)
	}
	var sent sendError
	switch {
	case err == nil:
	case errors.As(err, &sent):
	case buildhealth.IsSpillCap(err):
		fo.mustRetire.Store(true)
		_ = fo.fail(grpcstatus.Error(codes.ResourceExhausted, spillCapMessage))
	case outOfMemory(err):
		fo.mustRetire.Store(true)
		_ = fo.fail(grpcstatus.Error(codes.ResourceExhausted, memoryCapMessage))
	default:
		if ctx.Err() != nil {
			fo.mustRetire.Store(true)
		}
		_ = fo.fail(queryStatus(ctx, req.Public, err))
	}
}

// answerArrow runs the SQL of req as SelectArrow does and writes its rows as an Arrow IPC
// stream in frames, then the end. An error from writing is a sendError.
func answerArrow(ctx context.Context, engine *query.Engine, req workerRequest, fo *frameOut) error {
	rr, err := engine.SelectArrow(ctx, req.SQL, req.Rows)
	if err != nil {
		return err
	}
	defer rr.Release()
	bw := bufio.NewWriterSize(fo, 256<<10)
	_, err = arrow.WriteIPC(bw, rr)
	if err == nil {
		err = bw.Flush()
	}
	if err != nil {
		if fo.err != nil {
			return sendError{fo.err}
		}
		return err
	}
	if err := fo.send(workerFrame{Done: true}); err != nil {
		return sendError{err}
	}
	return nil
}

// outOfMemoryText is whether text from a worker's stderr says the Go runtime or the C
// allocator could not get memory: under RLIMIT_AS the runtime's mmap fails and it ends the
// process with a fatal error (exit status 2) before the worker writes its own memory error.
func outOfMemoryText(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "out of memory") || strings.Contains(text, "cannot allocate")
}

// outOfMemory is whether err is DuckDB's, or the allocator's, answer to a worker that hit
// its memory cap.
func outOfMemory(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "out of memory")
}
