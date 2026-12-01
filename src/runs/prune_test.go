package runs

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestPrune proves retention: a run that ended more than keep ago goes with its
// events, a recent one stays, and a queued or live run stays however old it is.
func TestPrune(t *testing.T) {
	st, c := openStore(t)
	ctx := t.Context()
	old := map[State]Run{}
	for _, s := range []State{Queued, Assigned, Running, Finished, Failed, Lost} {
		old[s] = runIn(t, st, s)
	}
	c.Add(48 * time.Hour)
	recent := runIn(t, st, Finished)

	got := make(chan int64, 1)
	pctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		st.PruneEvery(pctx, time.Hour, 24*time.Hour, func(n int64, err error) {
			if err != nil {
				t.Error(err)
			}
			got <- n
		})
	}()
	select {
	case n := <-got:
		if n != 3 {
			t.Fatalf("pruned %d runs, want 3", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PruneEvery did not prune at start")
	}
	cancel()
	<-done

	for s, r := range old {
		_, err := st.Get(ctx, r.ID)
		gone := s.Final()
		if gone != (err != nil) {
			t.Errorf("%s run: Get err %v, want gone=%v", s, err, gone)
		}
		var n int
		if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM run_events WHERE run_id = ?`, r.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if gone != (n == 0) {
			t.Errorf("%s run: %d events left, want gone=%v", s, n, gone)
		}
	}
	if _, err := st.Get(ctx, recent.ID); err != nil {
		t.Errorf("recent run was pruned: %v", err)
	}
	if len(allEvents(t, st, recent.ID)) == 0 {
		t.Error("recent run lost its events")
	}
}

// TestKeepIsValidated proves runs.keep has a floor and a default.
func TestKeepIsValidated(t *testing.T) {
	var s Settings
	s.SetDefaults()
	if s.Keep != DefaultKeep {
		t.Fatalf("default keep %s", s.Keep)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.Keep = time.Minute
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "runs.keep") {
		t.Fatalf("keep 1m: %v", err)
	}
}

// A decision is a row of the decisions view, with hashes and no state, and Prune
// deletes the decisions older than its cut-off with the runs.
func TestDecisions(t *testing.T) {
	st, c := openStore(t)
	ctx := t.Context()
	old := must[Decision](t)(st.AddDecision(ctx, Decision{
		Caller: "loopback", Provider: "local", Model: "m", QuestionsHash: QuestionsHash([]string{"b", "a"}),
		StateHash: Hash("state"), Answers: `{"a":{"choice":"x"}}`, LatencyMS: 12,
	}))
	if old.ID == "" || old.At.IsZero() {
		t.Fatalf("id and time are set: %+v", old)
	}
	if QuestionsHash([]string{"a", "b"}) != QuestionsHash([]string{"b", "a"}) {
		t.Error("the questions hash depends on order")
	}
	if _, err := st.AddDecision(ctx, Decision{Provider: "local"}); err == nil {
		t.Error("a decision without hashes was written")
	}
	c.Add(48 * time.Hour)
	must[Decision](t)(st.AddDecision(ctx, Decision{Caller: "loopback", Provider: "agent", QuestionsHash: "q", StateHash: "s", Answers: "{}", Abstained: true}))

	count := func() (n int) {
		if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM decisions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count() != 2 {
		t.Fatalf("decisions: %d", count())
	}
	if _, err := st.Prune(ctx, c.Now().Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if count() != 1 {
		t.Errorf("after prune: %d", count())
	}
}
