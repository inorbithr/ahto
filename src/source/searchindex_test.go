package source

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/testwait"
)

// TestSearchIndexMatchesSQL: each in-memory kind returns the rows, order and total of its
// SQL (SearchFiles, SearchSymbols, SearchCommits, SearchPeople), as
// TestCodeIndexGrepMatchesGitGrep holds the code index to git grep.
func TestSearchIndexMatchesSQL(t *testing.T) {
	w := searchFixture(t)
	// Names and paths with upper case, non-ASCII letters and a shared word, and a second
	// symbol of one name in two files.
	for p, c := range map[string]string{
		"pkg/Zoë.go":       "package pkg\n\n// Conn is a second conn.\nfunc Conn() {}\n\nfunc helper() {}\n",
		"pkg/ünder/b.go":   "package under\n\ntype OpenConnPool struct{}\n\nfunc (p *OpenConnPool) Get() {}\n",
		"pkg/conn/conn.go": "package conn\n\nconst Conn = 1\n",
	} {
		if err := os.MkdirAll(filepath.Join(w, filepath.Dir(p)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, w, "add", "-A")
	gittest.Git(t, w, "commit", "-q", "-m", "pkg: Conn pool, öpen the CONN", "--author", "Zoë Ünder <zoe@users.noreply.github.com>")
	f := serveParsed(t, w)
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var repoID string
	for id := range st.repos {
		repoID = id
	}
	r := st.repos[repoID]
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	x, err := r.BuildSearchIndex(t.Context(), head, 0)
	if err != nil || x.TooBig {
		t.Fatalf("build: %v too big %v", err, x != nil && x.TooBig)
	}
	lg, err := r.Logins(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	words := [][]string{{"conn"}, {"open"}, {"openconn"}, {"conn", "open"}, {"ana"}, {"zoë"}, {"ünder"}, {"net"}, {"go"}, {"c"},
		{"close"}, {"conn.conn"}, {"absent"}, {"conn", "absent"}, {string(head)[:6]}, {"a"}, {"in"}, {"pkg/"}}
	for _, ws := range words {
		for _, limit := range []int{1, 3, 8, 100} {
			if got, gt := x.Files(ws, limit); true {
				want, wt, err := r.SearchFiles(ctx, head, ws, limit)
				if err != nil || gt != wt || !reflect.DeepEqual(got, want) {
					t.Errorf("files %q limit %d:\n index %v %d\n sql   %v %d %v", ws, limit, got, gt, want, wt, err)
				}
			}
			if got, gt := x.Symbols(ws, limit); true {
				want, wt, err := r.SearchSymbols(ctx, head, ws, limit)
				if err != nil || gt != wt || !reflect.DeepEqual(got, want) {
					t.Errorf("symbols %q limit %d:\n index %v %d\n sql   %v %d %v", ws, limit, got, gt, want, wt, err)
				}
			}
			if got, gt := x.Commits(ws, limit); true {
				want, wt, err := r.SearchCommits(ctx, head, ws, limit)
				if err != nil || gt != wt || !reflect.DeepEqual(got, want) {
					t.Errorf("commits %q limit %d:\n index %v %d\n sql   %v %d %v", ws, limit, got, gt, want, wt, err)
				}
			}
			if got, gt := x.People(ws, limit, lg); true {
				want, wt, err := r.SearchPeople(ctx, head, ws, limit)
				if err != nil || gt != wt || !reflect.DeepEqual(got, want) {
					t.Errorf("people %q limit %d:\n index %v %d\n sql   %v %d %v", ws, limit, got, gt, want, wt, err)
				}
			}
		}
	}
	if small, err := r.BuildSearchIndex(ctx, head, 100); err != nil || !small.TooBig {
		t.Errorf("an index over its limit: %v too big %v", err, small != nil && small.TooBig)
	}
}

// TestSearchIndexKeptAcrossOtherRepositoryWrites: a write to another repository changes the
// lake's files and the state, not this repository's rows, so its search index stays ready (no
// rebuild), and the cache holds one search index per repository (#482).
func TestSearchIndexKeptAcrossOtherRepositoryWrites(t *testing.T) {
	w := searchFixture(t)
	f := serveParsed(t, w)
	f.srv.warming.Store(false)
	ctx := t.Context()
	st1, release1, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release1()
	var id string
	for k := range st1.repos {
		id = k
	}
	r1 := st1.repos[id]
	head, err := r1.Head(ctx, "commit")
	if err != nil {
		t.Fatal(err)
	}
	if x, err := f.srv.searchIndex(ctx, st1, r1, head, true); err != nil || x == nil {
		t.Fatalf("first build: %v %v", x, err)
	}

	// Another repository is crawled and parsed into the same lake.
	w2 := gittest.Init(t)
	if err := os.WriteFile(filepath.Join(w2, "other.go"), []byte("package other\n\nfunc Other() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w2, "add", "-A")
	gittest.Git(t, w2, "commit", "-q", "-m", "other: first")
	gittest.Git(t, w2, "tag", "v1")
	crawlParsed(t, f.s, w2)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st2, release2, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release2()
	if st2 == st1 || len(st2.repos) != 2 {
		t.Fatalf("no new state with two repositories: same %v, %d repositories", st2 == st1, len(st2.repos))
	}
	// Not waiting: a rebuild would answer nil here.
	if x, err := f.srv.searchIndex(ctx, st2, st2.repos[id], head, false); err != nil || x == nil {
		t.Fatalf("the index was dropped by another repository's write: %v %v", x, err)
	}
	// Build the new repository's index: the cache holds one search index per repository.
	r2 := st2.repos[otherRepo(st2, id)]
	head2, err := r2.Head(ctx, "commit")
	if err != nil {
		t.Fatal(err)
	}
	if x, err := f.srv.searchIndex(ctx, st2, r2, head2, true); err != nil || x == nil {
		t.Fatalf("second build: %v %v", x, err)
	}
	if n := searchIndexEntries(f.srv); n != 2 {
		t.Fatalf("%d search indexes in the cache, want one per repository (2)", n)
	}

	// A new commit replaces the repository's entry, not adds to it.
	if err := os.WriteFile(filepath.Join(w, "next.go"), []byte("package net\n\nfunc Next() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "-A")
	gittest.Git(t, w, "commit", "-q", "-m", "net: next")
	gittest.Git(t, w, "tag", "v2")
	crawlParsed(t, f.s, w)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st3, release3, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release3()
	r3 := st3.repos[id]
	head3, err := r3.Head(ctx, "commit")
	if err != nil || head3 == head {
		t.Fatalf("head did not move: %v", err)
	}
	// The other repository did not change: its index stays.
	if x, err := f.srv.searchIndex(ctx, st3, st3.repos[otherRepo(st3, id)], head2, false); err != nil || x == nil {
		t.Fatalf("the unchanged repository's index was dropped: %v %v", x, err)
	}
	if x, err := f.srv.searchIndex(ctx, st3, r3, head3, true); err != nil || x == nil {
		t.Fatalf("rebuild: %v %v", x, err)
	}
	if n := searchIndexEntries(f.srv); n != 2 {
		t.Fatalf("%d search indexes after a rebuild, want 2", n)
	}
}

// otherRepo is the id in st that is not id.
func otherRepo(st *state, id string) string {
	for k := range st.repos {
		if k != id {
			return k
		}
	}
	return ""
}

// searchIndexEntries is how many search indexes Server.codeIndexes holds.
func searchIndexEntries(s *Server) int {
	n := 0
	s.codeIndexes.c.Oldest(func(k string, _ any) bool {
		if strings.HasPrefix(k, "searchindex\x00") {
			n++
		}
		return true
	})
	return n
}

// TestSearchIndexStampMovesWhenSymbolsLand: symbols arrive after a head is first searched,
// with no new snapshot, and the repository's own key must change then (#482).
func TestSearchIndexStampMovesWhenSymbolsLand(t *testing.T) {
	w := searchFixture(t)
	f := serve(t, w) // crawled and derived, not parsed
	ctx := t.Context()
	stamp := func() (string, string) {
		st, release, err := f.srv.acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		for _, r := range st.repos {
			head, err := r.Head(ctx, "commit")
			if err != nil {
				t.Fatal(err)
			}
			s, err := st.searchStamp(ctx, r, head)
			if err != nil {
				t.Fatal(err)
			}
			return searchIndexKey(r.Row.RepoID, head, r.Snapshot, s), s
		}
		return "", ""
	}
	before, _ := stamp()
	l, err := lake.Open(ctx, f.s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(ctx, l, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if after, _ := stamp(); after == before {
		t.Fatal("the key did not change when the symbols landed")
	}
}

// TestIndexesThatDoNotFitLogOneLine: when the code and search indexes together are over
// search_memory, the cache drops one, and the next search that needs it logs one line naming
// the bound (#482). A rebuild of an index replaced by a new commit logs nothing.
func TestIndexesThatDoNotFitLogOneLine(t *testing.T) {
	buf := &testwait.Buffer{}
	// No Start: Start warms the indexes from its own goroutine, which reads the logger and
	// the cache while this test sets them (#504). refresh opens the lake without warming.
	srv, err := New(parsedLake(t, searchFixture(t)), "test", zerolog.New(buf))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.codeIndexes = newWholeLRU(codeIndexEntries, 1000)
	ctx := t.Context()
	if err := srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st, release, err := srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	build := func(n int) func(context.Context) (any, error) {
		return func(context.Context) (any, error) { return make([]byte, n), nil }
	}
	get := func(key, slot string, n int) {
		t.Helper()
		if _, err := srv.index(ctx, st, key, slot, slot, true, build(n)); err != nil {
			t.Fatal(err)
		}
	}
	lines := func() int { return strings.Count(buf.String(), "do not fit in search_memory") }
	get("a1", "a", 600)
	get("b1", "b", 600) // evicts a1
	if lines() != 0 {
		t.Fatalf("logged before any index was needed again: %s", buf.String())
	}
	get("a2", "a", 600) // a new commit of a: replaced, not evicted
	if lines() != 0 {
		t.Fatalf("a new commit logged: %s", buf.String())
	}
	get("b1", "b", 600) // b1 was evicted by a2: needed again
	if lines() != 1 {
		t.Fatalf("want one line for the evicted index, got %d: %s", lines(), buf.String())
	}
}

// A ranged file read that names a commit and no repository reads the text from the one
// repository holding the commit, as the entry already did (repoAt).
func TestGetFileRangeRepoFromCommit(t *testing.T) {
	w := searchFixture(t)
	f := serveParsed(t, w)
	f.srv.warming.Store(false)
	ctx := t.Context()
	head := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	w2 := gittest.Init(t)
	if err := os.WriteFile(filepath.Join(w2, "other.go"), []byte("package other\n\nfunc Other() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w2, "add", "-A")
	gittest.Git(t, w2, "commit", "-q", "-m", "other: first")
	gittest.Git(t, w2, "tag", "v1")
	crawlParsed(t, f.s, w2)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{head, head[:8]} {
		out, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: c, Path: "net/openConn.go", StartLine: 1, EndLine: 4})
		if err != nil {
			t.Fatalf("commit %s, no repository: %v", c, err)
		}
		if !strings.HasPrefix(out.GetText(), "package net") || out.GetTotalLines() != 10 {
			t.Fatalf("commit %s: text %q, %d lines", c, out.GetText(), out.GetTotalLines())
		}
	}
	// Without a commit the lake of two still asks for the repository.
	if _, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Path: "net/openConn.go", StartLine: 1}); status.Code(err) != codes.NotFound {
		t.Fatalf("no repository and no commit: %v, want not_found", err)
	}
}

// TestSearchRanksRustExportedAcrossFiles: a symbol search ranks by the same exported rule as
// exported_api (issue 622). Two items named probe are plain pub in their files; the one in
// a_hidden.rs sits behind a private mod x; and sorts first by path, so ranking by the parser
// flag alone puts it first. The SQL and the in-memory index must both put z_api.rs first.
func TestSearchRanksRustExportedAcrossFiles(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("run with -tags=duckdb_arrow")
	}
	w := gittest.Init(t)
	for path, src := range map[string]string{
		"c/src/lib.rs":      "mod a_hidden;\npub mod z_api;\n",
		"c/src/a_hidden.rs": "pub fn probe() {}\n",
		"c/src/z_api.rs":    "pub fn probe() {}\n",
	} {
		gittest.Commit(t, w, path, src, path)
	}
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var r *query.Repo
	for _, v := range st.repos {
		r = v
	}
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	hits, _, err := r.SearchSymbols(t.Context(), head, []string{"probe"}, 10)
	if err != nil || len(hits) != 2 || hits[0].Path != "c/src/z_api.rs" {
		t.Errorf("SearchSymbols probe = %v, %v; want c/src/z_api.rs first", hits, err)
	}
	x, err := r.BuildSearchIndex(t.Context(), head, 0)
	if err != nil || x.TooBig {
		t.Fatalf("build: %v", err)
	}
	if got, _ := x.Symbols([]string{"probe"}, 10); len(got) != 2 || got[0].Path != "c/src/z_api.rs" {
		t.Errorf("index probe = %v; want c/src/z_api.rs first", got)
	}
}

// TestSearchAgreesWithExportedAPIOnAnImplMember: two impls of a type named S write the same
// method, memb. In c.rs the S is the crate-private one of a.rs, in d.rs it is the pub one of
// b.rs. exported_api lists only the d.rs one, and search ranks it first though c.rs sorts
// first by path, both through the SQL and through the in-memory index.
func TestSearchAgreesWithExportedAPIOnAnImplMember(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("run with -tags=duckdb_arrow")
	}
	w := gittest.Init(t)
	for path, src := range map[string]string{
		"c/src/lib.rs": "pub mod a;\npub mod b;\npub mod c;\npub mod d;\n",
		"c/src/a.rs":   "struct S;\n",
		"c/src/b.rs":   "pub struct S;\n",
		"c/src/c.rs":   "use crate::a::S;\nimpl Tr for S { fn memb(&self) {} }\n",
		"c/src/d.rs":   "use crate::b::S;\nimpl Tr for S { fn memb(&self) {} }\n",
	} {
		gittest.Commit(t, w, path, src, path)
	}
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)
	rows, err := runTool(t, f, "exported_api", map[string]string{"path": "c", "limit": "100"})
	if err != nil {
		t.Fatal(err)
	}
	if has(rows, map[string]string{"path": "c/src/c.rs", "name": "memb"}) || !has(rows, map[string]string{"path": "c/src/d.rs", "name": "memb"}) {
		t.Errorf("exported_api memb: want only d.rs in\n%v", rows)
	}
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var r *query.Repo
	for _, v := range st.repos {
		r = v
	}
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	hits, _, err := r.SearchSymbols(t.Context(), head, []string{"memb"}, 10)
	if err != nil || len(hits) != 2 || hits[0].Path != "c/src/d.rs" {
		t.Errorf("SearchSymbols memb = %v, %v; want c/src/d.rs first", hits, err)
	}
	x, err := r.BuildSearchIndex(t.Context(), head, 0)
	if err != nil || x.TooBig {
		t.Fatalf("build: %v", err)
	}
	if got, _ := x.Symbols([]string{"memb"}, 10); len(got) != 2 || got[0].Path != "c/src/d.rs" {
		t.Errorf("index memb = %v; want c/src/d.rs first", got)
	}
}
