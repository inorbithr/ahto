package source

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// Rows that tie on the sort key come back in one fixed order: hot_files files with the
// same number of commits by path, explain_symbol callers on the same line by caller name.
// Two calls agree, and both match the expected order.
func TestTiedRowsHaveAFixedOrder(t *testing.T) {
	t.Parallel()
	if !duckdb.ArrowBuilt {
		t.Skip("run with -tags=duckdb_arrow")
	}
	w := gittest.Init(t)
	gittest.Commit(t, w, "go.mod", "module x\n\ngo 1.22\n", "mod")
	// Committed out of path order, one commit each: every file ties on commits.
	gittest.Commit(t, w, "z.go", "package x\n\nfunc Open() {}\n", "z")
	gittest.Commit(t, w, "m.go", "package x\n\nfunc Zeta() { Open() }; func Alpha() { Open() }; func Mid() { Open() }\n", "m")
	gittest.Commit(t, w, "a.go", "package x\n\nfunc Other() {}\n", "a")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)

	col := func(tool string, args map[string]string, keep func(map[string]string) bool, field string) []string {
		t.Helper()
		rows, err := runTool(t, f, tool, args)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			if keep(r) {
				out = append(out, r[field])
			}
		}
		return out
	}
	caller := func(r map[string]string) bool { return r["section"] == "caller" }
	for i, c := range []struct {
		tool  string
		args  map[string]string
		keep  func(map[string]string) bool
		field string
		want  []string
	}{
		{"hot_files", map[string]string{}, func(r map[string]string) bool { return r["path"] != "go.mod" }, "path", []string{"a.go", "m.go", "z.go"}},
		{"hot_files", map[string]string{"last": "10"}, func(r map[string]string) bool { return r["path"] != "go.mod" }, "path", []string{"a.go", "m.go", "z.go"}},
		{"explain_symbol", map[string]string{"name": "Open", "section": "caller"}, caller, "name", []string{"Alpha", "Mid", "Zeta"}},
	} {
		first := col(c.tool, c.args, c.keep, c.field)
		second := col(c.tool, c.args, c.keep, c.field)
		if !reflect.DeepEqual(first, second) {
			t.Errorf("case %d %s: two calls differ: %v then %v", i, c.tool, first, second)
		}
		if !reflect.DeepEqual(first, c.want) {
			t.Errorf("case %d %s = %v, want %v", i, c.tool, first, c.want)
		}
	}
}

// The same holds for similar_code (exact copies on one line) and explain_change (the symbols
// of one file on one line).
func TestTiedRowsHaveAFixedOrderMore(t *testing.T) {
	t.Parallel()
	if !duckdb.ArrowBuilt {
		t.Skip("run with -tags=duckdb_arrow")
	}
	w := gittest.Init(t)
	gittest.Commit(t, w, "go.mod", "module x\n\ngo 1.22\n", "mod")
	gittest.Commit(t, w, "z.go", "package x\n\nfunc Open() { Run() }\n", "z")
	gittest.Commit(t, w, "m.go", "package x\n\nfunc Zeta() { Run() }; func Alpha() { Run() }; func Mid() { Run() }\n", "m")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)

	all := func(map[string]string) bool { return true }
	for i, c := range []struct {
		tool  string
		args  map[string]string
		keep  func(map[string]string) bool
		field string
		want  []string
	}{
		{"similar_code", map[string]string{"name": "Open"}, all, "name", []string{"Alpha", "Mid", "Zeta"}},
		{"explain_change", map[string]string{"paths": "m.go"}, func(r map[string]string) bool { return r["section"] == "symbol" }, "name", []string{"Alpha", "Mid", "Zeta"}},
	} {
		run := func() []string {
			rows, err := runTool(t, f, c.tool, c.args)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, r := range rows {
				if c.keep(r) {
					out = append(out, r[c.field])
				}
			}
			return out
		}
		first, second := run(), run()
		if !reflect.DeepEqual(first, second) {
			t.Errorf("case %d %s: two calls differ: %v then %v", i, c.tool, first, second)
		}
		if !reflect.DeepEqual(first, c.want) {
			t.Errorf("case %d %s = %v, want %v", i, c.tool, first, c.want)
		}
	}
}
