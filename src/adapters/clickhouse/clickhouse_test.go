package clickhouse_test

import (
	"net"
	"os"
	"strings"
	"testing"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/adapterstest"
	"github.com/inorbithr/ahto/src/adapters/clickhouse"
)

func TestClientOptions(t *testing.T) {
	t.Setenv("AHTO_TEST_CH_PASSWORD", "secret")
	var s clickhouse.Settings
	s.SetDefaults()
	s.Addresses = []string{"a:8443", "b:8443"}
	s.Protocol, s.TLS, s.Compression = "http", true, "zstd"
	s.Password = adapters.Secret{Env: "AHTO_TEST_CH_PASSWORD"}
	s.Options = map[string]any{"max_execution_time": 60}
	o, err := s.ClientOptions()
	if err != nil {
		t.Fatal(err)
	}
	if o.Protocol != ch.HTTP || o.TLS == nil || len(o.Addr) != 2 || o.Auth.Password != "secret" {
		t.Fatalf("options = %+v", o.Addr)
	}
	if o.Compression == nil || o.Compression.Method != ch.CompressionZSTD || o.Settings["max_execution_time"] != 60 {
		t.Fatal("compression or settings are not what the settings say")
	}
}

func TestValidate(t *testing.T) {
	var s clickhouse.Settings
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.Addresses, s.Protocol, s.Compression = []string{"no-port"}, "grpc", "brotli"
	err := s.Validate()
	for _, want := range []string{"host:port", "protocol", "compression"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want it to hold %q", err, want)
		}
	}
}

// Runs against the ClickHouse of compose.yaml, over both protocols: mise run test:adapters.
func TestAgainstAServer(t *testing.T) {
	adapterstest.Live(t)
	port := func(name, def string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return def
	}
	for protocol, p := range map[string]string{
		"native": port("AHTO_CLICKHOUSE_NATIVE_PORT", "9000"),
		"http":   port("AHTO_CLICKHOUSE_HTTP_PORT", "8123"),
	} {
		t.Run(protocol, func(t *testing.T) {
			var s clickhouse.Settings
			s.SetDefaults()
			s.Addresses, s.Protocol = []string{net.JoinHostPort("127.0.0.1", p)}, protocol
			s.Database, s.User = "ahto", "ahto"
			s.Password = adapters.Secret{Env: "AHTO_CLICKHOUSE_PASSWORD"}
			db, err := clickhouse.Open(t.Context(), s)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			ctx := t.Context()
			if _, err := db.ExecContext(ctx, "CREATE OR REPLACE TABLE adapter_test (id UInt64, at DateTime) ENGINE = MergeTree ORDER BY id"); err != nil {
				t.Fatal(err)
			}
			defer func() { _, _ = db.ExecContext(ctx, "DROP TABLE adapter_test") }()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			batch, err := tx.PrepareContext(ctx, "INSERT INTO adapter_test")
			if err != nil {
				t.Fatal(err)
			}
			for i := range 100 {
				if _, err := batch.ExecContext(ctx, uint64(i), time.Unix(int64(i), 0)); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			var n, sum uint64
			var version string
			if err := db.QueryRowContext(ctx, "SELECT count(), sum(id), version() FROM adapter_test").Scan(&n, &sum, &version); err != nil {
				t.Fatal(err)
			}
			if n != 100 || sum != 4950 {
				t.Fatalf("count = %d, sum = %d", n, sum)
			}
			t.Logf("clickhouse %s", version)

			// The migrations of migrations/clickhouse go through a full cycle, in a
			// record table of the test's own, then leave nothing.
			s.Migrations.Table = "ahto_test_migrations_" + protocol
			m, err := adapters.NewMigrator("ch", clickhouse.Kind, db, &s)
			if err != nil {
				t.Fatal(err)
			}
			applied := adapterstest.Migrations(t, m)
			var owner string
			if err := db.QueryRowContext(ctx, "SELECT value FROM schema_info FINAL WHERE key = 'owner'").Scan(&owner); err != nil || owner != "ahto" {
				t.Fatalf("schema_info owner = %q, %v", owner, err)
			}
			adapterstest.Reset(t, m, applied)
			if _, err := db.ExecContext(ctx, "DROP TABLE "+s.Migrations.Table); err != nil {
				t.Fatal(err)
			}
		})
	}
}
