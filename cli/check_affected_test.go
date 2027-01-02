package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	checkrun "github.com/inorbithr/ahto/src/check"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/source"
)

// affectedFixture is a Go module whose package a has a test that calls Add and one that
// does not, and a package b with its own test, crawled into a lake; the work tree is
// on branch topic, off main, and is the working directory. more, if given, commits to main
// before the crawl.
func affectedFixture(t *testing.T, more func(work string)) (ahto func(args ...string) string, lakeDir, work string) {
	t.Helper()
	gittest.RequireGit(t)
	work = gittest.Init(t)
	gittest.Commit(t, work, "go.mod", "module ex\n\ngo 1.24\n", "module")
	gittest.Commit(t, work, "a/a.go", "package a\n\n// Add adds.\nfunc Add(x, y int) int { return x + y }\n\n// Sub subtracts.\nfunc Sub(x, y int) int { return x - y }\n", "a")
	gittest.Commit(t, work, "a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n\nfunc TestSub(t *testing.T) {\n\tif Sub(3, 2) != 1 {\n\t\tt.Fatal(\"sub\")\n\t}\n}\n", "a test")
	gittest.Commit(t, work, "b/b.go", "package b\n\n// B is b.\nfunc B() int { return 1 }\n", "b")
	gittest.Commit(t, work, "b/b_test.go", "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif B() != 1 {\n\t\tt.Fatal(\"b\")\n\t}\n}\n", "b test")
	if more != nil {
		more(work)
	}
	lakeDir = filepath.Join(t.TempDir(), "lake")
	ahto = ahtoOn(t, lakeDir)
	ahto("crawl", work)
	gittest.Git(t, work, "switch", "-q", "-c", "topic")
	t.Chdir(work)
	return ahto, lakeDir, work
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// check affected runs only the tests that reach the change: TestAdd for an edit to Add,
// a new untracked test file's package whole, nothing for a change no test reaches; a
// failing test fails the command, and the plain check subcommands still reach checkrun.
func TestCheckAffected(t *testing.T) {
	duckdbtest.NeedArrow(t)
	ahto, lakeDir, work := affectedFixture(t, nil)
	// A failing run's exit code goes to OsExiter; keep the test process alive.
	exited := -1
	defer func(f func(int)) { ucli.OsExiter = f }(ucli.OsExiter)
	ucli.OsExiter = func(code int) { exited = code }
	if got := ahto("check", "affected", "--base", "main", "-n"); got != "ahto check affected: no change against main\n" {
		t.Errorf("no change = %q", got)
	}

	write(t, filepath.Join(work, "a/a.go"), "package a\n\n// Add adds.\nfunc Add(x, y int) int { return y + x }\n\n// Sub subtracts.\nfunc Sub(x, y int) int { return x - y }\n")
	if got, want := ahto("check", "affected", "--base", "main", "--dry-run"), "go test ./a -run '^(TestAdd)$'\n"; got != want {
		t.Errorf("an edit to Add = %q, want %q", got, want)
	}
	gittest.Git(t, work, "commit", "-q", "-am", "swap") // a committed change reads the same
	if got, want := ahto("check", "affected", "-n"), "go test ./a -run '^(TestAdd)$'\n"; got != want {
		t.Errorf("committed, default base = %q, want %q", got, want)
	}

	write(t, filepath.Join(work, "b/new_test.go"), "package b\n\nimport \"testing\"\n\nfunc TestNew(t *testing.T) {}\n")
	if got, want := ahto("check", "affected", "-n"), "go test ./a -run '^(TestAdd)$'\ngo test ./b\n"; got != want {
		t.Errorf("an untracked test file = %q, want %q", got, want)
	}
	if err := os.Remove(filepath.Join(work, "b/new_test.go")); err != nil {
		t.Fatal(err)
	}

	if _, err := runCLI(t, "", "--lake", lakeDir, "check", "affected", "--base", "no-such-branch"); err == nil || !strings.Contains(err.Error(), "no-such-branch") {
		t.Errorf("an unknown base: %v", err)
	}
	var exit ucli.ExitCoder
	if _, err := runCLI(t, "", "--lake", lakeDir, "check", "nope"); !errors.As(err, &exit) || exit.ExitCode() != 1 || exited != 1 {
		t.Errorf("check nope did not reach checkrun: %v (exited %d)", err, exited)
	}

	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on PATH to run the tests with")
	}
	if got := ahto("check", "affected", "-j", "1"); !strings.Contains(got, "1 passed, 0 failed") {
		t.Errorf("a passing run = %q", got)
	}
	write(t, filepath.Join(work, "a/a.go"), "package a\n\n// Add adds.\nfunc Add(x, y int) int { return x * y }\n\n// Sub subtracts.\nfunc Sub(x, y int) int { return x - y }\n")
	out, err := runCLI(t, "", "--lake", lakeDir, "check", "affected", "-j", "1")
	if !errors.As(err, &exit) || exited != 1 || !strings.Contains(err.Error(), "0 passed, 1 failed") || !strings.Contains(out, "TestAdd") || strings.Contains(out, "TestSub") {
		t.Errorf("a failing run = %q, %v (exited %d)", out, err, exited)
	}
}

// changeArgs sends the diff while impact can read it, falls back to the paths past that,
// and refuses what it cannot name.
func TestChangeArgs(t *testing.T) {
	small := checkrun.Change{Diff: "--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-a\n+b\n", Paths: []string{"x.go"}, Untracked: []string{"n.go", "m.go"}}
	if args, err := changeArgs(small); err != nil || args["diff"] != small.Diff || args["paths"] != "n.go\nm.go" {
		t.Errorf("small = %v, %v", args, err)
	}
	spaced := small
	spaced.Untracked = []string{"new file.go"}
	if _, err := changeArgs(spaced); err == nil || !strings.Contains(err.Error(), "new file.go") {
		t.Errorf("an untracked path with a space: %v", err)
	}
	big := checkrun.Change{Diff: strings.Repeat("\n@@ -1 +1 @@", source.MaxImpactRanges+1), Paths: []string{"x.go", "y.go"}, Untracked: []string{"n.go"}}
	if args, err := changeArgs(big); err != nil || args["diff"] != "" || args["paths"] != "x.go\ny.go\nn.go" {
		t.Errorf("big = %v, %v", args, err)
	}
	big.Paths = []string{"a b.go"}
	if _, err := changeArgs(big); err == nil || !strings.Contains(err.Error(), "a b.go") {
		t.Errorf("a path with a space: %v", err)
	}
	big.Paths = make([]string, source.MaxImpactRanges+1)
	if _, err := changeArgs(big); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("too many files: %v", err)
	}
	// A diff with no range, of a binary file or a mode change, names its files by path.
	bare := checkrun.Change{Diff: "diff --git a/x.go b/x.go\nold mode 100644\nnew mode 100755\n", Paths: []string{"x.go"}}
	if args, err := changeArgs(bare); err != nil || args["diff"] != "" || args["paths"] != "x.go" {
		t.Errorf("no range = %v, %v", args, err)
	}
}

// check affected is a success only when it knows the change is covered: docs alone, or
// changed files that a test it ran reaches. Every other end is exit 3, after what could
// run has run; a failed test stays exit 1. A dry run ends the same way.
func TestCheckAffectedNotSure(t *testing.T) {
	duckdbtest.NeedArrow(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on PATH to run the tests with")
	}
	_, lakeDir, work := affectedFixture(t, func(work string) {
		// c has no test; e has one, and beside it a test file no job can run.
		gittest.Commit(t, work, "c/c.go", "package c\n\n// C is c.\nfunc C() int { return 1 }\n", "c")
		gittest.Commit(t, work, "e/e.go", "package e\n\n// E is e.\nfunc E() int { return 1 }\n", "e")
		gittest.Commit(t, work, "e/e_test.go", "package e\n\nimport \"testing\"\n\nfunc TestE(t *testing.T) {\n\tif E() != 1 {\n\t\tt.Fatal(\"e\")\n\t}\n}\n", "e test")
		gittest.Commit(t, work, "e/x.test.js", "it('x', () => {})\n", "js test")
		// i's only test is behind a build tag, k has only a benchmark, and m has a test of
		// f.go and a benchmark of g.go.
		gittest.Commit(t, work, "i/i.go", "package i\n\n// I is i.\nfunc I() int { return 1 }\n", "i")
		gittest.Commit(t, work, "i/i_test.go", "//go:build integration\n\npackage i\n\nimport \"testing\"\n\nfunc TestI(t *testing.T) { _ = I() }\n", "i test")
		gittest.Commit(t, work, "k/k.go", "package k\n\n// K is k.\nfunc K() int { return 1 }\n", "k")
		gittest.Commit(t, work, "k/k_test.go", "package k\n\nimport \"testing\"\n\nfunc BenchmarkK(b *testing.B) { _ = K() }\n", "k bench")
		gittest.Commit(t, work, "m/f.go", "package m\n\n// F is f.\nfunc F() int { return 1 }\n", "m f")
		gittest.Commit(t, work, "m/g.go", "package m\n\n// G is g.\nfunc G() int { return 1 }\n", "m g")
		gittest.Commit(t, work, "m/m_test.go", "package m\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { _ = F() }\n\nfunc BenchmarkG(b *testing.B) { _ = G() }\n", "m test")
	})

	defer func(f func(int)) { ucli.OsExiter = f }(ucli.OsExiter)
	ucli.OsExiter = func(int) {}
	// check starts a branch off main, makes the change and runs the command.
	n := 0
	check := func(change func(), args ...string) (int, string, string) {
		t.Helper()
		n++
		gittest.Git(t, work, "reset", "-q", "--hard")
		gittest.Git(t, work, "clean", "-qfd")
		gittest.Git(t, work, "switch", "-q", "-c", "case"+strconv.Itoa(n), "main")
		change()
		out, err := runCLI(t, "", append([]string{"--lake", lakeDir, "check", "affected", "--base", "main", "-j", "1"}, args...)...)
		var exit ucli.ExitCoder
		switch {
		case err == nil:
			return 0, out, ""
		case errors.As(err, &exit):
			return exit.ExitCode(), out, err.Error()
		}
		t.Fatal(err)
		return 0, "", ""
	}
	file := func(path, body string) func() {
		return func() {
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				t.Fatal(err)
			}
			write(t, path, body)
		}
	}
	remove := func(path string) func() {
		return func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	const sureNot = "ahto check affected: not sure: "
	cases := []struct {
		name   string
		change func()
		code   int
		out    string // in stdout
		msg    string // in the exit message
		ran    bool   // only a run can know, so a dry run is not held to it
	}{
		{"docs", file("docs/guide.md", "# Guide\n"), 0, "no tests reach", "", false},
		{"a changed test file", file("b/b_test.go", "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n"), 0, "1 passed, 0 failed", "", false},
		{"a covered change", file("a/a.go", "package a\n\n// Add adds.\nfunc Add(x, y int) int { return y + x }\n\n// Sub subtracts.\nfunc Sub(x, y int) int { return x - y }\n"), 0, "1 passed, 0 failed", "", false},
		{"no test at all", file("d/d.go", "package d\n\nfunc D() {}\n"), 3, "no tests reach", "no test is known to cover d/d.go", false},
		{"only the tests of the directory", file("c/c.go", "package c\n\n// C is c.\nfunc C() int { return 2 }\n"), 3, "", "no test is known to cover c/c.go", false},
		{"directory tests run and pass", file("a/mul.go", "package a\n\nfunc Mul() {}\n"), 3, "1 passed, 0 failed", "no test is known to cover a/mul.go", false},
		{"code named as a document", file("security.go", "package ex\n"), 3, "", "security.go", false},
		{"a build file", file("Makefile", "all:\n"), 3, "", "Makefile", false},
		{"a removed file", remove("c/c.go"), 3, "", "no test is known to cover c/c.go", false},
		{"a test no job runs", file("e/e.go", "package e\n\n// E is e.\nfunc E() int { return 2 - 1 }\n"), 3, "1 passed, 0 failed", "cannot run e/x.test.js", false},
		{"a name it cannot send", file("a b.go", "package ex\n"), 3, "", "a b.go", false},
		{"a failed test", func() {
			file("a/a.go", "package a\n\n// Add adds.\nfunc Add(x, y int) int { return x * y }\n\n// Sub subtracts.\nfunc Sub(x, y int) int { return x - y }\n")()
			file("d/d.go", "package d\n")()
		}, 1, "TestAdd", "0 passed, 1 failed", false},
		{"a test behind a build tag", file("i/i.go", "package i\n\n// I is i.\nfunc I() int { return 2 }\n"), 3, "1 passed, 0 failed", "no test ran in ex/i", true},
		{"only a benchmark", file("k/k.go", "package k\n\n// K is k.\nfunc K() int { return 2 }\n"), 3, "1 passed, 0 failed", "no test ran in ex/k", true},
		{"a benchmark beside tests", file("m/g.go", "package m\n\n// G is g.\nfunc G() int { return 2 }\n"), 3, "1 passed, 0 failed", "no test is known to cover m/g.go", false},
		{"one package of two runs no test", func() {
			file("a/a.go", "package a\n\n// Add adds.\nfunc Add(x, y int) int { return y + x }\n\n// Sub subtracts.\nfunc Sub(x, y int) int { return x - y }\n")()
			file("i/i.go", "package i\n\n// I is i.\nfunc I() int { return 2 }\n")()
		}, 3, "2 passed, 0 failed", "no test ran in ex/i", true},
	}
	for _, c := range cases {
		code, out, msg := check(c.change)
		if code != c.code || !strings.Contains(out, c.out) || !strings.Contains(msg, c.msg) || (c.code == 3 && (!strings.HasPrefix(msg, sureNot) || !strings.HasSuffix(msg, "; run the whole suite"))) {
			t.Errorf("%s: exit %d, want %d\nout: %s\nmsg: %s", c.name, code, c.code, out, msg)
		}
		if c.ran {
			continue
		}
		// A dry run says the same and exits the same; it cannot know of a failed test.
		want, wantMsg := c.code, msg
		if c.code == 1 {
			want, wantMsg = 3, sureNot
		}
		if dry, _, dryMsg := check(c.change, "--dry-run"); dry != want || !strings.Contains(dryMsg, wantMsg) {
			t.Errorf("%s, dry run: exit %d, want %d\nmsg: %s", c.name, dry, want, dryMsg)
		}
	}
}
