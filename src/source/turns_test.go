package source

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

func TestTurnsOfMemory(t *testing.T) {
	procs := int64(runtime.GOMAXPROCS(0))
	for memory, want := range map[int64]int64{0: procs, 1: 1, turnMemory: 1, 3 * turnMemory: min(3, procs), 1 << 50: procs} {
		if got := newTurns(memory).n; got != want {
			t.Errorf("%d bytes: %d turns, want %d", memory, got, want)
		}
	}
}

// Four turns, sixteen questions: never more than four compute at once. One that runs out of
// memory beside others is asked again alone and answers; one that runs out alone says so.
func TestTurnsAskAgainAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := turnsOf(4)
		lack := &query.QueryError{Kind: "out of memory", Message: "failed to allocate data of size 1.0 MiB"}
		var running, most atomic.Int64
		ask := func(fails func(beside int64) bool) (tries int, err error) {
			err = q.run(t.Context(), func() error {
				tries++
				n := running.Add(1)
				defer running.Add(-1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				time.Sleep(100 * time.Millisecond)
				if fails(running.Load() - 1) {
					return lack
				}
				return nil
			})
			return tries, err
		}
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Go(func() {
				tries, err := ask(func(beside int64) bool { return i%4 == 0 && beside > 0 })
				if err != nil || tries > 2 {
					t.Errorf("question %d: %d tries, %v", i, tries, err)
				}
			})
		}
		wg.Wait()
		if most.Load() != 4 {
			t.Errorf("%d at once, want 4", most.Load())
		}
		if tries, err := ask(func(int64) bool { return true }); tries != 2 || !errors.Is(err, lack) {
			t.Errorf("too large alone: %d tries, %v", tries, err)
		}
		if tries, err := ask(func(int64) bool { return false }); tries != 1 || err != nil {
			t.Errorf("after it: %d tries, %v", tries, err)
		}
	})
}

// A question that is too large even alone, asked again and again, does not stop quick ones.
func TestTurnsQuickBesideTooLarge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, n := range []int64{1, 4} {
			q := turnsOf(n)
			var wg sync.WaitGroup
			for range 2 {
				wg.Go(func() {
					for range 3 {
						_ = q.run(t.Context(), func() error {
							time.Sleep(20 * time.Second)
							return &query.QueryError{Kind: "out of memory", Message: "failed to allocate data of size 1.0 MiB"}
						})
					}
				})
			}
			var worst atomic.Int64
			for range 100 {
				wg.Go(func() {
					at := time.Now()
					_ = q.run(t.Context(), func() error { time.Sleep(100 * time.Millisecond); return nil })
					for d, m := int64(time.Since(at)), worst.Load(); d > m && !worst.CompareAndSwap(m, d); m = worst.Load() {
					}
				})
				time.Sleep(time.Second)
			}
			wg.Wait()
			if d := time.Duration(worst.Load()); d > 5*time.Second {
				t.Errorf("%d turns: a quick question took %s", n, d)
			}
		}
	})
}

// Waiting for a turn ends with the call, and a question that fails for another reason is asked once.
func TestTurnsWaitEndsWithTheCall(t *testing.T) {
	q := turnsOf(1)
	if err := q.run(t.Context(), func() error {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		return q.run(ctx, func() error { t.Error("ran without a turn"); return nil })
	}); !errors.Is(err, context.Canceled) {
		t.Errorf("a call that ended: %v", err)
	}
	other, tries := errors.New("other"), 0
	if err := turnsOf(4).run(t.Context(), func() error { tries++; return other }); !errors.Is(err, other) || tries != 1 {
		t.Errorf("%d tries, %v", tries, err)
	}
}

// TestTurnsEach: the parts of one call run one after the other when no turn is free, and beside
// each other, each in a turn, when some are.
func TestTurnsEach(t *testing.T) {
	for _, c := range []struct{ turns, most int64 }{{1, 1}, {3, 3}, {16, eachBeside}} {
		ts := turnsOf(c.turns)
		var now, most, ran atomic.Int64
		err := ts.run(t.Context(), func() error {
			return ts.each(t.Context(), 8, func(context.Context, int) error {
				n := now.Add(1)
				defer now.Add(-1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				ran.Add(1)
				time.Sleep(5 * time.Millisecond)
				return nil
			})
		})
		if err != nil || ran.Load() != 8 || most.Load() > c.most || c.turns > 1 && most.Load() < 2 {
			t.Errorf("%d turns: %d of 8 ran, %d at once, %v", c.turns, ran.Load(), most.Load(), err)
		}
		if !ts.sem.TryAcquire(c.turns) {
			t.Errorf("%d turns: one was not given back", c.turns)
		}
	}
	ts, bad := turnsOf(4), errors.New("bad")
	if err := ts.each(t.Context(), 8, func(_ context.Context, i int) error {
		if i == 3 {
			return bad
		}
		return nil
	}); !errors.Is(err, bad) {
		t.Errorf("the error of a part: %v", err)
	}
}

// A question that does not fit the engine's memory while the index of who uses a name is being built
// waits for it and is asked again; it is told to come back when the build outlasts the wait, and gets
// its own error at once when the index is there.
func TestLackOfMemoryWaitsForTheUsesIndex(t *testing.T) {
	t.Parallel()
	w := fixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.heavy <- struct{}{} // the build waits for its slot
	srv.StartReader()
	<-srv.Warmed()
	st := srv.peek()
	<-st.indexed
	lack := &query.QueryError{Kind: "out of memory", Message: "failed to allocate data of size 1.0 MiB"}
	asked := make(chan bool, 8)
	b := srv.lake(function.Builtin{}, func(_ context.Context, r *query.Repo, _ git.OID, call function.BuiltinCall) (query.Named, error) {
		asked <- r.UsesReady()
		if !r.UsesReady() || call.Args["name"] == "never" {
			return query.Named{}, lack
		}
		return query.Named{SQL: "SELECT 1 AS n", Release: func() {}}, nil
	})
	var id string
	for id = range st.repos {
	}
	if again, err := srv.waitUses(t.Context(), st, st.repos[id], time.Millisecond, lack); again || !isStillReading(err) {
		t.Errorf("a build that outlasts the wait: %v, %v; want still reading", again, err)
	}
	time.AfterFunc(300*time.Millisecond, func() { <-srv.heavy })
	rr, err := b.Run(t.Context(), function.BuiltinCall{Repository: id})
	if err != nil {
		t.Fatal(err)
	}
	rr.Release()
	if len(asked) < 2 || <-asked {
		t.Errorf("the index was there at the first try, or it was asked once")
	}
	if _, err := b.Run(t.Context(), function.BuiltinCall{Repository: id, Args: map[string]string{"name": "never"}}); !errors.Is(err, errQueryMemory) {
		t.Errorf("too large with the index there: %v", err)
	}
}
