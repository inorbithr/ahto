package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/buildhealth"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/testwait"
)

// TestSearchIndexMatchesSQL: each in-memory kind returns the rows, order and total of its
// SQL (SearchFiles, SearchSymbols, SearchCommits, SearchPeople), as
// TestCodeIndexGrepMatchesGitGrep holds the code index to git grep.
func TestSearchIndexMatchesSQL(t *testing.T) {
	t.Parallel()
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
	// A clock that was never set: it counts as a change but is no author's last time, in the index as in SQL.
	gittest.Git(t, w, "commit", "-q", "--allow-empty", "-m", "pkg: unset clock", "--author", "Eve Never <eve@users.noreply.github.com>", "--date", "@1 +0000")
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
	x, err := r.BuildSearchIndex(t.Context(), head, 0, nil)
	if err != nil || x.TooBig {
		t.Fatalf("build: %v too big %v", err, x != nil && x.TooBig)
	}
	lg, err := r.Logins(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	words := [][]string{{"conn"}, {"open"}, {"openconn"}, {"conn", "open"}, {"ana"}, {"zoë"}, {"ünder"}, {"eve"}, {"net"}, {"go"}, {"c"},
		{"close"}, {"conn.conn"}, {"absent"}, {"conn", "absent"}, {string(head)[:6]}, {"a"}, {"in"}, {"pkg/"},
		// Either of several words, as query.SearchWords gives it.
		{"conn" + query.Alt + "open"}, {"zoë" + query.Alt + "ünder", "conn"}, {"absent" + query.Alt + "close"}}
	for _, ws := range words {
		for _, limit := range []int{1, 3, 8, 100} {
			for _, path := range []string{"", "pkg", "pkg/conn", "pkg/Zoë.go", "pk"} {
				if got, gt := x.Files(ws, path, limit); true {
					want, wt, err := r.SearchFiles(ctx, head, ws, path, limit)
					if err != nil || gt != wt || !reflect.DeepEqual(got, want) {
						t.Errorf("files %q path %q limit %d:\n index %v %d\n sql   %v %d %v", ws, path, limit, got, gt, want, wt, err)
					}
				}
				if got, gt := x.Symbols(ws, path, limit); true {
					want, wt, err := r.SearchSymbols(ctx, head, ws, path, limit)
					if err != nil || gt != wt || !reflect.DeepEqual(got, want) {
						t.Errorf("symbols %q path %q limit %d:\n index %v %d\n sql   %v %d %v", ws, path, limit, got, gt, want, wt, err)
					}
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
	if small, err := r.BuildSearchIndex(ctx, head, 100, nil); err != nil || !small.TooBig {
		t.Errorf("an index over its limit: %v too big %v", err, small != nil && small.TooBig)
	}
}

// TestSearchIndexKeptAcrossOtherRepositoryWrites: a write to another repository changes the
// lake's files and the state, not this repository's rows, so its search index stays ready (no
// rebuild), and the cache holds one search index per repository (#482).
func TestSearchIndexKeptAcrossOtherRepositoryWrites(t *testing.T) {
	t.Parallel()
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
	if err := os.MkdirAll(filepath.Join(w2, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w2, "docs", "conn.md"), []byte("# other\n"), 0o600); err != nil {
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
	t.Parallel()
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
			return searchIndexKey(r.Row.RepoID, head, s), r.Snapshot
		}
		return "", ""
	}
	// A commit on another branch makes a new snapshot; the head's index stays.
	first, snapshot := stamp()
	gittest.Git(t, w, "branch", "aside")
	gittest.Git(t, w, "checkout", "-q", "aside")
	gittest.Commit(t, w, "aside.go", "package aside\n", "aside")
	gittest.Git(t, w, "checkout", "-q", "-")
	crawlInto(t, f.s, w, true)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	before, now := stamp()
	if before != first || now == snapshot {
		t.Fatalf("a commit on another branch: key %q then %q, snapshot %s then %s; want the key kept and a new snapshot", first, before, snapshot, now)
	}
	l := laketest.OpenWrite(t, f.s)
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
	t.Parallel()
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
	build := func(n int) func(context.Context, bool) (any, error) {
		return func(context.Context, bool) (any, error) { return make([]byte, n), nil }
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

// TestIndexesThatDoNotFitAreNotBuiltInALoop: two indexes of 600 bytes in 1000 bytes of
// search_memory used to push each other out for ever, one build per request (#1225). The
// index the cache let go is built once more without evicting the other one, and when it does
// not fit it is marked too_big, so ten rounds of both repositories build three times, not
// twenty.
func TestIndexesThatDoNotFitAreNotBuiltInALoop(t *testing.T) {
	t.Parallel()
	srv, err := New(parsedLake(t, searchFixture(t)), "test", zerolog.New(&testwait.Buffer{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.codeIndexes, srv.codeIndexBytes = newWholeLRU(codeIndexEntries, 1000), 1000
	ctx := t.Context()
	if err := srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st, release, err := srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	builds := 0
	get := func(repo string) {
		t.Helper()
		key, slot := "codeindex\x00"+repo+"\x00c1", "codeindex\x00"+repo
		_, err := srv.index(ctx, st, key, slot, repo, true, func(_ context.Context, rebuild bool) (any, error) {
			builds++
			if !srv.indexReserver(repo, "codeindex", rebuild)(600) {
				return &codeIndex{tooBig: true}, nil // what a build that does not fit stores
			}
			return make([]byte, 600), nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for range 10 {
		get("a")
		get("b")
	}
	if builds != 3 {
		t.Fatalf("%d builds in ten rounds, want 3 (a, b, a again)", builds)
	}
	if _, ok := srv.codeIndexes.get("codeindex\x00b\x00c1"); !ok {
		t.Fatal("the newest built index was evicted to rebuild the other")
	}
}

// A ranged file read that names a commit and no repository reads the text from the one
// repository holding the commit, as the entry already did (repoAt); one that names neither
// reads the one repository whose head has the path (repoOf).
func TestGetFileRangeRepoFromCommit(t *testing.T) {
	t.Parallel()
	w := searchFixture(t)
	f := serveParsed(t, w)
	f.srv.warming.Store(false)
	ctx := t.Context()
	head := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	w2 := gittest.Init(t)
	if err := os.WriteFile(filepath.Join(w2, "other.go"), []byte("package other\n\nfunc Other() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(w2, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w2, "docs", "conn.md"), []byte("# other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w2, "reconnect.go"), []byte("package other\n\nfunc Reconnect() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// More Close methods than the search keeps for one repository, and Pipe.Close after them.
	var closers strings.Builder
	closers.WriteString("package other\n")
	for i := range 60 {
		fmt.Fprintf(&closers, "\ntype A%02d struct{}\n\nfunc (A%02d) Close() {}\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(w2, "closers.go"), []byte(closers.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w2, "zpipe.go"), []byte("package other\n\ntype Pipe struct{}\n\nfunc (Pipe) Close() {}\n"), 0o600); err != nil {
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
	// Without a commit (or with HEAD) the one repository whose head has the path answers.
	var walked *sourcev1.GetFileResponse
	for _, c := range []string{"", "HEAD"} {
		out, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: c, Path: "net/openConn.go", StartLine: 1, EndLine: 4})
		if err != nil {
			t.Fatalf("commit %q, no repository: %v", c, err)
		}
		walked = out
		if !strings.HasPrefix(out.GetText(), "package net") || out.GetTotalLines() != 10 {
			t.Fatalf("commit %q: text %q, %d lines", c, out.GetText(), out.GetTotalLines())
		}
	}
	if out, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Path: "other.go", StartLine: 1}); err != nil || !strings.HasPrefix(out.GetText(), "package other") {
		t.Fatalf("other.go, no repository: %v", err)
	}
	// A path in both repositories names them; a path in neither asks for the repository.
	_, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Path: "docs/conn.md", StartLine: 1})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "2 repositories") {
		t.Fatalf("a path in two repositories: %v, want invalid_argument naming both", err)
	}
	if _, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Path: "net/missing.go", StartLine: 1}); status.Code(err) != codes.NotFound {
		t.Fatalf("a path in no repository: %v, want not_found", err)
	}
	// The history of a path and a built-in with a path arg find their repository as the file
	// read does: 8 of the history bench's 12 refused calls named a path and no repository.
	hist, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Path: "net/openConn.go"})
	if err != nil || len(hist.GetCommits()) != 1 {
		t.Fatalf("history of net/openConn.go, no repository: %v, %v", hist, err)
	}
	if _, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Path: "docs/conn.md"}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "2 repositories") {
		t.Fatalf("history of a path in two repositories: %v, want invalid_argument naming both", err)
	}
	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: f.srv.FunctionResolve(), RepoOf: f.srv.FunctionRepoOf(), Builtins: f.srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(ctx) })
	ran := map[string]string{}
	for _, c := range []struct{ path, commit string }{{"net/openConn.go", ""}, {"net/openConn.go", head}, {"other.go", ""}} {
		out, err := fns.Call(ctx, &functionv1.CallRequest{Name: "co_changes", CommitOid: c.commit, Args: map[string]string{"path": c.path}})
		if err != nil || out.GetRun().GetRepository() == "" {
			t.Fatalf("co_changes on %s at %q, no repository: %v, %v", c.path, c.commit, out, err)
		}
		if r, ok := ran[c.path]; ok && r != out.GetRun().GetRepository() {
			t.Fatalf("co_changes on %s read %s, then %s", c.path, r, out.GetRun().GetRepository())
		}
		ran[c.path] = out.GetRun().GetRepository()
	}
	if ran["net/openConn.go"] == ran["other.go"] {
		t.Fatalf("net/openConn.go and other.go both read %s", ran["other.go"])
	}
	if _, err := fns.Call(ctx, &functionv1.CallRequest{Name: "co_changes", Args: map[string]string{"path": "docs/conn.md"}}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "2 repositories") {
		t.Fatalf("co_changes on a path in two repositories: %v, want invalid_argument naming both", err)
	}
	if _, err := fns.Call(ctx, &functionv1.CallRequest{Name: "co_changes", Args: map[string]string{"path": "net/missing.go"}}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "needs a repository") {
		t.Fatalf("co_changes on a path in no repository: %v, want the repository asked for", err)
	}
	// A built-in with a symbol name and no path finds the one repository that defines it, as
	// one with a path does: the history bench's explain_symbol calls named only the symbol.
	for _, c := range []struct{ name, want string }{
		{"OpenConn", ran["net/openConn.go"]}, {"Conn.Close", ran["net/openConn.go"]},
		{"net.OpenConn", ran["net/openConn.go"]}, {"Other", ran["other.go"]},
		{"Pipe.Close", ran["other.go"]},
	} {
		out, err := fns.Call(ctx, &functionv1.CallRequest{Name: "explain_symbol", Args: map[string]string{"name": c.name}})
		if err != nil || out.GetRun().GetRepository() != c.want {
			t.Fatalf("explain_symbol %s, no repository: %v, %v; want %s", c.name, out.GetRun().GetRepository(), err, c.want)
		}
	}
	if _, err := fns.Call(ctx, &functionv1.CallRequest{Name: "explain_symbol", Args: map[string]string{"name": "Reconnect"}}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "defined in 2 repositories") {
		t.Fatalf("explain_symbol of a name in two repositories: %v, want invalid_argument naming both", err)
	}
	for _, name := range []string{"Missing", "net.Other"} {
		if _, err := fns.Call(ctx, &functionv1.CallRequest{Name: "explain_symbol", Args: map[string]string{"name": name}}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "needs a repository") {
			t.Fatalf("explain_symbol of %s, defined nowhere: %v, want the repository asked for", name, err)
		}
	}
	// The outline of a folder finds its repository as a file read does.
	if out, err := f.srv.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Path: "net"}); err != nil || out.GetFiles() == 0 {
		t.Fatalf("summary of the folder net, no repository: %v, %v", out, err)
	}
	if _, err := f.srv.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Path: "docs"}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "2 repositories") {
		t.Fatalf("summary of a folder in two repositories: %v, want invalid_argument naming both", err)
	}
	// ResolveHeads answers every repository's head and tree as Head does one at a time, so
	// Head after it runs no query (#644).
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	batched := make([]*query.Repo, 0, len(st.live))
	for _, row := range st.live {
		r, err := st.engine.Repo(row)
		if err != nil {
			t.Fatal(err)
		}
		batched = append(batched, r)
	}
	if len(batched) != 2 {
		t.Fatalf("%d repositories, want 2", len(batched))
	}
	if err := st.engine.ResolveHeads(ctx, batched); err != nil {
		t.Fatal(err)
	}
	rec := perf.NewRecorder()
	rctx := perf.WithRecorder(ctx, rec)
	for i, row := range st.live {
		one, err := st.engine.Repo(row)
		if err != nil {
			t.Fatal(err)
		}
		for _, to := range []string{"commit", "tree"} {
			want, err := one.Head(ctx, to)
			if err != nil {
				t.Fatal(err)
			}
			got, err := batched[i].Head(rctx, to)
			if err != nil || got != want {
				t.Fatalf("%s head to %s: %s, %v; Head alone says %s", row.DisplayName, to, got, err, want)
			}
		}
		wb, _ := one.DefaultBranch(ctx)
		if gb, err := batched[i].DefaultBranch(rctx); err != nil || gb != wb {
			t.Fatalf("%s branch: %q, %v; want %q", row.DisplayName, gb, err, wb)
		}
	}
	for _, r := range rec.Records() {
		if strings.HasPrefix(r.Name, "head.") {
			t.Fatalf("Head ran %s after ResolveHeads", r.Name)
		}
	}

	// IndexHeads keeps each head's files: the holders of a path and the entry of a file at
	// the head come from them with no walk of the tree, and answer as the walk does (#644).
	live := make([]*query.Repo, 0, len(st.repos))
	for _, r := range st.repos {
		live = append(live, r)
	}
	if err := st.engine.IndexHeads(ctx, live); err != nil {
		release()
		t.Fatal(err)
	}
	irec := perf.NewRecorder()
	ictx := perf.WithRecorder(ctx, irec)
	for path, want := range map[string]int{"net": 1, "docs": 2, "docs/conn.md": 2, "net/nope": 0, "other.go/x": 0} {
		ids, err := f.srv.holdersOfPath(ictx, st, path)
		if err != nil || len(ids) != want {
			release()
			t.Fatalf("holders of %s from the head files: %v, %v; want %d", path, ids, err, want)
		}
	}
	indexed, err := f.srv.GetFile(ictx, &sourcev1.GetFileRequest{Path: "net/openConn.go", StartLine: 1, EndLine: 4})
	if err != nil {
		release()
		t.Fatal(err)
	}
	if !proto.Equal(indexed, walked) {
		release()
		t.Fatalf("read from the head files:\n%v\nwant, as the walk read it:\n%v", indexed, walked)
	}
	release()
	for _, r := range irec.Records() {
		if r.Name == "holders.part" || r.Name == "file.lookup" || r.Name == "entries.tree" {
			t.Fatalf("a read at an indexed head ran %s", r.Name)
		}
	}

	// A new manifest whose crawl moved no head keeps the heads and the holders of a path.
	if _, err := f.srv.holdersOfPath(ctx, st, "other.go"); err != nil {
		t.Fatal(err)
	}
	for _, r := range st.repos {
		if _, err := r.Head(ctx, "commit"); err != nil {
			t.Fatal(err)
		}
	}
	crawlParsed(t, f.s, w2)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st2, release2, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release2()
	if st2 == st {
		t.Fatal("the crawl published no new manifest")
	}
	if st2.snaps != st.snaps {
		t.Fatalf("snapshots %q, want %q: a crawl that found nothing new moved a snapshot", st2.snaps, st.snaps)
	}
	rec2 := perf.NewRecorder()
	rctx2 := perf.WithRecorder(ctx, rec2)
	for _, r := range st2.repos {
		if _, err := r.Head(rctx2, "commit"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.srv.holdersOfPath(rctx2, st2, "other.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.GetFile(rctx2, &sourcev1.GetFileRequest{Path: "net/openConn.go", StartLine: 1, EndLine: 4}); err != nil {
		t.Fatal(err)
	}
	for _, r := range rec2.Records() {
		if strings.HasPrefix(r.Name, "head.") || strings.HasPrefix(r.Name, "holders.") || r.Name == "file.lookup" {
			t.Fatalf("the new manifest ran %s again", r.Name)
		}
	}
}

// TestSearchRanksRustExportedAcrossFiles: a symbol search ranks by the same exported rule as
// exported_api (issue 622). Two items named probe are plain pub in their files; the one in
// a_hidden.rs sits behind a private mod x; and sorts first by path, so ranking by the parser
// flag alone puts it first. The SQL and the in-memory index must both put z_api.rs first.
func TestSearchRanksRustExportedAcrossFiles(t *testing.T) {
	t.Parallel()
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
	hits, _, err := r.SearchSymbols(t.Context(), head, []string{"probe"}, "", 10)
	if err != nil || len(hits) != 2 || hits[0].Path != "c/src/z_api.rs" {
		t.Errorf("SearchSymbols probe = %v, %v; want c/src/z_api.rs first", hits, err)
	}
	x, err := r.BuildSearchIndex(t.Context(), head, 0, nil)
	if err != nil || x.TooBig {
		t.Fatalf("build: %v", err)
	}
	if got, _ := x.Symbols([]string{"probe"}, "", 10); len(got) != 2 || got[0].Path != "c/src/z_api.rs" {
		t.Errorf("index probe = %v; want c/src/z_api.rs first", got)
	}
}

// TestWarmRustFillsTheHeadTree: after the head warm-up (ResolveHeads, IndexHeads, WarmRust) the
// first exported condition on the head derives nothing, as the lazy path would on a repository
// that was not warmed; both answer the same condition.
func TestWarmRustFillsTheHeadTree(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	for path, src := range map[string]string{
		"c/src/lib.rs":    "mod hidden;\npub mod api;\n",
		"c/src/hidden.rs": "pub fn leak() {}\n",
		"c/src/api.rs":    "pub fn open() {}\n",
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
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	cond := func(warm bool) (string, bool) {
		var repos []*query.Repo
		for _, row := range st.live {
			r, err := st.engine.Repo(row)
			if err != nil {
				t.Fatal(err)
			}
			repos = append(repos, r)
		}
		ctx := t.Context()
		if err := st.engine.ResolveHeads(ctx, repos); err != nil {
			t.Fatal(err)
		}
		if err := st.engine.IndexHeads(ctx, repos); err != nil {
			t.Fatal(err)
		}
		if warm {
			if err := st.engine.WarmRust(ctx, repos); err != nil {
				t.Fatal(err)
			}
		}
		rec := perf.NewRecorder()
		c, err := repos[0].ExportedSQLUnder(perf.WithRecorder(ctx, rec), head, "s", "c/src/hidden.rs", "c")
		if err != nil {
			t.Fatal(err)
		}
		derived := false
		for _, r := range rec.Records() {
			derived = derived || r.Name == "rust.derive"
		}
		return c, derived
	}
	warmed, derivedWarm := cond(true)
	lazy, derivedLazy := cond(false)
	if derivedWarm || !derivedLazy {
		t.Errorf("derive after warm-up = %v (want false), lazy = %v (want true)", derivedWarm, derivedLazy)
	}
	if warmed != lazy || !strings.Contains(warmed, "hidden.rs") {
		t.Errorf("conditions differ or miss the hidden file:\nwarm: %s\nlazy: %s", warmed, lazy)
	}
}

func TestSearchAgreesWithExportedAPIOnAnImplMember(t *testing.T) {
	t.Parallel()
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
		// cross-file derive: a private mod x; hides a_priv.rs, whose pub fn dup is not exported,
		// while z_open.rs is a plain pub mod; z_hid.rs is hidden too, but a pub use brings rx back.
		"e/src/lib.rs":    "mod a_priv;\nmod z_hid;\npub use z_hid::rx;\npub mod z_open;\n",
		"e/src/a_priv.rs": "pub fn dup() {}\npub fn rx() {}\n",
		"e/src/z_hid.rs":  "pub fn rx() {}\n",
		"e/src/z_open.rs": "pub fn dup() {}\n",
	} {
		gittest.Commit(t, w, path, src, path)
	}
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)
	rows, err := runTool(t, f, "exported_api", map[string]string{"path": "e", "limit": "100"})
	if err != nil {
		t.Fatal(err)
	}
	if has(rows, map[string]string{"path": "e/src/a_priv.rs", "name": "dup"}) || !has(rows, map[string]string{"path": "e/src/z_open.rs", "name": "dup"}) ||
		has(rows, map[string]string{"path": "e/src/a_priv.rs", "name": "rx"}) || !has(rows, map[string]string{"path": "e/src/z_hid.rs", "name": "rx"}) {
		t.Errorf("exported_api e: want z_open dup and z_hid rx only in\n%v", rows)
	}
	rows, err = runTool(t, f, "exported_api", map[string]string{"path": "c", "limit": "100"})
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
	hits, _, err := r.SearchSymbols(t.Context(), head, []string{"memb"}, "", 10)
	if err != nil || len(hits) != 2 || hits[0].Path != "c/src/d.rs" {
		t.Errorf("SearchSymbols memb = %v, %v; want c/src/d.rs first", hits, err)
	}
	x, err := r.BuildSearchIndex(t.Context(), head, 0, nil)
	if err != nil || x.TooBig {
		t.Fatalf("build: %v", err)
	}
	if got, _ := x.Symbols([]string{"memb"}, "", 10); len(got) != 2 || got[0].Path != "c/src/d.rs" {
		t.Errorf("index memb = %v; want c/src/d.rs first", got)
	}
	// cross-file: the exported item ranks first although its path sorts later.
	for _, c := range []struct{ word, want string }{{"dup", "e/src/z_open.rs"}, {"rx", "e/src/z_hid.rs"}} {
		hits, _, err := r.SearchSymbols(t.Context(), head, []string{c.word}, "", 10)
		if err != nil || len(hits) != 2 || hits[0].Path != c.want {
			t.Errorf("SearchSymbols %s = %v, %v; want %s first", c.word, hits, err, c.want)
		}
		if got, _ := x.Symbols([]string{c.word}, "", 10); len(got) != 2 || got[0].Path != c.want {
			t.Errorf("index %s = %v; want %s first", c.word, got, c.want)
		}
	}
}

// A build evicts only as its real size needs room: indexes that fit together with it stay,
// and one that does not fit evicts the oldest first, then is too_big when even that is not
// enough. Before, a build evicted down to search_memory less its 75% worst case before it had
// read anything, so 3 x 200 MB held in 1 GiB lost two for a build that had not started.
func TestIndexReserverEvictsOnlyAsTheBuildGrows(t *testing.T) {
	t.Parallel()
	const mb = 1 << 20
	srv, err := New(parsedLake(t, searchFixture(t)), "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.codeIndexes = newWholeLRU(codeIndexEntries, 1024*mb)
	srv.codeIndexBytes, srv.codeIndexLimit = 1024*mb, 768*mb
	keys := []string{codeIndexKey("r1", "c"), codeIndexKey("r2", "c"), codeIndexKey("r3", "c")}
	fill := func() {
		for _, k := range keys {
			srv.codeIndexes.add(k, sized(200*mb))
		}
	}
	held := func() (n int) {
		for _, k := range keys {
			if _, ok := srv.codeIndexes.c.Peek(k); ok {
				n++
			}
		}
		return n
	}
	fill()
	if got := srv.indexLimit("r4", "codeindex"); got != 768*mb || held() != 3 {
		t.Fatalf("limit = %d, held = %d: a build that has read nothing evicted", got, held())
	}
	reserve := srv.indexReserver("r4", "codeindex", false)
	if !reserve(100*mb) || held() != 3 {
		t.Fatalf("a 100 MB build evicted: held = %d", held())
	}
	// 500 MB needs 600+500 > 1024: the oldest goes, then it fits.
	if !reserve(500*mb) || held() != 2 {
		t.Fatalf("a 500 MB build: held = %d, want 2", held())
	}
	if _, ok := srv.codeIndexes.c.Peek(keys[0]); ok {
		t.Fatal("the oldest index was not the one evicted")
	}
	// More than all of search_memory does not fit with everything gone.
	if reserve(1025*mb) || held() != 0 {
		t.Fatalf("a build over search_memory was accepted or left %d held", held())
	}
	// The other kind's index of the same repository takes its share off the limit.
	fill()
	srv.codeIndexes.add(codeIndexKey("r4", "c"), sized(300*mb))
	if got := srv.indexLimit("r4", "searchindex"); got > 724*mb || got < 700*mb {
		t.Fatalf("search limit = %d, want about 724 MB", got)
	}
}

// sized is a cached value that weighs n bytes without allocating them.
type sized int64

func (s sized) cacheSize() int64 { return int64(s) }

// Index builds and security warms run one at a time. Before, a search that started a build
// and the warm's own build ran on top of each other.
func TestIndexBuildsRunOneAtATime(t *testing.T) {
	t.Parallel()
	srv, err := New(parsedLake(t, searchFixture(t)), "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ctx := t.Context()
	if err := srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st, release, err := srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var running, peak atomic.Int32
	build := func(context.Context, bool) (any, error) {
		n := running.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(50 * time.Millisecond)
		running.Add(-1)
		return make([]byte, 10), nil
	}
	var wg sync.WaitGroup
	for _, k := range []string{"a", "b", "c"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := srv.index(ctx, st, k+"1", k, k, true, build); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if peak.Load() != 1 {
		t.Fatalf("%d builds ran at once, want 1", peak.Load())
	}
}

// TestSearchIndexUnderTinySpillCapSurfacesTheError: an index build whose engine hits its
// spill cap (lake.limits.spill_max, #1345) is an error the caller gets (the DuckDB error naming max_temp_directory_size
// ), never a nil index that reads as "none yet" or a silently degraded search; the
// same build under a roomy cap succeeds (#1410).
func TestSearchIndexUnderTinySpillCapSurfacesTheError(t *testing.T) {
	w := gittest.Init(t)
	for i := range 300 {
		var b strings.Builder
		fmt.Fprintf(&b, "package p%d\n\n", i)
		for j := range 40 {
			fmt.Fprintf(&b, "// Handler%d_%d serves request number %d of package %d.\nfunc Handler%d_%d(a, b, c int) int { return a + b + c }\n\n", i, j, j, i, i, j)
		}
		if err := os.WriteFile(filepath.Join(w, fmt.Sprintf("f%d.go", i)), []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, w, "add", "-A")
	gittest.Git(t, w, "commit", "-q", "-m", "many symbols")
	gittest.Git(t, w, "tag", "v1")
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	var last *Server
	build := func(memory, spill string) (*query.SearchIndex, error) {
		s := parsedLake(t, w)
		s.Limits.QueryMemory = memory
		s.Limits.SpillMax = spill
		// No Start: the warm-ups (graph, chain, head_reach, rust, security, search index)
		// would otherwise share the 4MB engine with the build and exhaust it before the
		// spill cap is reached (#1444). acquire opens the lake on demand.
		srv, err := New(s, "test", zerolog.Nop())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = srv.Close() })
		last = srv
		st, release, err := srv.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		var r *query.Repo
		for _, r = range st.repos {
		}
		return srv.searchIndex(t.Context(), st, r, head, true)
	}
	// With a 1KB cap DuckDB cannot make room for a block, and says so in one of two ways that
	// depend on timing, not on the memory limit (4MB, 8MB and 16MB all show both under a
	// loaded host, #1514): "failed to offload data block ... max_temp_directory_size" (the
	// cap) or "could not allocate block" (nothing was evictable yet, an Out of Memory
	// error). Either way the caller gets an error and never an index, and the record names
	// it as one of the two outcomes; "other" or no record is the bug (the lower-case
	// "out of memory error" of the engine's SQLError was once recorded as "other").
	x, err := build("4MB", "1KB")
	if x != nil || err == nil {
		t.Fatalf("under a 1KB spill cap: index %v, err %v, want an error and no index", x != nil, err)
	}
	// The failure is on the record GetInfo and /healthz?verbose report: the outcome, a
	// count, and no error text (#1418).
	record := func() *basev1.BuildHealth {
		for _, b := range last.BuildLog().Builds() {
			if b.GetKind() == "search_index" {
				return b
			}
		}
		return nil
	}
	b := record()
	if b == nil || b.GetFailuresSinceStart() < 1 || b.GetConsecutiveFailures() != b.GetFailuresSinceStart() || b.GetName() != "repo" {
		t.Fatalf("build record after a failure under a 1KB cap (err %v): %v", err, b)
	}
	switch b.GetLastOutcome() {
	case buildhealth.OutcomeSpillCap:
		if !buildhealth.IsSpillCap(err) && !strings.Contains(err.Error(), "search index of repo failed") {
			t.Errorf("spill cap outcome with an unrelated error: %v", err)
		}
		if total, hour := last.BuildLog().SpillCapHits(); total < 1 || hour != total { // no warm-ups run (no Start): at least one, all in the last hour
			t.Errorf("spill cap hits = %d, %d, want at least 1, all in the last hour", total, hour)
		}
	case buildhealth.OutcomeMemory:
		if !buildhealth.IsOutOfMemory(err) && !strings.Contains(err.Error(), "search index of repo failed") {
			t.Errorf("memory outcome with an unrelated error: %v", err)
		}
	default:
		t.Fatalf("outcome %q after a failure under a 1KB cap (err %v), want spill_cap or memory", b.GetLastOutcome(), err)
	}
	if x, err := build("", ""); err != nil || x == nil {
		t.Fatalf("under the default cap: index %v, err %v", x != nil, err)
	}
	if b := record(); b == nil || b.GetLastOutcome() != "ok" || b.GetFailuresSinceStart() != 0 {
		t.Errorf("build record after a success: %v", b)
	}
}

// A failed entry clears when the index is later served from the cache: no build runs, so
// the record learns of the recovery from the served index.
func TestSearchIndexServedFromCacheClearsAFailure(t *testing.T) {
	w := gittest.Init(t)
	if err := os.WriteFile(filepath.Join(w, "a.go"), []byte("package a\n\nfunc Handler() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "-A")
	gittest.Git(t, w, "commit", "-q", "-m", "one")
	gittest.Git(t, w, "tag", "v1")
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	f := serveSettings(t, w, parsedLake(t, w))
	f.srv.warming.Store(false)
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var r *query.Repo
	for _, r = range st.repos {
	}
	if x, err := f.srv.searchIndex(t.Context(), st, r, head, true); err != nil || x == nil {
		t.Fatalf("first build: %v %v", x != nil, err)
	}
	f.srv.builds.Record("search_index", r.Row.DisplayName, errors.New("max_temp_directory_size"))
	f.srv.builds.Record("search_index", r.Row.DisplayName, errors.New("max_temp_directory_size"))
	state := func() *basev1.BuildHealth {
		for _, b := range f.srv.BuildLog().Builds() {
			if b.GetKind() == "search_index" {
				return b
			}
		}
		return nil
	}
	if b := state(); b == nil || b.GetConsecutiveFailures() != 2 {
		t.Fatalf("setup: %v", b)
	}
	if x, err := f.srv.searchIndex(t.Context(), st, r, head, true); err != nil || x == nil {
		t.Fatalf("cached: %v %v", x != nil, err)
	}
	if b := state(); b.GetConsecutiveFailures() != 0 || b.GetLastOutcome() != "ok" {
		t.Errorf("after a cached success: %v", b)
	}
}

// The record is per repository, so a cache hit for an older commit must not clear a failure
// of the head build; a successful head build or a cache hit at the head does.
func TestCacheHitForAnOlderCommitKeepsTheHeadFailure(t *testing.T) {
	w := gittest.Init(t)
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(w, "a.go"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "add", "-A")
		gittest.Git(t, w, "commit", "-q", "-m", body)
	}
	write("package a\n\nfunc One() int { return 1 }\n")
	old := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	write("package a\n\nfunc Two() int { return 2 }\n")
	gittest.Git(t, w, "tag", "v1")
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	f := serveSettings(t, w, parsedLake(t, w))
	f.srv.warming.Store(false)
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var r *query.Repo
	for _, r = range st.repos {
	}
	consecutive := func() int32 {
		for _, b := range f.srv.BuildLog().Builds() {
			if b.GetKind() == "search_index" {
				return b.GetConsecutiveFailures()
			}
		}
		return -1
	}
	fail := func() {
		f.srv.builds.Record("search_index", r.Row.DisplayName, errors.New("max_temp_directory_size"))
		f.srv.builds.Record("search_index", r.Row.DisplayName, errors.New("max_temp_directory_size"))
	}
	if x, err := f.srv.searchIndex(t.Context(), st, r, old, true); err != nil || x == nil { // cached under the old commit
		t.Fatalf("old build: %v %v", x != nil, err)
	}
	fail()
	if x, err := f.srv.searchIndex(t.Context(), st, r, old, true); err != nil || x == nil || consecutive() != 2 {
		t.Fatalf("a cache hit for an older commit: index %v, err %v, consecutive failures %d, want 2 (still failed)", x != nil, err, consecutive())
	}
	if x, err := f.srv.searchIndex(t.Context(), st, r, head, true); err != nil || x == nil || consecutive() != 0 {
		t.Fatalf("a successful head build: index %v, err %v, consecutive failures %d, want 0", x != nil, err, consecutive())
	}
	fail()
	// A caller still holding an older state (the lake has moved on): its hit at the same commit
	// says nothing of the current state's build, so the failure stays.
	f.srv.mu.Lock()
	current := f.srv.cur
	f.srv.cur = &state{}
	f.srv.mu.Unlock()
	x, err := f.srv.searchIndex(t.Context(), st, r, head, true)
	f.srv.mu.Lock()
	f.srv.cur = current
	f.srv.mu.Unlock()
	if err != nil || x == nil || consecutive() != 2 {
		t.Fatalf("a cache hit from an older state: index %v, err %v, consecutive failures %d, want 2", x != nil, err, consecutive())
	}
	if x, err := f.srv.searchIndex(t.Context(), st, r, head, true); err != nil || x == nil || consecutive() != 0 {
		t.Fatalf("a head-key cache hit: index %v, err %v, consecutive failures %d, want 0", x != nil, err, consecutive())
	}
}
