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
// with the defaults, and its Down leaves them and drops what it added. Later migrations are
// rolled back first and applied again, so adding one does not change the test.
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
	down := func() {
		t.Helper()
		// Roll back the migrations newer than 00016, then 00016 itself: the test is about
		// 00016 and must not depend on which migration is the latest.
		for {
			res, err := m.Down(ctx)
			if err != nil || res == nil || res.Version < 16 {
				t.Fatalf("down: %+v %v", res, err)
			}
			if res.Version == 16 {
				return
			}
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

// Migration 00017 (the request record) applied to a database that already holds runs, as
// the gateway's data folder does after an upgrade: the runs read back unchanged, the two
// tables are new and empty, and its Down drops them and leaves the runs.
func TestMigration00017OnPopulatedDatabase(t *testing.T) {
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
	for { // back to the schema at version 16, the one before the record
		res, err := m.Down(ctx)
		if err != nil || res == nil || res.Version < 17 {
			t.Fatalf("down: %+v %v", res, err)
		}
		if res.Version == 17 {
			break
		}
	}
	if c := columns(t, db, "request_records"); len(c) != 0 {
		t.Fatalf("request_records at version 16: %v", c)
	}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `INSERT INTO runs (id, agent, state, created_at, queued_at, ended_at, last_seq) VALUES ('old1', 'claude', 'finished', ?, ?, ?, 1)`, now, now, now); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Up(ctx); err != nil { // 00017 on the populated database
		t.Fatal(err)
	}
	for _, table := range []string{"request_records", "request_meta"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d rows, %v; want an empty table", table, n, err)
		}
	}
	var id string
	if err := db.QueryRowContext(ctx, `SELECT id FROM runs`).Scan(&id); err != nil || id != "old1" {
		t.Errorf("the run after up: %q %v", id, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO request_records (scope, method, fingerprint, state, boot_epoch, created) VALUES ('s', '/a.B/C', ?, 'pending', 'e', ?)`, []byte("p"), now); err != nil {
		t.Fatal(err)
	}

	if res, err := m.Down(ctx); err != nil || res == nil || res.Version != 17 { // Down with a row in the table
		t.Fatalf("down: %+v %v", res, err)
	}
	if c := columns(t, db, "request_records"); len(c) != 0 {
		t.Errorf("request_records after down: %v", c)
	}
	if err := db.QueryRowContext(ctx, `SELECT id FROM runs`).Scan(&id); err != nil || id != "old1" {
		t.Errorf("the run after down: %q %v", id, err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
}
