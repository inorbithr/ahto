package query

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// DuckDB must know how many rows a table has, whatever its first file: taking a big table for a
// small one, a join keeps it in memory; taking a small one for big, it keeps the other side.
func TestReadParquetTellsTheRows(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	write := func(name, column string, rows int) string {
		p := filepath.Join(dir, name)
		if _, err := db.ExecContext(t.Context(), fmt.Sprintf("COPY (SELECT range::VARCHAR AS %s FROM range(%d)) TO '%s' (FORMAT parquet)", column, rows, p)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tiny, big, mid, other := write("tiny.parquet", "x", 1), write("big.parquet", "x", 90000), write("mid.parquet", "x", 500), write("other.parquet", "y", 70)
	estimates := regexp.MustCompile(`~([\d,]+) rows`)
	for _, c := range []struct {
		name  string
		files []string
		want  string
	}{
		{"a tiny file first", []string{tiny, big, mid}, "90,501"},
		{"a big file first", []string{big, tiny, mid}, "90,501"},
		{"one file", []string{mid}, "500"},
		{"two schemas", []string{tiny, other, big}, "90,001"},
	} {
		for _, place := range []bool{false, true} {
			var key, plan string
			if err := db.QueryRowContext(t.Context(), "EXPLAIN SELECT * FROM "+readParquetOf(c.files, place)).Scan(&key, &plan); err != nil {
				t.Fatal(err)
			}
			if got := estimates.FindAllString(plan, -1); !slices.Contains(got, "~"+c.want+" rows") {
				t.Errorf("%s, place %v: DuckDB expects %v, want %s", c.name, place, got, c.want)
			}
		}
	}
}

// BenchmarkReadParquetOf is the text of a table of 762 files, their footers read: what every
// query over it pays.
func BenchmarkReadParquetOf(b *testing.B) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	first := filepath.Join(b.TempDir(), "f0.parquet")
	if _, err := db.ExecContext(b.Context(), "COPY (SELECT 1 AS x) TO '"+first+"' (FORMAT parquet)"); err != nil {
		b.Fatal(err)
	}
	files := []string{first}
	for i := range 761 {
		p := filepath.Join(filepath.Dir(first), fmt.Sprintf("f%d.parquet", i+1))
		if err := os.Link(first, p); err != nil {
			b.Fatal(err)
		}
		files = append(files, p)
	}
	b.ReportAllocs()
	for b.Loop() {
		readParquetOf(files, true)
	}
}
