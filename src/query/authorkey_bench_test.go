package query

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
)

// BenchmarkMailmapKey counts the distinct authors of 5M commit rows through a .mailmap of
// N entries, once with the entries as a MAP read per row (element_at) and once as the VALUES
// relation Repo.authorKey builds (a scalar subquery DuckDB plans as a hash join).
func BenchmarkMailmapKey(b *testing.B) {
	ctx := context.Background()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `CREATE TABLE c AS SELECT 'name' || (i % 20000) AS author_name,
  'a' || (i % 20000) || '@example.com' AS author_email FROM range(5000000) t(i)`); err != nil {
		b.Fatal(err)
	}
	raw := "coalesce(nullif(author_email, ''), author_name)"
	for _, n := range []int{100, 2000, 10000} {
		var keys, vals, rows []string
		for i := 0; i < n; i++ {
			keys = append(keys, fmt.Sprintf("'name%d\x01a%d@example.com'", i, i))
			vals = append(vals, fmt.Sprintf("'m%d@example.com'", i))
			rows = append(rows, fmt.Sprintf("('name%d', 'a%d@example.com', 'm%d@example.com')", i, i, i))
		}
		mapKey := "coalesce(element_at(map([" + strings.Join(keys, ", ") + "], [" + strings.Join(vals, ", ") +
			"]), coalesce(author_name, '') || chr(1) || coalesce(author_email, ''))[1], " + raw + ")"
		joinKey := "coalesce((SELECT m.k FROM (VALUES " + strings.Join(rows, ", ") +
			") m(n, e, k) WHERE m.n = coalesce(author_name, '') AND m.e = coalesce(author_email, '')), " + raw + ")"
		for _, k := range []struct{ name, key string }{{"map", mapKey}, {"values", joinKey}} {
			b.Run(fmt.Sprintf("%s/entries=%d", k.name, n), func(b *testing.B) {
				for range b.N {
					var got int
					if err := db.QueryRowContext(ctx, "SELECT count(DISTINCT "+k.key+") FROM c").Scan(&got); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
