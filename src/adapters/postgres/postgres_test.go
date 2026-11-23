package postgres_test

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/0x19/ahto/src/adapters"
	"github.com/0x19/ahto/src/adapters/postgres"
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
	if os.Getenv("AHTO_TEST_ADAPTERS") == "" {
		t.Skip("set AHTO_TEST_ADAPTERS=1 with the compose stack up (mise run test:adapters)")
	}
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

	// A wrong password fails at Open, and the error does not hold it.
	t.Setenv("AHTO_TEST_PG_WRONG", "not-the-password")
	s.Password = adapters.Secret{Env: "AHTO_TEST_PG_WRONG"}
	if _, err := postgres.Open(ctx, s); err == nil || strings.Contains(err.Error(), "not-the-password") {
		t.Fatalf("err = %v", err)
	}
}
