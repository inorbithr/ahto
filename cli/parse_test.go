package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/parse"
)

// A crawl runs the parse stage, so ahto parse after it parses nothing; inspect --ast
// prints the tree of a Go file from syntax_nodes, or parses it now when a crawl left the
// nodes out with --no-syntax-nodes.
func TestParseAndInspectAST(t *testing.T) {
	ahto, lakeDir, w := lakeCLI(t)
	var st parse.Stats
	if err := json.Unmarshal([]byte(ahto("parse", "-o", "json")), &st); err != nil || st.Parsed != 0 || st.Blobs != 0 {
		t.Fatalf("parse after crawl: %+v %v", st, err)
	}

	src := gittest.Git(t, w, "cat-file", "-p", "HEAD:sub/b.go") + "\n"
	want := parse.Go([]byte(src), parse.Options{Nodes: true})
	ast := func(ahto func(...string) string, stored bool) {
		t.Helper()
		var d astDoc
		if err := json.Unmarshal([]byte(ahto("inspect", "-o", "json", "--ast", "HEAD:sub/b.go")), &d); err != nil {
			t.Fatal(err)
		}
		if d.Stored != stored || d.Status != want.Status || d.Blob != gittest.Git(t, w, "rev-parse", "HEAD:sub/b.go") || len(d.Nodes) != len(want.Nodes) {
			t.Fatalf("inspect --ast: stored %v status %s, %d nodes; want stored %v, %s, %d nodes", d.Stored, d.Status, len(d.Nodes), stored, want.Status, len(want.Nodes))
		}
		for i, n := range d.Nodes {
			w := want.Nodes[i]
			if n.Kind != w.Kind || n.Parent != w.Parent || n.Start != w.Start || n.End != w.End || (n.Name != nil) != w.HasName {
				t.Fatalf("node %d: %+v, want %+v", i, n, w)
			}
		}
	}
	ast(ahto, true)
	if out := ahto("storage", "status"); !strings.Contains(out, "syntax_nodes") || !strings.Contains(out, "parse_status") {
		t.Errorf("storage status lists no parsing table:\n%s", out)
	}

	other := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	other("crawl", "--all-branches", "--tag", "*", "--no-syntax-nodes", w)
	ast(other, false)

	for _, bad := range [][]string{{"--ast", "HEAD"}, {"--ast", "HEAD:nope.go"}, {"--ast", "HEAD:sub"}, {"--ast", "HEAD:sub/b.go", "HEAD"}} {
		if _, err := runCLI(t, "", append([]string{"--lake", lakeDir, "inspect"}, bad...)...); err == nil {
			t.Errorf("ahto inspect %q succeeded", bad)
		}
	}
}

// crawl --no-parse and lake.parse.enabled: false leave the parse stage out, and ahto
// parse catches up; parse --rebuild parses every Go file again, for one repository or
// all, with or without syntax_nodes, and never counts a file twice.
func TestCrawlNoParseAndRebuild(t *testing.T) {
	w := historyFixture(t)
	lakeDir := filepath.Join(t.TempDir(), "lake")
	ahto := ahtoOn(t, lakeDir)
	count := func(ahto func(...string) string, table string) string {
		t.Helper()
		return strings.TrimSpace(ahto("query", "sql", "-o", "csv", "SELECT count(*) AS n FROM "+table))
	}
	stats := func(args ...string) parse.Stats {
		t.Helper()
		var st parse.Stats
		if err := json.Unmarshal([]byte(ahto(append([]string{"parse", "-o", "json"}, args...)...)), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	ahto("crawl", "--all-branches", "--tag", "*", "--no-parse", w)
	if n := count(ahto, "parse_status"); n != "n\n0" {
		t.Fatalf("crawl --no-parse parsed: %s", n)
	}
	if st := stats(); st.Parsed == 0 || st.Reparsed != 0 {
		t.Fatalf("parse after crawl --no-parse: %+v", st)
	}
	status, nodes := count(ahto, "parse_status"), count(ahto, "syntax_nodes")

	if st := stats("--rebuild"); st.Blobs == 0 || st.Reparsed != st.Blobs {
		t.Errorf("parse --rebuild: %+v", st)
	}
	if count(ahto, "parse_status") != status || count(ahto, "syntax_nodes") != nodes {
		t.Errorf("after --rebuild: parse_status %s, syntax_nodes %s; want %s, %s", count(ahto, "parse_status"), count(ahto, "syntax_nodes"), status, nodes)
	}
	repo := strings.Fields(ahto("query", "sql", "-o", "csv", "SELECT repo_id FROM repositories"))[1]
	if st := stats("--rebuild", "--no-syntax-nodes", "--repo", repo, "--lock-timeout", "5s"); st.Reparsed != st.Blobs || st.SyntaxNodes {
		t.Errorf("parse --rebuild --no-syntax-nodes --repo: %+v", st)
	}
	if count(ahto, "parse_status") != status || count(ahto, "syntax_nodes") != "n\n0" {
		t.Errorf("after --rebuild --no-syntax-nodes: parse_status %s, syntax_nodes %s", count(ahto, "parse_status"), count(ahto, "syntax_nodes"))
	}

	off := filepath.Join(t.TempDir(), "lake")
	if _, err := runCLI(t, "lake:\n  parse:\n    enabled: false\n", "--lake", off, "crawl", w); err != nil {
		t.Fatal(err)
	}
	if n := count(ahtoOn(t, off), "parse_status"); n != "n\n0" {
		t.Errorf("crawl with lake.parse.enabled false parsed: %s", n)
	}
}

// GetInfo's parsed_languages put Go first, give each language its parser, and between
// them hold every extension the parse stage reads, each once.
func TestParsedLanguages(t *testing.T) {
	got := parsedLanguages()
	if len(got) == 0 || got[0].GetName() != parse.Language || got[0].GetParser() != parse.Parser {
		t.Fatalf("first parsed language: %v", got)
	}
	seen := map[string]string{}
	for _, l := range got {
		if l.GetParser() == "" || len(l.GetExtensions()) == 0 {
			t.Errorf("%s: parser %q, extensions %v", l.GetName(), l.GetParser(), l.GetExtensions())
		}
		for _, x := range l.GetExtensions() {
			if prev, ok := seen[x]; ok {
				t.Errorf("%s is under %s and %s", x, prev, l.GetName())
			}
			seen[x] = l.GetName()
			if parse.LanguageOf("f"+x) != l.GetName() {
				t.Errorf("%s: LanguageOf = %q, want %q", x, parse.LanguageOf("f"+x), l.GetName())
			}
		}
	}
	if all := parse.Extensions(); len(all) != len(seen) {
		t.Errorf("Extensions() has %d, parsed_languages %d", len(all), len(seen))
	}
}
