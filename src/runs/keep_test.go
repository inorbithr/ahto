package runs

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// A cut row says so: truncated and the length before the cut; a row that was not cut has
// neither.
func TestEventCutIsMarked(t *testing.T) {
	st, _ := openStore(t)
	r := runIn(t, st, Running)
	long := strings.Repeat("a", 3*MaxText)
	cut := must[Event](t)(st.AddEvent(t.Context(), r.ID, "text", long))
	short := must[Event](t)(st.AddEvent(t.Context(), r.ID, "text", "hi"))
	if !cut.Truncated || cut.FullBytes != int64(len(long)) || len(cut.Text) > MaxText {
		t.Errorf("cut event %v bytes %d full %d", cut.Truncated, len(cut.Text), cut.FullBytes)
	}
	if short.Truncated || short.FullBytes != 0 {
		t.Errorf("short event %+v", short)
	}
	evs := must[[]Event](t)(st.Events(t.Context(), r.ID, cut.Seq-1, 10))
	if len(evs) != 2 || !evs[0].Truncated || evs[0].FullBytes != int64(len(long)) || evs[1].Truncated {
		t.Errorf("events read back %+v", evs)
	}
}

// The whole final answer is kept in the run's row up to the bound, marked when cut.
func TestAnswerKeptWhole(t *testing.T) {
	st, _ := openStore(t)
	r := runIn(t, st, Running)
	long := strings.Repeat("word ", 20<<10/5) // 20 KiB
	if err := st.SetAnswer(t.Context(), r.ID, long, 256<<10); err != nil {
		t.Fatal(err)
	}
	got, cut, n := must3(t)(st.Answer(t.Context(), r.ID))
	if got != long || cut || n != int64(len(long)) {
		t.Errorf("answer %d bytes cut %v n %d", len(got), cut, n)
	}
	if err := st.SetAnswer(t.Context(), r.ID, long, 4<<10); err != nil {
		t.Fatal(err)
	}
	got, cut, n = must3(t)(st.Answer(t.Context(), r.ID))
	if len(got) > 4<<10 || !cut || n != int64(len(long)) || !strings.HasSuffix(got, "...") {
		t.Errorf("cut answer %d bytes cut %v n %d", len(got), cut, n)
	}
	other := runIn(t, st, Running)
	if err := st.SetAnswer(t.Context(), other.ID, long, 0); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := must3(t)(st.Answer(t.Context(), other.ID)); got != "" {
		t.Errorf("max 0 kept %d bytes", len(got))
	}
}

func must3(t testing.TB) func(string, bool, int64, error) (string, bool, int64) {
	return func(s string, b bool, n int64, err error) (string, bool, int64) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return s, b, n
	}
}

// A diff is kept up to the per-run cap; past the total budget the oldest are emptied and
// marked dropped while their rows stay; a prune takes a diff with its run.
func TestDiffBudgetDropsOldest(t *testing.T) {
	st, clk := openStore(t)
	mk := func(n int) (Run, []byte) {
		clk.Add(time.Second)
		r := runIn(t, st, Running)
		d := bytes.Repeat([]byte{'x'}, n)
		kept, err := st.KeepDiff(t.Context(), r.ID, d, 100, 250)
		if err != nil {
			t.Fatal(err)
		}
		if !kept {
			t.Fatalf("diff of %d not kept", n)
		}
		return r, d
	}
	a, da := mk(100)
	b, db := mk(100)
	if got, dropped, err := st.Diff(t.Context(), a.ID); err != nil || dropped || !bytes.Equal(got, da) {
		t.Fatalf("a before: %d dropped %v %v", len(got), dropped, err)
	}
	c, dc := mk(100) // 300 in all, budget 250: the oldest goes
	if got, dropped, _ := st.Diff(t.Context(), a.ID); !dropped || len(got) != 0 {
		t.Errorf("oldest: %d bytes dropped %v", len(got), dropped)
	}
	for _, x := range []struct {
		id string
		d  []byte
	}{{b.ID, db}, {c.ID, dc}} {
		if got, dropped, _ := st.Diff(t.Context(), x.id); dropped || !bytes.Equal(got, x.d) {
			t.Errorf("newer diff %s: %d bytes dropped %v", x.id, len(got), dropped)
		}
	}
	if _, err := st.Get(t.Context(), a.ID); err != nil {
		t.Errorf("the row of a dropped diff stays: %v", err)
	}
	// Over the per-run cap, or a cap of 0: not kept at all.
	big := runIn(t, st, Running)
	if kept, _ := st.KeepDiff(t.Context(), big.ID, bytes.Repeat([]byte{'y'}, 101), 100, 250); kept {
		t.Error("a diff over the per-run cap was kept")
	}
	if kept, _ := st.KeepDiff(t.Context(), big.ID, []byte("z"), 0, 250); kept {
		t.Error("a diff was kept with the cap at 0")
	}
	if got, dropped, _ := st.Diff(t.Context(), big.ID); got != nil || dropped {
		t.Errorf("no diff expected: %q %v", got, dropped)
	}
}

// A finished run's diff goes with it when the run is pruned.
func TestDiffPrunedWithRun(t *testing.T) {
	st, clk := openStore(t)
	r := runIn(t, st, Running)
	if _, err := st.KeepDiff(t.Context(), r.ID, []byte("+x\n"), 100, 100); err != nil {
		t.Fatal(err)
	}
	must[Run](t)(st.Finish(t.Context(), r.ID, "p1", 0))
	clk.Add(48 * time.Hour)
	if n, err := st.Prune(t.Context(), clk.Now().Add(-time.Hour)); err != nil || n != 1 {
		t.Fatalf("pruned %d %v", n, err)
	}
	if got, _, err := st.Diff(t.Context(), r.ID); err != nil || got != nil {
		t.Errorf("diff after prune: %q %v", got, err)
	}
}

func TestKeptUntil(t *testing.T) {
	st, clk := openStore(t)
	r := runIn(t, st, Running)
	keep := 30 * 24 * time.Hour
	if got := r.KeptUntil(keep); !got.Equal(r.StartedAt.Add(keep)) {
		t.Errorf("live run kept until %v, started %v", got, r.StartedAt)
	}
	clk.Add(30 * time.Second)
	r = must[Run](t)(st.Finish(t.Context(), r.ID, "p1", 0))
	if got := r.KeptUntil(keep); !got.Equal(r.EndedAt.Add(keep)) {
		t.Errorf("ended run kept until %v, ended %v", got, r.EndedAt)
	}
}

// An event or an answer cut at its bound is cut on a rune boundary, whatever byte the bound
// falls on, and says how long it was before the cut.
func TestCutIsOnARuneBoundary(t *testing.T) {
	st, _ := openStore(t)
	for pad := range 4 { // the cut falls on each byte of a 3-byte character
		long := strings.Repeat("a", pad) + strings.Repeat("€", 2*MaxText)
		r := runIn(t, st, Running)
		ev := must[Event](t)(st.AddEvent(t.Context(), r.ID, "text", long))
		if !ev.Truncated || ev.FullBytes != int64(len(long)) || len(ev.Text) > MaxText || !utf8.ValidString(ev.Text) {
			t.Errorf("pad %d: event cut %v, %d bytes, full %d, valid %v", pad, ev.Truncated, len(ev.Text), ev.FullBytes, utf8.ValidString(ev.Text))
		}
		if err := st.SetAnswer(t.Context(), r.ID, long, MaxText); err != nil {
			t.Fatal(err)
		}
		text, cut, n, err := st.Answer(t.Context(), r.ID)
		if err != nil || !cut || n != int64(len(long)) || len(text) > MaxText || !utf8.ValidString(text) {
			t.Errorf("pad %d: answer cut %v, %d bytes, full %d, valid %v, %v", pad, cut, len(text), n, utf8.ValidString(text), err)
		}
	}
}
