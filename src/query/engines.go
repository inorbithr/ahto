package query

import (
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/rs/zerolog/log"
)

// logged is the thread choices already logged, so a process that opens many engines with
// the same limits says it once.
var logged sync.Map

// logThreads logs, once per distinct choice, how many threads a DuckDB engine uses and the
// rule that chose it (lake.Limits.EngineThreads).
func logThreads(threads, procs int, memory, rule string) {
	key := fmt.Sprintf("%d/%d/%s/%s", threads, procs, memory, rule)
	if _, dup := logged.LoadOrStore(key, true); dup {
		return
	}
	log.Info().Int("threads", threads).Int("procs", procs).Str("memory_limit", memory).Str("chosen_by", rule).
		Msg("query: engine threads")
}

// EngineEvent is an engine opening or closing, as ObserveEngines reports it.
type EngineEvent struct {
	// Memory is the engine's memory_limit ("" when DuckDB's own) and Threads its thread count.
	Memory  string
	Threads int
	// Open is true when the engine opened, false when it closed.
	Open bool
}

var observer atomic.Pointer[func(EngineEvent)]

// ObserveEngines calls fn for every engine this process opens or closes until the returned
// function is called. A test counts the engines a stage keeps open with it.
func ObserveEngines(fn func(EngineEvent)) (stop func()) {
	observer.Store(&fn)
	return func() { observer.Store(nil) }
}

func observed(e *Engine, open bool) {
	if f := observer.Load(); f != nil {
		(*f)(EngineEvent{Memory: e.memory, Threads: e.threads, Open: open})
	}
}
