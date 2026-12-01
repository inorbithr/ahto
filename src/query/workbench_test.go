package query

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// Select runs one read-only SELECT (or WITH) over the views of a locked-down engine, cut
// to its row limit, and refuses every other statement without naming the SQL.
func TestSelectReadOnly(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "b.txt", "two\n", "two")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	w, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	in, err := crawl.ResolveInputs(s, []string{"file://" + src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{}); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if err := e.LockDown(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		sql       string
		rows      int
		want      int
		truncated bool
	}{
		{"SELECT count(*) FROM commits", 10, 1, false},
		{"WITH x AS (SELECT commit_oid FROM commits) SELECT * FROM x;\n", 10, 2, false},
		{"SELECT commit_oid FROM commits -- a trailing comment", 1, 1, true},
		{"FROM range(5)", 5, 5, false},
		{"SELECT * FROM range(5) UNION ALL SELECT 9", 3, 3, true},
		// The words of the refusals below inside a string are text, not a walk.
		{`SELECT '"RECURSIVE_CTE_NODE" "function_name":"files_at" WITH RECURSIVE files_at('''')'`, 10, 1, false},
		{"SELECT count(*) FROM head_files((SELECT repo_id FROM repositories))", 10, 1, false},
	} {
		res, truncated, err := e.Select(t.Context(), tc.sql, tc.rows)
		if err != nil || len(res.Rows) != tc.want || truncated != tc.truncated {
			t.Errorf("%q: %d rows, truncated %v, %v; want %d, %v", tc.sql, len(res.Rows), truncated, err, tc.want, tc.truncated)
		}
	}
	for _, sql := range []string{
		"", ";", "SELECT 1; SELECT 2", "DROP VIEW commits", "INSERT INTO commits VALUES (1)",
		"PRAGMA version", "SET threads = 1", "CREATE TABLE x AS SELECT 1", "ATTACH 'x.db'",
		"COPY (SELECT 1) TO 'x.csv'", "SELEC 1", "SELECT 1; DROP VIEW commits",
		"INSTALL httpfs", "LOAD httpfs", "EXPORT DATABASE 'x'", "CALL pragma_version()",
		"SELECT 1) UNION (SELECT 2", "SELECT 1 /*", "SELECT 1); DROP VIEW commits; SELECT (1",
		// A recursive walk is not held to memory_limit (2026-11-25), however it is spelled.
		"WITH RECURSIVE w(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM w WHERE x < 3) SELECT * FROM w",
		"SELECT * FROM (WITH RECURSIVE w(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM w) SELECT x FROM w) LIMIT 1",
		"SELECT * FROM files_at((SELECT tree_oid FROM commits LIMIT 1))",
		"SELECT count(*) FROM commits WHERE EXISTS (SELECT 1 FROM FILES_AT(tree_oid))",
		// SQL inside a string runs unchecked, so no function that runs SQL text is called.
		"SELECT * FROM query('WITH RECURSIVE w(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM w) SELECT x FROM w') LIMIT 1",
		"SELECT * FROM QUERY('SELECT * FROM files_at((SELECT tree_oid FROM commits LIMIT 1))')",
		"SELECT count(*) FROM query_table('commits')",
		"SELECT * FROM json_execute_serialized_sql(json_serialize_sql('SELECT 1'))",
		`SELECT * FROM "query"('SELECT 1')`,
		// The shadow is the only way to a table that holds addresses (ADR 0028): no
		// qualified name past it, no file, no other table function, no own text.
		"SELECT author_email FROM main.commits", "SELECT author_email FROM memory.main.commits",
		`SELECT author_email FROM "main"."commits"`, "SELECT 1 FROM lake.commits",
		"SELECT * FROM read_parquet('x.parquet')", "SELECT * FROM read_csv('x.csv')", "SELECT * FROM 'x.parquet'",
		"SELECT * FROM glob('*')", "SELECT * FROM duckdb_tables()", "SELECT * FROM main.range(3)",
		"SELECT current_query()", "SELECT length(current_query()) FROM commits",
		"SELECT * FROM (SUMMARIZE commits)", "SELECT * FROM (DESCRIBE commits)", "SUMMARIZE commits",
	} {
		_, _, err := e.Select(t.Context(), sql, 10)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v, want ErrInvalid", sql, err)
		} else if len(sql) > 4 && contains(err.Error(), sql) {
			t.Errorf("%q: the error names the SQL: %v", sql, err)
		}
	}
	// DuckDB's error and where it points, as an offset into the SQL as sent in UTF-16
	// units: a parse error, a binder error after leading space and a two-byte letter, a
	// missing table, a failed cast while it runs.
	for _, tc := range []struct {
		sql, kind, msg string
		at, n          int
	}{
		{"SELEC 1", "parser", `syntax error at or near "SELEC"`, 0, 5},
		{" \n SELECT nope FROM commits;", "binder", `Referenced column "nope" not found`, 10, 4},
		{"SELECT 'é', nope FROM commits", "binder", `"nope"`, 12, 4},
		{"SELECT 1 FROM nosuch", "catalog", "nosuch does not exist", 14, 6},
		{"SELECT CAST(author_name AS INTEGER) FROM commits", "conversion", "Could not convert", -2, 0},
	} {
		_, _, err := e.Select(t.Context(), tc.sql, 10)
		var qe *QueryError
		if !errors.As(err, &qe) || !errors.Is(err, ErrInvalid) || qe.Kind != tc.kind || !strings.Contains(qe.Message, tc.msg) ||
			tc.at != -2 && (qe.Position != tc.at || qe.Length != tc.n) || strings.Contains(qe.Message, "LINE ") {
			t.Errorf("%q: %#v (%v), want %s %q at %d+%d", tc.sql, qe, err, tc.kind, tc.msg, tc.at, tc.n)
		}
	}
	// The views are still there.
	if res, _, err := e.Select(t.Context(), "SELECT count(*) FROM commits", 1); err != nil || res.Rows[0][0] != int64(2) {
		t.Errorf("commits after the refusals: %v %v", res.Rows, err)
	}
	// A DATE is a date and a TIME a time, not a timestamp; a TIMESTAMP stays a time.Time.
	if res, _, err := e.Select(t.Context(), "SELECT DATE '2026-11-26' AS d, TIME '13:05:09.5' AS t, TIMESTAMP '2026-11-26 01:02:03' AS ts, CAST(NULL AS DATE) AS n", 1); err != nil ||
		res.Rows[0][0] != "2026-11-26" || res.Rows[0][1] != "13:05:09.5" || res.Rows[0][3] != nil {
		t.Errorf("civil columns: %#v %v", res.Rows, err)
	} else if _, ok := res.Rows[0][2].(time.Time); !ok {
		t.Errorf("a timestamp: %#v", res.Rows[0][2])
	}

	// No answer holds an email address: not a column, an alias, a list, a struct, an
	// address inside text, a raw person blob, nor through SELECT *.
	for _, sql := range []string{
		"SELECT author_email, committer_email AS who, list(author_email) OVER () AS l FROM commits",
		"SELECT {'e': author_email} AS s, map([1], [author_email]) AS m FROM commits",
		"SELECT 'Signed-off-by: A <a.b@example.org>' AS msg, author_raw, committer_raw FROM commits",
		"SELECT * FROM commits", "SELECT * FROM path_changes", "SELECT * FROM tags",
	} {
		res, _, err := e.Select(t.Context(), sql, 10)
		if err != nil || len(res.Rows) == 0 && strings.Contains(sql, "commits") {
			t.Fatalf("%q: %v rows, %v", sql, len(res.Rows), err)
		}
		if s := fmt.Sprint(res.Rows); strings.Contains(s, "@") {
			t.Errorf("%q answers an address: %s", sql, s)
		}
	}
	// An address reads as its salted hash (ADR 0028): 16 hex characters, the same in
	// every table, so authors still group and join; nothing that rebuilds the text
	// before the answer is checked gives the address back.
	res, _, err := e.Select(t.Context(), "SELECT author_email, length(author_name) AS n FROM commits", 1)
	if h, _ := res.Rows[0][0].(string); err != nil || !hexHash.MatchString(h) || res.Rows[0][1] != int64(len("ahto test")) || res.Columns[0] != "author_email" {
		t.Errorf("a hashed address: %v %v %v", res.Columns, res.Rows, err)
	}
	for _, sql := range []string{
		"SELECT reverse(author_email), hex(author_email), upper(committer_email), author_email || '' FROM commits",
		"SELECT string_agg(author_email, ',' ORDER BY author_email) FROM path_changes",
		"SELECT hex(author_raw) AS r, decode(committer_raw) AS c FROM commits",
		"SELECT author_email FROM commits_of((SELECT repo_id FROM repositories))",
	} {
		res, _, err := e.Select(t.Context(), sql, 10)
		if err != nil {
			t.Errorf("%q: %v", sql, err)
			continue
		}
		s := strings.ToLower(fmt.Sprint(res.Rows))
		if strings.Contains(s, "@") || strings.Contains(s, "example") || strings.Contains(s, "moc.") || strings.Contains(s, "6578616d706c65") {
			t.Errorf("%q gives an address back: %s", sql, s)
		}
	}
	// The same address hashes the same in each column and table, so it still joins.
	if res, _, err := e.Select(t.Context(), "SELECT count(*) FROM commits a JOIN commits c ON a.author_email = c.committer_email", 1); err != nil || res.Rows[0][0] != int64(4) {
		t.Errorf("a join on hashed addresses: %v %v", res.Rows, err)
	}
	r, err := e.SelectArrow(t.Context(), "SELECT author_email FROM commits", 1)
	if !duckdb.ArrowBuilt {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	for r.Next() {
		if s := fmt.Sprint(r.RecordBatch()); strings.Contains(s, "@") {
			t.Errorf("Arrow answers an address: %s", s)
		}
	}
	r.Release()

	for _, tc := range []struct {
		rows        int
		timeout     time.Duration
		wantRows    int
		wantTimeout time.Duration
		ok          bool
	}{
		{0, 0, DefaultSelectRows, DefaultSelectTime, true},
		{5, time.Second, 5, time.Second, true},
		{MaxSelectRows, MaxSelectTime, MaxSelectRows, MaxSelectTime, true},
		{MaxSelectRows + 1, 0, 0, 0, false},
		{-1, 0, 0, 0, false},
		{1, MaxSelectTime + 1, 0, 0, false},
	} {
		rows, timeout, err := SelectArgs(tc.rows, tc.timeout)
		if (err == nil) != tc.ok || rows != tc.wantRows || timeout != tc.wantTimeout {
			t.Errorf("SelectArgs(%d, %s) = %d, %s, %v", tc.rows, tc.timeout, rows, timeout, err)
		}
	}
}

// hexHash is an address as client SQL reads it.
var hexHash = regexp.MustCompile(`^[0-9a-f]{16}$`)

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// UpkeepOf finds the last change, the whole months since and the active authors.
func TestUpkeepOf(t *testing.T) {
	at := func(s string) *int64 {
		v, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		u := v.Unix()
		return &u
	}
	asOf := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	a := Owner{Commits: 9, Last: at("2024-01-10")}
	b := Owner{Commits: 3, Last: at("2026-03-24")}
	c := Owner{Commits: 1, Last: at("2025-11-23")}
	u := UpkeepOf([]Owner{a, b, c}, asOf)
	if u.Last == nil || *u.Last != *b.Last || u.MonthsIdle != 7 || u.Authors != 3 || len(u.Active) != 2 || u.Active[0].Commits != 3 || u.Active[1].Commits != 1 {
		t.Errorf("UpkeepOf = %+v", u)
	}
	if u := UpkeepOf(nil, asOf); u.Last != nil || u.MonthsIdle != 0 || u.Active == nil {
		t.Errorf("UpkeepOf(nil) = %+v", u)
	}

	// One person with two emails is one author: commits summed, the widest span, the
	// email they used most. An author without a name is never merged.
	str := func(s string) *string { return &s }
	ana1 := Owner{Name: str("Ana"), Email: str("ana@work"), Commits: 2, First: at("2025-01-01"), Last: at("2026-06-01")}
	ana2 := Owner{Name: str("Ana"), Email: str("ana@home"), Commits: 5, First: at("2024-01-01"), Last: at("2026-02-01")}
	bo := Owner{Name: str("Bo"), Email: str("bo@x"), Commits: 6, First: at("2026-01-01"), Last: at("2026-01-02")}
	u = UpkeepOf([]Owner{bo, ana1, ana2, {Email: str("x@a"), Commits: 1, Last: at("2026-05-01")}, {Email: str("x@b"), Commits: 1, Last: at("2026-05-01")}}, asOf)
	var got []string
	for _, o := range u.Active {
		got = append(got, fmt.Sprintf("%s|%s|%d", deref(o.Name), deref(o.Email), o.Commits))
	}
	want := []string{"Ana|ana@home|7", "Bo|bo@x|6", "|x@a|1", "|x@b|1"}
	if u.Authors != 4 || !slices.Equal(got, want) || *u.Active[0].First != *ana2.First || *u.Active[0].Last != *ana1.Last {
		t.Errorf("UpkeepOf by name = %d authors %q, want %q", u.Authors, got, want)
	}
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"2026-01-31", "2026-02-28", 0}, {"2026-01-31", "2026-03-01", 1}, {"2025-11-23", "2026-11-23", 12},
		{"2026-11-23", "2025-11-23", 0}, {"2026-11-22", "2026-11-23", 0},
	} {
		if got := monthsBetween(time.Unix(*at(tc.a), 0).UTC(), time.Unix(*at(tc.b), 0).UTC()); got != tc.want {
			t.Errorf("monthsBetween(%s, %s) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
