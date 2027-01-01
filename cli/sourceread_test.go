package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// ahto cat prints a file as git show does, at the head and at a tag, and only the lines of
// a range or a match.
func TestCatPrintsAFile(t *testing.T) {
	duckdbtest.NeedArrow(t)
	ahto, _, w := lakeCLI(t)
	for _, c := range []struct {
		args []string
		rev  string
		path string
	}{
		{nil, "HEAD", "sub/b.go"},
		{[]string{"--at", "v1"}, "v1", "a.txt"},
		{[]string{"--at", "dev"}, "dev", "a.txt"},
	} {
		if got, want := ahto(append([]string{"cat", c.path}, c.args...)...), gittest.Git(t, w, "show", c.rev+":"+c.path); strings.TrimRight(got, "\n") != strings.TrimRight(want, "\n") {
			t.Errorf("cat %v %s = %q, want %q", c.args, c.path, got, want)
		}
	}
	if got := ahto("cat", "--at", "dev", "a.txt", "--start-line", "2"); strings.TrimSpace(got) != "dev" {
		t.Errorf("cat --start-line 2 = %q", got)
	}
	if got := ahto("cat", "--at", "dev", "a.txt", "--match", "^de"); strings.TrimSpace(got) != "2:dev" {
		t.Errorf("cat --match = %q", got)
	}
	if _, err := runCLI(t, "", "--lake", t.TempDir(), "cat"); err == nil {
		t.Error("cat with no path was accepted")
	}
}

// ahto show prints the commit and the diff git makes against the first parent, whole and
// under a path, and its files and counts as source_get_commit gives them.
func TestShowPrintsACommitAndItsDiff(t *testing.T) {
	duckdbtest.NeedArrow(t)
	ahto, _, w := lakeCLI(t)
	diff := func(rev string, path ...string) string {
		args := []string{"diff-tree", "-p", "-r", "--no-commit-id", "--no-renames", rev + "^", rev}
		if len(path) > 0 {
			args = append(args, "--", path[0])
		}
		return gittest.Git(t, w, args...)
	}
	out := ahto("show", "main")
	if want := diff("main"); !strings.Contains(out, strings.TrimRight(want, "\n")) {
		t.Errorf("show main has no diff of git:\n%s\nwant\n%s", out, want)
	}
	if !strings.Contains(out, "commit "+gittest.Git(t, w, "rev-parse", "main")) || !strings.Contains(out, "type change") {
		t.Errorf("show main has no header and message:\n%s", out)
	}
	// A commit that changes two files, cut to one path.
	rev := gittest.Git(t, w, "rev-parse", "main~1")
	one := ahto("show", rev, "--path", "link")
	if want := diff(rev, "link"); !strings.Contains(one, strings.TrimRight(want, "\n")) {
		t.Errorf("show --path link:\n%s\nwant\n%s", one, want)
	}
	if strings.Contains(one, "run.sh") && strings.Contains(one, "diff --git a/run.sh") {
		t.Errorf("show --path link has run.sh's diff:\n%s", one)
	}
	if nd := ahto("show", "main", "--no-diff"); strings.Contains(nd, "diff --git") || !strings.Contains(nd, "link") {
		t.Errorf("show --no-diff:\n%s", nd)
	}
	if cut := ahto("show", "main", "--max-bytes", "10"); !strings.Contains(cut, "the diff is cut") {
		t.Errorf("show --max-bytes 10 does not say it cut:\n%s", cut)
	}
	// The same rows an API caller gets from the commit_diff function.
	if got := ahto("function", "call", "commit_diff", "--at", "main", "-o", "csv"); !strings.Contains(got, "commit,patch,truncated") {
		t.Errorf("function call commit_diff:\n%s", got)
	}
}

// ahto search finds fix commits by their message, and files, symbols and code, as
// source_search does.
func TestSearchFindsCommitsAndCode(t *testing.T) {
	duckdbtest.NeedArrow(t)
	ahto, _, _ := lakeCLI(t)
	if out := ahto("search", "--kind", "commit", "type", "change"); !strings.Contains(out, "type change") || strings.Contains(out, "submodule") {
		t.Errorf("search --kind commit type change:\n%s", out)
	}
	if out := ahto("search", "--kind", "file,symbol", "b"); !strings.Contains(out, "sub/b.go") || !strings.Contains(out, "function B") {
		t.Errorf("search --kind file,symbol b:\n%s", out)
	}
	if out := ahto("search", "--kind", "code", "-o", "json", "package"); !strings.Contains(out, "sub/b.go") {
		t.Errorf("search --kind code json:\n%s", out)
	}
	if _, err := runCLI(t, "", "--lake", t.TempDir(), "search", "--kind", "nope", "x"); err == nil {
		t.Error("search --kind nope was accepted")
	}
}

// A repository that cannot be read leaves the search of all of them partial: the text
// answer names it, and a whole answer says nothing.
func TestSearchTextSaysPartial(t *testing.T) {
	duckdbtest.NeedArrow(t)
	ahto, lakeDir, _ := lakeCLI(t)
	other := historyFixture(t)
	ahto("crawl", other)
	search := []string{"--lake", lakeDir, "search", "--kind", "code", "ü"} // outside ASCII: git grep answers, from the mirror
	if _, errOut, err := runCLI2(t, "", search...); err != nil || errOut != "" {
		t.Fatalf("whole search: stderr %q, %v", errOut, err)
	}
	if err := os.RemoveAll(filepath.Join(lakeDir, "git")); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runCLI2(t, "", search...)
	if want := "note: the search of code did not get through: "; err != nil || !strings.HasPrefix(errOut, want) || strings.Count(errOut, "\n") != 1 {
		t.Errorf("partial search: stderr %q, %v", errOut, err)
	}
	// A long list is the first three and a count.
	long := []*sourcev1.SearchGroup{{Kind: sourcev1.SearchKind_SEARCH_KIND_CODE, Partial: true, PartialRepos: []string{"a", "b", "c", "d", "e"}}}
	if got, want := partialNote(long), "note: the search of code did not get through: a, b, c and 2 more"; got != want {
		t.Errorf("long list: %q, want %q", got, want)
	}
}

// repo list names the identity key next to the name: the name of `crawl` and of the
// repositories table's identity_key, which --repo accepts as it does the name.
func TestRepoListShowsTheIdentityKey(t *testing.T) {
	ahto, _, w := lakeCLI(t)
	out := ahto("repo", "list")
	if !strings.Contains(out, "IDENTITY") || !strings.Contains(out, "file:"+w) && !strings.Contains(out, w) {
		t.Errorf("repo list has no identity key:\n%s", out)
	}
}
