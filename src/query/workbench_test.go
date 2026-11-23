package query

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/0x19/ahto/src/crawl"
	"github.com/0x19/ahto/src/git/gittest"
	"github.com/0x19/ahto/src/lake"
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
	} {
		_, _, err := e.Select(t.Context(), sql, 10)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v, want ErrInvalid", sql, err)
		} else if len(sql) > 4 && contains(err.Error(), sql) {
			t.Errorf("%q: the error names the SQL: %v", sql, err)
		}
	}
	// The views are still there.
	if res, _, err := e.Select(t.Context(), "SELECT count(*) FROM commits", 1); err != nil || res.Rows[0][0] != int64(2) {
		t.Errorf("commits after the refusals: %v %v", res.Rows, err)
	}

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
