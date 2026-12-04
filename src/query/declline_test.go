package query

import (
	"database/sql"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
)

// The declaration line of a symbol: name_line when the parse has it, else the line after
// its doc comment (an older parse), else start_line. DocEndSQL reads the comments only for
// the symbols without name_line, and agrees with DeclLineSQL's correlated form.
func TestDeclLineDocEnd(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, `CREATE TABLE s(blob_oid VARCHAR, idx INTEGER, name VARCHAR, start_line INTEGER, name_line INTEGER);
INSERT INTO s VALUES ('a', 0, 'New', 3, 5), ('a', 1, 'Old', 10, NULL), ('b', 0, 'Bare', 7, NULL), ('b', 1, 'Two', 20, NULL);
CREATE TABLE comments(blob_oid VARCHAR, symbol_idx INTEGER, end_line INTEGER);
INSERT INTO comments VALUES ('a', 0, 4), ('a', 1, 11), ('a', 1, 12), ('a', NULL, 1), ('b', 1, 21), ('c', 0, 99)`); err != nil {
		t.Fatal(err)
	}
	q := `WITH dc AS (` + DocEndSQL(`SELECT blob_oid, idx FROM s WHERE name_line IS NULL`) + `)
SELECT s.name, ` + DeclLineFromSQL("s", "dc.l") + `, ` + DeclLineSQL("s") + `
FROM s LEFT JOIN dc ON dc.blob_oid = s.blob_oid AND dc.symbol_idx = s.idx ORDER BY s.name`
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	want := map[string]int64{"Bare": 7, "New": 5, "Old": 13, "Two": 22}
	n := 0
	for rows.Next() {
		var name string
		var joined, correlated int64
		if err := rows.Scan(&name, &joined, &correlated); err != nil {
			t.Fatal(err)
		}
		n++
		if joined != want[name] || correlated != want[name] {
			t.Errorf("%s: joined %d, correlated %d, want %d", name, joined, correlated, want[name])
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(want) {
		t.Fatalf("%d rows, want %d", n, len(want))
	}
}
