package query

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// commits_of head form lists what git log lists at the default branch, where commits_of also has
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
	l := laketest.OpenWrite(t, s)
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
		// The one-argument form and the rev form walk no repository's head: on a lake of
		// many repositories that walk cost a second.
		if !locked {
			_ = count(fmt.Sprintf("SELECT count(*) FROM commits_of('%s', 'HEAD')", res.RepoID))
			if len(e.headFilled) != 0 {
				t.Errorf("commits_of without 'head' filled the head of %v", e.headFilled)
			}
		}
		// The one-argument form takes a name too, with the same resolution as the head form.
		dn, _ := count(fmt.Sprintf("SELECT display_name FROM repositories WHERE repo_id = '%s'", res.RepoID)).(string)
		if n := count(fmt.Sprintf("SELECT count(*) FROM commits_of('%s')", dn)); n != int64(5) {
			t.Errorf("locked %v: commits_of(%q) has %v commits, want 5", locked, dn, n)
		}
		got := count(fmt.Sprintf("SELECT string_agg(commit_oid, ' ' ORDER BY commit_oid) FROM commits_of('%s', 'head')", res.RepoID))
		if g, _ := got.(string); len(strings.Fields(g)) != len(want) || !sameSet(strings.Fields(g), want) {
			t.Errorf("locked %v: commits_of head form = %v, git log = %v", locked, got, want)
		}
		// Twice, and through a subquery: head_reach is filled once per repository.
		if n := count("SELECT count(*) FROM COMMITS_OF((SELECT repo_id FROM repositories), 'head')"); n != int64(len(want)) {
			t.Errorf("locked %v: commits_of head form by subquery has %v commits, want %d", locked, n, len(want))
		}
		// By name, as agents write it: the display name and its last part list the same
		// commits as the id.
		name, _ := count(fmt.Sprintf("SELECT display_name FROM repositories WHERE repo_id = '%s'", res.RepoID)).(string)
		for _, arg := range []string{name, name[strings.LastIndex(name, "/")+1:]} {
			if n := count(fmt.Sprintf("SELECT count(*) FROM commits_of('%s', 'head')", arg)); n != int64(len(want)) {
				t.Errorf("locked %v: commits_of(%q, head) has %v commits, want %d", locked, arg, n, len(want))
			}
		}
		// The id comes back by name too, and NULL is every repository's commits once, after
		// calls by name filled the same repository again.
		if id := count(fmt.Sprintf("SELECT min(repo_id) FROM commits_of('%s', 'head')", name)); id != res.RepoID {
			t.Errorf("locked %v: commits_of(%q, head) repo_id = %v, want %s", locked, name, id, res.RepoID)
		}
		if n := count("SELECT count(*) FROM commits_of(NULL, 'head') WHERE repo_id = '" + res.RepoID + "'"); n != int64(len(want)) {
			t.Errorf("locked %v: commits_of(NULL, 'head') has %v commits of the repository, want %d", locked, n, len(want))
		}
		// A commit id, a branch or HEAD in place of 'head' lists what git log <rev> lists.
		side := strings.Fields(gittest.Git(t, src, "log", "--format=%H", "side"))
		for _, c := range []struct {
			repo, rev string
			want      int
		}{{res.RepoID, side[0], len(side)}, {name, "side", len(side)}, {res.RepoID, "HEAD", len(want)}, {res.RepoID, want[1], len(want) - 1}} {
			if n := count(fmt.Sprintf("SELECT count(DISTINCT commit_oid) FROM commits_of('%s', '%s')", c.repo, c.rev)); n != int64(c.want) {
				t.Errorf("locked %v: commits_of(%q, %q) has %v commits, want %d", locked, c.repo, c.rev, n, c.want)
			}
		}
		if _, _, err := e.Select(t.Context(), fmt.Sprintf("SELECT count(*) FROM commits_of('%s', 'no-such-ref')", res.RepoID), 1); err == nil {
			t.Errorf("locked %v: commits_of with an unknown ref answered", locked)
		}
		unknownRepo(t, e, "no-such-repo")
		if locked {
			if s := fmt.Sprint(count(fmt.Sprintf("SELECT min(author_email) FROM commits_of('%s', 'head')", res.RepoID))); strings.Contains(s, "@") {
				t.Errorf("commits_of head form gives an address back: %s", s)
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

func TestRepoArgs(t *testing.T) {
	for _, c := range []struct {
		q            string
		heads, names string
		revs         string
		every        bool
	}{
		{q: "SELECT * FROM commits_of('a', 'head') JOIN COMMITS_OF ( 'b' , 'HEAD' ) USING (commit_oid)", heads: "[a]", names: "[]", revs: "[{b HEAD}]"},
		{q: "SELECT * FROM commits_of('a'), commits_of('b')", heads: "[]", names: "[a b]"},
		{q: "SELECT * FROM commits_of(repo_id, 'head')", heads: "[]", names: "[]", every: true},
		{q: "SELECT * FROM commits_of('a', 'head'), commits_of((SELECT 'b'), 'head')", heads: "[a]", names: "[]", every: true},
		{q: "SELECT repo_id FROM commits_of(NULL, 'head')", heads: "[]", names: "[]", every: true},
		// A quote that is not followed by the end of the arguments is not the literal.
		{q: "SELECT * FROM commits_of('a' || x, 'head')", heads: "[]", names: "[]", every: true},
		{q: "SELECT * FROM commits_of('a'||'b', 'head')", heads: "[]", names: "[]", every: true},
		{q: "SELECT * FROM commits_of('a'||'b')", heads: "[]", names: "[]"},
		{q: "SELECT * FROM commits_of('a', 'v1.2'), commits_of('b', 'c58fec1c')", heads: "[]", names: "[]", revs: "[{a v1.2} {b c58fec1c}]"},
		// A quote in a name, and a name or a branch that is named like a macro.
		{q: "SELECT * FROM commits_of('o''b', 'head'), commits_of('o''b'), commits_of('a', 'it''s')", heads: "[o'b]", names: "[o'b]", revs: "[{a it's}]"},
		{q: "SELECT 'commits_of(''z'', ''head'')' FROM commits_of('x/head_files', 'files_at')", heads: "[]", names: "[]", revs: "[{x/head_files files_at}]"},
	} {
		heads, names, revs, every := repoArgs(unquoted(c.q))
		if c.revs == "" {
			c.revs = "[]"
		}
		if fmt.Sprint(heads) != c.heads || fmt.Sprint(names) != c.names || fmt.Sprint(revs) != c.revs || every != c.every {
			t.Errorf("repoArgs(%q) = %v %v %v %v, want %s %s %s %v", c.q, heads, names, revs, every, c.heads, c.names, c.revs, c.every)
		}
	}
}

// Two repositories with one name: commits_of by that name is an invalid argument, in both
// forms, and not an empty answer; the id of either still works.
func TestCommitsOfAmbiguousName(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	var ids []string
	for range 2 {
		src := gittest.Init(t)
		gittest.Commit(t, src, "a.txt", "one\n", "one")
		gittest.Git(t, src, "tag", "v1")
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.RepoID)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	for _, q := range []string{
		"SELECT count(*) FROM commits_of('repo')",
		"SELECT count(*) FROM commits_of('repo', 'head')",
		"SELECT count(*) FROM head_files('repo')",
		"SELECT head_tree('repo')",
	} {
		if _, _, err := e.Select(t.Context(), q, 1); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: error = %v, want ErrInvalid", q, err)
		} else if ae := new(crawl.AmbiguousError); !errors.As(err, ae) || len(ae.Candidates) != 2 {
			// The typed error reaches the caller with the candidates, matched by type (issue 1023).
			t.Errorf("%s: error = %v, want crawl.AmbiguousError with two candidates", q, err)
		}
	}
	res, _, err := e.Select(t.Context(), fmt.Sprintf("SELECT count(*) FROM commits_of('%s', 'head')", ids[0]), 1)
	if err != nil || res.Rows[0][0] != int64(1) {
		t.Errorf("commits_of by id = %v, %v, want 1", res, err)
	}
}

// head_files and head_tree take a repository by name as commits_of does, on an open and on a
// locked engine. A removed repository's name answers as a name the lake never had.
func TestHeadFilesByName(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	var ids []string
	for _, file := range []string{"kept.txt", "gone.txt"} {
		src := filepath.Join(t.TempDir(), strings.TrimSuffix(file, ".txt"))
		gittest.Git(t, t.TempDir(), "init", "-q", "-b", "main", src)
		gittest.Commit(t, src, file, file+"\n", file)
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.RepoID)
	}
	if _, err := crawl.Remove(t.Context(), l, "gone"); err != nil {
		t.Fatal(err)
	}
	for _, locked := range []bool{false, true} {
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		if locked {
			if err := e.LockDown(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		answer := func(q string) string {
			t.Helper()
			res, _, err := e.Select(t.Context(), q, 10)
			if err != nil {
				return "error: " + err.Error()
			}
			return fmt.Sprint(res.Rows)
		}
		// Of a column too it is planned as hash joins. A form that takes the name inside the repo_id
		// filter loses them, and then costs repositories times crawls (study 0154).
		res, err := e.SQL(t.Context(), "EXPLAIN SELECT head_tree(repo_id) FROM repositories")
		if err != nil {
			t.Fatal(err)
		}
		plan := fmt.Sprint(res.Rows)
		if !strings.Contains(plan, "Hash Join") {
			t.Fatalf("locked %v: no hash join in the plan, or DuckDB names it anew:\n%s", locked, plan)
		}
		for _, op := range []string{"Cross Product", "Nested Loop", "Blockwise"} {
			if strings.Contains(plan, op) {
				t.Errorf("locked %v: the plan of head_tree(column) has a %s:\n%s", locked, op, plan)
			}
		}
		if got := answer("SELECT path FROM head_files('kept')"); got != "[[kept.txt]]" {
			t.Errorf("locked %v: head_files by name = %s", locked, got)
		}
		byID := answer("SELECT head_tree('" + ids[0] + "')")
		if got := answer("SELECT head_tree('kept')"); got != byID || got == "[[<nil>]]" {
			t.Errorf("locked %v: head_tree by name = %s, by id %s", locked, got, byID)
		}
		for _, q := range []string{
			"SELECT path FROM head_files('%s')",
			"SELECT head_tree('%s')",
			"SELECT count(*) FROM commits_of('%s')",
		} {
			unknown := answer(fmt.Sprintf(q, "never"))
			for _, arg := range []string{"gone", ids[1]} {
				// The name the caller wrote is the one difference.
				if got := strings.ReplaceAll(answer(fmt.Sprintf(q, arg)), arg, "never"); got != unknown || !strings.Contains(got, "no repository") {
					t.Errorf("locked %v: %s of a removed repository (%s) = %s, unknown = %s", locked, q, arg, got, unknown)
				}
			}
		}
		_ = e.Close()
	}
}

// Two statements that fill head_reach and repo_arg at once fill each repository once: the
// engine's mutex covers the append and the filled maps (run with -race).
func TestHeadReachConcurrent(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "b.txt", "two\n", "two")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if err := e.makeMacros(t.Context()); err != nil {
		t.Fatal(err)
	}
	// A string that reads like calls loads nothing.
	if err := e.withMacros(t.Context(), `SELECT 'commits_of(NULL, ''head''), commits_of(''x''), head_files(y), head_tree(''z'')'`); err != nil {
		t.Fatal(err)
	}
	if len(e.headFilled) > 0 || len(e.headWalked) > 0 || len(e.argFilled) > 0 {
		t.Errorf("a string loaded history of %v, files of %v, names %v", e.headFilled, e.headWalked, e.argFilled)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.headReach(t.Context(), []string{res.RepoID}); err != nil {
				t.Error(err)
			}
			if err := e.fillArgs(t.Context(), "SELECT * FROM commits_of('"+res.RepoID+"', 'head')"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	r, _, err := e.Select(t.Context(), "SELECT count(*) FROM head_reach", 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(2); r.Rows[0][0] != want {
		t.Errorf("head_reach has %v rows, want %d (one fill)", r.Rows[0][0], want)
	}
}

// A call is found however SQL lets it be written: a missed one answers no rows and no error.
// The repository is crawled and not derived, so head_files has to walk its head.
func TestCallSpellings(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	w := laketest.TempLake(t)
	in, err := crawl.ResolveInputs(w.Settings(), []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	l := laketest.ReopenRead(t, w)
	ne, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := ne.Select(t.Context(), "SELECT display_name FROM repositories", 1)
	_ = ne.Close()
	if err != nil {
		t.Fatal(err)
	}
	name, _ := n.Rows[0][0].(string)
	for _, c := range []struct{ fn, id, rest string }{
		{"head_files", res.RepoID, ""},
		{"head_files", name, ""},
		{"commits_of", res.RepoID, ", 'head'"},
		{"commits_of", res.RepoID, ", 'main'"},
		{"commits_of", name, ", 'head'"},
		{"commits_of", name, ""},
	} {
		lit := "'" + c.id + "'" + c.rest
		qs := []string{
			c.fn + "(" + lit + ")",
			strings.ToUpper(c.fn) + " ( " + lit + " )",
			`"` + c.fn + `"(` + lit + ")",
			c.fn + " /* a ' b */ (" + lit + ")",
			c.fn + " -- c\n(" + lit + ")",
			c.fn + "(/* c */ '" + c.id + "' /* d */" + c.rest + " -- e\n)",
		}
		if c.id == res.RepoID && c.rest != ", 'main'" { // these fall back to every repository, by id
			qs = append(qs, c.fn+"(E'"+c.id+"'"+c.rest+")", c.fn+"($$"+c.id+"$$"+c.rest+")", c.fn+" /* /* nested */ */ ("+lit+")")
		}
		for _, q := range qs {
			// An engine of its own: a call before would have filled the table.
			e, err := Open(t.Context(), l)
			if err != nil {
				t.Fatal(err)
			}
			r, _, err := e.Select(t.Context(), "SELECT count(*) FROM "+q, 1)
			_ = e.Close()
			if err != nil {
				t.Errorf("%q: %v", q, err)
			} else if r.Rows[0][0] != int64(1) {
				t.Errorf("%q answers %v rows, want 1", q, r.Rows[0][0])
			}
		}
	}
}

// unknownRepo checks that every function that takes a repository refuses name with one text.
func unknownRepo(t *testing.T, e *Engine, name string) {
	t.Helper()
	want := fmt.Sprintf("no repository %q in the lake", name)
	for _, q := range []string{
		"SELECT count(*) FROM commits_of('%s')",
		"SELECT count(*) FROM commits_of('%s', 'head')",
		"SELECT count(*) FROM commits_of('%s', 'main')",
		"SELECT count(*) FROM head_files('%s')",
		"SELECT head_tree('%s')",
	} {
		for range 2 { // the second time nothing is remembered as an empty answer
			if _, _, err := e.Select(t.Context(), fmt.Sprintf(q, name), 1); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
				t.Errorf(q+": error = %v, want %q", name, err, want)
			}
		}
	}
}

// A removed repository is refused as one that never was, by its name and by its id, and does
// not stop the calls that ask for every repository.
func TestRemovedRepositoryIsUnknown(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := crawl.Remove(t.Context(), l, res.RepoID)
	if err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	unknownRepo(t, e, res.RepoID)
	unknownRepo(t, e, r.DisplayName)
	for _, q := range []string{
		"SELECT count(*) FROM commits_of(NULL, 'head')",
		"SELECT count(*) FROM repositories r, head_files(r.repo_id)",
	} {
		if got, _, err := e.Select(t.Context(), q, 1); err != nil || got.Rows[0][0] != int64(0) {
			t.Errorf("%s = %v, %v, want 0", q, got, err)
		}
	}
	if err := e.WarmHeads(t.Context()); err != nil {
		t.Errorf("WarmHeads: %v", err)
	}
}
