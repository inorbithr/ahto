package duckdb_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// Any store's file can be written anew: what stayed is there, what was removed is not in its
// bytes, and a copy that fails leaves the store open and the next rewrite able to run.
func TestRewriteAStore(t *testing.T) {
	ctx := context.Background()
	for _, private := range []bool{true, false} {
		f := duckdb.StoreFile{Name: "task", Migrations: "tasks", Key: "tasks.path", Path: filepath.Join(t.TempDir(), "s", "store.duckdb"), Private: private}
		db, _, err := duckdb.OpenStore(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		exec := func(q string) {
			t.Helper()
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if !private {
			if err := os.Chmod(f.Path, 0o640); err != nil {
				t.Fatal(err)
			}
		}
		exec("CREATE TABLE words (w VARCHAR)")
		exec("INSERT INTO words VALUES ('kept-word-1234'), ('removed-word-5678')")
		exec("CHECKPOINT")
		exec("DELETE FROM words WHERE w LIKE 'removed%'")

		// DuckDB cannot copy the rows of a table that refers to itself.
		exec("CREATE TABLE self (n INTEGER PRIMARY KEY, up INTEGER REFERENCES self(n))")
		exec("INSERT INTO self VALUES (1, NULL)")
		exec("INSERT INTO self VALUES (2, 1)")
		if closed, err := f.Rewrite(ctx, db); err == nil || closed {
			t.Fatalf("a rewrite with a copy that fails: closed %v, %v", closed, err)
		}
		exec("DROP TABLE self")

		if closed, err := f.Rewrite(ctx, db); err != nil || !closed {
			t.Fatalf("rewrite: closed %v, %v", closed, err)
		}
		b, err := os.ReadFile(f.Path)
		if err != nil || !bytes.Contains(b, []byte("kept-word-1234")) || bytes.Contains(b, []byte("removed-word-5678")) {
			t.Errorf("the new file: %d bytes, %v", len(b), err)
		}
		want := os.FileMode(0o600)
		if !private {
			want = 0o640
		}
		if info, err := os.Stat(f.Path); err != nil || info.Mode().Perm() != want && os.PathSeparator == '/' {
			t.Errorf("mode %v, %v; want %v", info.Mode(), err, want)
		}
		if files, err := filepath.Glob(f.Path + "?*"); err != nil || len(files) != 0 {
			t.Errorf("left beside it: %q, %v", files, err)
		}
		if db, _, err = duckdb.OpenStore(ctx, f); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM words").Scan(&n); err != nil || n != 1 {
			t.Errorf("%d rows, %v", n, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
