package source

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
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
