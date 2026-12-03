package query

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// DuckDB reads every file the crawl wrote, and each view has the rows the manifest counts.
// With lake.parquet.max_file_rows at 2 the crawl rolls each table to a new file every
// 2 rows (study 0005, 2026-11-23: the setting was unused before) and the views still
// have every row.
func TestViewsMatchManifest(t *testing.T) {
	t.Run("default", func(t *testing.T) { viewsMatchManifest(t, 0) })
	t.Run("max_file_rows=2", func(t *testing.T) { viewsMatchManifest(t, 2) })
}

func viewsMatchManifest(t *testing.T, maxFileRows int64) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "d/b.txt", "two\n", "two")
	gittest.Git(t, src, "tag", "-a", "-m", "first", "v1", "HEAD~1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	if maxFileRows > 0 {
		s.Parquet.MaxFileRows = maxFileRows
	}
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{Tags: []string{"*"}}}); err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	for _, tb := range Tables(l.Current()) {
		if tb.Files == 0 {
			continue
		}
		res, err := e.SQL(t.Context(), "SELECT count(*) FROM "+duckdb.QuoteName(tb.Name))
		if err != nil {
			t.Fatalf("%s: %v", tb.Name, err)
		}
		if n, ok := res.Rows[0][0].(int64); !ok || n != tb.Rows {
			t.Errorf("%s: view has %v rows, manifest %d", tb.Name, res.Rows[0][0], tb.Rows)
		}
		if limit := s.Parquet.MaxFileRows; int64(tb.Files) != (tb.Rows+limit-1)/limit {
			t.Errorf("%s: %d rows in %d files; want files of at most %d rows", tb.Name, tb.Rows, tb.Files, limit)
		}
	}
	res, err := e.SQL(t.Context(), "SELECT name FROM tags")
	if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != "v1" {
		t.Fatalf("tags: %v %+v", err, res)
	}
	// The engine never fetches an extension (atlas/rfc/0004, offline): autoinstall and
	// autoload are off, and the bundled parquet extension still reads the files above.
	res, err = e.SQL(t.Context(), "SELECT current_setting('autoinstall_known_extensions'), current_setting('autoload_known_extensions')")
	if err != nil || res.Rows[0][0] != false || res.Rows[0][1] != false {
		t.Fatalf("autoinstall, autoload = %v, %v; want false, false", res.Rows, err)
	}
}

// A table with no files is an empty view with its columns; repo_commits shows the latest
// row of a commit, so a shallow crawl then a full one leaves one row per commit; the
// macros read the same trees as git.
func TestEmptyViewsLatestRowsMacros(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "d/b.txt", "two\n", "two")
	gittest.Commit(t, src, "d/c.txt", "three\n", "three")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	s.Limits.QueryMemory = "2GiB"
	crawlURL := func(o crawl.Options) {
		l, err := lake.Open(t.Context(), s, lake.Write)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		in, err := crawl.ResolveInputs(s, []string{"file://" + src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], o); err != nil {
			t.Fatal(err)
		}
	}
	crawlURL(crawl.Options{Depth: 1})
	crawlURL(crawl.Options{})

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

	// An engine opened with no spill folder spills into its own folder under the system
	// temporary folder, not DuckDB's .tmp in the working directory, and Close removes it.
	e2, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := e2.SQL(t.Context(), "SELECT current_setting('temp_directory')")
	if err != nil {
		t.Fatal(err)
	}
	spill := e2.spill
	if fi, err := os.Stat(spill); err != nil || !fi.IsDir() || filepath.Dir(spill) != filepath.Clean(os.TempDir()) || sr.Rows[0][0] != spill || spill == e.spill {
		t.Fatalf("spill folder %q (DuckDB %v, first engine %q): %v", spill, sr.Rows[0][0], e.spill, err)
	}
	if err := e2.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spill); !os.IsNotExist(err) {
		t.Fatalf("spill folder %s after Close: %v", spill, err)
	}

	one := func(q string, args ...any) any {
		t.Helper()
		res, err := e.SQL(t.Context(), q, args...)
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("%s: %v %+v", q, err, res)
		}
		return res.Rows[0][0]
	}
	// Open makes no macro; the first statement that names one makes them all. (The name is
	// built in SQL here, so this check does not make them itself.)
	const macroCount = "SELECT count(*) FROM duckdb_functions() WHERE function_name IN ('files' || '_at', 'commits' || '_of', 'head' || '_tree', 'head' || '_files')"
	if n := one(macroCount); n != int64(0) {
		t.Errorf("%v macros after Open, want 0", n)
	}
	// The engine takes lake.limits.query_memory.
	if v := one("SELECT current_setting('memory_limit')"); v != "2.0 GiB" {
		t.Errorf("memory_limit = %v, want 2.0 GiB", v)
	}
	if n := one("SELECT count(*) FROM submodules WHERE url IS NOT NULL AND name <> ''"); n != int64(0) {
		t.Errorf("submodules has %v rows", n)
	}
	if n := one("SELECT count(*) FROM (DESCRIBE submodules)"); n != int64(5) {
		t.Errorf("the empty submodules view has %v columns, want 5", n)
	}
	if n := one("SELECT count(*) FROM repo_commits WHERE NOT shallow"); n != int64(3) {
		t.Errorf("repo_commits has %v full rows, want 3", n)
	}
	if n := one("SELECT count(*) FROM repo_commits"); n != int64(3) {
		t.Errorf("repo_commits has %v rows after a shallow and a full crawl, want 3", n)
	}
	repo := one("SELECT repo_id FROM repositories")
	if n := one("SELECT count(*) FROM commits_of(?)", repo); n != int64(3) {
		t.Errorf("commits_of has %v rows", n)
	}
	head := gittest.Git(t, src, "rev-parse", "HEAD^{tree}")
	want := gittest.Git(t, src, "ls-tree", "-r", "--format=%(path) %(objectname)", "HEAD")
	res, err := e.SQL(t.Context(), "SELECT string_agg(path || ' ' || oid, chr(10) ORDER BY path) FROM files_at(?)", head)
	if err != nil || res.Rows[0][0] != want {
		t.Fatalf("files_at = %v, %v; want %q", res.Rows, err, want)
	}
	if got := one("SELECT string_agg(path || ' ' || oid, chr(10) ORDER BY path) FROM head_files(?)", repo); got != want {
		t.Errorf("head_files = %q, want %q", got, want)
	}
	if n := one(macroCount); n != int64(5) {
		t.Errorf("%v macro overloads after a query called one, want 5", n)
	}
}

// A lake crawled before file_versions.role existed has the column as NULL in the view, and
// file_role() gives the role the crawl writes now.
func TestViewAddsMissingColumnsFileRole(t *testing.T) {
	dir := t.TempDir()
	var s duckdb.Settings
	s.SetDefaults()
	db, err := duckdb.OpenWith(t.Context(), s, duckdb.Options{Functions: functions})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	old := filepath.Join(dir, "old.parquet")
	if _, err := db.ExecContext(t.Context(), `COPY (SELECT 'devops/Dockerfile' AS path, 'b1' AS blob_oid, '100644' AS mode,
		'Dockerfile' AS language, false AS is_vendor, false AS is_generated, false AS is_test, false AS is_documentation)
		TO `+duckdb.QuoteText(old)+` (FORMAT parquet)`); err != nil {
		t.Fatal(err)
	}
	sel, err := view(lake.TableFileVersions, dir, []string{"old.parquet"}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	stmt := "CREATE VIEW file_versions AS " + sel
	if _, err := db.ExecContext(t.Context(), stmt); err != nil {
		t.Fatalf("%s: %v", stmt, err)
	}
	var role *string
	var fallback string
	if err := db.QueryRowContext(t.Context(), `SELECT role, file_role(path, language, is_generated) FROM file_versions`).Scan(&role, &fallback); err != nil {
		t.Fatal(err)
	}
	if role != nil || fallback != "build" {
		t.Errorf("role %v, file_role %q; want NULL and build", role, fallback)
	}
}
