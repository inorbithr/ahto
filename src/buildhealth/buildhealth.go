// Package buildhealth keeps a small, bounded record of the background builds and warm-ups
// of a gateway (search and code indexes, the warm-ups of a state): per kind and repository,
// how many failed since start, how many in a row, when one last worked or failed, and the
// last outcome as a short enum. It never keeps an error text, a path or a size, so what it
// reports is safe on a public gateway (#1418; a spill cap that failed 155 builds in two
// hours on 2026-12-09 showed only in the log).
package buildhealth

import (
	"strings"
	"sync"
	"time"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
)

// The outcomes. An index that failed because the spill cap (lake.limits.spill_max) was too
// small is OutcomeSpillCap, one that ran out of memory OutcomeMemory.
const (
	OutcomeOK       = "ok"
	OutcomeSpillCap = "spill_cap"
	OutcomeMemory   = "memory"
	OutcomeOther    = "other"
)

// MaxEntries bounds the record: a kind and repository pair past it gets no entry. Its spill
// cap hits are still counted.
const MaxEntries = 512

// maxHits bounds the spill cap hit times kept for the last hour.
const maxHits = 256

// IsSpillCap is whether err is DuckDB's error for a spill that went past
// lake.limits.spill_max (max_temp_directory_size).
func IsSpillCap(err error) bool {
	return err != nil && strings.Contains(err.Error(), "max_temp_directory_size")
}

// IsOutOfMemory is whether err is DuckDB's out of memory error. It is the one place that
// matches the text, for the record here and for the compaction that cuts a range in two
// (src/query). The match ignores case: DuckDB writes "Out of Memory Error", but an error
// that went through the engine's own SQLError (src/adapters/duckdb) reads "out of memory
// error", and a case-sensitive match missed it, so such a failure was recorded as "other".
func IsOutOfMemory(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "out of memory")
}

// Classify names the outcome of err: OutcomeOK for nil.
func Classify(err error) string {
	switch {
	case err == nil:
		return OutcomeOK
	case IsSpillCap(err):
		return OutcomeSpillCap
	case IsOutOfMemory(err):
		return OutcomeMemory
	}
	return OutcomeOther
}

type key struct{ kind, name string }

type entry struct {
	failures, consecutive int
	lastOK, lastFailure   time.Time
	outcome               string
}

// Log is the record. The zero value is ready; a nil *Log records nothing.
type Log struct {
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu      sync.Mutex
	entries map[key]*entry
	order   []key
	hits    []time.Time // spill cap hits, oldest first
	total   int
}

func (l *Log) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Record notes that a build of kind (for repository name, "" for all) ended with err, nil
// for a success. A spill cap failure is also one hit.
func (l *Log) Record(kind, name string, err error) { l.record(kind, name, err, true) }

// RecordRepeat is Record for a step that only repeats the outcome of a build that Record
// already counted (a warm-up that asks for an index): the entry shows the failure, but a
// spill cap is not a second hit, so one failed build is one hit.
func (l *Log) RecordRepeat(kind, name string, err error) { l.record(kind, name, err, false) }

func (l *Log) record(kind, name string, err error, hit bool) {
	if l == nil {
		return
	}
	out := Classify(err)
	at := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	// A spill cap hit is counted first: the bound on entries drops a new kind and repository
	// pair, never a hit, so the counts the probe alerts on are never lost.
	if err != nil && out == OutcomeSpillCap && hit {
		l.total++
		l.hits = append(l.hits, at)
		if len(l.hits) > maxHits {
			l.hits = l.hits[len(l.hits)-maxHits:]
		}
	}
	k := key{kind, name}
	e := l.entries[k]
	if e == nil {
		if len(l.order) >= MaxEntries {
			return
		}
		if l.entries == nil {
			l.entries = map[key]*entry{}
		}
		e = &entry{}
		l.entries[k] = e
		l.order = append(l.order, k)
	}
	e.outcome = out
	if err == nil {
		e.lastOK, e.consecutive = at, 0
		return
	}
	e.failures++
	e.consecutive++
	e.lastFailure = at
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Builds is the record, in the order the kinds first ran.
func (l *Log) Builds() []*basev1.BuildHealth {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]*basev1.BuildHealth, 0, len(l.order))
	for _, k := range l.order {
		e := l.entries[k]
		out = append(out, &basev1.BuildHealth{
			Kind: k.kind, Name: k.name,
			FailuresSinceStart: int32(e.failures), ConsecutiveFailures: int32(e.consecutive), //nolint:gosec // bounded by the runs of one process
			LastOk: stamp(e.lastOK), LastFailure: stamp(e.lastFailure), LastOutcome: e.outcome,
		})
	}
	return out
}

// SpillCapHits is how many builds hit the spill cap since start, and how many in the last
// hour.
func (l *Log) SpillCapHits() (total, lastHour int) {
	if l == nil {
		return 0, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := l.now().Add(-time.Hour)
	for _, h := range l.hits {
		if h.After(cut) {
			lastHour++
		}
	}
	return l.total, lastHour
}
