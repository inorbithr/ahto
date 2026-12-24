package query_test

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/runs"
)

// Every view a client reads is shadowed, not only the ones with an email column: an
// address in a file name, a branch and a tag name, file contents, a comment and a
// submodule url does not come back through a function that rewrites the text before
// the answer is checked (reverse, hex), from any lake view, nor any part of it.
func TestShadowEveryView(t *testing.T) {
	const who = "leaky@secret-corp.io"
	src := gittest.Init(t)
	gittest.Commit(t, src, who+".txt", "write to "+who+"\n", "one")
	gittest.Commit(t, src, "main.go", "package main\n\n// Hello is by "+who+".\nfunc Hello() string { return \""+who+"\" }\n", "two")
	gittest.Commit(t, src, ".gitmodules", "[submodule \"x\"]\n\tpath = x\n\turl = https://host.test/"+who+".git\n", "three")
	gittest.Git(t, src, "branch", who)
	gittest.Git(t, src, "tag", "-a", "-m", "by "+who, "v1-"+who)
	w := laketest.TempLake(t)
	s := w.Settings()
	in, err := crawl.ResolveInputs(s, []string{"file://" + src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{Selection: crawl.Selection{AllBranches: true, Tags: []string{"*"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(t.Context(), w, parse.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	l := laketest.ReopenRead(t, w)
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if err := e.LockDown(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The address and the test author's, their parts, reversed and in hex.
	var parts []string
	for _, p := range []string{"leaky", "secret", "corp.io", "example"} {
		r := []rune(p)
		slices.Reverse(r)
		parts = append(parts, p, string(r), hex.EncodeToString([]byte(p)))
	}
	leaks := func(sql string, rows [][]any) {
		t.Helper()
		got := strings.ToLower(fmt.Sprint(rows))
		if strings.Contains(got, "@") {
			t.Errorf("%q answers an '@': %s", sql, got)
		}
		for _, p := range parts {
			if strings.Contains(got, p) {
				t.Errorf("%q gives %q back: %s", sql, p, got)
			}
		}
	}
	// Each holds the address before the shadow, so each answers rows.
	for _, sql := range []string{
		"SELECT reverse(text), hex(text), text FROM blob_contents WHERE text LIKE '%write%' OR text LIKE '%Hello%'",
		"SELECT reverse(path), hex(path) FROM changes WHERE path LIKE '%hidden%'",
		"SELECT reverse(path), hex(path) FROM file_versions WHERE path LIKE '%hidden%'",
		"SELECT reverse(path) FROM head_files((SELECT repo_id FROM repositories)) WHERE path LIKE '%hidden%'",
		"SELECT reverse(name), hex(name) FROM refs WHERE name NOT IN ('HEAD', 'refs/heads/main', 'refs/heads/master')",
		"SELECT reverse(name) FROM tree_entries WHERE name LIKE '%hidden%'",
		"SELECT reverse(name) FROM tags",
		"SELECT reverse(text) FROM comments",
		"SELECT reverse(name), reverse(signature) FROM symbols WHERE name = 'Hello'",
		"WITH refs AS (SELECT * FROM refs) SELECT reverse(name) FROM refs WHERE name LIKE '%hidden%'",
	} {
		res, _, err := e.Select(t.Context(), sql, 100)
		if err != nil || len(res.Rows) == 0 {
			t.Errorf("%q: %d rows, %v", sql, len(res.Rows), err)
			continue
		}
		leaks(sql, res.Rows)
	}
	// The lake is not derived, so head_files above walked the head into head_walk: a client
	// reads it through the macro only, masked, never by its name.
	if n, err := e.SQL(t.Context(), "SELECT count(*) FROM head_walk"); err != nil || n.Rows[0][0] == int64(0) {
		t.Errorf("head_walk is not filled: %v", err)
	}
	if res, _, err := e.Select(t.Context(), "SELECT reverse(path) FROM head_walk", 100); err == nil {
		t.Errorf("client SQL reads head_walk by its name: %d rows", len(res.Rows))
	}
	// Every column of every lake view, as text reversed and in hex.
	for _, v := range query.Views(e) {
		if slices.ContainsFunc(runs.Views, func(r runs.View) bool { return r.Name == v }) {
			continue // runs_test.go reads them, admitted
		}
		for _, f := range []string{"reverse", "hex"} {
			sql := fmt.Sprintf("SELECT %s(CAST(COLUMNS(*) AS VARCHAR)) FROM %s", f, v)
			res, _, err := e.Select(t.Context(), sql, 1000)
			if err != nil {
				t.Errorf("%q: %v", sql, err)
				continue
			}
			leaks(sql, res.Rows)
		}
	}
	// A filter on a plain column or an id still reads the right rows.
	res, _, err := e.Select(t.Context(), "SELECT count(*) FROM commits c JOIN changes ch ON ch.commit_oid = c.commit_oid WHERE ch.path = 'main.go'", 1)
	if err != nil || res.Rows[0][0] != int64(1) {
		t.Errorf("a join and a path filter: %v %v", res.Rows, err)
	}
}
