//go:build duckdb_arrow

package duckdb_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"

	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

var (
	_ arrow.Querier  = (*duckdb.DB)(nil)
	_ arrow.Importer = (*duckdb.DB)(nil)
)

// values reads every row of r as id and name. A string of a batch points into the
// batch's memory, which the next Next frees, so it is copied.
func values(t *testing.T, r array.RecordReader) (ids []int64, names []string) {
	t.Helper()
	for r.Next() {
		rec := r.RecordBatch()
		id, name := rec.Column(0).(*array.Int64), rec.Column(1).(*array.String)
		for i := range int(rec.NumRows()) {
			ids = append(ids, id.Value(i))
			names = append(names, strings.Clone(name.Value(i)))
		}
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	return ids, names
}

func TestQueryArrowAndIPC(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Fatal("ArrowBuilt is false in a build with the tag")
	}
	db := open(t, nil)
	ctx := t.Context()
	r, err := db.QueryArrow(ctx, "SELECT i::BIGINT AS id, 'n' || i AS name FROM range(?) t(i) ORDER BY i", 3000)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Schema().Field(0).Name + "," + r.Schema().Field(1).Name; got != "id,name" {
		t.Fatalf("fields %s", got)
	}

	var buf bytes.Buffer
	n, err := arrow.WriteIPC(&buf, r)
	r.Release()
	if err != nil || n != 3000 {
		t.Fatalf("WriteIPC = %d, %v; want 3000 rows", n, err)
	}
	back, err := arrow.ReadIPC(&buf)
	if err != nil {
		t.Fatal(err)
	}
	defer back.Release()
	ids, names := values(t, back)
	if len(ids) != 3000 || ids[0] != 0 || ids[2999] != 2999 || names[42] != "n42" {
		t.Fatalf("%d rows, first %v, name 42 %q", len(ids), ids[:1], names[42])
	}
}

func TestQueryArrowGivesTheConnectionBack(t *testing.T) {
	db := open(t, func(s *duckdb.Settings) { s.Pool.MaxOpen, s.Pool.MaxIdle = 1, 1 })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for i := range 3 {
		r, err := db.QueryArrow(ctx, "SELECT 1::BIGINT AS id, 'x' AS name")
		if err != nil {
			t.Fatalf("query %d: %v", i+1, err)
		}
		r.Retain()
		r.Release() // one reference is left: the connection stays out
		if got := db.Stats().InUse; got != 1 {
			t.Fatalf("query %d: %d connections in use before the last Release, want 1", i+1, got)
		}
		r.Release()
		r.Release() // a Release too many does nothing
		if got := db.Stats().InUse; got != 0 {
			t.Fatalf("query %d: %d connections in use after Release, want 0", i+1, got)
		}
	}
	if _, err := db.QueryArrow(ctx, "SELECT * FROM no_such_table"); err == nil {
		t.Fatal("query of a missing table: no error")
	}
	if got := db.Stats().InUse; got != 0 {
		t.Fatalf("%d connections in use after a failed query, want 0", got)
	}
}

func TestImportArrow(t *testing.T) {
	// One connection: the import views would be seen on it if one were left behind.
	db := open(t, func(s *duckdb.Settings) { s.Pool.MaxOpen, s.Pool.MaxIdle = 1, 1 })
	ctx := t.Context()
	// read runs a query and returns its result as a reader in Go memory, through IPC, so
	// the reader holds no connection.
	read := func(query string) array.RecordReader {
		t.Helper()
		r, err := db.QueryArrow(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Release()
		var buf bytes.Buffer
		if _, err := arrow.WriteIPC(&buf, r); err != nil {
			t.Fatal(err)
		}
		back, err := arrow.ReadIPC(&buf)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(back.Release)
		return back
	}

	// A new table is made from the reader's schema.
	n, err := db.ImportArrow(ctx, "", "people", read("SELECT i::BIGINT AS id, 'n' || i AS name FROM range(5) t(i)"))
	if err != nil || n != 5 {
		t.Fatalf("import into a new table = %d, %v; want 5", n, err)
	}
	// An existing table gets the rows by column name, in any order.
	n, err = db.ImportArrow(ctx, "main", "people", read("SELECT 'm' || i AS name, (i + 5)::BIGINT AS id FROM range(3) t(i)"))
	if err != nil || n != 3 {
		t.Fatalf("import into an existing table = %d, %v; want 3", n, err)
	}
	ids, names := values(t, read("SELECT id, name FROM people ORDER BY id"))
	if len(ids) != 8 || ids[7] != 7 || names[5] != "m0" {
		t.Fatalf("table has ids %v names %v", ids, names)
	}
	// A failed import writes nothing, and the view of the reader is gone.
	if _, err := db.ImportArrow(ctx, "", "people", read("SELECT 'x' AS nope")); err == nil {
		t.Fatal("import of a column the table does not have: no error")
	}
	var views, rows int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM duckdb_views() WHERE view_name LIKE 'ahto_arrow_import_%'").Scan(&views); err != nil || views != 0 {
		t.Fatalf("%d import views left, %v", views, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM people").Scan(&rows); err != nil || rows != 8 {
		t.Fatalf("%d rows after a failed import, %v; want 8", rows, err)
	}
	if got := db.Stats().InUse; got != 0 {
		t.Fatalf("%d connections in use, want 0", got)
	}
}

func TestArrowHandleView(t *testing.T) {
	db := open(t, nil)
	ctx := t.Context()
	src, err := db.QueryArrow(ctx, "SELECT i::BIGINT AS id, 'n' || i AS name FROM range(4) t(i)")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Release()
	a, err := db.Arrow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	release, err := a.RegisterView(src, "mine")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var sum int64
	if err := a.Conn().QueryRowContext(ctx, "SELECT sum(id) FROM mine").Scan(&sum); err != nil || sum != 6 {
		t.Fatalf("sum over the view = %d, %v; want 6", sum, err)
	}
}
