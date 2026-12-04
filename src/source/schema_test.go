package source

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/function/derive"
	"github.com/inorbithr/ahto/src/function/functiontest"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// TestGetSchemaFunctionTables: the schema lists the tables the lake's functions wrote,
// with the columns DuckDB reads from them, next to the lake's own tables (a play retest,
// 2026-11-29: fn_todo_count of 203,153 rows was missing from it).
func TestGetSchemaFunctionTables(t *testing.T) {
	t.Parallel()
	const example = "../../examples/functions/todo_count"
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n\n// TODO one\n", "a")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)

	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(function.Dir(l.Dir()), "todo_count")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	m, err := os.ReadFile(filepath.Join(example, function.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	// A description beside the short type form shows in the schema.
	m = []byte(strings.Replace(string(m), "todos: int32", "todos: { type: int32, description: TODO comments in the blob }", 1))
	if err := os.WriteFile(filepath.Join(dir, function.ManifestFile), m, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "todo_count.wasm"), functiontest.Module(t, example), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := derive.Run(t.Context(), l, zerolog.Nop(), nil); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()

	f := serveSettings(t, w, s)
	// The descriptions come from the loaded functions, as `ahto serve` wires them.
	fns, err := function.NewServer(function.ServerOptions{Dir: function.Dir(s.Dir)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(context.WithoutCancel(t.Context())) })
	fns.Start(t.Context())
	f.srv.SetColumnDocs(fns.ColumnDocs)
	all, err := f.srv.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{})
	if err != nil || len(all.GetTables()) != len(lake.Tables)+1 || all.GetTables()[len(lake.Tables)].GetName() != "fn_todo_count" {
		t.Fatalf("GetSchema: %d tables, %v", len(all.GetTables()), err)
	}
	one, err := f.srv.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "fn_todo_count"})
	if err != nil || len(one.GetTables()) != 1 {
		t.Fatalf("GetSchema fn_todo_count: %v %v", one, err)
	}
	cols, docs := map[string]string{}, map[string]string{}
	for _, c := range one.GetTables()[0].GetColumns() {
		cols[c.GetName()], docs[c.GetName()] = c.GetType(), c.GetDescription()
	}
	if docs["todos"] != "TODO comments in the blob" || docs["fixmes"] != "written by a function of the lake" {
		t.Errorf("fn_todo_count descriptions: %v", docs)
	}
	if cols["blob_oid"] != "VARCHAR" || cols["todos"] == "" || cols["fixmes"] == "" {
		t.Errorf("fn_todo_count columns: %v", cols)
	}
	mixed, err := f.srv.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "commits,fn_todo_count"})
	if err != nil || len(mixed.GetTables()) != 2 {
		t.Fatalf("GetSchema commits,fn_todo_count: %v %v", mixed, err)
	}
	if _, err := f.srv.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "fn_todo_count,fn_nope"}); err == nil {
		t.Error("GetSchema of a written and an unwritten fn_ table: no error")
	}
	if _, err := f.srv.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "fn_nope"}); err == nil {
		t.Error("GetSchema of an fn_ table no function wrote: no error")
	}
}

// Every column a built-in answers has a description, so ahto query schema and the
// function listing say what it holds (issue 304).
func TestBuiltinColumnsDescribed(t *testing.T) {
	t.Parallel()
	for _, b := range (&Server{}).Builtins() {
		for _, c := range b.Columns {
			if strings.TrimSpace(c.Description) == "" {
				t.Errorf("built-in %s: column %s has no description", b.Name, c.Name)
			}
		}
	}
}
