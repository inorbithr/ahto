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
	w := historyFixture(t)
	lakeDir := filepath.Join(t.TempDir(), "lake")
	ahto := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, "", append([]string{"--lake", lakeDir}, args...)...)
		if err != nil {
			t.Fatalf("ahto %s: %v", strings.Join(args, " "), err)
		}
		return out
	}
	ahto("crawl", "--all-branches", "--tag", "*", w)

	files := func(args ...string) []string {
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
	revs := map[string]string{"": "HEAD", "main": "main", "refs/heads/dev": "dev", "v1": "v1", "refs/tags/v1": "v1"}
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
		var docs []historyDoc
		if err := json.Unmarshal([]byte(ahto("history", "-o", "json", p)), &docs); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range docs {
			got = append(got, d.Commit)
		}
		var want []string
		if out := gittest.Git(t, w, "log", "--no-renames", "--first-parent", "--format=%H", "--", p); out != "" {
			want = strings.Split(out, "\n")
		}
		if !slices.Equal(got, want) {
			t.Errorf("history %q\n%q\ngit log\n%q", p, got, want)
		}
	}
	if out := ahto("history", "a.txt"); !strings.Contains(out, "COMMIT") || !strings.Contains(out, "merge dev") || !strings.Contains(out, "2026-01-02T03:04:05Z") {
		t.Errorf("history table:\n%s", out)
	}

	for _, bad := range [][]string{{"history"}, {"history", "/"}, {"files", "a", "b"}, {"files", "--at", "nope"},
		{"files", "--at", strings.Repeat("f", 40)}, {"files", "--repo", "nope"}} {
		if _, err := runCLI(t, "", append([]string{"--lake", lakeDir}, bad...)...); err == nil {
			t.Errorf("ahto %q succeeded", bad)
		}
	}
}
