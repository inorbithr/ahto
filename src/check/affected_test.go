package check

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// tree writes empty files under a new root and returns it.
func tree(t testing.TB, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func goHit(file, test string) Hit {
	cmd := "go test ./" + filepath.ToSlash(filepath.Dir(file))
	if test != "" {
		cmd += " -run '^" + test + "$'"
	}
	return Hit{Path: file, Test: test, Why: "calls it", Command: cmd}
}

// PlanTests groups Go tests per package in the module that holds it, lets a whole
// package win over its names, runs one pytest with node ids where a whole file wins, and
// notes what it cannot run.
func TestPlanTests(t *testing.T) {
	root := tree(t, "go.mod", "a/a_test.go", "a/b_test.go", "b/b_test.go", "c/c_test.go",
		"tools/go.mod", "tools/x/x_test.go", "py/test_m.py", "py/test_n.py", "js/x.test.js", "js/y.test.ts", "rs/tests/api.rs",
		"web/package.json", "web/src/a.test.ts", "web/src/b.test.ts", "crate/Cargo.toml", "crate/src/lib.rs")
	hits := []Hit{
		{Why: notFound + "name: NoSuch"},
		goHit("a/b_test.go", "TestB"),
		goHit("a/a_test.go", "TestA"),
		goHit("a/a_test.go", "TestA"), // a duplicate
		goHit("b/b_test.go", "TestB"),
		goHit("b/b_test.go", ""), // the whole package wins
		goHit("b/b_test.go", "TestC"),
		goHit("tools/x/x_test.go", "TestX"),
		goHit("gone/g_test.go", "TestG"),
		{Path: "py/test_m.py", Test: "test_one", Command: "pytest py/test_m.py::test_one"},
		{Path: "py/test_n.py", Test: "C.test_two", Command: "pytest py/test_n.py::C::test_two"},
		{Path: "py/test_n.py", Command: "pytest py/test_n.py"}, // the whole file wins
		{Path: "js/x.test.js", Why: "in the directory of the change"},
		{Path: "js/x.test.js", Why: "calls it"},
		{Path: "js/y.test.ts", Command: "npx jest js/y.test.ts"},
		{Path: "rs/tests/api.rs", Test: "it_works", Command: "cargo test --test api it_works"},
		{Path: "web/src/a.test.ts", Command: "cd web && npx vitest run src/a.test.ts"},
		{Path: "web/src/b.test.ts", Command: "cd web && npx vitest run src/b.test.ts"},
		{Path: "web/src/a.test.ts", Command: "cd web && npx vitest run src/a.test.ts"}, // a duplicate
		{Path: "crate/src/lib.rs", Test: "tests::one", Command: "cargo test --manifest-path crate/Cargo.toml tests::one"},
		{Path: "crate/src/lib.rs", Test: "tests::two", Command: "cargo test --manifest-path crate/Cargo.toml tests::two"},
		{Path: "a/a_test.go", Command: "go test ./a", Why: "in the directory of the change"},
	}
	jobs, notes, _ := PlanTests(root, hits, []string{"c/c.go", "c/c_test.go", "a/a.go"}, nil)
	want := []Job{
		{Name: "cargo --test api", Args: []string{"cargo", "test", "--test", "api", "--", "it_works"}},
		{Name: "cargo crate", Dir: "crate", Args: []string{"cargo", "test", "--", "tests::one", "tests::two"}},
		{Name: "go ./a", Args: []string{"go", "test", "./a"}},
		{Name: "go ./b", Args: []string{"go", "test", "./b"}},
		{Name: "go ./c", Args: []string{"go", "test", "./c"}},
		{Name: "go ./tools/x", Dir: "tools", Args: []string{"go", "test", "./x", "-run", "^(TestX)$"}},
		{Name: "npx jest", Args: []string{"npx", "--no-install", "jest", "js/y.test.ts"}},
		{Name: "npx vitest run in web", Dir: "web", Args: []string{"npx", "--no-install", "vitest", "run", "src/a.test.ts", "src/b.test.ts"}},
		{Name: "pytest", Args: []string{"pytest", "py/test_m.py::test_one", "py/test_n.py"}},
	}
	if !reflect.DeepEqual(jobs, want) {
		t.Errorf("jobs:\n got %+v\nwant %+v", jobs, want)
	}
	wantNotes := []string{"name: NoSuch", "gone/g_test.go: gone from the working tree", "no runner for js/x.test.js"}
	if !reflect.DeepEqual(notes, wantNotes) {
		t.Errorf("notes = %q, want %q", notes, wantNotes)
	}

	// Names alone stay a -run list, sorted.
	jobs, _, _ = PlanTests(root, []Hit{goHit("a/b_test.go", "TestZ"), goHit("a/a_test.go", "TestA")}, nil, nil)
	if len(jobs) != 1 || strings.Join(jobs[0].Args, " ") != "go test ./a -run ^(TestA|TestZ)$" {
		t.Errorf("names = %+v", jobs)
	}
	// A module at the root of a package dir runs as ./ in it; nothing to run is no job.
	jobs, _, _ = PlanTests(tree(t, "tools/go.mod", "tools/t_test.go"), []Hit{goHit("tools/t_test.go", "")}, nil, nil)
	if len(jobs) != 1 || jobs[0].Dir != "tools" || strings.Join(jobs[0].Args, " ") != "go test ./" {
		t.Errorf("module root = %+v", jobs)
	}
	if jobs, notes, _ = PlanTests(root, nil, []string{"a/a.go", "README.md"}, nil); jobs != nil || notes != nil {
		t.Errorf("no tests = %+v %q", jobs, notes)
	}
	// A changed Python test file runs whole, in either naming.
	jobs, _, _ = PlanTests(tree(t, "q/test_a.py", "q/b_test.py"), nil, []string{"q/b_test.py", "q/test_a.py", "q/a.py"}, nil)
	if len(jobs) != 1 || strings.Join(jobs[0].Args, " ") != "pytest q/b_test.py q/test_a.py" {
		t.Errorf("python files = %+v", jobs)
	}
}

// Line quotes what a shell would read and leaves plain words alone.
func TestJobLine(t *testing.T) {
	for j, want := range map[*Job]string{
		{Args: []string{"go", "test", "./a", "-run", "^(TestA|TestB)$"}}:     "go test ./a -run '^(TestA|TestB)$'",
		{Dir: "my tools", Args: []string{"go", "test", "./"}}:                "cd 'my tools' && go test ./",
		{Args: []string{"pytest", "p/test_x.py::C::t", "it's", ""}}:          `pytest p/test_x.py::C::t 'it'\''s' ''`,
		{Args: []string{"go", "test", "./x", "-run", "^(TestA)$"}, Dir: "t"}: "cd t && go test ./x -run '^(TestA)$'",
	} {
		if got := j.Line(); got != want {
			t.Errorf("Line(%q) = %s, want %s", j.Args, got, want)
		}
	}
}

// Change reads committed, staged, unstaged and untracked edits against the merge base,
// a rename on both sides and a delete in the diff only; DefaultBase falls back to main.
func TestChange(t *testing.T) {
	dir := gittest.Init(t)
	gittest.Commit(t, dir, "a/a.go", "package a\n\nfunc A() int { return 1 }\n", "a")
	gittest.Commit(t, dir, "old.go", "package x\n", "old")
	gittest.Commit(t, dir, "del.go", "package x\n", "del")
	base := gittest.Git(t, dir, "rev-parse", "HEAD")
	gittest.Git(t, dir, "switch", "-q", "-c", "topic")
	gittest.Commit(t, dir, "b/b.go", "package b\n", "b")
	gittest.Git(t, dir, "mv", "old.go", "new.go")
	gittest.Git(t, dir, "rm", "-q", "del.go")
	gittest.Git(t, dir, "commit", "-q", "-m", "mv")
	if err := os.WriteFile(filepath.Join(dir, "a/a.go"), []byte("package a\n\nfunc A() int { return 2 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new file_test.go"), []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Repo{Dir: dir}
	b, err := r.DefaultBase(t.Context())
	if err != nil || b != "main" {
		t.Fatalf("DefaultBase = %q, %v", b, err)
	}
	c, err := r.Change(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	if c.MergeBase != base {
		t.Errorf("merge base = %s, want %s", c.MergeBase, base)
	}
	if want := []string{"a/a.go", "b/b.go", "new.go"}; !slices.Equal(c.Paths, want) {
		t.Errorf("paths = %q, want %q", c.Paths, want)
	}
	if want := []string{"del.go", "old.go"}; !slices.Equal(c.Deleted, want) {
		t.Errorf("deleted = %q, want %q", c.Deleted, want)
	}
	if want := []string{"new file_test.go"}; !slices.Equal(c.Untracked, want) {
		t.Errorf("untracked = %q, want %q", c.Untracked, want)
	}
	for _, s := range []string{"--- a/old.go", "+++ b/new.go", "--- a/del.go", "@@ -3 +3 @@", "+func A() int { return 2 }"} {
		if !strings.Contains(c.Diff, s) {
			t.Errorf("diff lacks %q:\n%s", s, c.Diff)
		}
	}
	if _, err := r.Change(t.Context(), "no-such-branch"); err == nil {
		t.Error("an unknown base read as a change")
	}
	gittest.Git(t, dir, "branch", "-q", "-m", "main", "trunk")
	if _, err := r.DefaultBase(t.Context()); err == nil || !strings.Contains(err.Error(), "--base") {
		t.Errorf("no base: %v", err)
	}
}

// PlanTests on a change that reaches about 2,000 tests over 200 packages; the
// existence and module checks are cached per path and per directory.
func BenchmarkPlanTests(b *testing.B) {
	var files []string
	var hits []Hit
	for p := range 200 {
		f := "pkg" + strconv.Itoa(p) + "/x_test.go"
		files = append(files, f)
		for i := range 10 {
			hits = append(hits, goHit(f, "Test"+strconv.Itoa(i)))
		}
	}
	root := tree(b, append(files, "go.mod")...)
	b.ReportAllocs()
	for b.Loop() {
		if jobs, _, _ := PlanTests(root, hits, nil, nil); len(jobs) != 200 {
			b.Fatal(len(jobs))
		}
	}
}

// BenchmarkChange reads a change of a commit, an edit and an untracked file: git's own
// start-up time is most of it.
func BenchmarkChange(b *testing.B) {
	dir := gittest.Init(b)
	gittest.Commit(b, dir, "a/a.go", "package a\n", "a")
	gittest.Git(b, dir, "switch", "-q", "-c", "topic")
	gittest.Commit(b, dir, "b/b.go", "package b\n", "b")
	if err := os.WriteFile(filepath.Join(dir, "a/a.go"), []byte("package a\n\nvar X = 1\n"), 0o600); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "n.go"), []byte("package x\n"), 0o600); err != nil {
		b.Fatal(err)
	}
	r := &Repo{Dir: dir}
	b.ReportAllocs()
	for b.Loop() {
		if c, err := r.Change(b.Context(), "main"); err != nil || len(c.Paths) != 2 || len(c.Untracked) != 1 {
			b.Fatal(c, err)
		}
	}
}

// A changed file is covered by a job that runs a test reaching it, or runs it whole as a
// test file; docs need no test.
func TestPlanTestsUnsure(t *testing.T) {
	root := tree(t, "a/a.go", "a/a_test.go", "a/b.go", "README.md", "docs/guide.md", "examples/run.py", "history.py", "conftest.py", "q/test_q.py", "j/x.test.js")
	hits := []Hit{
		{Path: "a/a_test.go", Test: "TestA", Command: "go test ./a -run '^TestA$'", Reaches: []string{"a/a.go", "old.go"}},
		{Path: "a/a_test.go", Why: "in the directory of the change", Command: "go test ./a"},
	}
	_, _, unsure := PlanTests(root, hits, []string{"a/a.go", "q/test_q.py", "README.md", "docs/guide.md"}, []string{"old.go", "gone.md"})
	if len(unsure) != 0 {
		t.Errorf("all covered: unsure = %q", unsure)
	}
	_, _, unsure = PlanTests(root, hits, []string{"a/b.go", "examples/run.py", "history.py", "conftest.py"}, []string{"c.go"})
	if want := []string{"no test is known to cover a/b.go, examples/run.py, history.py, conftest.py, c.go"}; !slices.Equal(unsure, want) {
		t.Errorf("unsure = %q, want %q", unsure, want)
	}
	hits = []Hit{
		{Path: "j/x.test.js"},
		{Path: "a/a_test.go", Command: "go test ./a", Reaches: []string{"a/a.go"}},
		{Path: "gone_test.go", Command: "go test ./"},
		{Path: "old_test.go", Command: "go test ./"},
	}
	_, _, unsure = PlanTests(root, hits, []string{"a/a.go"}, []string{"old_test.go"})
	if want := []string{"no test is known to cover old_test.go", "cannot run j/x.test.js, gone_test.go"}; !slices.Equal(unsure, want) {
		t.Errorf("unsure = %q, want %q", unsure, want)
	}
}
