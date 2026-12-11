package runs

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

func columns(t *testing.T, db *duckdb.DB, table string) map[string]bool {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT column_name FROM information_schema.columns WHERE table_name = ?`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		got[c] = true
	}
	return got
}

// Migration 00016 applied to a table that holds runs: the rows from before it read back
// with the defaults, and its Down leaves them and drops what it added.
func TestMigration00016OnPopulatedTable(t *testing.T) {
	ctx := t.Context()
	ds := duckdb.Settings{Path: filepath.Join(t.TempDir(), "runs.duckdb")}
	ds.SetDefaults()
	db, err := duckdb.Open(ctx, ds)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m, err := adapters.NewMigrator("runs", duckdb.Kind, db, &ds)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if res, err := m.Down(ctx); err != nil || res == nil || res.Version != 17 { // 00017 is the newest
		t.Fatalf("down of 00017: %+v %v", res, err)
	}
	down := func() {
		t.Helper()
		res, err := m.Down(ctx)
		if err != nil || res == nil || res.Version != 16 {
			t.Fatalf("down: %+v %v", res, err)
		}
	}
	down() // the table as it was before 00016
	if c := columns(t, db, "runs"); c["answer"] || c["answer_bytes"] || c["answer_truncated"] {
		t.Fatalf("columns after the first down: %v", c)
	}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `INSERT INTO runs (id, agent, state, created_at, queued_at, ended_at, last_seq) VALUES ('old1', 'claude', 'finished', ?, ?, ?, 1)`, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO run_events (run_id, seq, happened_at, kind, text) VALUES ('old1', 1, ?, 'answer', 'old answer')`, now); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Up(ctx); err != nil { // 00016 on the populated table
		t.Fatal(err)
	}
	var answer string
	var cut bool
	var n int64
	if err := db.QueryRowContext(ctx, `SELECT answer, answer_truncated, answer_bytes FROM runs WHERE id = 'old1'`).Scan(&answer, &cut, &n); err != nil {
		t.Fatal(err)
	}
	if answer != "" || cut || n != 0 {
		t.Errorf("old run reads %q %v %d, want the defaults", answer, cut, n)
	}
	var text string
	if err := db.QueryRowContext(ctx, `SELECT text, truncated, full_bytes FROM run_events WHERE run_id = 'old1'`).Scan(&text, &cut, &n); err != nil {
		t.Fatal(err)
	}
	if text != "old answer" || cut || n != 0 {
		t.Errorf("old event reads %q %v %d, want the defaults", text, cut, n)
	}
	var diffs int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM run_diffs`).Scan(&diffs); err != nil || diffs != 0 {
		t.Errorf("run_diffs: %d %v", diffs, err)
	}

	if res, err := m.Down(ctx); err != nil || res == nil || res.Version != 17 { // 00017 sits on top again
		t.Fatalf("down of 00017: %+v %v", res, err)
	}
	down() // Down with data in the table
	if c := columns(t, db, "run_events"); c["truncated"] || c["full_bytes"] {
		t.Errorf("run_events after down: %v", c)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM run_diffs`).Scan(&diffs); err == nil {
		t.Error("run_diffs still exists after down")
	}
	var id string
	if err := db.QueryRowContext(ctx, `SELECT id FROM runs`).Scan(&id); err != nil || id != "old1" {
		t.Errorf("the run after down: %q %v", id, err)
	}
	if _, err := m.Up(ctx); err != nil { // and up again
		t.Fatal(err)
	}
}

// dumpRuns is every column of every row of runs, by id, as text: the thing a rebuild of the
// table must keep whole.
func dumpRuns(t *testing.T, db *duckdb.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT * FROM runs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for i, c := range cols {
			fmt.Fprintf(&b, "%s=%v|", c, vals[i])
		}
		out = append(out, b.String())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Migration 00017 rebuilds runs without the CHECK that named the states: every column of
// every row is kept (compared whole, before and after Up and after Down), cancelled is
// accepted, and its Down puts the CHECK back, reading cancelled as failed.
func TestMigration00017RunCancelled(t *testing.T) {
	ctx := t.Context()
	ds := duckdb.Settings{Path: filepath.Join(t.TempDir(), "runs.duckdb")}
	ds.SetDefaults()
	db, err := duckdb.Open(ctx, ds)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m, err := adapters.NewMigrator("runs", duckdb.Kind, db, &ds)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	after := columns(t, db, "runs")
	if res, err := m.Down(ctx); err != nil || res == nil || res.Version != 17 {
		t.Fatalf("down: %+v %v", res, err)
	}
	before := columns(t, db, "runs")
	if len(before) != len(after) {
		t.Fatalf("columns before %v, after %v", before, after)
	}
	for c := range before {
		if !after[c] {
			t.Errorf("column %s is gone after 00017", c)
		}
	}

	// Rows of every state the old CHECK allows, every column set to a value of its own.
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	ins := `INSERT INTO runs (id, task_id, agent, base_commit, peer, state, created_at, queued_at, assigned_at, started_at, ended_at,
	lease_until, exit_code, error, last_seq, provider, repo, model, input_tokens, output_tokens, cached_tokens, cost_usd, turns,
	tool_calls, failed_tool_calls, started_by, answer, answer_truncated, answer_bytes)
	VALUES (?, ?, 'claude', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'local', 'example.com/a/b', 'sonnet', ?, ?, ?, ?, ?, ?, ?, 'ann', ?, ?, ?)`
	for i, st := range []string{"queued", "assigned", "running", "finished", "failed", "lost"} {
		n := int64(i + 1)
		at := now.Add(time.Duration(n) * time.Minute)
		if _, err := db.ExecContext(ctx, ins, fmt.Sprintf("r%d", n), fmt.Sprintf("t%d", n), fmt.Sprintf("c%d", n), fmt.Sprintf("peer%d", n),
			st, at, at, at, at, at, at, n, "e"+st, 10*n, 100*n, 200*n, 300*n, float64(n)/4, n, 5*n, n, "answer "+st, i%2 == 0, 1000*n); err != nil {
			t.Fatalf("a %s row: %v", st, err)
		}
	}
	if _, err := db.ExecContext(ctx, ins, "rx", "tx", "cx", "peerx", "cancelled", now, now, now, now, now, now, 1, "e", 1, 1, 1, 1, 0.5, 1, 1, 1, "a", false, 1); err == nil {
		t.Fatal("00004's CHECK accepted cancelled")
	}
	old := dumpRuns(t, db)
	if len(old) != 6 {
		t.Fatalf("%d rows", len(old))
	}

	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := dumpRuns(t, db); !slices.Equal(got, old) {
		t.Fatalf("a row changed by up:\nbefore %q\nafter  %q", old, got)
	}
	// A cancelled row is accepted now; it is the seventh row.
	if _, err := db.ExecContext(ctx, ins, "r7", "t7", "c7", "peer7", "cancelled", now, now, now, now, now, now, 7, "e", 70, 700, 1400, 2100, 1.75, 7, 35, 7, "answer so far", true, 7000); err != nil {
		t.Fatalf("cancelled after up: %v", err)
	}
	withCancelled := dumpRuns(t, db)

	if res, err := m.Down(ctx); err != nil || res == nil || res.Version != 17 {
		t.Fatalf("down with a cancelled run: %+v %v", res, err)
	}
	// Down turns the cancelled row into failed and changes nothing else in any row.
	want := slices.Clone(withCancelled)
	want[6] = strings.Replace(want[6], "state=cancelled|", "state=failed|", 1)
	if got := dumpRuns(t, db); !slices.Equal(got, want) {
		t.Fatalf("rows after down:\nwant %q\ngot  %q", want, got)
	}
	if _, err := db.ExecContext(ctx, ins, "ry", "ty", "cy", "peery", "cancelled", now, now, now, now, now, now, 1, "e", 1, 1, 1, 1, 0.5, 1, 1, 1, "a", false, 1); err == nil {
		t.Error("the CHECK is not back after down")
	}
	// Up again keeps the rows as Down left them.
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := dumpRuns(t, db); !slices.Equal(got, want) {
		t.Errorf("rows after up again:\nwant %q\ngot  %q", want, got)
	}
}
