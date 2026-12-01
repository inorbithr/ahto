package runs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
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
		StateHash: st.HashState("state"), Answers: `{"a":{"choice":"x"}}`, LatencyMS: 12,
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
	// The outcome is recorded beside the decision and read back with the rest of the row.
	if err := st.SetOutcome(ctx, old.ID, `{"a":"x"}`); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetDecision(ctx, old.ID)
	if err != nil || got.Outcomes != `{"a":"x"}` || got.OutcomeAt.IsZero() || got.Calibrated || got.StateHash != old.StateHash {
		t.Errorf("after the outcome: %+v, %v", got, err)
	}
	if err := st.SetOutcome(ctx, "01NOPE", "{}"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown decision: %v", err)
	}
	if _, err := st.GetDecision(ctx, "01NOPE"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown decision: %v", err)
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

// The state hash is keyed: a guessable state is not matched by a plain sha256 of the
// guess, the same state hashes the same under the same key, and the key lives beside the
// file, private, and survives a reopen.
func TestStateHashIsKeyed(t *testing.T) {
	st, _ := openStore(t)
	const guess = "approve"
	plain := sha256.Sum256([]byte(guess))
	h := st.HashState(guess)
	if h == hex.EncodeToString(plain[:]) {
		t.Fatal("the state hash is a plain sha256, so a guess confirms it")
	}
	if h != st.HashState(guess) || h == st.HashState("reject") {
		t.Error("the hash is not stable or not distinct")
	}
	dir := filepath.Dir(st.keyPath)
	fi, err := os.Stat(filepath.Join(dir, keyName))
	if err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("key file: %v, %v", fi, err)
	}
	other, err := loadKey(t.TempDir())
	if err != nil || hex.EncodeToString(other) == hex.EncodeToString(st.key) {
		t.Errorf("another node shares the key: %v", err)
	}
	again, err := loadKey(dir)
	if err != nil || string(again) != string(st.key) {
		t.Errorf("the key changed on reopen: %v", err)
	}
}
