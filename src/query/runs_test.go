package query

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/runs"
)

// runEngine is a locked-down engine over an empty lake, and a run table with one run
// that ended with a patch.
func runEngine(t *testing.T) (*Engine, *runs.Store, string) {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	w, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	if err := e.LockDown(t.Context()); err != nil {
		t.Fatal(err)
	}
	st, err := runs.Open(t.Context(), runs.Settings{Path: filepath.Join(t.TempDir(), "runs", "runs.duckdb")}, runs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := t.Context()
	r, err := st.Create(ctx, runs.New{Agent: "claude", BaseCommit: "abc", Provider: "firecracker", Repo: "https://example.com/r.git"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Assign(ctx, r.ID, "peer-1", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Start(ctx, r.ID, "peer-1", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddEvent(ctx, r.ID, "tool", "asked dev@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddPatch(ctx, r.ID, "patch", runs.Patch{
		Files: []string{"a.go"}, Commands: []string{"go test ./..."}, Hosts: []string{"proxy.golang.org"}, BaseCommit: "abc", DiffSHA256: "d1ff",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Finish(ctx, r.ID, "peer-1", 0); err != nil {
		t.Fatal(err)
	}
	return e, st, r.ID
}

func admitting(st *runs.Store) Admit {
	return func(context.Context) (RunSource, error) { return st, nil }
}

// An admitted query reads the run views by their bare names, joins them, and gets its
// text masked like any client SQL.
func TestRunViews(t *testing.T) {
	e, st, id := runEngine(t)
	ctx := WithRuns(t.Context(), admitting(st))
	res, _, err := e.Select(ctx, `SELECT run_id, peer, provider, agent, repo, base_commit, diff_sha256, files, commands, hosts, state
		FROM run_changes ORDER BY ended_at DESC`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("rows %v", res.Rows)
	}
	got := strings.TrimSpace(fmt.Sprintln(res.Rows[0]...))
	want := id + " peer-1 firecracker claude https://example.com/r.git abc d1ff [a.go] [go test ./...] [proxy.golang.org] finished"
	if got != want {
		t.Errorf("run_changes\n got %s\nwant %s", got, want)
	}
	res, _, err = e.Select(ctx, `SELECT e.kind, e.text FROM run_events e JOIN runs r ON r.id = e.run_id WHERE e.kind = 'tool'`, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 || res.Rows[0][1] != "asked "+HiddenEmail {
		t.Errorf("events %v; want the address hidden", res.Rows)
	}
	var n int
	if _, err := e.SelectEach(ctx, "SELECT * FROM run_events", 100, func([]string) error { return nil }, func([]any) error { n++; return nil }); err != nil || n != 6 {
		t.Errorf("SelectEach: %d events, %v", n, err)
	}
}

// A query that is not admitted cannot read a run view whatever the SQL around it, and
// fails with ErrDenied, not a query error.
func TestRunViewsDenied(t *testing.T) {
	e, st, _ := runEngine(t)
	refuse := WithRuns(t.Context(), func(context.Context) (RunSource, error) { return nil, errors.New("not an admin") })
	for _, sql := range []string{
		"SELECT * FROM runs",
		"SELECT count(*) FROM run_events",
		"SELECT files FROM run_changes",
		"SELECT * FROM run_changes()",
		"WITH x AS (SELECT * FROM runs) SELECT id FROM x",
		"SELECT * FROM query_table('run_events')",
		"SELECT * FROM (SELECT 1) a, (SELECT count(*) FROM RUN_CHANGES) b",
		"SELECT 1 WHERE EXISTS (SELECT 1 FROM run_events)",
	} {
		for name, ctx := range map[string]context.Context{"no gate": t.Context(), "refused": refuse} {
			_, _, err := e.Select(ctx, sql, 10)
			if !errors.Is(err, ErrDenied) {
				t.Errorf("%s: %s: %v, want ErrDenied", name, sql, err)
			}
			_, err = e.SelectEach(ctx, sql, 10, func([]string) error { return nil }, func([]any) error { return nil })
			if !errors.Is(err, ErrDenied) {
				t.Errorf("%s: SelectEach %s: %v, want ErrDenied", name, sql, err)
			}
		}
	}
	if _, _, err := e.Select(refuse, "SELECT * FROM runs", 1); err == nil || !strings.Contains(err.Error(), "not an admin") {
		t.Errorf("the refusal %v does not say why", err)
	}
	// A query that reads no run view does not ask: admit is not called.
	asked := false
	ctx := WithRuns(t.Context(), func(context.Context) (RunSource, error) { asked = true; return st, nil })
	if _, _, err := e.Select(ctx, "SELECT 1", 1); err != nil || asked {
		t.Errorf("SELECT 1: %v, asked %v", err, asked)
	}
}
