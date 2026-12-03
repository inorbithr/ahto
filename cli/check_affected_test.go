package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
// on branch topic, off main, and is the working directory.
func affectedFixture(t *testing.T) (ahto func(args ...string) string, lakeDir, work string) {
	t.Helper()
	gittest.RequireGit(t)
	work = gittest.Init(t)
	gittest.Commit(t, work, "go.mod", "module ex\n\ngo 1.24\n", "module")
	gittest.Commit(t, work, "a/a.go", "package a\n\n// Add adds.\nfunc Add(x, y int) int { return x + y }\n\n// Sub subtracts.\nfunc Sub(x, y int) int { return x - y }\n", "a")
	gittest.Commit(t, work, "a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n\nfunc TestSub(t *testing.T) {\n\tif Sub(3, 2) != 1 {\n\t\tt.Fatal(\"sub\")\n\t}\n}\n", "a test")
	gittest.Commit(t, work, "b/b.go", "package b\n\n// B is b.\nfunc B() int { return 1 }\n", "b")
	gittest.Commit(t, work, "b/b_test.go", "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif B() != 1 {\n\t\tt.Fatal(\"b\")\n\t}\n}\n", "b test")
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
	ahto, lakeDir, work := affectedFixture(t)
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
}
