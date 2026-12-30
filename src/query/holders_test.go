package query

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// HoldersOfPath resolves the heads side by side and walks the path in one query. Its answer
// is the repositories whose head Lookup finds the path in, for a file, a directory, a path
// below a file, a missing path, a deep path and two repositories with the same head tree.
// A repository without a head (here one whose snapshot holds no ref and no crawled tip) is left out with no
// error, as the sequential walk left it out.
func TestHoldersOfPathMatchesLookup(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	var rows []lake.RepositoryRow
	add := func(files map[string]string, msg string) {
		src := gittest.Init(t)
		for _, name := range slices.Sorted(func(yield func(string) bool) {
			for k := range files {
				if !yield(k) {
					return
				}
			}
		}) {
			gittest.Commit(t, src, name, files[name], msg)
		}
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	}
	add(map[string]string{"a.txt": "a\n", "d/b.txt": "b\n", "deep/x/y/z.txt": "z\n"}, "first")
	add(map[string]string{"d/b.txt": "b\n", "e.txt": "e\n"}, "second")
	add(map[string]string{"c.txt": "c\n", "deep/x/y/z.txt": "z\n"}, "third")
	// The fourth repository has the second one's files, so the same head tree.
	add(map[string]string{"d/b.txt": "b\n", "e.txt": "e\n"}, "fourth")
	if _, err := Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	var repos []*Repo
	for _, row := range rows {
		r, err := e.Repo(row)
		if err != nil {
			t.Fatal(err)
		}
		repos = append(repos, r)
	}
	if repos[1].Row.RepoID == repos[3].Row.RepoID {
		t.Fatal("the fixtures must be two repositories")
	}
	// A repository whose snapshot holds no ref and no crawled tip: Head fails.
	ghost := &Repo{e: e, Row: lake.RepositoryRow{RepoID: "no-such-repo", DisplayName: "ghost"}, Snapshot: "no-such-snapshot",
		heads: lrucache.New[git.OID](2), named: lrucache.New[git.OID](2), trees: lrucache.New[string](lookEntries), hasFiles: lrucache.New[bool](lookEntries)}
	if _, err := ghost.Head(t.Context(), "commit"); err == nil {
		t.Fatal("the repository without a snapshot must fail to resolve a head")
	}
	repos = append(repos, ghost)
	// The same paths twice: walked, then from the head file index (#644), which must agree.
	for pass := range 2 {
		if pass == 1 {
			if err := e.IndexHeads(t.Context(), repos); err != nil {
				t.Fatal(err)
			}
			for _, r := range repos[:4] {
				if r.hf.Load() == nil {
					t.Fatalf("%s: no head file index", r.Row.DisplayName)
				}
			}
		}
		checkHolders(t, e, repos)
	}
	// One that cannot be read may have the path too, so it is an error, not a repository without it.
	shut, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	unread, err := shut.Repo(rows[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := shut.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := e.HoldersOfPath(t.Context(), append(repos[1:4:4], unread), "deep/x/y/z.txt"); err == nil {
		t.Errorf("with a repository that cannot be read: %v and no error", got)
	}
}

func checkHolders(t *testing.T, e *Engine, repos []*Repo) {
	t.Helper()
	for _, path := range []string{"a.txt", "d/b.txt", "d", "deep/x/y/z.txt", "deep/x", "c.txt", "e.txt", "d/b.txt/x", "d/missing", "nope", "/d/", "deep/x/y/z.txt/"} {
		got, err := e.HoldersOfPath(t.Context(), repos, path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		var want []string
		for _, r := range repos {
			head, err := r.Head(t.Context(), "commit")
			if err != nil {
				continue
			}
			_, err = r.Lookup(t.Context(), head, strings.Trim(path, "/"))
			if errors.Is(err, ErrNotInLake) {
				continue
			}
			if err != nil {
				t.Fatalf("%s: Lookup: %v", path, err)
			}
			want = append(want, r.Row.RepoID)
		}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: HoldersOfPath = %v, Lookup says %v", path, got, want)
		}
		if strings.HasPrefix(strings.Trim(path, "/"), "e.txt") && len(got) != 2 {
			t.Fatalf("%s: two repositories share the head tree, got %v", path, got)
		}
	}
}
