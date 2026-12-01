package query

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/runs"
)

// ErrDenied is the error of a query that reads the run table (runs, run_events,
// run_changes) for a caller who may not: only a network admin of `ahto serve` may.
var ErrDenied = errors.New("permission denied")

// RunSource is the run table as the query engine reads it: *runs.Store.
type RunSource interface {
	Rows(ctx context.Context, view string) (iter.Seq2[[]any, error], error)
}

// Admit says whether the caller of ctx may read the run table, and gives it.
type Admit func(ctx context.Context) (RunSource, error)

type runsKey struct{}

// runsGate is the run table of one query: admit is asked once, when DuckDB first binds a
// run view, and denied records a refusal so the query fails with ErrDenied.
type runsGate struct {
	admit  Admit
	once   sync.Once
	src    RunSource
	err    error
	denied bool
	mu     sync.Mutex
}

// WithRuns is ctx in which a query may read the run views once admit lets it. A query
// without it reads none: the source service attaches it to a client's SQL (RunQuery,
// StreamQuery) and the run built-ins to theirs; a function's SQL never has it.
func WithRuns(ctx context.Context, admit Admit) context.Context {
	return context.WithValue(ctx, runsKey{}, &runsGate{admit: admit})
}

// probe is ctx with a gate that admits no one when ctx has none, so a refusal is seen.
func probe(ctx context.Context) (context.Context, *runsGate) {
	if g, ok := ctx.Value(runsKey{}).(*runsGate); ok {
		return ctx, g
	}
	g := &runsGate{}
	return context.WithValue(ctx, runsKey{}, g), g
}

// source is the run table for a query in ctx, or the refusal, which it records.
func (g *runsGate) source(ctx context.Context) (RunSource, error) {
	g.once.Do(func() {
		if g.admit == nil {
			g.err = errors.New("this query does not read the run table")
			return
		}
		g.src, g.err = g.admit(ctx)
		if g.err == nil && g.src == nil {
			g.err = errors.New("this gateway keeps no run table (ahto serve does)")
		}
	})
	if g.err != nil {
		g.mu.Lock()
		g.denied = true
		g.mu.Unlock()
		return nil, g.refusal()
	}
	return g.src, nil
}

// refusal is the error of a query the gate refused, without DuckDB's wrapping.
func (g *runsGate) refusal() error { return Refusal(g.err) }

// Refusal is the error of a read of the run table that admit refused with why: it is
// ErrDenied, and keeps why, so a status in it keeps its code.
func Refusal(why error) error {
	return fmt.Errorf("query: the run table is for a network admin of ahto serve only: %w: %w", why, ErrDenied)
}

func (g *runsGate) wasDenied() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.denied
}

// runFunctions are the table functions of the run views (runs.Views), each named as its
// view; views maps the bare names to them.
func runFunctions() []duckdb.Function {
	out := make([]duckdb.Function, 0, len(runs.Views))
	for _, v := range runs.Views {
		out = append(out, duckdb.Table(v.Name, duckdb.TableSpec{
			Columns: v.Columns,
			Rows: func(ctx context.Context, _ map[string]any, _ ...any) (iter.Seq2[[]any, error], error) {
				_, g := probe(ctx)
				src, err := g.source(ctx)
				if err != nil {
					return nil, err
				}
				return src.Rows(ctx, v.Name)
			},
		}))
	}
	return out
}
