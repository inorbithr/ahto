package function

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// RunsDir is the folder in Dir that keeps each function's last runs, one file per
// function, so they outlast a restart. Its name is not a function name, so Start skips it.
const RunsDir = ".runs"

// flushAfter is how long a run waits before its function's file is written, so a burst
// of calls costs one write, not one fsync each. A crash loses at most this much; Close
// writes what is left.
const flushAfter = 100 * time.Millisecond

// runLog is the last runs of one function, newest first, and the file that keeps them.
// A replaced function keeps its log, so its runs and their ids go on across versions.
type runLog struct {
	mu     sync.Mutex
	path   string // "" keeps the runs in memory only
	runs   []*functionv1.FunctionRun
	seq    uint64      // the id of the newest run; ids count up per function
	due    *time.Timer // the write that is waiting, nil when none is
	closed bool        // set by close: a run added later is written at once, not behind
	write  sync.Mutex  // one write of the file at a time, so a later one is never overtaken
	report func(error) // where a write that fails is told; nil drops it
}

// openRunLog reads the runs of the function name from dir, if it has any. A file that does
// not read is reported and the log starts empty; the next run writes it again.
func openRunLog(dir, name string) (*runLog, error) {
	l := &runLog{path: filepath.Join(dir, RunsDir, name+".json")}
	b, err := os.ReadFile(l.path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	var kept functionv1.ListRunsResponse
	if err == nil {
		err = protojson.Unmarshal(b, &kept)
	}
	if err != nil {
		return l, err
	}
	l.runs = kept.GetRuns()[:min(len(kept.GetRuns()), MaxRuns)]
	for _, r := range l.runs {
		l.seq = max(l.seq, runSeq(r))
	}
	return l, nil
}

// add gives run the next id of the function and keeps it first. The file is written
// flushAfter later, once for every run added meanwhile. Once the log is closed, add
// writes the file before it returns, so a call that ends during shutdown keeps its run.
func (l *runLog) add(run *functionv1.FunctionRun) {
	l.mu.Lock()
	l.seq++
	run.Id = strconv.FormatUint(l.seq, 10)
	l.runs = append([]*functionv1.FunctionRun{run}, l.runs[:min(len(l.runs), MaxRuns-1)]...)
	if l.path != "" && l.due == nil {
		l.due = time.AfterFunc(flushAfter, l.flushReported)
	}
	now := l.closed
	l.mu.Unlock()
	if now {
		l.flushReported()
	}
}

// flushReported flushes and tells report when the write fails.
func (l *runLog) flushReported() {
	if err := l.flush(); err != nil && l.report != nil {
		l.report(err)
	}
}

// close writes what waits and makes every later add write at once. Close calls it before
// the calls still running have ended.
func (l *runLog) close() error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	return l.flush()
}

// flush writes the file now if a write is waiting.
func (l *runLog) flush() error {
	l.write.Lock()
	defer l.write.Unlock()
	l.mu.Lock()
	if l.due == nil {
		l.mu.Unlock()
		return nil
	}
	l.due.Stop()
	l.due = nil
	b, err := protojson.Marshal(&functionv1.ListRunsResponse{Runs: l.runs})
	l.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o750); err != nil {
		return err
	}
	return atomicfile.Write(l.path, b)
}

// list is the runs, newest first.
func (l *runLog) list() []*functionv1.FunctionRun {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.runs)
}

// remove forgets the runs and their file, for a function that is removed.
func (l *runLog) remove() error {
	l.write.Lock()
	defer l.write.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.due != nil {
		l.due.Stop()
		l.due = nil
	}
	l.runs, l.seq = nil, 0
	if l.path == "" {
		return nil
	}
	if err := os.Remove(l.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// runSeq is the number of a run's id, which counts up per function.
func runSeq(r *functionv1.FunctionRun) uint64 {
	n, _ := strconv.ParseUint(r.GetId(), 10, 64)
	return n
}
