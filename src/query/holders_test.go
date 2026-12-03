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
	"github.com/inorbithr/ahto/src/lake"
)

// HoldersOfPath resolves the heads side by side and walks the path in one query. Its answer
// is the repositories whose head Lookup finds the path in, for a file, a directory, a path
// below a file, a missing path, a deep path and two repositories with the same head tree.
func TestHoldersOfPathMatchesLookup(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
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
	for _, path := range []string{"a.txt", "d/b.txt", "d", "deep/x/y/z.txt", "deep/x", "c.txt", "e.txt", "d/b.txt/x", "d/missing", "nope", "/d/", "deep/x/y/z.txt/"} {
		got, err := e.HoldersOfPath(t.Context(), repos, path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		var want []string
		for _, r := range repos {
			head, err := r.Head(t.Context(), "commit")
			if err != nil {
				t.Fatal(err)
			}
			_, err = r.Lookup(t.Context(), git.OID(head), strings.Trim(path, "/"))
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
		t.Logf("%s: %d holders", path, len(got))
	}
}
