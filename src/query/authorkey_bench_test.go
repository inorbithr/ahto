package query

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"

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

// A NULL email and an empty one are the same author; the relation holds one row for them, so
// the lookup joins once and never twice (DuckDB would also reject a MAP with the key twice).
func TestMappedValuesNullAndEmptyEmail(t *testing.T) {
	ctx := t.Context()
	mm := git.ParseMailmap([]byte("Edward <ed@example.com> Ed <>\nAnn <ann@example.com> <ann.old@example.com>\n"))
	got := mappedValues(mm, [][]any{{"Ed", nil}, {"Ed", ""}, {"A. Old", "ann.old@example.com"}, {"Bo", "bo@example.com"}})
	want := "(VALUES ('Ed', '', 'ed@example.com'), ('A. Old', 'ann.old@example.com', 'ann@example.com')) m(n, e, k)"
	if got != want {
		t.Fatalf("mappedValues = %s, want %s", got, want)
	}
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, `CREATE TABLE c(author_name VARCHAR, author_email VARCHAR);
INSERT INTO c VALUES ('Ed', NULL), ('Ed', ''), ('Ed', 'ed@example.com'), ('A. Old', 'ann.old@example.com'), ('Ann', 'ann@example.com'), ('Bo', 'bo@example.com')`); err != nil {
		t.Fatal(err)
	}
	r := &Repo{ak: got, akRead: true}
	r.mm, r.mmRead = mm, true
	key, err := r.authorKey(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	var rows, people int
	if err := db.QueryRowContext(ctx, "SELECT count(*), count(DISTINCT "+key+") FROM c c").Scan(&rows, &people); err != nil {
		t.Fatal(err)
	}
	if rows != 6 || people != 3 { // Edward under three forms, Ann under two, Bo
		t.Fatalf("%d rows, %d people; want 6 rows, 3 people", rows, people)
	}
}

// The author read behind the mailmap key is limited to the repository's own commits: a name
// that only another repository of the lake holds must not get a row in this one's relation.
func TestMappedKeysOnlyOwnRepository(t *testing.T) {
	a, b := gittest.Init(t), gittest.Init(t)
	commit := func(dir, file, content, author string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, dir, "add", file)
		gittest.Git(t, dir, "commit", "-q", "-m", "c", "--author", author)
	}
	commit(a, ".mailmap", "Ann <ann@example.com> <ann.old@example.com>\n", "Ann <ann@example.com>")
	commit(b, "b.txt", "one\n", "Ann Old <ann.old@example.com>")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for i, src := range in {
		res, err := crawl.Crawl(t.Context(), l, src, crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			id = res.RepoID
		}
	}
	if _, err := Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	r, err := e.Repo(lake.RepositoryRow{RepoID: id, DisplayName: "a"})
	if err != nil {
		t.Fatal(err)
	}
	// The map changes ann.old, but only the other repository has a commit by it.
	if m, err := r.mappedKeys(t.Context()); err != nil || m != "" {
		t.Fatalf("mappedKeys = %q, %v; want none: no commit of this repository is by an address the map changes", m, err)
	}
}
