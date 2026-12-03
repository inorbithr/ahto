package query

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadParquetOfGroupsBySchema checks the relation readParquetOf builds over a table's
// files (#644): files of one schema are one read_parquet with no union_by_name; files of
// several schemas are one read_parquet per schema joined by UNION ALL BY NAME, with NULL
// for the columns a file does not have; place keeps filename and file_row_number; and a
// file whose footer cannot be read falls back to union_by_name over every file.
func TestReadParquetOfGroupsBySchema(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	write := func(name, sel string) string {
		p := filepath.Join(dir, name)
		if _, err := db.ExecContext(t.Context(), "COPY ("+sel+") TO '"+p+"' (FORMAT parquet)"); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := write("a.parquet", "SELECT 1::INTEGER AS x, 'one' AS y")
	b := write("b.parquet", "SELECT 2::INTEGER AS x, 'two' AS y")
	c := write("c.parquet", "SELECT 3::INTEGER AS x, 0.5::DOUBLE AS z")

	if got := readParquetOf([]string{a}, false); strings.Contains(got, "union_by_name") || strings.Contains(got, "UNION") {
		t.Errorf("one file: %s", got)
	}
	if got := readParquetOf([]string{a, b}, false); strings.Contains(got, "union_by_name") || strings.Contains(got, "UNION") {
		t.Errorf("one schema: %s", got)
	}
	mixed := readParquetOf([]string{a, c, b}, false)
	if strings.Contains(mixed, "union_by_name") || strings.Count(mixed, "read_parquet(") != 2 || !strings.Contains(mixed, "UNION ALL BY NAME") {
		t.Fatalf("two schemas: %s", mixed)
	}
	var n, ys, zs int
	var sum float64
	if err := db.QueryRowContext(t.Context(), "SELECT count(*), count(y), count(z), sum(x) + coalesce(sum(z), 0) FROM "+mixed).Scan(&n, &ys, &zs, &sum); err != nil {
		t.Fatal(err)
	}
	if n != 3 || ys != 2 || zs != 1 || sum != 6.5 {
		t.Errorf("two schemas read %d rows, %d y, %d z, sum %v; want 3, 2, 1, 6.5", n, ys, zs, sum)
	}
	placed := readParquetOf([]string{a, c}, true)
	var files, rows int
	if err := db.QueryRowContext(t.Context(), "SELECT count(DISTINCT filename), max(file_row_number) + 1 FROM "+placed).Scan(&files, &rows); err != nil {
		t.Fatalf("place: %v in %s", err, placed)
	}
	if files != 2 || rows != 1 {
		t.Errorf("place: %d files, %d rows a file; want 2, 1", files, rows)
	}
	bad := filepath.Join(dir, "bad.parquet")
	if err := os.WriteFile(bad, []byte("not parquet"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readParquetOf([]string{a, bad}, false); !strings.Contains(got, "union_by_name = true") {
		t.Errorf("unreadable footer: %s", got)
	}
}
