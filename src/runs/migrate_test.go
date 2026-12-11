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

// downTo rolls back the migrations newer than version v, then v itself, so a test of one
// migration does not depend on which one is the latest.
func downTo(t *testing.T, m *adapters.Migrator, v int64) {
	t.Helper()
	for {
		res, err := m.Down(t.Context())
		if err != nil || res == nil || res.Version < v {
			t.Fatalf("down: %+v %v", res, err)
		}
		if res.Version == v {
			return
		}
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

// Migration 00018 rebuilds runs without the CHECK that named the states: every column of
// every row is kept (compared whole, before and after Up and after Down), cancelled is
// accepted, and its Down puts the CHECK back, reading cancelled as failed.
func TestMigration00018RunCancelled(t *testing.T) {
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
	// Later migrations are rolled back, so the table is the one 00018 leaves.
	up18 := func() {
		t.Helper()
		if _, err := m.Up(ctx); err != nil {
			t.Fatal(err)
		}
		downTo(t, m, 19)
	}
	downTo(t, m, 19)
	after := columns(t, db, "runs")
	downTo(t, m, 18)
	before := columns(t, db, "runs")
	if len(before) != len(after) {
		t.Fatalf("columns before %v, after %v", before, after)
	}
	for c := range before {
		if !after[c] {
			t.Errorf("column %s is gone after 00018", c)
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

	up18()
	if got := dumpRuns(t, db); !slices.Equal(got, old) {
		t.Fatalf("a row changed by up:\nbefore %q\nafter  %q", old, got)
	}
	// A cancelled row is accepted now; it is the seventh row.
	if _, err := db.ExecContext(ctx, ins, "r7", "t7", "c7", "peer7", "cancelled", now, now, now, now, now, now, 7, "e", 70, 700, 1400, 2100, 1.75, 7, 35, 7, "answer so far", true, 7000); err != nil {
		t.Fatalf("cancelled after up: %v", err)
	}
	withCancelled := dumpRuns(t, db)

	downTo(t, m, 18)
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
	up18()
	if got := dumpRuns(t, db); !slices.Equal(got, want) {
		t.Errorf("rows after up again:\nwant %q\ngot  %q", want, got)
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

	for { // Down with a row in the table: the newer migrations first, then 00017
		res, err := m.Down(ctx)
		if err != nil || res == nil || res.Version < 17 {
			t.Fatalf("down: %+v %v", res, err)
		}
		if res.Version == 17 {
			break
		}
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

// Migration 00019 on a database that holds runs: a row with a cost above 0 was a price
// (known), a row with a cost of 0 or none is unknown, not free; Down drops the column and
// keeps the rows; Up again reads them the same way.
func TestMigration00019RunCostKnown(t *testing.T) {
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
	downTo(t, m, 19)
	if columns(t, db, "runs")["cost_known"] {
		t.Fatal("cost_known exists before 00019")
	}
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	for id, cost := range map[string]any{"priced": 0.25, "zero": 0.0, "none": nil} {
		if _, err := db.ExecContext(ctx, `INSERT INTO runs (id, agent, state, created_at, queued_at, ended_at, last_seq, cost_usd) VALUES (?, 'claude', 'finished', ?, ?, ?, 1, ?)`, id, now, now, now, cost); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string) {
		t.Helper()
		for id, want := range map[string]bool{"priced": true, "zero": false, "none": false} {
			var known bool
			if err := db.QueryRowContext(ctx, `SELECT COALESCE(cost_known, false) FROM runs WHERE id = ?`, id).Scan(&known); err != nil || known != want {
				t.Errorf("%s: run %s cost_known %v %v, want %v", when, id, known, err, want)
			}
		}
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	check("after up")
	downTo(t, m, 19)
	if columns(t, db, "runs")["cost_known"] {
		t.Error("cost_known is still there after down")
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM runs`).Scan(&n); err != nil || n != 3 {
		t.Errorf("rows after down: %d %v", n, err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	check("after up again")
}
