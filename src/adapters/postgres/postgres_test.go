package postgres_test

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/adapterstest"
	"github.com/inorbithr/ahto/src/adapters/postgres"
)

func TestConnConfigKeepsThePasswordOutOfStrings(t *testing.T) {
	t.Setenv("AHTO_TEST_PG_PASSWORD", "p@ss/w:rd?")
	var s postgres.Settings
	s.SetDefaults()
	s.Database, s.User, s.Host, s.Port = "orders", "app", "db.internal", 6543
	s.SSLMode = "disable"
	s.Password = adapters.Secret{Env: "AHTO_TEST_PG_PASSWORD"}
	s.Params = map[string]string{"search_path": "app"}
	cfg, err := s.ConnConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "db.internal" || cfg.Port != 6543 || cfg.Database != "orders" || cfg.User != "app" {
		t.Fatalf("config = %s:%d/%s as %s", cfg.Host, cfg.Port, cfg.Database, cfg.User)
	}
	if cfg.Password != "p@ss/w:rd?" || cfg.RuntimeParams["search_path"] != "app" || cfg.TLSConfig != nil {
		t.Fatal("password, params or TLS are not what the settings say")
	}
	if strings.Contains(cfg.ConnString(), "p@ss") {
		t.Fatal("the connection string holds the password")
	}
}

func TestValidate(t *testing.T) {
	var s postgres.Settings
	s.SetDefaults()
	err := s.Validate()
	if err == nil || !strings.Contains(err.Error(), "database is empty") {
		t.Fatalf("err = %v", err)
	}
	s.Database, s.SSLMode, s.Port = "x", "sometimes", 0
	err = s.Validate()
	if err == nil || !strings.Contains(err.Error(), "sslmode") || !strings.Contains(err.Error(), "port") {
		t.Fatalf("err = %v", err)
	}
}

// Runs against the Postgres of compose.yaml: mise run test:adapters.
func TestAgainstAServer(t *testing.T) {
	adapterstest.Live(t)
	var s postgres.Settings
	s.SetDefaults()
	s.Database, s.User, s.SSLMode = "ahto", "ahto", "disable"
	s.Password = adapters.Secret{Env: "AHTO_POSTGRES_PASSWORD"}
	if p, err := strconv.Atoi(os.Getenv("AHTO_POSTGRES_PORT")); err == nil {
		s.Port = p
	}
	db, err := postgres.Open(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "CREATE TEMP TABLE t (id int PRIMARY KEY, name text NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO t VALUES ($1, $2), ($3, $4)", 1, "a", 2, "b"); err != nil {
		t.Fatal(err)
	}
	var n int
	var version string
	if err := tx.QueryRowContext(ctx, "SELECT count(*), current_setting('server_version') FROM t").Scan(&n, &version); err != nil || n != 2 {
		t.Fatalf("count = %d, %v", n, err)
	}
	t.Logf("postgres %s", version)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	// The migrations of migrations/postgres go through a full cycle under the
	// advisory lock, in a record table of the test's own, then leave nothing.
	s.Migrations.Table = "ahto_test_migrations"
	m, err := adapters.NewMigrator("pg", postgres.Kind, db, &s)
	if err != nil {
		t.Fatal(err)
	}
	n = adapterstest.Migrations(t, m)
	var owner string
	if err := db.QueryRowContext(ctx, "SELECT value FROM schema_info WHERE key = 'owner'").Scan(&owner); err != nil || owner != "ahto" {
		t.Fatalf("schema_info owner = %q, %v", owner, err)
	}
	adapterstest.Reset(t, m, n)
	// Two runners, each on its own pool, take turns on the advisory lock.
	adapterstest.Concurrent(t, n, func() (*adapters.Migrator, error) {
		other, err := postgres.Open(ctx, s)
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { _ = other.Close() })
		return adapters.NewMigrator("pg", postgres.Kind, other, &s)
	})
	adapterstest.Reset(t, m, n)
	if _, err := db.ExecContext(ctx, "DROP TABLE "+s.Migrations.Table); err != nil {
		t.Fatal(err)
	}

	// A wrong password fails at Open, and the error does not hold it.
	t.Setenv("AHTO_TEST_PG_WRONG", "not-the-password")
	s.Password = adapters.Secret{Env: "AHTO_TEST_PG_WRONG"}
	if _, err := postgres.Open(ctx, s); err == nil || strings.Contains(err.Error(), "not-the-password") {
		t.Fatalf("err = %v", err)
	}
}
