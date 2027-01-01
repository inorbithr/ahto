package source

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/internal/racetest"
)

// historyFixture is a repository whose history git log walks past the first parent: a
// side branch merged with --no-ff, a branch never merged, an exact text added, moved,
// respaced and removed. Commit times are one day apart from base; author times all stay
// at the fixture's fixed date, so a window over author times would find nothing.
func historyFixture(t *testing.T, base time.Time) string {
	t.Helper()
	w := gittest.Init(t)
	day := 0
	git := func(args ...string) {
		t.Helper()
		at := base.AddDate(0, 0, day).Format(time.RFC3339)
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // a test fixture
		cmd.Dir = w
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.TempDir(), "LC_ALL=C",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=ana", "GIT_AUTHOR_EMAIL=ana@example.com", "GIT_AUTHOR_DATE=2026-01-02T03:04:05Z",
			"GIT_COMMITTER_NAME=ana", "GIT_COMMITTER_EMAIL=ana@example.com", "GIT_COMMITTER_DATE=" + at}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	commit := func(msg string, files map[string]string) {
		t.Helper()
		for p, content := range files {
			if err := os.WriteFile(filepath.Join(w, p), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		git("add", "-A")
		git("commit", "-q", "-m", msg)
		day++
	}
	commit("add a", map[string]string{"a.go": "package a\n", "b.go": "package b\n"})
	commit("touch a and c", map[string]string{"a.go": "package a\n// one\n", "c.go": "package c\n"})
	git("branch", "other")
	git("checkout", "-q", "-b", "side")
	commit("add the needle on a side branch", map[string]string{"a.go": "package a\n// one\nx := needle()\n", "d.go": "package d\n"})
	git("checkout", "-q", "main")
	commit("touch b", map[string]string{"b.go": "package b\n// two\n"})
	git("merge", "-q", "--no-ff", "-m", "merge side", "side")
	day++
	commit("move the needle", map[string]string{"a.go": "package a\nx := needle()\n// one\n"})
	commit("respace the needle", map[string]string{"a.go": "package a\nx :=  needle()\n// one\n", "c.go": "package c\n// three\n"})
	commit("drop the needle", map[string]string{"a.go": "package a\n// one\n", "e.go": "package e\n"})
	git("checkout", "-q", "other")
	commit("a needle never merged", map[string]string{"a.go": "needle needle\n", "f.go": "package f\n"})
	git("checkout", "-q", "main")
	git("tag", "v1")
	return w
}

// TestHistoryBuiltins checks co_changes, introduced_by and hot_files with a window against
// git log on the same repository, with the read models derived and not: every commit
// reachable from the head counts, a merge and a branch never merged do not.
func TestHistoryBuiltins(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	w := historyFixture(t, base)
	lines := func(args ...string) []string {
		return strings.Fields(gittest.Git(t, w, args...))
	}
	for _, derive := range []bool{false, true} {
		t.Run(fmt.Sprintf("derive=%v", derive), func(t *testing.T) {
			f := serveLake(t, w, derive)
			if !duckdb.ArrowBuilt {
				return // a built-in runs over Arrow
			}
			run := func(name string, args map[string]string) []map[string]string {
				t.Helper()
				rows, err := runTool(t, f, name, args)
				if err != nil {
					t.Fatalf("%s %v: %v", name, args, err)
				}
				return rows
			}

			// co_changes is git log --no-merges --full-diff --name-only -- a.go, counted.
			commits := lines("log", "--no-merges", "--format=%H", "main", "--", "a.go")
			want := map[string]int{}
			for _, p := range lines("log", "--no-merges", "--full-diff", "--name-only", "--format=", "main", "--", "a.go") {
				if p != "a.go" {
					want[p]++
				}
			}
			got := map[string]int{}
			for _, r := range run("co_changes", map[string]string{"path": "a.go"}) {
				n, _ := strconv.Atoi(r["commits"])
				got[r["path"]] = n
				if r["path_commits"] != strconv.Itoa(len(commits)) {
					t.Errorf("co_changes path_commits = %s, want %d", r["path_commits"], len(commits))
				}
			}
			if !maps.Equal(got, want) {
				t.Errorf("co_changes a.go = %v, want %v", got, want)
			}
			if got["f.go"] != 0 {
				t.Errorf("co_changes counts the branch never merged: %v", got)
			}
			if _, err := runTool(t, f, "co_changes", map[string]string{"path": ""}); err == nil {
				t.Error("co_changes with no path answered")
			}

			// introduced_by is git log --reverse -S: the add on the side branch and the
			// drop, not the move or the respace (whitespace counts), not the merge.
			pick := func(args map[string]string) []string {
				var out []string
				for _, r := range run("introduced_by", args) {
					out = append(out, r["commit"])
				}
				return out
			}
			for _, args := range []map[string]string{
				{"text": "needle()", "path": "a.go"}, {"text": "needle()"}, {"text": "x := needle"}, {"text": "x :=  needle"},
			} {
				gl := []string{"log", "--reverse", "--format=%H", "-S", args["text"], "main"}
				if args["path"] != "" {
					gl = append(gl, "--", args["path"])
				}
				if want, got := lines(gl...), pick(args); !slices.Equal(got, want) {
					t.Errorf("introduced_by %v = %v, want %v", args, got, want)
				}
			}
			// A literal pattern as a regex finds the same commits as the exact text; a
			// pattern with a class finds the commits git log -S --pickaxe-regex does.
			for _, args := range []map[string]string{
				{"text": `needle\(\)`, "path": "a.go"}, {"text": `needle\(\)`}, {"text": `x := needle`},
			} {
				args["match"] = "regex"
				exact := map[string]string{"text": strings.NewReplacer(`\`, "").Replace(args["text"]), "path": args["path"]}
				if want, got := pick(exact), pick(args); !slices.Equal(got, want) || len(got) == 0 {
					t.Errorf("introduced_by regex %v = %v, exact %v", args, got, want)
				}
			}
			{
				args := map[string]string{"text": `need[l]e\(\)`, "match": "regex"}
				if want, got := lines("log", "--reverse", "--format=%H", "-S", args["text"], "--pickaxe-regex", "main"), pick(args); !slices.Equal(got, want) {
					t.Errorf("introduced_by %v = %v, want %v", args, got, want)
				}
			}
			for _, bad := range []string{"(", "a*", "[", strings.Repeat("a", 1001)} {
				if _, err := runTool(t, f, "introduced_by", map[string]string{"text": bad, "match": "regex"}); err == nil || !strings.Contains(err.Error(), "introduced_by regex") {
					t.Errorf("introduced_by regex %.20q: err = %v, want a refusal", bad, err)
				}
			}
			if got := pick(map[string]string{"text": "needle()", "limit": "1"}); len(got) != 1 {
				t.Errorf("introduced_by limit 1 = %v", got)
			}
			rows := run("introduced_by", map[string]string{"text": "needle()"})
			if len(rows) == 0 || rows[0]["before"] != "0" || rows[0]["after"] != "1" || rows[0]["path"] != "a.go" ||
				rows[0]["subject"] != "add the needle on a side branch" {
				t.Errorf("introduced_by first row = %v", rows)
			}

			// hot_files with a window is git log --no-merges --name-only --since --until
			// over commit times; the bounds fall between commits, where [since, until) and
			// git's inclusive ends agree.
			since, until := base.AddDate(0, 0, 1).Add(-time.Hour), base.AddDate(0, 0, 6).Add(-time.Hour)
			want = map[string]int{}
			for _, p := range lines("log", "--no-merges", "--name-only", "--format=", "--since="+since.Format(time.RFC3339),
				"--until="+until.Format(time.RFC3339), "main") {
				want[p]++
			}
			got = map[string]int{}
			for _, r := range run("hot_files", map[string]string{"since": since.Format(time.RFC3339), "until": until.Format(time.RFC3339), "limit": "100"}) {
				n, _ := strconv.Atoi(r["commits"])
				got[r["path"]] = n
				if r["path"] == "e.go" || r["path"] == "f.go" {
					t.Errorf("hot_files window counts %s", r["path"])
				}
			}
			if !maps.Equal(got, want) {
				t.Errorf("hot_files window = %v, want %v", got, want)
			}
			// hot_files last=3 is git log --no-merges -n 3 --name-only: the newest three.
			want = map[string]int{}
			for _, p := range lines("log", "--no-merges", "-n", "3", "--name-only", "--format=", "main") {
				want[p]++
			}
			got = map[string]int{}
			for _, r := range run("hot_files", map[string]string{"last": "3", "limit": "100"}) {
				n, _ := strconv.Atoi(r["commits"])
				got[r["path"]] = n
			}
			if !maps.Equal(got, want) {
				t.Errorf("hot_files last=3 = %v, want %v", got, want)
			}
			if rows := run("hot_files", map[string]string{"since": since.Format(time.RFC3339), "path": "c.go"}); len(rows) != 1 || rows[0]["language"] == "" {
				t.Errorf("hot_files window on c.go = %v", rows)
			}
		})
	}
}

// TestHistoryReadsAreBounded: introduced_by counts the matches of a pattern without a list of them, it and GetBlame each wait for
// a place of their own, and a .mailmap that is too large maps nothing. Not parallel: it counts what the process allocates.
func TestHistoryReadsAreBounded(t *testing.T) {
	w := gittest.Init(t)
	const size = 4 << 20
	gittest.Commit(t, w, "a.txt", "a\n", "a")
	gittest.Commit(t, w, ".mailmap", "Ann <ann@example.com> <"+gittest.Git(t, w, "log", "-1", "--format=%ae")+">\n"+strings.Repeat("# a line\n", 5<<20/9), "names")
	gittest.Commit(t, w, "large.txt", strings.Repeat("abcdefg\n", size/8), "a large text")
	gittest.Git(t, w, "tag", "v1")
	f := serve(t, w)
	var authors sourcev1.ListAuthorsResponse
	f.rest(t, "/v1/source/authors", url.Values{}, &authors)
	if len(authors.GetAuthors()) != 1 || authors.GetAuthors()[0].GetName() == "Ann" {
		t.Errorf("with a .mailmap of 5 MB: %v", authors.GetAuthors())
	}
	if !duckdb.ArrowBuilt {
		return // a built-in runs over Arrow
	}
	args := map[string]string{"text": "[a-z]", "match": "regex", "path": "large.txt"}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows, err := runTool(t, f, "introduced_by", args)
	runtime.ReadMemStats(&after)
	if err != nil || len(rows) != 1 || rows[0]["after"] != strconv.Itoa(size/8*7) {
		t.Errorf("a pattern that matches each letter: %v, %v", rows, err)
	}
	if took := after.TotalAlloc - before.TotalAlloc; took > 16*size && !racetest.Enabled { // under the race detector regexp allocates for a match
		t.Errorf("a file of %d bytes took %d", size, took)
	}
	f.srv.placeWait = 10 * time.Millisecond
	blame := func(path string) error {
		_, err := f.srv.blame(t.Context(), &sourcev1.GetBlameRequest{Path: path})
		return err
	}
	for range cap(f.srv.pasts) {
		f.srv.pasts <- struct{}{}
	}
	args["text"] = "[a-f]" // the first answer is kept
	if _, err := runTool(t, f, "introduced_by", args); err == nil || !strings.Contains(err.Error(), "try again") {
		t.Errorf("introduced_by without a place: %v", err)
	}
	if err := blame("large.txt"); err != nil {
		t.Errorf("a blame while the places of introduced_by are taken: %v", err)
	}
	for range cap(f.srv.pasts) {
		<-f.srv.pasts
	}
	for range cap(f.srv.blames) {
		f.srv.blames <- struct{}{}
	}
	if err := blame("a.txt"); !errors.Is(err, errReadBusy) {
		t.Errorf("blame without a place: %v", err)
	}
	if rows, err := runTool(t, f, "introduced_by", args); err != nil || len(rows) != 1 {
		t.Errorf("introduced_by while the places of the blames are taken: %v, %v", rows, err)
	}
}
