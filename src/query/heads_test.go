package query

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// head_commits lists what git log lists at the default branch, where commits_of also has
// a crawled side branch's commits, on an open and on a locked engine; a call with a
// subquery for the repository fills every repository, and NULL lists them all with
// their repo_id.
func TestHeadCommits(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "b.txt", "two\n", "two")
	gittest.Git(t, src, "switch", "-c", "side")
	gittest.Commit(t, src, "c.txt", "three\n", "three")
	gittest.Commit(t, src, "d.txt", "four\n", "four")
	gittest.Git(t, src, "switch", "-")
	gittest.Commit(t, src, "e.txt", "five\n", "five")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{AllBranches: true}})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Fields(gittest.Git(t, src, "log", "--format=%H", "HEAD"))
	for _, locked := range []bool{false, true} {
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		if locked {
			if err := e.LockDown(t.Context()); err != nil {
				t.Fatal(err)
			}
			// A warm-up fills head_reach for every repository before the first query.
			if err := e.WarmHeads(t.Context()); err != nil {
				t.Fatal(err)
			}
			for id := range e.m.Repos {
				if !e.headFilled[id] {
					t.Errorf("WarmHeads left %s unfilled", id)
				}
			}
		}
		count := func(sql string) any {
			res, _, err := e.Select(t.Context(), sql, 1)
			if err != nil {
				t.Fatalf("locked %v: %s: %v", locked, sql, err)
			}
			return res.Rows[0][0]
		}
		if n := count(fmt.Sprintf("SELECT count(*) FROM commits_of('%s')", res.RepoID)); n != int64(5) {
			t.Errorf("locked %v: commits_of has %v commits, want 5", locked, n)
		}
		got := count(fmt.Sprintf("SELECT string_agg(commit_oid, ' ' ORDER BY commit_oid) FROM head_commits('%s')", res.RepoID))
		if g, _ := got.(string); len(strings.Fields(g)) != len(want) || !sameSet(strings.Fields(g), want) {
			t.Errorf("locked %v: head_commits = %v, git log = %v", locked, got, want)
		}
		// Twice, and through a subquery: head_reach is filled once per repository.
		if n := count("SELECT count(*) FROM HEAD_COMMITS((SELECT repo_id FROM repositories))"); n != int64(len(want)) {
			t.Errorf("locked %v: head_commits by subquery has %v commits, want %d", locked, n, len(want))
		}
		// By name, as agents write it: the display name and its last part list the same
		// commits as the id.
		name, _ := count(fmt.Sprintf("SELECT display_name FROM repositories WHERE repo_id = '%s'", res.RepoID)).(string)
		for _, arg := range []string{name, name[strings.LastIndex(name, "/")+1:]} {
			if n := count(fmt.Sprintf("SELECT count(*) FROM head_commits('%s')", arg)); n != int64(len(want)) {
				t.Errorf("locked %v: head_commits(%q) has %v commits, want %d", locked, arg, n, len(want))
			}
		}
		// The id comes back by name too, and NULL is every repository's commits once, after
		// calls by name filled the same repository again.
		if id := count(fmt.Sprintf("SELECT min(repo_id) FROM head_commits('%s')", name)); id != res.RepoID {
			t.Errorf("locked %v: head_commits(%q) repo_id = %v, want %s", locked, name, id, res.RepoID)
		}
		if n := count("SELECT count(*) FROM head_commits(NULL) WHERE repo_id = '" + res.RepoID + "'"); n != int64(len(want)) {
			t.Errorf("locked %v: head_commits(NULL) has %v commits of the repository, want %d", locked, n, len(want))
		}
		if n := count("SELECT count(*) FROM head_commits('no-such-repo')"); n != int64(0) {
			t.Errorf("locked %v: head_commits of an unknown repository has %v rows", locked, n)
		}
		if locked {
			if s := fmt.Sprint(count(fmt.Sprintf("SELECT min(author_email) FROM head_commits('%s')", res.RepoID))); strings.Contains(s, "@") {
				t.Errorf("head_commits gives an address back: %s", s)
			}
		}
		_ = e.Close()
	}
}

func sameSet(a, b []string) bool {
	m := map[string]int{}
	for _, s := range a {
		m[s]++
	}
	for _, s := range b {
		m[s]--
	}
	for _, n := range m {
		if n != 0 {
			return false
		}
	}
	return true
}

func TestHeadCommitsArgs(t *testing.T) {
	for q, want := range map[string]string{
		"SELECT * FROM head_commits('a') JOIN HEAD_COMMITS ( 'b' ) USING (commit_oid)": "[a b]",
		"SELECT * FROM head_commits(repo_id)":                                          "[]",
		"SELECT * FROM head_commits('a'), head_commits((SELECT 'b'))":                  "[]",
		"SELECT repo_id FROM head_commits(NULL)":                                       "[]",
	} {
		got := headCommitsArgs(q)
		if fmt.Sprint(got) != want || (want == "[]") != (got == nil) {
			t.Errorf("headCommitsArgs(%q) = %#v, want %s", q, got, want)
		}
	}
}
