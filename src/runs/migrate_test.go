package runs

import (
	"path/filepath"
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

// Migration 00017 rebuilds runs without the CHECK that named the states: every row and column
// is kept, cancelled is accepted, and its Down puts the CHECK back, reading cancelled as failed.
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
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	ins := `INSERT INTO runs (id, agent, state, created_at, queued_at, last_seq, model, cost_usd, started_by) VALUES (?, 'claude', ?, ?, ?, 3, 'sonnet', 0.5, 'ann')`
	if _, err := db.ExecContext(ctx, ins, "r1", "finished", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ins, "r2", "cancelled", now, now); err == nil {
		t.Fatal("00004's CHECK accepted cancelled")
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var model, by string
	var cost float64
	if err := db.QueryRowContext(ctx, `SELECT model, cost_usd, started_by FROM runs WHERE id = 'r1'`).Scan(&model, &cost, &by); err != nil || model != "sonnet" || cost != 0.5 || by != "ann" {
		t.Fatalf("the run after up: %q %v %q %v", model, cost, by, err)
	}
	if _, err := db.ExecContext(ctx, ins, "r2", "cancelled", now, now); err != nil {
		t.Fatalf("cancelled after up: %v", err)
	}
	if res, err := m.Down(ctx); err != nil || res == nil || res.Version != 17 {
		t.Fatalf("down with a cancelled run: %+v %v", res, err)
	}
	var state string
	if err := db.QueryRowContext(ctx, `SELECT state FROM runs WHERE id = 'r2'`).Scan(&state); err != nil || state != "failed" {
		t.Errorf("the cancelled run after down: %q %v", state, err)
	}
}
