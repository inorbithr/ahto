package runs

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a wall clock a test moves by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func openAt(t testing.TB, path string, c *clock) *Store {
	t.Helper()
	st, err := Open(t.Context(), Settings{Path: path}, Options{Now: c.Now})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func openStore(t testing.TB) (*Store, *clock) {
	t.Helper()
	c := newClock()
	st := openAt(t, filepath.Join(t.TempDir(), "runs", "runs.duckdb"), c)
	t.Cleanup(func() { _ = st.Close() })
	return st, c
}

func must[T any](t testing.TB) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// runIn makes a run and moves it to s along the table, on peer p1.
func runIn(t testing.TB, st *Store, s State) Run {
	t.Helper()
	ctx, ok := t.Context(), must[Run](t)
	r := ok(st.Create(ctx, New{TaskID: "task-1", Agent: "coder", BaseCommit: "abc123"}))
	if s == Queued {
		return r
	}
	r = ok(st.Assign(ctx, r.ID, "p1", time.Minute))
	switch s {
	case Assigned:
		return r
	case Lost:
		return ok(st.Lose(ctx, r.ID, "gone"))
	}
	r = ok(st.Start(ctx, r.ID, "p1", time.Minute))
	switch s {
	case Cancelled:
		r = ok(st.Transition(ctx, r.ID, Change{From: Running, To: Cancelled, Peer: "p1", Reason: "asked"}))
	case Finished:
		r = ok(st.Finish(ctx, r.ID, "p1", 0))
	case Failed:
		r = ok(st.Fail(ctx, r.ID, "p1", 2, "boom"))
	}
	return r
}

func allEvents(t testing.TB, st *Store, id string) []Event {
	t.Helper()
	var out []Event
	var after int64
	for {
		page := must[[]Event](t)(st.Events(t.Context(), id, after, 7))
		if len(page) == 0 {
			return out
		}
		out = append(out, page...)
		after = page[len(page)-1].Seq
	}
}

func TestEveryTransitionPair(t *testing.T) {
	st, _ := openStore(t)
	ctx := t.Context()
	for _, from := range States {
		for _, to := range States {
			t.Run(fmt.Sprintf("%s-%s", from, to), func(t *testing.T) {
				r := runIn(t, st, from)
				if r.State != from {
					t.Fatalf("set up %s, got %s", from, r.State)
				}
				before := allEvents(t, st, r.ID)
				c := Change{From: from, To: to, ExitCode: 3, Error: "why", Reason: "test"}
				if to == Assigned {
					c.Peer, c.Lease = "p2", time.Minute
				}
				got, err := st.Transition(ctx, r.ID, c)
				if Allowed(from, to) {
					if err != nil {
						t.Fatalf("allowed move refused: %v", err)
					}
					if got.State != to || got.Seq != r.Seq+1 {
						t.Fatalf("got %s seq %d, want %s seq %d", got.State, got.Seq, to, r.Seq+1)
					}
					last := allEvents(t, st, r.ID)[len(before)]
					if last.Kind != KindState || last.From != from || last.To != to || last.Seq != got.Seq {
						t.Fatalf("event %+v", last)
					}
					if got.LeaseUntil.IsZero() == to.Live() {
						t.Fatalf("lease %v in state %s", got.LeaseUntil, to)
					}
					return
				}
				var te *TransitionError
				if !errors.Is(err, ErrRefused) || !errors.As(err, &te) || te.Reason != ReasonNotAllowed {
					t.Fatalf("want a refusal by the table, got %v", err)
				}
				if after := must[Run](t)(st.Get(ctx, r.ID)); !reflect.DeepEqual(after, r) {
					t.Fatalf("row changed:\n%+v\n%+v", r, after)
				}
				if after := allEvents(t, st, r.ID); len(after) != len(before) {
					t.Fatalf("events %d, want %d", len(after), len(before))
				}
			})
		}
	}
}

func TestRowFields(t *testing.T) {
	st, c := openStore(t)
	ctx, ok := t.Context(), must[Run](t)
	r := ok(st.Create(ctx, New{TaskID: "t", Agent: "coder", BaseCommit: "abc"}))
	t0 := c.Now()
	if r.State != Queued || r.Seq != 1 || r.Peer != "" || !r.CreatedAt.Equal(t0) || !r.QueuedAt.Equal(t0) || r.ExitCode != nil {
		t.Fatalf("new run %+v", r)
	}
	c.Add(time.Second)
	r = ok(st.Assign(ctx, r.ID, "p1", time.Minute))
	if r.Peer != "p1" || !r.AssignedAt.Equal(c.Now()) || !r.LeaseUntil.Equal(c.Now().Add(time.Minute)) {
		t.Fatalf("assigned %+v", r)
	}
	r = ok(st.Refuse(ctx, r.ID, "p1", "busy"))
	if r.State != Queued || r.Peer != "" || !r.LeaseUntil.IsZero() || !r.QueuedAt.Equal(c.Now()) {
		t.Fatalf("refused %+v", r)
	}
	r = ok(st.Assign(ctx, r.ID, "p2", time.Minute))
	c.Add(time.Second)
	r = ok(st.Start(ctx, r.ID, "p2", 2*time.Minute))
	if !r.StartedAt.Equal(c.Now()) || !r.LeaseUntil.Equal(c.Now().Add(2*time.Minute)) {
		t.Fatalf("started %+v", r)
	}
	c.Add(time.Second)
	r = ok(st.Fail(ctx, r.ID, "p2", 7, "exit status 7"))
	if r.State != Failed || r.ExitCode == nil || *r.ExitCode != 7 || r.Error != "exit status 7" || !r.EndedAt.Equal(c.Now()) || !r.LeaseUntil.IsZero() {
		t.Fatalf("failed %+v", r)
	}
	var kinds []string
	for _, e := range allEvents(t, st, r.ID) {
		kinds = append(kinds, string(e.From)+">"+string(e.To)+"@"+e.Peer)
	}
	want := ">queued@ queued>assigned@p1 assigned>queued@p1 queued>assigned@p2 assigned>running@p2 running>failed@p2"
	if got := strings.Join(kinds, " "); got != want {
		t.Fatalf("events\n got %s\nwant %s", got, want)
	}
}

func TestRefusals(t *testing.T) {
	st, c := openStore(t)
	ctx := t.Context()
	reason := func(err error) string {
		var te *TransitionError
		if !errors.As(err, &te) {
			t.Fatalf("want a *TransitionError, got %v", err)
		}
		return te.Reason
	}
	r := runIn(t, st, Running)
	if _, err := st.Finish(ctx, r.ID, "p2", 0); reason(err) != ReasonOtherPeer {
		t.Fatalf("finish by another peer: %v", err)
	}
	if _, err := st.Assign(ctx, r.ID, "p1", time.Minute); reason(err) != ReasonStale {
		t.Fatalf("stale from: %v", err)
	}
	if _, err := st.Renew(ctx, r.ID, "p2", time.Minute); reason(err) != ReasonOtherPeer {
		t.Fatalf("renew by another peer: %v", err)
	}
	if _, err := st.Get(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get unknown: %v", err)
	}
	if _, err := st.Transition(ctx, "nope", Change{To: Lost}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("move unknown: %v", err)
	}
	if _, err := st.Events(ctx, "nope", 0, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("events of unknown: %v", err)
	}
	if _, err := st.Create(ctx, New{}); err == nil {
		t.Fatal("a run without an agent was made")
	}
	if _, err := st.AddEvent(ctx, r.ID, KindState, "x"); err == nil {
		t.Fatal("a state event was added by hand")
	}

	q := runIn(t, st, Finished)
	if _, err := st.Renew(ctx, q.ID, "p1", time.Minute); reason(err) != ReasonNoLease {
		t.Fatalf("renew a final run: %v", err)
	}

	a := runIn(t, st, Assigned)
	c.Add(2 * time.Minute)
	if _, err := st.Start(ctx, a.ID, "p1", time.Minute); reason(err) != ReasonExpired {
		t.Fatalf("start after the lease: %v", err)
	}
	if _, err := st.Renew(ctx, a.ID, "p1", time.Minute); reason(err) != ReasonExpired {
		t.Fatalf("renew after the lease: %v", err)
	}
	if got := must[Run](t)(st.Get(ctx, a.ID)); !reflect.DeepEqual(got, a) {
		t.Fatalf("row changed:\n%+v\n%+v", a, got)
	}
}

func TestOneWinnerPerTransition(t *testing.T) {
	st, _ := openStore(t)
	ctx := t.Context()
	r := runIn(t, st, Queued)
	const n = 16
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			_, errs[i] = st.Assign(ctx, r.ID, fmt.Sprintf("p%d", i), time.Minute)
		})
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrRefused):
			t.Fatalf("a loser got %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d winners", won)
	}
	if got := must[Run](t)(st.Get(ctx, r.ID)); got.Seq != 2 || len(allEvents(t, st, r.ID)) != 2 {
		t.Fatalf("seq %d after one move", got.Seq)
	}
}

func TestSeqGaplessUnderConcurrentWrites(t *testing.T) {
	st, _ := openStore(t)
	ctx := t.Context()
	r := runIn(t, st, Assigned)
	const writers, each = 8, 20
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for i := range each {
				if _, err := st.AddEvent(ctx, r.ID, "log", fmt.Sprintf("w%d-%d", w, i)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	// Renewals and a start race the appends: only transitions take seqs.
	wg.Go(func() {
		for range 5 {
			if _, err := st.Renew(ctx, r.ID, "p1", time.Minute); err != nil {
				t.Error(err)
			}
		}
		if _, err := st.Start(ctx, r.ID, "p1", time.Minute); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	events := allEvents(t, st, r.ID)
	want := 2 + writers*each + 1
	if len(events) != want {
		t.Fatalf("%d events, want %d", len(events), want)
	}
	for i, e := range events {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
	}
	if got := must[Run](t)(st.Get(ctx, r.ID)); got.Seq != int64(want) {
		t.Fatalf("row seq %d, want %d", got.Seq, want)
	}
}

func TestEventsAfter(t *testing.T) {
	st, _ := openStore(t)
	ctx := t.Context()
	r := runIn(t, st, Queued)
	for i := range 9 {
		if _, err := st.AddEvent(ctx, r.ID, "log", fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	ok := must[[]Event](t)
	page := ok(st.Events(ctx, r.ID, 3, 4))
	if len(page) != 4 || page[0].Seq != 4 || page[3].Seq != 7 || page[0].Text != "2" {
		t.Fatalf("page %+v", page)
	}
	if rest := ok(st.Events(ctx, r.ID, 7, 0)); len(rest) != 3 || rest[2].Seq != 10 {
		t.Fatalf("rest %+v", rest)
	}
	if none := ok(st.Events(ctx, r.ID, 10, 0)); len(none) != 0 {
		t.Fatalf("after the end %+v", none)
	}

	// A watcher wakes on the next write.
	ch := st.Changed()
	if _, err := st.AddEvent(ctx, r.ID, "log", "wake"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("no wake")
	}
}

func TestExpireMovesExactlyExpiredRuns(t *testing.T) {
	st, c := openStore(t)
	ctx, ok := t.Context(), must[Run](t)
	queued := runIn(t, st, Queued)
	assigned := runIn(t, st, Assigned)                                         // lease ends at +1m
	short := ok(st.Start(ctx, runIn(t, st, Assigned).ID, "p1", 3*time.Minute)) // +3m
	long := ok(st.Start(ctx, runIn(t, st, Assigned).ID, "p1", 9*time.Minute))  // +9m
	done := runIn(t, st, Finished)

	if lost := must[[]Run](t)(st.Expire(ctx, c.Now().Add(30*time.Second))); len(lost) != 0 {
		t.Fatalf("nothing has expired yet, lost %d", len(lost))
	}
	at := c.Now().Add(3 * time.Minute) // a lease ending exactly now has expired
	lost := must[[]Run](t)(st.Expire(ctx, at))
	var ids []string
	for _, r := range lost {
		ids = append(ids, r.ID)
		if r.State != Lost || !r.EndedAt.Equal(at) || !strings.HasPrefix(r.Error, "lease expired at ") {
			t.Fatalf("lost run %+v", r)
		}
		events := allEvents(t, st, r.ID)
		e := events[len(events)-1]
		if e.To != Lost || e.Seq != r.Seq || !e.At.Equal(at) || e.Text != r.Error {
			t.Fatalf("lost event %+v", e)
		}
	}
	want := []string{assigned.ID, short.ID} // ids made in one millisecond sort in any order
	slices.Sort(want)
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("lost %v, want %v", ids, want)
	}
	for _, r := range []Run{queued, long, done} {
		if got := ok(st.Get(ctx, r.ID)); !reflect.DeepEqual(got, r) {
			t.Fatalf("untouched run changed:\n%+v\n%+v", r, got)
		}
	}
	if again := must[[]Run](t)(st.Expire(ctx, at)); len(again) != 0 {
		t.Fatalf("second pass lost %d", len(again))
	}
}

func TestReconcile(t *testing.T) {
	asOf := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	claimed := []Run{
		{ID: "a", State: Running, AssignedAt: asOf.Add(-time.Minute)},
		{ID: "b", State: Assigned, AssignedAt: asOf.Add(-time.Minute)},
		{ID: "c", State: Running, AssignedAt: asOf.Add(-time.Minute)},
		{ID: "d", State: Assigned, AssignedAt: asOf.Add(time.Second)}, // too new to judge
		{ID: "e", State: Finished, AssignedAt: asOf.Add(-time.Hour)},  // not live
	}
	rep := Reconcile(claimed, []string{"z", "a", "x", "z"}, asOf)
	var missing []string
	for _, r := range rep.Missing {
		missing = append(missing, r.ID)
	}
	if !reflect.DeepEqual(missing, []string{"b", "c"}) || !reflect.DeepEqual(rep.Orphans, []string{"x", "z"}) {
		t.Fatalf("missing %v orphans %v", missing, rep.Orphans)
	}
	if !Reconcile(claimed[:1], []string{"a"}, asOf).Empty() {
		t.Fatal("agreeing sets reported a mismatch")
	}

	st, c := openStore(t)
	ctx := t.Context()
	alive := runIn(t, st, Running)
	gone := runIn(t, st, Assigned)
	other := must[Run](t)(st.Assign(ctx, runIn(t, st, Queued).ID, "p2", time.Minute))
	runIn(t, st, Finished)
	got := must[Report](t)(st.ReconcilePeer(ctx, "p1", []string{alive.ID, other.ID, "stray"}, c.Now()))
	if len(got.Missing) != 1 || got.Missing[0].ID != gone.ID || !reflect.DeepEqual(got.Orphans, []string{other.ID, "stray"}) {
		t.Fatalf("report %+v", got)
	}
}

func TestSurvivesReopen(t *testing.T) {
	c := newClock()
	path := filepath.Join(t.TempDir(), "runs", "runs.duckdb")
	st := openAt(t, path, c)
	ctx := t.Context()
	r := runIn(t, st, Running)
	if _, err := st.AddEvent(ctx, r.ID, "log", "before"); err != nil {
		t.Fatal(err)
	}
	r = must[Run](t)(st.Get(ctx, r.ID))
	before := allEvents(t, st, r.ID)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st = openAt(t, path, c)
	defer func() { _ = st.Close() }()
	if got := must[Run](t)(st.Get(ctx, r.ID)); !reflect.DeepEqual(got, r) {
		t.Fatalf("row after reopen:\n%+v\n%+v", r, got)
	}
	if got := allEvents(t, st, r.ID); !reflect.DeepEqual(got, before) {
		t.Fatalf("events after reopen:\n%+v\n%+v", before, got)
	}
	fin := must[Run](t)(st.Finish(ctx, r.ID, "p1", 0))
	if fin.Seq != r.Seq+1 {
		t.Fatalf("seq after reopen %d, want %d", fin.Seq, r.Seq+1)
	}
	if list := must[[]Run](t)(st.List(ctx, Filter{TaskID: "task-1", States: []State{Finished}})); len(list) != 1 {
		t.Fatalf("list %d", len(list))
	}
}

// A run keeps the person that started it, and a run with none keeps NULL, read back as "".
func TestRunStartedBy(t *testing.T) {
	st := openAt(t, filepath.Join(t.TempDir(), "runs", "runs.duckdb"), newClock())
	by, err := st.Create(t.Context(), New{Agent: "claude", StartedBy: "p-alice"})
	if err != nil {
		t.Fatal(err)
	}
	none, err := st.Create(t.Context(), New{Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{by.ID: "p-alice", none.ID: ""} {
		if r, err := st.Get(t.Context(), id); err != nil || r.StartedBy != want {
			t.Errorf("run %s started_by %q %v; want %q", id, r.StartedBy, err, want)
		}
	}
}

// Cancelled is final: a queued, assigned or running run moves to it, and nothing leaves it.
func TestCancelledIsFinal(t *testing.T) {
	if !Cancelled.Final() || Cancelled.Live() || !Cancelled.Valid() {
		t.Fatalf("cancelled: final %v live %v valid %v", Cancelled.Final(), Cancelled.Live(), Cancelled.Valid())
	}
	for _, from := range []State{Queued, Assigned, Running} {
		if !Allowed(from, Cancelled) {
			t.Errorf("%s to cancelled is not allowed", from)
		}
	}
	for _, to := range States {
		if Allowed(Cancelled, to) {
			t.Errorf("cancelled to %s is allowed", to)
		}
	}
	st, _ := openStore(t)
	r := runIn(t, st, Cancelled)
	if r.State != Cancelled || r.EndedAt.IsZero() || !r.LeaseUntil.IsZero() {
		t.Fatalf("cancelled run %+v", r)
	}
	if _, err := st.Prune(t.Context(), r.EndedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(t.Context(), r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a cancelled run is pruned like a final one: %v", err)
	}
}

// The row keeps whether the cost is a price: 0 with CostKnown false reads back unknown, a
// price reads back known, on Get and on List.
func TestUsageCostKnownStored(t *testing.T) {
	st, _ := openStore(t)
	ctx, ok := t.Context(), must[Run](t)
	for name, u := range map[string]Usage{
		"unknown": {InputTokens: 5, Turns: 1},
		"known":   {InputTokens: 5, CostUSD: 0.02, CostKnown: true, Turns: 1},
		"free":    {InputTokens: 5, CostKnown: true}, // a real price of 0 stays known
	} {
		r := ok(st.Create(ctx, New{Agent: name, BaseCommit: "abc"}))
		r = ok(st.Assign(ctx, r.ID, "p1", time.Minute))
		r = ok(st.Start(ctx, r.ID, "p1", time.Minute))
		r = ok(st.Transition(ctx, r.ID, Change{From: Running, To: Finished, Peer: "p1", Usage: &u}))
		got := ok(st.Get(ctx, r.ID))
		if got.Usage.CostKnown != u.CostKnown || got.Usage.CostUSD != u.CostUSD {
			t.Errorf("%s: row reads %+v, want %+v", name, got.Usage, u)
		}
	}
}
