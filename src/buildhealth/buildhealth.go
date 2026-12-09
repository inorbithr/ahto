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

// MaxEntries bounds the record: a kind and repository pair past it is not recorded.
const MaxEntries = 512

// maxHits bounds the spill cap hit times kept for the last hour.
const maxHits = 256

// Classify names the outcome of err: "" is OutcomeOK.
func Classify(err error) string {
	switch {
	case err == nil:
		return OutcomeOK
	case strings.Contains(err.Error(), "max_temp_directory_size"):
		return OutcomeSpillCap
	case strings.Contains(err.Error(), "Out of Memory"):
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
// for a success.
func (l *Log) Record(kind, name string, err error) {
	if l == nil {
		return
	}
	out := Classify(err)
	at := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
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
	if out == OutcomeSpillCap {
		l.total++
		l.hits = append(l.hits, at)
		if len(l.hits) > maxHits {
			l.hits = l.hits[len(l.hits)-maxHits:]
		}
	}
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
