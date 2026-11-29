package derive_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/function/derive"
	"github.com/inorbithr/ahto/src/function/functiontest"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

const example = "../../../examples/functions/todo_count"

// install puts the todo_count example into the lake's functions folder, its manifest
// edited by edit.
func install(t *testing.T, l *lake.Lake, edit func(string) string) {
	t.Helper()
	dir := filepath.Join(function.Dir(l.Dir()), "todo_count")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	m, err := os.ReadFile(filepath.Join(example, "function.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(m)
	if edit != nil {
		s = edit(s)
	}
	if err := os.WriteFile(filepath.Join(dir, function.ManifestFile), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "todo_count.wasm"), functiontest.Module(t, example), 0o600); err != nil {
		t.Fatal(err)
	}
}

func crawlInto(t *testing.T, l *lake.Lake, s lake.Settings, src string) {
	t.Helper()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
		t.Fatal(err)
	}
}

func rows(t *testing.T, l *lake.Lake, q string) [][]any {
	t.Helper()
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(t.Context(), q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return res.Rows
}

func run(t *testing.T, l *lake.Lake) derive.Stats {
	t.Helper()
	st, err := derive.Run(t.Context(), l, zerolog.New(zerolog.NewTestWriter(t)), nil)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestRun proves the derive stage: the table is a view SQL can join, a second run over
// the same blobs runs on none, a new blob runs alone, and a new version starts over.
func TestRun(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.go", "package a\n\n// TODO one\n// TODO two\n// FIXME three\n", "a")
	gittest.Commit(t, src, "b.py", "# TODO py\n", "b")
	gittest.Commit(t, src, "c/a.go", "package a\n\n// TODO one\n// TODO two\n// FIXME three\n", "the same blob at a second path")
	gittest.Commit(t, src, "README.md", "TODO not code\n", "readme")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	crawlInto(t, l, s, src)

	// No functions folder: nothing to do.
	if st := run(t, l); st.Functions != 0 {
		t.Fatalf("no folder: %+v", st)
	}

	install(t, l, nil)
	st := run(t, l)
	if st.Functions != 1 || st.Ran["fn_todo_count"] != 2 || st.Rows["fn_todo_count"] != 2 || len(st.Restarted) != 1 {
		t.Fatalf("first run %+v", st)
	}
	got := rows(t, l, `SELECT t.todos, t.fixmes, count(DISTINCT f.path)
		FROM fn_todo_count t JOIN file_versions f USING (blob_oid)
		GROUP BY 1, 2 ORDER BY 1`)
	if len(got) != 2 || got[0][0] != int32(1) || got[0][1] != int32(0) ||
		got[1][0] != int32(2) || got[1][1] != int32(1) || got[1][2] != int64(2) {
		t.Fatalf("joined rows %v", got)
	}

	// The same blobs again: the seen index skips them all.
	if st := run(t, l); st.Ran["fn_todo_count"] != 0 || len(st.Restarted) != 0 {
		t.Fatalf("second run %+v", st)
	}

	// A new blob: only it runs, and the table keeps the old rows.
	gittest.Commit(t, src, "d.rs", "fn main() {\n    // TODO rust\n    let x = 1;\n}\n", "d")
	crawlInto(t, l, s, src)
	if st := run(t, l); st.Ran["fn_todo_count"] != 1 || len(st.Restarted) != 0 {
		t.Fatalf("new blob %+v", st)
	}
	if n := rows(t, l, `SELECT count(*) FROM fn_todo_count`)[0][0]; n != int64(3) {
		t.Fatalf("after the new blob: %v rows", n)
	}

	// A new version (here a narrower match) starts the table over.
	install(t, l, func(m string) string {
		return strings.Replace(m, "language: [go, rust, python]", "language: [go]", 1)
	})
	st = run(t, l)
	if st.Ran["fn_todo_count"] != 1 || len(st.Restarted) != 1 {
		t.Fatalf("new version %+v", st)
	}
	if n := rows(t, l, `SELECT count(*) FROM fn_todo_count`)[0][0]; n != int64(1) {
		t.Fatalf("after the new version: %v rows", n)
	}
}
