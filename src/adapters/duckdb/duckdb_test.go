package duckdb_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/adapters/parquet"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

type row struct {
	ID   int64  `parquet:"id"`
	Name string `parquet:"name"`
}

func TestInMemoryAndFile(t *testing.T) {
	var s duckdb.Settings
	s.SetDefaults()
	s.Threads = 2
	for _, path := range []string{"", filepath.Join(t.TempDir(), "sub", "test.duckdb")} {
		s.Path = path
		db, err := duckdb.Open(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "CREATE TABLE t AS SELECT range AS n FROM range(10)"); err != nil {
			t.Fatal(err)
		}
		var sum int
		if err := db.QueryRowContext(t.Context(), "SELECT sum(n) FROM t").Scan(&sum); err != nil || sum != 45 {
			t.Fatalf("sum = %d, %v", sum, err)
		}
		if db.Kind() != duckdb.Kind {
			t.Fatalf("kind = %s", db.Kind())
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// The file is still there and opens read only.
	s.AccessMode = "read_only"
	db, err := duckdb.Open(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), "INSERT INTO t VALUES (1)"); err == nil {
		t.Fatal("a read_only database took a write")
	}
}

func TestValidate(t *testing.T) {
	var s duckdb.Settings
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.AccessMode = "read_only"
	if err := s.Validate(); err == nil {
		t.Fatal("read_only in memory passed")
	}
}

// DuckDB reads the files the parquet adapter writes, both opened by name.
func TestReadsParquetThroughTheRegistry(t *testing.T) {
	dir := t.TempDir()
	var s adapters.Settings
	p := &parquet.Settings{}
	p.SetDefaults()
	p.Dir = dir
	d := &duckdb.Settings{}
	d.SetDefaults()
	if err := s.Set("lake", parquet.Kind, p); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("local", duckdb.Kind, d); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	set, err := s.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = set.Close() }()
	store, err := adapters.As[*parquet.Store](set, "lake")
	if err != nil {
		t.Fatal(err)
	}
	if err := parquet.Write(store, "rows.parquet", []row{{1, "a"}, {2, "b"}, {3, "c"}}); err != nil {
		t.Fatal(err)
	}
	db, err := adapters.As[*duckdb.DB](set, "local")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var last string
	q := "SELECT count(*), max(name) FROM read_parquet(?)"
	if err := db.QueryRowContext(t.Context(), q, filepath.Join(dir, "rows.parquet")).Scan(&n, &last); err != nil {
		t.Fatal(err)
	}
	if n != 3 || last != "c" {
		t.Fatalf("got %d rows, max %q", n, last)
	}
}

func open(t *testing.T, change func(*duckdb.Settings)) *duckdb.DB {
	t.Helper()
	var s duckdb.Settings
	s.SetDefaults()
	if change != nil {
		change(&s)
	}
	db, err := duckdb.Open(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Extensions, attached databases and init statements are set up at Open, and every
// connection of the pool runs the init statements.
func TestSetupAtOpen(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "other.duckdb")
	seed := open(t, func(s *duckdb.Settings) { s.Path = other })
	if _, err := seed.ExecContext(t.Context(), "CREATE TABLE t AS SELECT 7 AS n"); err != nil {
		t.Fatal(err)
	}
	if err := seed.Checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	db := open(t, func(s *duckdb.Settings) {
		s.TempDirectory = filepath.Join(dir, "tmp")
		s.Extensions = []duckdb.Extension{{Name: "parquet"}, {Name: "json"}}
		s.Attach = []duckdb.Attachment{{Name: "other", Path: other, ReadOnly: true}}
		s.Init = []string{"USE other", "SET VARIABLE who = 'ahto'"}
		s.Pool.MaxOpen = 5
	})
	ctx := t.Context()
	exts, err := db.Extensions(ctx)
	if err != nil || !slices.Contains(exts, "parquet") || !slices.Contains(exts, "json") {
		t.Fatalf("extensions %v, %v", exts, err)
	}
	dbs, err := db.Databases(ctx)
	if err != nil || !slices.Contains(dbs, "other") {
		t.Fatalf("databases %v, %v", dbs, err)
	}
	if v, err := db.Version(ctx); err != nil || !strings.HasPrefix(v, "v2.") {
		t.Fatalf("version %q, %v", v, err)
	}
	// Three connections held at once: each one ran the init statements.
	for range 3 {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		var n int
		var who, tmp string
		q := "SELECT n, getvariable('who'), current_setting('temp_directory') FROM t"
		if err := conn.QueryRowContext(ctx, q).Scan(&n, &who, &tmp); err != nil {
			t.Fatal(err)
		}
		if n != 7 || who != "ahto" || !strings.HasSuffix(tmp, "tmp") {
			t.Fatalf("n=%d who=%q tmp=%q", n, who, tmp)
		}
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO other.t VALUES (1)"); err == nil {
		t.Fatal("a read only attachment took a write")
	}

	// Attach and detach while open.
	if err := db.Attach(ctx, duckdb.Attachment{Name: "third", Path: filepath.Join(dir, "third.duckdb")}); err != nil {
		t.Fatal(err)
	}
	if err := db.Detach(ctx, "third"); err != nil {
		t.Fatal(err)
	}
	if dbs, _ := db.Databases(ctx); slices.Contains(dbs, "third") {
		t.Fatalf("third is still attached: %v", dbs)
	}
	if err := db.LoadExtension(ctx, duckdb.Extension{Name: "no_such_extension_here"}); err == nil {
		t.Fatal("an unknown extension loaded")
	}
}

// A setup step that fails stops Open, and a refused secret does not leak its value.
func TestSetupFailures(t *testing.T) {
	t.Setenv("DUCK_TEST_SECRET", "hunter2-value")
	var s duckdb.Settings
	s.SetDefaults()
	s.Options = map[string]string{"autoinstall_known_extensions": "false", "autoload_known_extensions": "false"}
	s.Secrets = []duckdb.SecretSettings{{
		Name: "x", Type: "no_such_type",
		SecretParams: map[string]adapters.Secret{"token": {Env: "DUCK_TEST_SECRET"}},
	}}
	_, err := duckdb.Open(t.Context(), s)
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("refused secret: %v", err)
	}
	s.Secrets = nil
	s.Attach = []duckdb.Attachment{{Name: "gone", Path: filepath.Join(t.TempDir(), "none", "x.duckdb"), ReadOnly: true}}
	if _, err := duckdb.Open(t.Context(), s); err == nil || !strings.Contains(err.Error(), "attach gone") {
		t.Fatalf("missing attachment: %v", err)
	}
	s.Attach = nil
	s.Init = []string{"SELECT 1", "USE nowhere"}
	if _, err := duckdb.Open(t.Context(), s); err == nil || !strings.Contains(err.Error(), "init statement 2") {
		t.Fatalf("bad init: %v", err)
	}
}

// Rows go in through the appender and out and back through Parquet.
func TestAppendAndParquet(t *testing.T) {
	db := open(t, nil)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, "CREATE TABLE events (id BIGINT, kind VARCHAR, seen TIMESTAMP, score DOUBLE)"); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	const total = 10_000
	n, err := db.Append(ctx, "", "events", func(yield func([]any) bool) {
		for i := range total {
			kind := "odd"
			if i%2 == 0 {
				kind = "even"
			}
			if !yield([]any{int64(i), kind, at, float64(i) / 2}) {
				return
			}
		}
	})
	if err != nil || n != total {
		t.Fatalf("appended %d, %v", n, err)
	}
	if n, err := db.AppendRows(ctx, "main", "events", [][]any{{int64(total), "even", at, nil}}); err != nil || n != 1 {
		t.Fatalf("appended %d, %v", n, err)
	}
	if _, err := db.AppendRows(ctx, "", "events", [][]any{{"not a number", "x", at, 1.0}}); err == nil {
		t.Fatal("a row of the wrong type was appended")
	}
	if _, err := db.Appender(ctx, "", "no_such_table"); err == nil {
		t.Fatal("an appender opened on a missing table")
	}
	// The pool got its connections back.
	if open := db.Stats().InUse; open != 0 {
		t.Fatalf("%d connections still in use", open)
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "events.parquet")
	n, err = db.ExportParquet(ctx, "SELECT * FROM events;", file, duckdb.ParquetOptions{Compression: "zstd", RowGroupSize: 4096})
	if err != nil || n != total+1 {
		t.Fatalf("exported %d, %v", n, err)
	}
	parts := filepath.Join(dir, "by_kind")
	for range 2 { // the second run overwrites
		o := duckdb.ParquetOptions{PartitionBy: []string{"kind"}, Overwrite: true}
		if _, err := db.ExportParquet(ctx, "SELECT * FROM events", parts, o); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExportParquet(ctx, "SELECT 1", file, duckdb.ParquetOptions{Compression: "rar"}); err == nil {
		t.Fatal("an unknown codec passed")
	}

	// A missing table is made from the file; a second import adds to it.
	for i := range 2 {
		n, err = db.ImportParquet(ctx, "", "copy", file)
		if err != nil || n != total+1 {
			t.Fatalf("import %d: %d rows, %v", i, n, err)
		}
	}
	n, err = db.ImportParquet(ctx, "main", "by_kind", filepath.Join(parts, "**", "*.parquet"))
	if err != nil || n != total+1 {
		t.Fatalf("imported %d, %v", n, err)
	}
	var rows, evens int
	q := "SELECT (SELECT count(*) FROM copy), (SELECT count(*) FROM by_kind WHERE kind = 'even')"
	if err := db.QueryRowContext(ctx, q).Scan(&rows, &evens); err != nil {
		t.Fatal(err)
	}
	if rows != 2*(total+1) || evens != total/2+1 {
		t.Fatalf("rows=%d evens=%d", rows, evens)
	}
}

// With AHTO_TEST_NETWORK=1 the test downloads the httpfs extension and makes an S3
// secret from the environment; it does not contact S3.
func TestInstallAndSecret(t *testing.T) {
	if os.Getenv("AHTO_TEST_NETWORK") == "" {
		t.Skip("set AHTO_TEST_NETWORK=1 to download the httpfs extension")
	}
	t.Setenv("DUCK_TEST_KEY", "an-example-key")
	db := open(t, func(s *duckdb.Settings) {
		s.Options = map[string]string{"extension_directory": filepath.Join(t.TempDir(), "ext")}
		s.Extensions = []duckdb.Extension{{Name: "httpfs", Install: true}}
		s.Secrets = []duckdb.SecretSettings{{
			Name: "lake", Type: "s3",
			Params:       map[string]string{"region": "eu-central-1", "scope": "s3://example-bucket", "key_id": "example"},
			SecretParams: map[string]adapters.Secret{"secret": {Env: "DUCK_TEST_KEY"}},
		}}
	})
	var name, typ, text string
	q := "SELECT name, type, secret_string FROM duckdb_secrets()"
	if err := db.QueryRowContext(t.Context(), q).Scan(&name, &typ, &text); err != nil {
		t.Fatal(err)
	}
	if name != "lake" || typ != "s3" || strings.Contains(text, "an-example-key") {
		t.Fatalf("secret %s of type %s: %s", name, typ, text)
	}
}

// A store opened with StoreLimits reports them back: the threads and memory_limit it was
// given, not DuckDB's defaults (one thread per core, 80% of host memory).
func TestOpenStoreLimits(t *testing.T) {
	var logged bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&logged).Level(zerolog.DebugLevel)
	defer func() { log.Logger = old }()
	db, _, err := duckdb.OpenStore(t.Context(), duckdb.StoreFile{
		Name: "task", Migrations: "tasks", Key: "tasks.path", Path: filepath.Join(t.TempDir(), "s.duckdb"),
		Limits: duckdb.StoreLimits{Threads: 2, MemoryLimit: "256MiB"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var threads, async int
	var mem string
	if err := db.QueryRowContext(t.Context(), "SELECT current_setting('threads'), current_setting('async_threads'), current_setting('memory_limit')").Scan(&threads, &async, &mem); err != nil {
		t.Fatal(err)
	}
	if threads != 2 || async != 2 || mem != "256.0 MiB" {
		t.Errorf("threads = %d, async_threads = %d, memory_limit = %q, want 2, 2 and 256.0 MiB", threads, async, mem)
	}
	// The open logs one debug line with the values DuckDB reports.
	var raw map[string]any
	if err := json.Unmarshal(logged.Bytes(), &raw); err != nil {
		t.Fatalf("log %q: %v", logged.String(), err)
	}
	if raw["level"] != "debug" || raw["store"] != "task" || raw["memory_limit"] != "256.0 MiB" || raw["threads"] != float64(2) || raw["async_threads"] != float64(2) {
		t.Errorf("log line = %s, want debug, store task, threads 2, async_threads 2, memory_limit 256.0 MiB", logged.String())
	}
}
