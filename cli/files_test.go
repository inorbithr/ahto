package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/0x19/ahto/src/git/gittest"
)

// historyFixture is a repository with a subdirectory, a delete, a symlink, an executable,
// a mode change, a type change, a merge of a branch, a gitlink with its .gitmodules and
// names with a space and a non-ASCII letter.
func historyFixture(t *testing.T) string {
	t.Helper()
	w := gittest.Init(t)
	first := gittest.Commit(t, w, "a.txt", "one\n", "one")
	gittest.Commit(t, w, "sub/b.go", "package b\n", "two")
	gittest.Commit(t, w, "docs/README.md", "# docs\n", "three")
	gittest.Commit(t, w, "vendor/x/y.go", "package x\n", "vendor")
	gittest.Git(t, w, "checkout", "-q", "-b", "dev")
	gittest.Commit(t, w, "dev.txt", "dev\n", "dev one")
	gittest.Commit(t, w, "a.txt", "one\ndev\n", "dev two")
	gittest.Git(t, w, "checkout", "-q", "main")
	gittest.Commit(t, w, "sub/b.go", "package b\n\nfunc B() {}\n", "four")
	gittest.Git(t, w, "rm", "-q", "docs/README.md")
	gittest.Git(t, w, "commit", "-q", "-m", "five")
	if err := os.Symlink("sub/b.go", filepath.Join(w, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // an executable fixture file
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "--", "link", "run.sh")
	gittest.Git(t, w, "commit", "-q", "-m", "six")
	gittest.Git(t, w, "tag", "-a", "-m", "release one", "v1")
	gittest.Git(t, w, "merge", "-q", "--no-ff", "-m", "merge dev", "dev")
	gittest.Git(t, w, "update-index", "--chmod=-x", "run.sh")
	gittest.Git(t, w, "commit", "-q", "-m", "seven")
	if err := os.WriteFile(filepath.Join(w, ".gitmodules"), []byte("[submodule \"ext\"]\n\tpath = ext\n\turl = https://example.com/ext.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", ".gitmodules")
	gittest.Git(t, w, "update-index", "--add", "--cacheinfo", "160000,"+first+",ext")
	gittest.Git(t, w, "commit", "-q", "-m", "submodule")
	gittest.Commit(t, w, "dir with space/ü.txt", "x\n", "names")
	gittest.Git(t, w, "rm", "-q", "link")
	gittest.Commit(t, w, "link", "a file now\n", "type change")
	return w
}

// lsTree is `git ls-tree -r` of rev, limited to paths, as "mode oid path" lines.
func lsTree(t *testing.T, w, rev string, paths ...string) []string {
	t.Helper()
	out := gittest.Git(t, w, append([]string{"-c", "core.quotePath=false", "ls-tree", "-r", "--format=%(objectmode) %(objectname) %(path)", rev, "--"}, paths...)...)
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// ahto files --at equals git ls-tree -r for refs, tags, commit and tree ids and path
// prefixes; ahto history equals git log --no-renames --first-parent for every path and
// directory the repository ever had.
func TestFilesHistoryMatchGit(t *testing.T) {
	ahto, lakeDir, w := lakeCLI(t)
	files := func(args ...string) []string { t.Helper(); return filesOf(t, ahto, args...) }
	revs := map[string]string{"": "HEAD", "HEAD": "HEAD", "main": "main", "refs/heads/dev": "dev", "v1": "v1", "refs/tags/v1": "v1"}
	two := gittest.Git(t, w, "rev-parse", "HEAD~5")
	revs[two] = two
	tree := gittest.Git(t, w, "rev-parse", "dev^{tree}")
	revs[tree] = tree
	tag := gittest.Git(t, w, "rev-parse", "v1")
	revs[tag] = tag
	for at, rev := range revs {
		if got, want := files("--at", at), lsTree(t, w, rev); !slices.Equal(got, want) {
			t.Errorf("files --at %q\n%q\nls-tree -r %s\n%q", at, got, rev, want)
		}
	}
	for _, p := range []string{"sub", "sub/", "sub/b.go", "dir with space", "su", "nope"} {
		if got, want := files(p), lsTree(t, w, "HEAD", p); !slices.Equal(got, want) {
			t.Errorf("files %q\n%q\nls-tree -r HEAD -- %q\n%q", p, got, p, want)
		}
	}
	if out := ahto("files", "sub"); !strings.Contains(out, "PATH") || !strings.Contains(out, "sub/b.go") || !strings.Contains(out, " Go") {
		t.Errorf("files table:\n%s", out)
	}

	paths := strings.Split(gittest.Git(t, w, "-c", "core.quotePath=false", "log", "--all", "--no-renames", "--name-only", "--format="), "\n")
	paths = append(paths, "sub", "docs", "vendor/x", "dir with space", "nope", "sub/")
	slices.Sort(paths)
	for _, p := range slices.Compact(paths) {
		if p == "" {
			continue
		}
		if got, want := historyOf(t, ahto, p), gitLog(t, w, "HEAD", p); !slices.Equal(got, want) {
			t.Errorf("history %q\n%q\ngit log\n%q", p, got, want)
		}
	}
	if out := ahto("history", "a.txt"); !strings.Contains(out, "COMMIT") || !strings.Contains(out, "merge dev") || !strings.Contains(out, "2026-01-02T03:04:05Z") {
		t.Errorf("history table:\n%s", out)
	}

	for _, bad := range [][]string{{"history"}, {"history", "/"}, {"files", "a", "b"}, {"files", "--at", "nope"},
		{"files", "--at", strings.Repeat("f", 40)}, {"files", "--repo", "nope"}, {"history", "--at", tree, "a.txt"}} {
		if _, err := runCLI(t, "", append([]string{"--lake", lakeDir}, bad...)...); err == nil {
			t.Errorf("ahto %q succeeded", bad)
		}
	}

	// history --at starts the first-parent walk at a ref or a commit id, as git log <rev>.
	for at, p := range map[string]string{"HEAD": "a.txt", "v1": "a.txt", "dev": "a.txt", "refs/heads/dev": "dev.txt", two: "sub"} {
		if got, want := historyOf(t, ahto, "--at", at, p), gitLog(t, w, at, p); !slices.Equal(got, want) {
			t.Errorf("history --at %s %s\n%q\ngit log\n%q", at, p, got, want)
		}
	}

	// A lake of one commit that no crawled ref points at (study 0005, 2026-11-23): the
	// snapshot records the default branch, but its commit was never crawled, so files and
	// history fall back to the one crawled tip, and naming the branch fails clearly.
	only := gittest.Git(t, w, "rev-parse", "HEAD~3")
	lakeDir = filepath.Join(t.TempDir(), "commit-lake")
	ahto = ahtoOn(t, lakeDir)
	ahto("crawl", "--commit", only, "--baseline", "none", w)
	for _, at := range []string{"", "HEAD", only} {
		if got, want := files("--at", at), lsTree(t, w, only); !slices.Equal(got, want) {
			t.Errorf("commit lake: files --at %q\n%q\nls-tree -r %s\n%q", at, got, only, want)
		}
	}
	for _, p := range []string{"a.txt", "sub", "dev.txt"} {
		if got, want := historyOf(t, ahto, p), gitLog(t, w, only, p); !slices.Equal(got, want) {
			t.Errorf("commit lake: history %s\n%q\ngit log\n%q", p, got, want)
		}
	}
	for _, bad := range [][]string{{"files", "--at", "main"}, {"history", "--at", "main", "a.txt"}} {
		if out, err := runCLI(t, "", append([]string{"--lake", lakeDir}, bad...)...); err == nil || !strings.Contains(err.Error(), "was not crawled") {
			t.Errorf("commit lake: ahto %q = %v\n%s", bad, err, out)
		}
	}
}

// Every first-parent commit of github.com/golang/example and 20 of its paths, crawled
// from the remote (RFC 0004 Phase 2 acceptance; 76 commits on 2026-11-23).
func TestFilesHistoryMatchGitNetwork(t *testing.T) {
	gittest.Network(t)
	const url = "https://github.com/golang/example"
	w := filepath.Join(t.TempDir(), "example")
	gittest.Git(t, "", "clone", "-q", url, w)
	ahto := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	ahto("crawl", url)
	commits := strings.Split(gittest.Git(t, w, "rev-list", "--first-parent", "HEAD"), "\n")
	if len(commits) < 76 {
		t.Fatalf("%d first-parent commits, want at least 76", len(commits))
	}
	for _, c := range commits {
		if got, want := filesOf(t, ahto, "--at", c), lsTree(t, w, c); !slices.Equal(got, want) {
			t.Errorf("files --at %s: %d files, ls-tree -r: %d", c, len(got), len(want))
		}
	}
	paths := strings.Split(gittest.Git(t, w, "-c", "core.quotePath=false", "log", "--no-renames", "--name-only", "--format=", "HEAD"), "\n")
	slices.Sort(paths)
	paths = slices.DeleteFunc(slices.Compact(paths), func(p string) bool { return p == "" })
	if len(paths) < 17 {
		t.Fatalf("%d paths, want at least 17", len(paths))
	}
	// 17 files spread over the sorted paths and 3 directories.
	check := []string{"hello", "gotypes", "slog-handler-guide"}
	for i := range 17 {
		check = append(check, paths[i*len(paths)/17])
	}
	for _, p := range check {
		if got, want := historyOf(t, ahto, p), gitLog(t, w, "HEAD", p); !slices.Equal(got, want) || len(want) == 0 {
			t.Errorf("history %q\n%q\ngit log\n%q", p, got, want)
		}
	}
	t.Logf("%d commits; history of %d of %d paths", len(commits), len(check), len(paths))
}

// filesOf is ahto files as "mode oid path" lines.
func filesOf(t *testing.T, ahto func(args ...string) string, args ...string) []string {
	t.Helper()
	var docs []fileDoc
	if err := json.Unmarshal([]byte(ahto(append([]string{"files", "-o", "json"}, args...)...)), &docs); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range docs {
		out = append(out, d.Mode+" "+d.OID+" "+deref(d.Path))
	}
	return out
}

// historyOf is the commit ids ahto history prints.
func historyOf(t *testing.T, ahto func(args ...string) string, args ...string) []string {
	t.Helper()
	var docs []historyDoc
	if err := json.Unmarshal([]byte(ahto(append([]string{"history", "-o", "json"}, args...)...)), &docs); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range docs {
		got = append(got, d.Commit)
	}
	return got
}

// gitLog is `git log --no-renames --first-parent --format=%H rev -- path`.
func gitLog(t *testing.T, w, rev, path string) []string {
	t.Helper()
	if out := gittest.Git(t, w, "log", "--no-renames", "--first-parent", "--format=%H", rev, "--", path); out != "" {
		return strings.Split(out, "\n")
	}
	return nil
}
