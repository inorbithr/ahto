package duckdb_test

import (
	"path/filepath"
	"testing"

	"github.com/0x19/ahto/src/adapters"
	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/adapters/parquet"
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
