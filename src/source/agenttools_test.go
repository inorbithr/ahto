package source

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/parse"
	sourcev1 "github.com/inorbithr/ahto/src/pb/ahto/source/v1"
)

// agentFixture is a Go module of one package with a function called from another file
// of the package, from an importing package, from a method and from a test, a copy of
// its body under another name, and a history that changes its body, then its signature,
// then only another function of its file.
func agentFixture(t *testing.T) string {
	t.Helper()
	w := gittest.Init(t)
	open := func(sig, extra string) string {
		return `package a

import (
	"fmt"
	"os"
	"strings"
)

// Open opens name; mail ops@example.com.
func Open(` + sig + `) error {
	helper()
	fmt.Println(name)
	strings.TrimSpace(name)
	os.Getenv(name)` + extra + `
	return nil
}

func helper() {}

// T runs.
type T struct{}

// Run runs Open.
func (t *T) Run() { _ = Open("x") }
`
	}
	gittest.Commit(t, w, "go.mod", "module example.com/m\n\ngo 1.24\n", "module")
	gittest.Commit(t, w, "pkg/a/a.go", open("name string", ""), "add Open")
	b := `package a

import (
	"fmt"
	"os"
	"strings"
)

func Use() { _ = Open("y") }

// Copy is Open by another name.
func Copy(name string) error {
	helper()
	fmt.Println(name)
	strings.TrimSpace(name)
	os.Getenv(name)
	return nil
}

// Near calls most of what Open calls.
func Near(name string) {
	fmt.Println(name)
	strings.TrimSpace(name)
	os.Getenv(name)
	fmt.Sprint(name)
}
`
	gittest.Commit(t, w, "pkg/a/b.go", b, "add b")
	gittest.Commit(t, w, "pkg/a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestOpen(t *testing.T) { _ = Open(\"z\") }\n", "test Open")
	// b.go and its test change together once, so impact on b.go has a co-change.
	if err := os.WriteFile(filepath.Join(w, "pkg/a/b_test.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "--", "pkg/a/b_test.go")
	gittest.Commit(t, w, "pkg/a/b.go", strings.Replace(b, "func Use()", "// Use opens y.\nfunc Use()", 1), "Use and its test")
	gittest.Commit(t, w, "cmd/main.go", "package main\n\nimport \"example.com/m/pkg/a\"\n\nfunc main() { _ = a.Open(\"w\") }\n", "add main")
	gittest.Commit(t, w, "pkg/a/a.go", open("name string", "\n\tfmt.Print()"), "Open prints <dev@example.com>")
	gittest.Commit(t, w, "pkg/a/a.go", open("name string, mode int", "\n\tfmt.Print()"), "Open takes a mode")
	s := strings.Replace(open("name string, mode int", "\n\tfmt.Print()"), "func helper() {}", "func helper() { _ = 1 }", 1)
	gittest.Commit(t, w, "pkg/a/a.go", s, "helper")
	// A method call through a field from a package that imports a, and an unrelated Run
	// of another type in a package that does not.
	gittest.Commit(t, w, "pkg/srv/srv.go", "package srv\n\nimport \"example.com/m/pkg/a\"\n\ntype S struct{ t *a.T }\n\nfunc (s *S) Go() { s.t.Run() }\n", "add srv")
	gittest.Commit(t, w, "cmd/other/other.go", "package main\n\ntype R struct{}\n\nfunc (R) Run() {}\n\nfunc main() { var r R; r.Run() }\n", "add other")
	gittest.Git(t, w, "tag", "v1") // crawlInto asks for every tag
	return w
}

// runTool calls the built-in name at the head of the one repository of f, with the
// defaults of its params under args, and answers its rows by column name.
func runTool(t *testing.T, f *fixtureServer, name string, args map[string]string) ([]map[string]string, error) {
	t.Helper()
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	i := slices.IndexFunc(f.srv.Builtins(), func(b function.Builtin) bool { return b.Name == name })
	if i < 0 {
		t.Fatalf("no built-in %s", name)
	}
	b := f.srv.Builtins()[i]
	call := function.BuiltinCall{Repository: repos.GetRepositories()[0].GetId(), Args: map[string]string{}}
	for _, p := range b.Params {
		call.Args[p.Name] = p.Default
	}
	for k, v := range args {
		call.Args[k] = v
	}
	rr, err := b.Run(t.Context(), call)
	if err != nil {
		return nil, err
	}
	defer rr.Release()
	var out []map[string]string
	for rr.Next() {
		rec := rr.RecordBatch()
		for r := range int(rec.NumRows()) {
			row := map[string]string{}
			for c, col := range rec.Columns() {
				if !col.IsNull(r) {
					row[rec.ColumnName(c)] = strings.Clone(col.ValueStr(r))
				}
			}
			out = append(out, row)
		}
	}
	return out, rr.Err()
}

// has says some row has every field of want.
func has(rows []map[string]string, want map[string]string) bool {
	return slices.ContainsFunc(rows, func(r map[string]string) bool {
		for k, v := range want {
			if r[k] != v {
				return false
			}
		}
		return true
	})
}

func TestAgentTools(t *testing.T) {
	w := agentFixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, true)
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(t.Context(), l, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	f := serveSettings(t, w, s)
	must := func(rows []map[string]string, err error) []map[string]string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	// A built-in answers in Arrow record batches: without -tags=duckdb_arrow it is
	// Unimplemented, as /arrow is.
	if !duckdb.ArrowBuilt {
		if _, err := runTool(t, f, "explain_symbol", map[string]string{"name": "Open"}); status.Code(err) != codes.Unimplemented {
			t.Fatalf("without the tag: %v", err)
		}
		return
	}

	// explain_symbol: every section of Open in one answer.
	rows := must(runTool(t, f, "explain_symbol", map[string]string{"name": "Open"}))
	for _, want := range []map[string]string{
		{"section": "definition", "path": "pkg/a/a.go", "name": "Open"},
		{"section": "caller", "path": "pkg/a/b.go", "name": "Use"},
		{"section": "caller", "path": "cmd/main.go", "name": "main"},
		{"section": "caller", "path": "pkg/a/a.go", "name": "T.Run"},
		{"section": "caller", "path": "pkg/a/a_test.go", "name": "TestOpen"},
		{"section": "callee", "name": "helper"},
		{"section": "callee", "name": "fmt.Println"},
		{"section": "test", "path": "pkg/a/a_test.go", "name": "TestOpen"},
		{"section": "doc", "name": "Open"},
	} {
		if !has(rows, want) {
			t.Errorf("explain_symbol has no row %v in\n%v", want, rows)
		}
	}
	var history []string
	for _, r := range rows {
		switch r["section"] {
		case "history":
			history = append(history, strings.SplitN(r["detail"], " ", 2)[0])
		case "doc", "owner":
			if strings.Contains(r["detail"]+r["name"], "@example.com") {
				t.Errorf("an email address is not masked: %v", r)
			}
		}
	}
	if !slices.Equal(history, []string{"signature", "body", "added"}) {
		t.Errorf("explain_symbol history = %v, want signature, body, added", history)
	}
	if rows := must(runTool(t, f, "explain_symbol", map[string]string{"name": "Nope"})); len(rows) != 1 || rows[0]["section"] != "not_found" {
		t.Errorf("a missing symbol answers %v, want one not_found row", rows)
	}
	if rows := must(runTool(t, f, "explain_symbol", map[string]string{"name": "Open", "limit": "1"})); has(rows, map[string]string{"section": "caller", "name": "main"}) &&
		has(rows, map[string]string{"section": "caller", "name": "Use"}) {
		t.Errorf("limit 1 kept two callers: %v", rows)
	} else if !has(rows, map[string]string{"section": "more", "name": "caller"}) {
		t.Errorf("limit 1 cut the callers and says nothing: %v", rows)
	}
	// A method call is ranked by how near it is: through a field in a package that
	// imports the definition's before one that only shares the name.
	rows = must(runTool(t, f, "explain_symbol", map[string]string{"name": "Run", "container": "T"}))
	srv, other := -1, -1
	for i, r := range rows {
		switch {
		case r["section"] == "caller" && r["name"] == "S.Go" && strings.HasPrefix(r["detail"], "method via an import"):
			srv = i
		case r["section"] == "caller" && r["path"] == "cmd/other/other.go" && strings.HasPrefix(r["detail"], "method by name only"):
			other = i
		}
	}
	if srv < 0 || other < 0 || srv > other {
		t.Errorf("explain_symbol Run of T: the srv caller (%d) is not ranked above the name-only one (%d) in\n%v", srv, other, rows)
	}

	// symbol_history: the changes of Open newest first; changes=all adds the commit that
	// only changed helper.
	rows = must(runTool(t, f, "symbol_history", map[string]string{"name": "Open"}))
	var changes []string
	for _, r := range rows {
		changes = append(changes, r["change"])
		if strings.Contains(r["subject"], "@example.com") {
			t.Errorf("an email address is not masked: %v", r)
		}
	}
	if !slices.Equal(changes, []string{"signature", "body", "added"}) || rows[0]["signature"] == "" || rows[0]["subject"] != "Open takes a mode" {
		t.Errorf("symbol_history = %v", rows)
	}
	if rows := must(runTool(t, f, "symbol_history", map[string]string{"name": "Open", "changes": "all"})); len(rows) != 4 || rows[0]["change"] != "touched" {
		t.Errorf("symbol_history changes=all = %v", rows)
	}

	// similar_code: Copy has Open's first body? No: Open changed since, so Copy matches by
	// calls, as Near does; Use calls none of them.
	rows = must(runTool(t, f, "similar_code", map[string]string{"name": "Open"}))
	if !has(rows, map[string]string{"name": "Copy", "match": "calls"}) || !has(rows, map[string]string{"name": "Near", "match": "calls"}) ||
		has(rows, map[string]string{"name": "Use"}) || has(rows, map[string]string{"name": "Open"}) {
		t.Errorf("similar_code Open = %v", rows)
	}
	// An answer with no match says why: Use calls one name, and Nope is not there.
	if rows := must(runTool(t, f, "similar_code", map[string]string{"name": "Use"})); len(rows) != 1 || rows[0]["match"] != "none" || rows[0]["shared_calls"] != "1" {
		t.Errorf("similar_code Use = %v, want one none row", rows)
	}
	if rows := must(runTool(t, f, "similar_code", map[string]string{"name": "Nope"})); len(rows) != 1 || rows[0]["match"] != "not_found" {
		t.Errorf("similar_code Nope = %v, want one not_found row", rows)
	}
	rows = must(runTool(t, f, "similar_code", map[string]string{"name": "Copy", "min_score": "90"}))
	if has(rows, map[string]string{"name": "Near"}) {
		t.Errorf("similar_code min_score 90 kept Near: %v", rows)
	}

	// impact: a diff of Open's body reaches Open, its callers outside the file, the test,
	// and the files changed with a.go.
	diff := `diff --git a/pkg/a/a.go b/pkg/a/a.go
--- a/pkg/a/a.go
+++ b/pkg/a/a.go
@@ -12,3 +12,4 @@ func Open(name string, mode int) error {
 	helper()
+	fmt.Print("x")
 	fmt.Println(name)
 	strings.TrimSpace(name)
`
	rows = must(runTool(t, f, "impact", map[string]string{"diff": diff}))
	for _, want := range []map[string]string{
		{"section": "symbol", "name": "Open"},
		{"section": "caller", "path": "cmd/main.go"},
		{"section": "caller", "path": "pkg/a/b.go"},
		{"section": "test", "path": "pkg/a/a_test.go"},
	} {
		if !has(rows, want) {
			t.Errorf("impact has no row %v in\n%v", want, rows)
		}
	}
	if has(rows, map[string]string{"section": "symbol", "name": "helper"}) || has(rows, map[string]string{"section": "symbol", "name": "T.Run"}) {
		t.Errorf("impact counts symbols the diff does not reach: %v", rows)
	}
	rows = must(runTool(t, f, "impact", map[string]string{"paths": "pkg/a/b.go"}))
	if !has(rows, map[string]string{"section": "symbol", "name": "Copy"}) || !has(rows, map[string]string{"section": "co_change"}) {
		t.Errorf("impact paths = %v", rows)
	}
	if _, err := runTool(t, f, "impact", nil); err == nil {
		t.Error("impact with no diff and no paths answered")
	}
}

func TestChangedRanges(t *testing.T) {
	got, err := changedRanges(`--- a/x.go
+++ b/x.go
@@ -3,4 +3,3 @@
 a
-b
 c
@@ -20,0 +20,2 @@
+new
+new
--- /dev/null
+++ b/new.go
@@ -0,0 +1,2 @@
+x
+y
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []lineRange{{"x.go", 4, 4}, {"x.go", 20, 21}, {"new.go", 0, maxLine}}
	if !slices.Equal(got, want) {
		t.Errorf("changedRanges = %v, want %v", got, want)
	}
	if _, err := changedRanges("--- a/x\n+++ b/x\n@@ nonsense @@\n"); err == nil {
		t.Error("a bad hunk header parsed")
	}
}
