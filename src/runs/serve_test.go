package runs

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

// TestExpireEvery proves the ticker judges leases by the store's clock: with the wall
// clock still, nothing is lost however often it ticks; once the injected clock passes
// the lease, the next tick marks the run lost and hands it over.
func TestExpireEvery(t *testing.T) {
	st, c := openStore(t)
	ctx := t.Context()
	r := runIn(t, st, Running) // lease ends at +1m on the injected clock
	got := make(chan []Run, 4)
	go st.ExpireEvery(ctx, 5*time.Millisecond, func(lost []Run, err error) {
		if err != nil {
			t.Error(err)
		}
		got <- lost
	})
	time.Sleep(50 * time.Millisecond) // about ten ticks at the same injected time
	if cur := must[Run](t)(st.Get(ctx, r.ID)); cur.State != Running {
		t.Fatalf("lost before its lease ran out: %+v", cur)
	}
	c.Add(time.Minute)
	select {
	case lost := <-got:
		if len(lost) != 1 || lost[0].ID != r.ID || lost[0].State != Lost {
			t.Fatalf("lost %+v", lost)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the ticker lost nothing")
	}
}

// TestLoseMissing proves a node's start marks lost the runs it held, and only those.
func TestLoseMissing(t *testing.T) {
	st, c := openStore(t)
	ctx := t.Context()
	running := runIn(t, st, Running)
	assigned := runIn(t, st, Assigned)
	alive := runIn(t, st, Running)
	other := must[Run](t)(st.Assign(ctx, runIn(t, st, Queued).ID, "p2", time.Minute))
	done := runIn(t, st, Finished)
	lost, err := st.LoseMissing(ctx, "p1", []string{alive.ID}, c.Now(), "the node restarted")
	if err != nil {
		t.Fatal(err)
	}
	if len(lost) != 2 {
		t.Fatalf("lost %d runs, want 2", len(lost))
	}
	for _, r := range lost {
		if (r.ID != running.ID && r.ID != assigned.ID) || r.State != Lost || r.Error != "the node restarted" {
			t.Fatalf("lost %+v", r)
		}
	}
	for _, r := range []Run{alive, other, done} {
		if cur := must[Run](t)(st.Get(ctx, r.ID)); cur.State != r.State {
			t.Fatalf("run %s moved to %s", r.ID, cur.State)
		}
	}

	// With no peer, every live run not in alive goes, whoever holds it.
	lost, err = st.LoseMissing(ctx, "", []string{alive.ID}, c.Now(), "ahto restarted")
	if err != nil {
		t.Fatal(err)
	}
	if len(lost) != 1 || lost[0].ID != other.ID || lost[0].State != Lost || lost[0].Peer != "p2" {
		t.Fatalf("lost %+v, want only p2's run", lost)
	}
	if cur := must[Run](t)(st.Get(ctx, alive.ID)); cur.State != Running {
		t.Fatalf("the alive run moved to %s", cur.State)
	}
}

func TestListPages(t *testing.T) {
	st, c := openStore(t)
	ctx := t.Context()
	var ids []string
	for range 5 {
		ids = append(ids, runIn(t, st, Queued).ID)
		c.Add(time.Millisecond) // one id per millisecond, so they sort as made
	}
	if _, err := st.Create(ctx, New{Agent: "other"}); err != nil {
		t.Fatal(err)
	}
	var got []string
	after := ""
	for {
		page := must[[]Run](t)(st.List(ctx, Filter{Agent: "coder", Newest: true, After: after, Limit: 2}))
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			got = append(got, r.ID)
		}
		after = page[len(page)-1].ID
	}
	want := []string{ids[4], ids[3], ids[2], ids[1], ids[0]}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("newest first %v, want %v", got, want)
	}
	if old := must[[]Run](t)(st.List(ctx, Filter{After: ids[3]})); len(old) != 2 || old[0].ID != ids[4] {
		t.Fatalf("oldest first after %s: %+v", ids[3], old)
	}
}

func TestEventTextIsCapped(t *testing.T) {
	st, _ := openStore(t)
	ctx := t.Context()
	r := runIn(t, st, Running)
	long := strings.Repeat("é", MaxText) // two bytes each
	e := must[Event](t)(st.AddEvent(ctx, r.ID, "log", long))
	fin := must[Run](t)(st.Transition(ctx, r.ID, Change{From: Running, To: Failed, Error: long}))
	events := allEvents(t, st, r.ID)
	for _, got := range []string{e.Text, events[len(events)-2].Text, events[len(events)-1].Text, fin.Error} {
		if len(got) > MaxText || !utf8.ValidString(got) || !strings.HasSuffix(got, "...") {
			t.Fatalf("text of %d bytes, valid %v", len(got), utf8.ValidString(got))
		}
	}
	if events[len(events)-1].Seq != fin.Seq {
		t.Fatalf("seq %d, want %d", events[len(events)-1].Seq, fin.Seq)
	}
}

// TestAssignedCanFail proves a run its peer could not start ends failed, not stuck.
func TestAssignedCanFail(t *testing.T) {
	st, _ := openStore(t)
	r := runIn(t, st, Assigned)
	got, err := st.Transition(t.Context(), r.ID, Change{From: Assigned, To: Failed, Peer: "p1", ExitCode: NoExitCode, Error: "not ready"})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Failed || got.ExitCode == nil || *got.ExitCode != NoExitCode || !got.StartedAt.IsZero() || !got.LeaseUntil.IsZero() {
		t.Fatalf("%+v", got)
	}
}

// TestSecretsAreRedacted proves no secret reaches the file: not in a prompt, a tool's
// input or output, an answer, nor a run's error, on the row or in its event.
func TestSecretsAreRedacted(t *testing.T) {
	st, _ := openStore(t)
	ctx := t.Context()
	fake := secscantest.Fake()
	r := runIn(t, st, Running)
	for kind, text := range map[string]string{
		"prompt":      "use the token " + fake["github-pat"] + " to push",
		"tool_call":   `http_get {"url":"https://bot:` + fake["generic-secret"] + `@git.example.com/x.git","api_key": "` + fake["generic-secret"] + `"}`,
		"tool_result": "http_get: AWS_SECRET_ACCESS_KEY=" + fake["aws-secret-access-key"] + "\nid " + fake["aws-access-key"],
		"answer":      fake["private-key"],
		"usage":       "ANTHROPIC_API_KEY=" + fake["anthropic-key"] + " CLAUDE_CODE_OAUTH_TOKEN " + strings.Replace(fake["anthropic-key"], "api03", "oat01", 1),
	} {
		e := must[Event](t)(st.AddEvent(ctx, r.ID, kind, text))
		if leak := secscantest.Leaks(e.Text); leak != "" {
			t.Errorf("%s event kept %s: %s", kind, leak, e.Text)
		}
	}
	fin := must[Run](t)(st.Transition(ctx, r.ID, Change{From: Running, To: Failed, Error: "push failed for " + fake["slack-bot-token"]}))
	if leak := secscantest.Leaks(fin.Error); leak != "" {
		t.Errorf("the error kept %s: %s", leak, fin.Error)
	}
	for _, e := range allEvents(t, st, r.ID) {
		if leak := secscantest.Leaks(e.Text); leak != "" {
			t.Errorf("event %d (%s) kept %s: %s", e.Seq, e.Kind, leak, e.Text)
		}
	}
	if got := must[Run](t)(st.Get(ctx, r.ID)); secscantest.Leaks(got.Error) != "" || !strings.Contains(got.Error, "push failed for ") {
		t.Errorf("row error %q", got.Error)
	}
}

// TestStoreIsPrivate proves the run table keeps its file to this user: the file is
// 0600 after a write, and a folder its group or others can use is refused, since the
// write-ahead log DuckDB makes again after each checkpoint takes the umask's mode.
func TestStoreIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes do not hold permissions on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "runs", "runs.duckdb")
	st, err := Open(t.Context(), Settings{Path: path}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Create(t.Context(), New{Agent: "coder"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Dir(path), path} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %v, want no access for others", filepath.Base(p), fi.Mode().Perm())
		}
	}
	_ = st.Close()

	open := filepath.Join(dir, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o755, 0o777} {
		if err := os.Chmod(open, mode); err != nil {
			t.Fatal(err)
		}
		st, err := Open(t.Context(), Settings{Path: filepath.Join(open, "runs.duckdb")}, Options{})
		if err == nil {
			_ = st.Close()
			t.Errorf("a folder of mode %v was taken", mode)
		} else if !strings.Contains(err.Error(), "open to others") {
			t.Errorf("mode %v: %v", mode, err)
		}
	}
}
