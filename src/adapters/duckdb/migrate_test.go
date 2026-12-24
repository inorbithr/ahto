package duckdb_test

import (
	"path/filepath"
	"strconv"
	"testing"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/adapterstest"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/adapters/parquet"
)

// The migrations of migrations/duckdb go through a full cycle, two runners at once
// apply each one once, and Parquet, which has no migrations, returns cleanly.
func TestMigrations(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	var s adapters.Settings
	d := &duckdb.Settings{}
	d.SetDefaults()
	d.Path = filepath.Join(dir, "local.duckdb")
	p := &parquet.Settings{}
	p.SetDefaults()
	p.Dir = dir
	if err := s.Set("local", duckdb.Kind, d); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("lake", parquet.Kind, p); err != nil {
		t.Fatal(err)
	}
	set, err := s.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = set.Close() }()
	db, err := adapters.As[*duckdb.DB](set, "local")
	if err != nil {
		t.Fatal(err)
	}
	m, err := set.Migrator("local")
	if err != nil {
		t.Fatal(err)
	}

	n := adapterstest.Migrations(t, m)
	var owner string
	if err := db.QueryRowContext(ctx, "SELECT value FROM schema_info WHERE key = 'owner'").Scan(&owner); err != nil || owner != "ahto" {
		t.Fatalf("schema_info owner = %q, %v", owner, err)
	}
	adapterstest.Reset(t, m, n)
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM duckdb_tables() WHERE table_name = 'schema_info'").Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("schema_info after down: %d tables, %v", tables, err)
	}

	// Two runners at once: each migration is applied once.
	adapterstest.Concurrent(t, n, func() (*adapters.Migrator, error) { return set.Migrator("local") })
	var rows int
	q := "SELECT count(*) FROM " + adapters.DefaultMigrationsTable + " WHERE version_id = 1 AND is_applied"
	if err := db.QueryRowContext(ctx, q).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("applied rows of version 1 = %d, %v", rows, err)
	}

	// Parquet has nothing to migrate.
	pm, err := set.Migrator("lake")
	if err != nil || pm.Has() {
		t.Fatalf("parquet migrator: %v", err)
	}
	if res, err := pm.Up(ctx); err != nil || res != nil {
		t.Fatalf("parquet up = %v, %v", res, err)
	}
	if st, err := pm.Status(ctx); err != nil || st != nil {
		t.Fatalf("parquet status = %v, %v", st, err)
	}
}

// migrations.auto runs the migrations when the adapter opens, and a table name
// that is not a plain SQL name is refused.
func TestMigrationsAuto(t *testing.T) {
	var s adapters.Settings
	d := &duckdb.Settings{}
	d.SetDefaults()
	d.Migrations.Auto, d.Migrations.Table = true, "my_migrations"
	if err := s.Set("local", duckdb.Kind, d); err != nil {
		t.Fatal(err)
	}
	set, err := s.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = set.Close() }()
	m, err := set.Migrator("local")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := m.Version(t.Context()); err != nil || v < 1 {
		t.Fatalf("version after auto = %d, %v", v, err)
	}

	d.Migrations.Table = "bad-name; DROP"
	if err := d.Validate(); err == nil {
		t.Fatal("a table name that is not a plain SQL name passed")
	}
}

// Migrations 00025 (an index of artifact_blobs by hash) and 00026 (the title a peer holds, filled from the network-chain ops) build on a store that already holds
// blob rows (they are rolled back, rows are added, and they are applied again).
func TestArtifactBlobsIndexOnPopulatedStore(t *testing.T) {
	ctx := t.Context()
	var s adapters.Settings
	d := &duckdb.Settings{}
	d.SetDefaults()
	d.Path = filepath.Join(t.TempDir(), "local.duckdb")
	if err := s.Set("local", duckdb.Kind, d); err != nil {
		t.Fatal(err)
	}
	set, err := s.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = set.Close() }()
	db, err := adapters.As[*duckdb.DB](set, "local")
	if err != nil {
		t.Fatal(err)
	}
	m, err := set.Migrator("local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for _, v := range []int64{29, 28, 27, 26, 25} {
		if r, err := m.Down(ctx); err != nil || r.Version != v {
			t.Fatalf("down to before %d: %v, %v", v, r, err)
		}
	}
	// An artifact whose network chain holds a create and a retitle, and a later retitle that stayed on the node.
	if _, err := db.ExecContext(ctx, `INSERT INTO artifacts VALUES ('art1', 'p', 'picture', 'local', '3', false, '1', false, now(), 'me')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO artifact_versions VALUES ('v1', 'art1', 1, 'pa', [], 'picture', '{}', '', '1'), ('v2', 'art1', 2, 'pa', [], 'picture', '{}', '', '3')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO artifact_comments VALUES ('c1', 'art1', 'v1', '', 'x', '', '', '', 'pa', false, '', '3')`); err != nil {
		t.Fatal(err)
	}
	for i, o := range []struct{ kind, title, hlc, network string }{
		{"artifact.create", "first", "1", "studio"}, {"artifact.retitle", "second", "2", "studio"}, {"artifact.retitle", "local", "3", ""},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO task_ops VALUES (?, 'pa', ?, ?, 'art1', ?, ?, NULL, 'artifact:art1', ?, '')`, "o"+strconv.Itoa(i), i, o.hlc, o.kind, `{"title":"`+o.title+`"}`, o.network); err != nil {
			t.Fatal(err)
		}
	}
	for i, o := range []struct{ id, kind, network string }{{"v1", "artifact.version", "studio"}, {"c1", "artifact.comment", ""}} {
		if _, err := db.ExecContext(ctx, `INSERT INTO task_ops VALUES (?, 'pa', ?, '9', 'art1', ?, '{}', NULL, 'artifact:art1', ?, '')`, o.id, 10+i, o.kind, o.network); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO artifact_blobs SELECT 'v' || i, 'a' || i, 'p', repeat('a', 64), 1, 'image/png' FROM range(1000) t(i)`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("up over 1000 blob rows: %v", err)
	}
	var idx, rows int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM duckdb_indexes() WHERE index_name = 'artifact_blobs_sha256'), (SELECT count(*) FROM artifact_blobs WHERE sha256 = repeat('a', 64))`).Scan(&idx, &rows); err != nil || idx != 1 || rows != 1000 {
		t.Fatalf("index %d, rows %d, %v", idx, rows, err)
	}
	var on, off bool
	if err := db.QueryRowContext(ctx, `SELECT (SELECT on_chain FROM artifact_versions WHERE id = 'v1'), (SELECT on_chain FROM artifact_comments WHERE id = 'c1')`).Scan(&on, &off); err != nil || !on || off {
		t.Fatalf("on_chain of a chain version %v and a local comment %v, %v", on, off, err)
	}
	var net, hlc string
	if err := db.QueryRowContext(ctx, `SELECT net_title, net_title_hlc FROM artifacts WHERE id = 'art1'`).Scan(&net, &hlc); err != nil || net != "second" || hlc != "2" {
		t.Fatalf("net_title %q at %q, %v", net, hlc, err)
	}
}
