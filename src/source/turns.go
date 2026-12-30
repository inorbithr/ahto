package source

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/inorbithr/ahto/src/buildhealth"
	"github.com/inorbithr/ahto/src/query"
)

// turnMemory is the engine memory one turn stands for: three explain_symbol at once fit an engine
// with 1 GB on a large repository, four sometimes do not (atlas/studies/0156).
const turnMemory = 300 << 20

// A slow question must not stop the others: it keeps its turn for turnHold and then computes on
// without one. So a turn comes free every turnHold at the latest; behind a long line nobody waits
// longer than turnWait.
const (
	turnHold = 2 * time.Second
	turnWait = 10 * time.Second
)

// turns lets as many built-ins compute at the same time as the engine's memory holds; the others
// wait for a turn. DuckDB bounds the memory of the engine only, not of a query, so without it a
// few agents that ask at once take each other's memory and all of them fail.
type turns struct {
	sem *semaphore.Weighted
	n   int64
}

// newTurns is the turns of an engine with memory bytes; 0 is an engine without a limit.
func newTurns(memory int64) *turns {
	n := int64(runtime.GOMAXPROCS(0))
	if memory > 0 {
		n = max(min(n, memory/turnMemory), 1)
	}
	return turnsOf(n)
}

func turnsOf(n int64) *turns { return &turns{semaphore.NewWeighted(n), n} }

// run runs do in a turn. When the engine has no memory left for it, do runs once more with every
// turn, so no other built-in runs beside it. Waiting ends with ctx.
func (t *turns) run(ctx context.Context, do func() error) error {
	err := t.with(ctx, 1, do)
	if t.n > 1 && lacksMemory(err) {
		err = t.with(ctx, t.n, do)
	}
	return err
}

// lacksMemory is whether err says that the engine had no memory left: its own error, or one of our two answers for
// it. Another status can hold a caller's own words.
func lacksMemory(err error) bool {
	if isStatus(err) {
		return errors.Is(err, errQueryMemory) || errors.Is(err, errLackMemory)
	}
	return ownLack(err) && buildhealth.IsOutOfMemory(err)
}

func (t *turns) with(ctx context.Context, n int64, do func() error) error {
	wait, cancel := context.WithTimeout(ctx, turnWait)
	err := t.sem.Acquire(wait, n)
	cancel()
	if err != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return do()
	}
	release := sync.OnceFunc(func() { t.sem.Release(n) })
	defer release()
	defer time.AfterFunc(turnHold, release).Stop()
	return do()
}

// eachBeside is the most queries of one call that run at once.
const eachBeside = 4

// each runs do for 0 to n-1 in the turn its caller holds: one after the other, and beside each
// other only in turns that are free now.
func (t *turns) each(ctx context.Context, n int, do func(ctx context.Context, i int) error) error {
	g, gctx := errgroup.WithContext(ctx)
	var next atomic.Int64
	work := func() error {
		for gctx.Err() == nil {
			i := int(next.Add(1)) - 1
			if i >= n {
				return nil
			}
			if err := do(gctx, i); err != nil {
				return err
			}
		}
		return nil
	}
	g.Go(work)
	for range min(n, eachBeside) - 1 {
		if !t.sem.TryAcquire(1) {
			break
		}
		g.Go(func() error {
			defer t.sem.Release(1)
			return work()
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

// arrow is the rows of q and of the queries that follow it, all computed when it returns. The rows
// of several are taken out of the engine: a reader holds a connection until it is released, and
// calls that hold some while they wait for more would wait for each other.
func (t *turns) arrow(ctx context.Context, r *query.Repo, q query.Named) (array.RecordReader, error) {
	if len(q.Next) == 0 {
		return r.Arrow(ctx, q)
	}
	qs := append([]query.Named{q}, q.Next...)
	schemas, batches := make([]*arrow.Schema, len(qs)), make([][]arrow.RecordBatch, len(qs))
	defer func() {
		for _, b := range slices.Concat(batches...) {
			b.Release()
		}
	}()
	err := t.each(ctx, len(qs), func(ctx context.Context, i int) error {
		rr, err := r.Arrow(ctx, qs[i])
		if err != nil {
			return err
		}
		defer rr.Release()
		schemas[i] = rr.Schema()
		for rr.Next() {
			b := rr.RecordBatch()
			b.Retain()
			batches[i] = append(batches[i], b)
		}
		return rr.Err()
	})
	if err != nil {
		return nil, err
	}
	return array.NewRecordReader(schemas[0], slices.Concat(batches...))
}
