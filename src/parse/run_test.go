package parse_test

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

const mainGo = `// Package main says hi.
package main

import (
	"fmt"
	"strings"
)

// Greeting is said.
const Greeting = "hi"

// Shout says it loud.
func Shout(s string) string { return strings.ToUpper(s) }

func main() {
	fmt.Println(Shout(Greeting)) //nolint
}
`

// newLake is a lake with src crawled into it, open for writing.
func newLake(t *testing.T, src string, edit func(*lake.Settings)) (*lake.Lake, lake.Settings) {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	if edit != nil {
		edit(&s)
	}
	l := laketest.OpenWrite(t, s)
	crawlInto(t, l, s, src)
	return l, s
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

func TestRun(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", mainGo, "main")
	gittest.Commit(t, src, "bad.go", "package main\n\nfunc broken( {\n", "bad")
	gittest.Commit(t, src, "big.go", "package main\n\n// "+strings.Repeat("x", 600)+"\n", "big")
	gittest.Commit(t, src, "copy/main.go", mainGo, "the same blob at a second path")
	gittest.Commit(t, src, "README.md", "# not Go\n", "readme")
	l, _ := newLake(t, src, func(s *lake.Settings) { s.Parse.MaxBytes = 500 })

	st, err := parse.Run(t.Context(), l, parse.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if st.Blobs != 3 || st.Parsed != 2 || st.SyntaxErrors != 1 || st.Skipped != 1 || !st.SyntaxNodes {
		t.Fatalf("stats %+v", st)
	}
	got := map[string]int64{}
	for _, r := range rows(t, l, `SELECT status, count(*) FROM parse_status GROUP BY 1`) {
		got[r[0].(string)] = r[1].(int64)
	}
	if got[lake.ParseOK] != 1 || got[lake.ParseSyntaxError] != 1 || got[lake.ParseSkippedSize] != 1 {
		t.Errorf("parse_status %v", got)
	}
	for _, tb := range lake.ParseTables {
		n := rows(t, l, "SELECT count(*) FROM "+tb)[0][0].(int64)
		if n == 0 || n != st.Rows[tb] {
			t.Errorf("%s: %d rows, stats say %d", tb, n, st.Rows[tb])
		}
	}
	// The symbols of main.go, reached from a path.
	syms := rows(t, l, `SELECT s.kind || ' ' || s.name FROM symbols s
JOIN file_versions v ON v.blob_oid = s.blob_oid WHERE v.path = 'main.go' ORDER BY s.idx`)
	if len(syms) != 3 || syms[0][0] != "constant Greeting" || syms[1][0] != "function Shout" || syms[2][0] != "function main" {
		t.Errorf("symbols %v", syms)
	}
	calls := rows(t, l, `SELECT callee, resolution, import_path FROM calls ORDER BY start_byte`)
	if len(calls) != 3 || calls[0][0] != "ToUpper" || calls[1][0] != "Println" || calls[2][1] != "same_file" {
		t.Errorf("calls %v", calls)
	}
	if n := rows(t, l, `SELECT count(*) FROM comments WHERE text = '//nolint'`)[0][0]; n != int64(1) {
		t.Errorf("nolint comments %v", n)
	}
	// syntax_tree rebuilds offsets and parents: the root File spans the blob, and every
	// Ident's text is its name.
	bad := rows(t, l, `WITH b AS (SELECT blob_oid, size FROM blobs WHERE blob_oid IN (SELECT blob_oid FROM parse_status WHERE status = 'ok'))
SELECT count(*) FILTER (WHERE t.parent_idx IS NULL AND (t.node_idx <> 0 OR t.start_byte <> 0 OR t.kind <> 'File')),
  count(*) FILTER (WHERE t.parent_idx >= t.node_idx), count(*) FILTER (WHERE t.end_byte > b.size), count(*)
FROM syntax_tree t JOIN b USING (blob_oid)`)
	if bad[0][0] != int64(0) || bad[0][1] != int64(0) || bad[0][2] != int64(0) || bad[0][3] != st.Rows[lake.TableSyntaxNodes]-rows(t, l, `SELECT nodes FROM parse_status WHERE status = 'syntax_error'`)[0][0].(int64) {
		t.Errorf("syntax_tree %v", bad)
	}
	// Load gives back the stored tree, node for node, without reading the blob.
	mainBlob := rows(t, l, `SELECT blob_oid FROM file_versions WHERE path = 'main.go'`)[0][0].(string)
	syn := load(t, l, mainBlob, nil)
	if want := parse.Go([]byte(mainGo), parse.Options{Nodes: true}).Nodes; !syn.Stored || !slices.Equal(syn.Nodes, want) {
		t.Errorf("stored tree: stored %v, %d nodes, want %d", syn.Stored, len(syn.Nodes), len(want))
	}

	// Nothing new: the next run reads nothing.
	st, err = parse.Run(t.Context(), l, parse.RunOptions{})
	if err != nil || st.Blobs != 0 {
		t.Fatalf("second run %+v %v", st, err)
	}

	// One new blob: the next crawl and run parse only it, without syntax_nodes.
	gittest.Commit(t, src, "main.go", mainGo+"\nfunc extra() {}\n", "extra")
	crawlInto(t, l, l.Settings(), src)
	st, err = parse.Run(t.Context(), l, parse.RunOptions{NoSyntaxNodes: true})
	if err != nil || st.Blobs != 1 || st.Parsed != 1 || st.Rows[lake.TableSyntaxNodes] != 0 {
		t.Fatalf("third run %+v %v", st, err)
	}
	if n := rows(t, l, `SELECT count(*) FROM symbols WHERE name = 'extra'`)[0][0]; n != int64(1) {
		t.Errorf("extra symbols %v", n)
	}
	// A blob parsed without syntax_nodes is parsed again on demand.
	extra := mainGo + "\nfunc extra() {}\n"
	blob := rows(t, l, `SELECT p.blob_oid FROM parse_status p JOIN symbols s USING (blob_oid) WHERE s.name = 'extra'`)[0][0].(string)
	if syn := load(t, l, blob, []byte(extra)); syn.Stored || syn.Status != lake.ParseOK || len(syn.Nodes) == 0 {
		t.Errorf("tree on demand: stored %v, status %s, %d nodes", syn.Stored, syn.Status, len(syn.Nodes))
	}
	problems, err := query.VerifySeen(t.Context(), l)
	if err != nil || len(problems) > 0 {
		t.Errorf("verify seen: %v %v", problems, err)
	}
}

// load is parse.Load of blob; src nil means the blob must not be read.
func load(t *testing.T, l *lake.Lake, blob string, src []byte) *parse.Syntax {
	t.Helper()
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	syn, err := parse.Load(t.Context(), e, blob, parse.Language, 0, 0, func() ([]byte, error) {
		if src == nil {
			return nil, errors.New("read")
		}
		return src, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return syn
}

// TestRunGivenUp: a source that Parse gives up keeps its status, so the next run does not parse it again.
func TestRunGivenUp(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", mainGo, "main")
	gittest.Commit(t, src, "import.dart", "import 'a'"+strings.Repeat(" if(a)'b'", 300)+" show a"+strings.Repeat(",b", 1300)+";\n", "import")
	gittest.Commit(t, src, "word.go", "package main\n\nvar x int \""+strings.Repeat("q", 100<<10)+"\"\n", "word")
	l, _ := newLake(t, src, nil)
	if st, err := parse.Run(t.Context(), l, parse.RunOptions{}); err != nil || st.Parsed != 3 || st.SyntaxErrors != 2 {
		t.Fatalf("first run %+v %v", st, err)
	}
	if got := rows(t, l, "SELECT count(*) FROM parse_status WHERE status = 'syntax_error' AND nodes = 0 AND starts_with(error, 'more parser work')")[0][0]; got != int64(1) {
		t.Errorf("%v rows for the source given up", got)
	}
	if got := rows(t, l, "SELECT count(*) FROM parse_status WHERE length(error) > 410")[0][0]; got != int64(0) {
		t.Errorf("%v errors with a long text", got)
	}
	if st, err := parse.Run(t.Context(), l, parse.RunOptions{}); err != nil || st.Blobs != 0 {
		t.Errorf("second run %+v %v", st, err)
	}
}

// A blob an older parse.Version parsed is parsed again by the next run, and --rebuild
// (RunOptions.Rebuild) parses every blob again, for every repository or the named ones,
// with or without syntax_nodes: either way each blob keeps its latest parse alone, so no
// table or view counts a blob twice.
func TestReparse(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", mainGo, "main")
	gittest.Commit(t, src, "bad.go", "package main\n\nfunc broken( {\n", "bad")
	gittest.Commit(t, src, "big.go", "package main\n\n// "+strings.Repeat("x", 600)+"\n", "big")
	other := gittest.Init(t)
	gittest.Commit(t, other, "main.go", mainGo, "the same blob in a second repository")
	gittest.Commit(t, other, "other.go", "package other\n\nfunc Other() {}\n", "other")
	l, s := newLake(t, src, func(s *lake.Settings) { s.Parse.MaxBytes = 500 })

	// tables checks that each blob has one parse_status row and no key is held twice, and
	// returns the rows per table.
	tables := func() map[string]int64 {
		t.Helper()
		got := map[string]int64{}
		for _, tb := range lake.ParseTables {
			got[tb] = rows(t, l, "SELECT count(*) FROM "+tb)[0][0].(int64)
		}
		dup := rows(t, l, `SELECT
  (SELECT count(*) - count(DISTINCT blob_oid) FROM parse_status),
  (SELECT count(*) - count(DISTINCT (blob_oid, idx)) FROM symbols),
  (SELECT count(*) - count(DISTINCT (blob_oid, idx)) FROM calls),
  (SELECT count(*) - count(DISTINCT (blob_oid, node_idx)) FROM syntax_tree),
  (SELECT count(*) FROM syntax_tree WHERE parent_idx >= node_idx),
  (SELECT count(*) FROM parse_status WHERE parser <> `+duckdb.QuoteText(parse.Parser)+`)`)[0]
		for i, n := range dup {
			if n != int64(0) {
				t.Errorf("check %d: %v rows held twice or wrong; tables %v", i, n, got)
			}
		}
		problems, err := query.VerifySeen(t.Context(), l)
		if err != nil || len(problems) > 0 {
			t.Errorf("verify seen: %v %v", problems, err)
		}
		return got
	}
	runs := func(blob string) string {
		t.Helper()
		return rows(t, l, "SELECT run_id FROM parse_status WHERE blob_oid = "+duckdb.QuoteText(blob))[0][0].(string)
	}

	// An older ahto parsed the lake.
	parser := parse.Parser
	parse.Parser = "go/parser go1.0 v0"
	if st, err := parse.Run(t.Context(), l, parse.RunOptions{}); err != nil || st.Parsed != 2 || st.Reparsed != 0 {
		t.Fatalf("old run %+v %v", st, err)
	}
	parse.Parser = parser
	// The next run parses its three blobs again and drops their old rows.
	st, err := parse.Run(t.Context(), l, parse.RunOptions{})
	if err != nil || st.Blobs != 3 || st.Parsed != 2 || st.Skipped != 1 || st.Reparsed != 3 {
		t.Fatalf("reparse %+v %v", st, err)
	}
	want := tables()
	for _, tb := range lake.ParseTables {
		if want[tb] == 0 || want[tb] != st.Rows[tb] {
			t.Errorf("%s: %d rows, the run wrote %d", tb, want[tb], st.Rows[tb])
		}
	}
	if st, err := parse.Run(t.Context(), l, parse.RunOptions{}); err != nil || st.Blobs != 0 {
		t.Fatalf("nothing left %+v %v", st, err)
	}

	// --rebuild parses every blob again, the same rows.
	st, err = parse.Run(t.Context(), l, parse.RunOptions{Rebuild: true})
	if err != nil || st.Blobs != 3 || st.Reparsed != 3 {
		t.Fatalf("rebuild %+v %v", st, err)
	}
	if got := tables(); !maps.Equal(got, want) {
		t.Errorf("after --rebuild %v, want %v", got, want)
	}
	// --rebuild --no-syntax-nodes drops the old nodes and writes none.
	st, err = parse.Run(t.Context(), l, parse.RunOptions{Rebuild: true, NoSyntaxNodes: true})
	if err != nil || st.Reparsed != 3 {
		t.Fatalf("rebuild without nodes %+v %v", st, err)
	}
	if got := tables(); got[lake.TableSyntaxNodes] != 0 || got[lake.TableSymbols] != want[lake.TableSymbols] {
		t.Errorf("after --rebuild --no-syntax-nodes %v", got)
	}
	if _, err := parse.Run(t.Context(), l, parse.RunOptions{Rebuild: true}); err != nil {
		t.Fatal(err)
	}

	// --rebuild --repo parses again only the blobs of that repository's mirror: the blob
	// both repositories hold and other.go, which is new. bad.go keeps its rows.
	in, err := crawl.ResolveInputs(s, []string{other})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	badBlob := gittest.Git(t, src, "rev-parse", "HEAD:bad.go")
	mainBlob := gittest.Git(t, src, "rev-parse", "HEAD:main.go")
	badRun, mainRun := runs(badBlob), runs(mainBlob)
	// The blobs the run keeps keep their syntax nodes as they were, in their order: the
	// files that also hold main.go's nodes are written again without them, row by row.
	otherBlob := gittest.Git(t, other, "rev-parse", "HEAD:other.go")
	nodes := func() string {
		t.Helper()
		return rows(t, l, `SELECT count(*) || ':' || coalesce(sum(hash(blob_oid, node_idx, parent_idx, depth, kind, start_byte, end_byte)), 0)
FROM syntax_tree WHERE blob_oid NOT IN (`+duckdb.QuoteText(mainBlob)+`, `+duckdb.QuoteText(otherBlob)+`)`)[0][0].(string)
	}
	kept := nodes()
	if strings.HasPrefix(kept, "0:") {
		t.Fatal("no syntax nodes outside main.go to keep")
	}
	st, err = parse.Run(t.Context(), l, parse.RunOptions{Rebuild: true, Repos: []string{res.RepoID}})
	if err != nil || st.Blobs != 2 || st.Parsed != 2 || st.Reparsed != 1 {
		t.Fatalf("rebuild --repo %+v %v", st, err)
	}
	got := tables()
	if got[lake.TableParseStatus] != want[lake.TableParseStatus]+1 || got[lake.TableSymbols] != want[lake.TableSymbols]+1 {
		t.Errorf("after --rebuild --repo %v, want %v and other.go", got, want)
	}
	if got := nodes(); got != kept {
		t.Errorf("--rebuild --repo: the kept blobs' syntax nodes %s, were %s", got, kept)
	}
	if runs(badBlob) != badRun || runs(mainBlob) == mainRun {
		t.Errorf("--rebuild --repo: bad.go run %s (was %s), main.go run %s (was %s)", runs(badBlob), badRun, runs(mainBlob), mainRun)
	}
}

// A shallow crawl (--depth 1) writes no file_versions, so the Go blobs of the snapshot
// come from tree_files, which Derive writes for every crawled ref tip.
func TestRunShallowSnapshot(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "old.go", "package old\n\nfunc Old() {}\n", "old")
	gittest.Commit(t, src, "main.go", mainGo, "main")
	gittest.Commit(t, src, "copy/main.go", mainGo, "the same blob at a second path")
	gittest.Commit(t, src, "README.md", "# not Go\n", "readme")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	in, err := crawl.ResolveInputs(s, []string{"file://" + src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Depth: 1}); err != nil {
		t.Fatal(err)
	}
	if n := rows(t, l, `SELECT count(*) FROM file_versions`)[0][0]; n != int64(0) {
		t.Fatalf("a shallow crawl wrote %v file_versions", n)
	}
	if _, err := query.Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	st, err := parse.Run(t.Context(), l, parse.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if st.Blobs != 2 || st.Parsed != 2 {
		t.Fatalf("stats %+v", st)
	}
	syms := rows(t, l, `SELECT s.name FROM symbols s JOIN tree_files f ON f.oid = s.blob_oid
WHERE f.path = 'main.go' ORDER BY s.idx`)
	if len(syms) != 3 || syms[1][0] != "Shout" {
		t.Errorf("symbols %v", syms)
	}
	if st, err = parse.Run(t.Context(), l, parse.RunOptions{}); err != nil || st.Blobs != 0 {
		t.Fatalf("second run %+v %v", st, err)
	}
}

// TestRunTipsFirst: the blobs at the head are parsed and published in a lake run of their
// own before the history, so HEAD is queryable while the history parses; progress counts
// both passes as one.
func TestRunTipsFirst(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", mainGo, "main")
	gittest.Commit(t, src, "main.go", strings.Replace(mainGo, `"hi"`, `"hello"`, 1), "edit")
	l, _ := newLake(t, src, nil)
	if _, err := query.Derive(t.Context(), l); err != nil { // tree_files, as a crawl writes it before it parses
		t.Fatal(err)
	}

	var last [2]int64
	st, err := parse.Run(t.Context(), l, parse.RunOptions{Progress: func(done, total int64) { last = [2]int64{done, total} }})
	if err != nil {
		t.Fatal(err)
	}
	if st.Parsed != 2 || last != [2]int64{2, 2} {
		t.Fatalf("stats %+v, last progress %v", st, last)
	}
	got := rows(t, l, `SELECT s.blob_oid IN (SELECT oid FROM tree_files) AS tip, s.run_id
FROM parse_status s ORDER BY s.run_id`)
	if len(got) != 2 || got[0][0] != true || got[1][0] != false || got[0][1] == got[1][1] {
		t.Fatalf("parse_status by run %v, want the head blob in the first run, the old one in a later one", got)
	}
	if st, err := parse.Run(t.Context(), l, parse.RunOptions{}); err != nil || st.Blobs != 0 {
		t.Fatalf("second run: %+v, %v", st, err)
	}
}

// A blob is generated only when every path that holds it is: golang/go holds the same
// request.go under src/vendor (generated by go-enry's vendor rule) and as its own
// package's code. One skipped while only its vendored path held it is parsed once a
// path that is not generated holds it too.
func TestRunSharedGeneratedBlob(t *testing.T) {
	const h = "package h\n\n// Parse reads a request.\nfunc Parse(s string) string { return s }\n"
	const only = "package o\n\nfunc Only() {}\n"
	src := gittest.Init(t)
	gittest.Commit(t, src, "vendor/golang.org/x/net/h/h.go", h, "vendored")
	gittest.Commit(t, src, "vendor/golang.org/x/net/o/o.go", only, "vendored only")
	l, s := newLake(t, src, nil)
	status := func() map[string]int64 {
		t.Helper()
		got := map[string]int64{}
		for _, r := range rows(t, l, "SELECT status, count(*) FROM parse_status GROUP BY status") {
			got[r[0].(string)] = r[1].(int64)
		}
		return got
	}
	if _, err := parse.Run(t.Context(), l, parse.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := status(); got[lake.ParseSkippedGenerated] != 2 || len(got) != 1 {
		t.Fatalf("vendored only: %v, want both skipped_generated", got)
	}

	gittest.Commit(t, src, "h/h.go", h, "the same file as the package's own")
	crawlInto(t, l, s, src)
	st, err := parse.Run(t.Context(), l, parse.RunOptions{})
	if err != nil || st.Reparsed != 1 {
		t.Fatalf("after the own path: %+v %v, want 1 reparsed", st, err)
	}
	if got := status(); got[lake.ParseOK] != 1 || got[lake.ParseSkippedGenerated] != 1 {
		t.Fatalf("after the own path: %v, want 1 ok and the vendor-only blob still skipped", got)
	}
	if n := rows(t, l, "SELECT count(*) - count(DISTINCT blob_oid) FROM parse_status")[0][0]; n != int64(0) {
		t.Errorf("%v blobs hold two parse_status rows", n)
	}
	if n := rows(t, l, "SELECT count(*) FROM symbols WHERE name = 'Parse'")[0][0]; n != int64(1) {
		t.Errorf("symbols named Parse: %v, want 1", n)
	}
	// A third run has nothing left to do.
	if st, err := parse.Run(t.Context(), l, parse.RunOptions{}); err != nil || st.Parsed+st.Reparsed != 0 {
		t.Errorf("third run: %+v %v, want no work", st, err)
	}
}

// A parse run that supersedes old rows keeps one stage engine open at a time (candidates,
// measure, Supersede in turn), each with the share that StageLimit gives (lake.limits.stage_memory, else half of query_memory), so the gateway's engine and the run's engine together stay within DuckDBBytes,
// which GoMemoryLimit subtracts. Before, each engine had the whole query_memory.
func TestRunEnginesWithinBudget(t *testing.T) {
	for _, stage := range []string{"", "1GB"} {
		t.Run("stage_memory="+stage, func(t *testing.T) { runEnginesWithinBudget(t, stage) })
	}
}

func runEnginesWithinBudget(t *testing.T, stage string) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", mainGo, "main")
	gittest.Commit(t, src, "other.go", "package other\n\nfunc Other() {}\n", "other")
	l, s := newLake(t, src, func(s *lake.Settings) { s.Limits.QueryMemory = "3GB"; s.Limits.StageMemory = stage })
	parser := parse.Parser
	parse.Parser = "go/parser go1.0 v0"
	if _, err := parse.Run(t.Context(), l, parse.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	parse.Parser = parser

	var open, peak, opened int
	var memory []string
	stop := query.ObserveEngines(func(ev query.EngineEvent) {
		if !ev.Open {
			open--
			return
		}
		open++
		opened++
		peak = max(peak, open)
		memory = append(memory, ev.Memory)
	})
	st, err := parse.Run(t.Context(), l, parse.RunOptions{})
	stop()
	if err != nil || st.Reparsed != 2 {
		t.Fatalf("reparse %+v %v", st, err)
	}
	if opened < 2 { // candidates and Supersede, at least
		t.Fatalf("%d engines opened, want the candidates and the Supersede engines", opened)
	}
	if peak != 1 {
		t.Errorf("%d engines open at once in a parse run, want 1", peak)
	}
	share := s.Limits.StageLimit(lake.HostMemory())
	gateway := s.Limits.QueryBytes(lake.HostMemory())
	for _, m := range memory {
		got, err := lake.MemoryBytes(m, 0)
		if err != nil {
			t.Fatalf("engine memory %q: %v", m, err)
		}
		if m != share || gateway+got > s.Limits.DuckDBBytes(lake.HostMemory()) {
			t.Errorf("a run engine has %q, want the share %q: with the gateway's %d it must stay within %d", m, share, gateway, s.Limits.DuckDBBytes(lake.HostMemory()))
		}
	}
}
