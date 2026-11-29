package duckdb_test

import (
	"path/filepath"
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
