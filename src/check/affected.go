package check

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-enry/go-enry/v2"
	"golang.org/x/sync/errgroup"

	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/testcmd"
)

// TopLevel is the root of the repository the working directory is in.
func TopLevel(ctx context.Context) (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	out, err := (&Repo{Dir: wd}).git(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// DefaultBase is the first of origin/HEAD, main and master the repository has.
func (r *Repo) DefaultBase(ctx context.Context) (string, error) {
	for _, b := range []string{"origin/HEAD", "main", "master"} {
		if _, err := r.git(ctx, "rev-parse", "--verify", "--quiet", b+"^{commit}"); err == nil {
			return b, nil
		}
	}
	return "", errors.New("no origin/HEAD, main or master; name the base with --base")
}

// Change is the working tree's change against the merge base with a branch.
type Change struct {
	Base      string
	MergeBase string
	// Diff is the change as a zero-context unified diff from the merge base, renames
	// read as a delete and an add so a moved file counts on both sides.
	Diff string
	// Paths are the changed paths that still exist, Deleted the ones the change removed,
	// and Untracked the new files git does not track yet (the diff does not show them).
	Paths     []string
	Deleted   []string
	Untracked []string
}

// Change reads the working tree's change against the merge base of base and HEAD:
// committed, staged and unstaged edits, and untracked files.
func (r *Repo) Change(ctx context.Context, base string) (Change, error) {
	c := Change{Base: base}
	mb, err := r.git(ctx, "merge-base", base, "HEAD")
	if err != nil {
		return c, err
	}
	c.MergeBase = strings.TrimSpace(string(mb))
	// The three reads are independent; run together they cost one git start, not three.
	var diff, names, untracked []byte
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		diff, err = r.git(gctx, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", "-U0", c.MergeBase)
		return err
	})
	g.Go(func() (err error) {
		names, err = r.git(gctx, "diff", "--no-renames", "--name-status", "-z", c.MergeBase)
		return err
	})
	g.Go(func() (err error) {
		untracked, err = r.git(gctx, "ls-files", "--others", "--exclude-standard", "-z")
		return err
	})
	if err := g.Wait(); err != nil {
		return c, err
	}
	c.Diff = string(diff)
	// --name-status -z is a status and a path, each ended by NUL.
	for f := splitZ(names); len(f) >= 2; f = f[2:] {
		if f[0] == "D" {
			c.Deleted = append(c.Deleted, f[1])
		} else {
			c.Paths = append(c.Paths, f[1])
		}
	}
	c.Untracked = splitZ(untracked)
	return c, nil
}

func splitZ(b []byte) []string {
	s := strings.TrimSuffix(string(b), "\x00")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\x00")
}

// Hit is one row of relevant_tests: the test file, the test (empty for a whole file),
// why it answers, the command it gives (empty when it has no runner) and the changed
// files the test reaches (none for a test taken from the directory of the change).
type Hit struct {
	Path, Test, Why, Command string
	Reaches                  []string
}

const notFound = "not_found: "

// PlanTests turns relevant_tests rows and the changed paths into the jobs to run under
// root, and notes on what it cannot run. Go tests group per package, in the module that
// holds it, as one `go test -run '^(A|B)$'`; a package with a whole-package row, or a
// changed test file, runs whole. Python tests run as one pytest with their node ids; a
// whole file wins over its tests. A changed test file runs whole, since the lake read
// the merge base and does not know its new tests.
//
// unsure says why the jobs may not be enough: a test relevant_tests names that no job
// runs, or a changed file (changed, deleted), other than docs, that no job covers. A file
// is covered when a job runs a test that reaches it, or runs it whole as a test file. A
// test run only because it is in the directory of the change covers no file, and neither
// does a Go benchmark, which go test does not run.
func PlanTests(root string, hits []Hit, changed, deleted []string) (jobs []Job, notes, unsure []string) {
	pkgs := map[string][]string{} // a package dir to its test names; nil runs it whole
	var order []string
	py := map[string][]string{} // a file to its node ids; nil runs it whole
	var pyOrder []string
	var noRunner, cannot []string
	covered := map[string]bool{}
	cargo := newTestGroups()
	npx := newTestGroups()
	gone := map[string]bool{}
	exists := func(p string) bool {
		if v, ok := gone[p]; ok {
			return !v
		}
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(p)))
		gone[p] = err != nil
		return err == nil
	}
	addPkg := func(dir, test string) {
		names, ok := pkgs[dir]
		if !ok {
			order = append(order, dir)
		}
		switch {
		case ok && names == nil:
		case test == "":
			pkgs[dir] = nil
		case !slices.Contains(names, test):
			pkgs[dir] = append(names, test)
		default:
			pkgs[dir] = names
		}
	}
	addPy := func(file, id string) {
		ids, ok := py[file]
		if !ok {
			pyOrder = append(pyOrder, file)
		}
		switch {
		case ok && ids == nil:
		case id == "":
			py[file] = nil
		case !slices.Contains(ids, id):
			py[file] = append(ids, id)
		default:
			py[file] = ids
		}
	}
	for _, h := range hits {
		switch {
		case strings.HasPrefix(h.Why, notFound):
			notes = append(notes, strings.TrimPrefix(h.Why, notFound))
		case h.Path == "":
		case !exists(h.Path):
			notes = append(notes, h.Path+": gone from the working tree")
			// The change removed it: nothing to run, and the file itself is judged below.
			if !slices.Contains(deleted, h.Path) {
				cannot = append(cannot, h.Path)
			}
			continue
		case testcmd.Runner(h.Command) == filerole.RunnerGo:
			test := ""
			if strings.Contains(h.Command, testcmd.GoRun) {
				test = h.Test
			}
			addPkg(path.Dir(h.Path), test)
		case testcmd.Runner(h.Command) == filerole.RunnerPython:
			id := strings.TrimPrefix(h.Command, testcmd.Pytest)
			if id == h.Path {
				id = ""
			}
			addPy(h.Path, id)
		case h.Command == "":
			noRunner = append(noRunner, h.Path)
			continue
		case cargo.addCargo(h):
		case npx.addNpx(h):
		default:
			// A command ahto gives but does not run (gradle, mvn, dotnet test, ctest or a runner this planner does not know):
			// the row is a note.
			noRunner = append(noRunner, h.Path+" (run: "+h.Command+")")
			continue
		}
		// The row is in a job.
		// go test runs no benchmark, so one covers no file.
		if h.Path == "" || strings.HasPrefix(h.Why, notFound) ||
			(testcmd.Runner(h.Command) == filerole.RunnerGo && strings.HasPrefix(h.Test, "Benchmark")) {
			continue
		}
		for _, p := range h.Reaches {
			covered[p] = true
		}
		if h.Test == "" && filerole.IsTest(h.Path, true) {
			covered[h.Path] = true
		}
	}
	for _, p := range changed {
		switch filerole.TestRunner(p) {
		case filerole.RunnerGo:
			addPkg(path.Dir(p), "")
			covered[p] = true
		case filerole.RunnerPython:
			addPy(p, "")
			covered[p] = true
		}
	}
	mods := map[string]string{}
	for _, dir := range order {
		mod := moduleOf(root, dir, mods)
		rel := dir
		switch {
		case dir == mod:
			rel = "."
		case mod != ".":
			rel = dir[len(mod)+1:]
		}
		arg := "./"
		if rel != "." {
			arg += rel
		}
		args := []string{"go", "test", arg}
		if names := pkgs[dir]; names != nil {
			slices.Sort(names)
			args = append(args, "-run", "^("+strings.Join(names, "|")+")$")
		}
		jobDir := mod
		if jobDir == "." {
			jobDir = ""
		}
		name := "go ./"
		if dir != "." {
			name += dir
		}
		jobs = append(jobs, Job{Name: name, Dir: jobDir, Args: args})
	}
	if len(pyOrder) > 0 {
		args := []string{"pytest"}
		slices.Sort(pyOrder)
		for _, f := range pyOrder {
			if ids := py[f]; ids != nil {
				slices.Sort(ids)
				args = append(args, ids...)
			} else {
				args = append(args, f)
			}
		}
		jobs = append(jobs, Job{Name: "pytest", Args: args})
	}
	jobs = append(jobs, cargo.jobs()...)
	jobs = append(jobs, npx.jobs()...)
	slices.SortFunc(jobs, func(a, b Job) int { return strings.Compare(a.Name, b.Name) })
	slices.Sort(noRunner)
	noRunner = slices.Compact(noRunner)
	for _, p := range noRunner {
		notes = append(notes, "no runner for "+p)
	}
	var uncovered []string
	for _, p := range slices.Concat(changed, deleted) {
		if !covered[p] && !isDocs(root, p) {
			uncovered = append(uncovered, p)
		}
	}
	if len(uncovered) > 0 {
		unsure = append(unsure, "no test is known to cover "+someOf(uncovered))
	}
	slices.Sort(cannot)
	if cannot = append(noRunner, slices.Compact(cannot)...); len(cannot) > 0 {
		unsure = append(unsure, "cannot run "+someOf(cannot))
	}
	return jobs, notes, unsure
}

// isDocs says whether the file at p under root is prose. filerole calls code under
// examples/ or docs/, or named as a document (security.go, history.py), docs as well, so a
// file in a programming language is not.
func isDocs(root, p string) bool {
	// A removed file has no content; its name then gives the language.
	b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	lang := enry.GetLanguage(p, b)
	return filerole.Of(p, lang, false) == filerole.Docs && enry.GetLanguageType(lang) != enry.Programming
}

// someOf names the first files of a list, and how many more there are.
func someOf(ps []string) string {
	const most = 5
	if len(ps) <= most {
		return strings.Join(ps, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(ps[:most], ", "), len(ps)-most)
}

// testGroup is the files or test names one cargo or npx job runs, in the folder it runs in.
type testGroup struct {
	dir, name string
	head      []string
	args      []string // files (npx) or test names (cargo), in order
	whole     bool     // cargo: a row without a test name runs the whole target
}

// testGroups groups the cargo and npx rows of relevant_tests into jobs. It reads the
// command line the lake gave (cargo test [--manifest-path <crate>/Cargo.toml] [--test
// <stem>] [<name>] and [cd <pkg> && ]npx <runner> <file>), so the crate or package
// folder is the job's Dir and nothing runs through a shell.
type testGroups struct {
	by    map[string]*testGroup
	order []string
}

func newTestGroups() *testGroups { return &testGroups{by: map[string]*testGroup{}} }

func (g *testGroups) group(key string, mk func() *testGroup) *testGroup {
	if t, ok := g.by[key]; ok {
		return t
	}
	t := mk()
	g.by[key] = t
	g.order = append(g.order, key)
	return t
}

// addCargo takes a hit whose command is a cargo test line; one job per crate and test
// target, the names after --, a row with no name running the whole target.
func (g *testGroups) addCargo(h Hit) bool {
	c, ok := testcmd.ParseCargo(h.Command)
	if !ok {
		return false
	}
	label := "cargo"
	if c.Dir != "" {
		label += " " + c.Dir
	}
	head := []string{"cargo", "test"}
	if c.Stem != "" {
		label += " --test " + c.Stem
		head = append(head, "--test", c.Stem)
	}
	t := g.group(c.Dir+"\x00"+c.Stem, func() *testGroup { return &testGroup{dir: c.Dir, name: label, head: head} })
	switch {
	case t.whole:
	case c.Name == "":
		t.whole, t.args = true, nil
	case !slices.Contains(t.args, c.Name):
		t.args = append(t.args, c.Name)
	}
	return true
}

// addNpx takes a hit whose command is [cd <pkg> && ]npx <runner> <file>; one job per
// package and runner, with its files. The job runs `npx --no-install`, so it never downloads a package.
func (g *testGroups) addNpx(h Hit) bool {
	n, ok := testcmd.ParseNpx(h.Command)
	if !ok {
		return false
	}
	label := "npx " + strings.Join(n.Runner, " ")
	if n.Dir != "" {
		label += " in " + n.Dir
	}
	t := g.group(n.Dir+"\x00"+label, func() *testGroup {
		return &testGroup{dir: n.Dir, name: label, head: append([]string{"npx", "--no-install"}, n.Runner...)}
	})
	if !slices.Contains(t.args, n.File) {
		t.args = append(t.args, n.File)
	}
	return true
}

func (g *testGroups) jobs() (jobs []Job) {
	for _, k := range g.order {
		t := g.by[k]
		args := slices.Clone(t.head)
		if t.head[0] == "cargo" {
			if len(t.args) > 0 {
				slices.Sort(t.args)
				args = append(args, "--")
			}
		} else {
			slices.Sort(t.args)
		}
		jobs = append(jobs, Job{Name: t.name, Dir: t.dir, Args: append(args, t.args...)})
	}
	return jobs
}

// moduleOf is the nearest directory from dir up to root (".") that holds a go.mod,
// or "." when none does.
func moduleOf(root, dir string, seen map[string]string) string {
	if m, ok := seen[dir]; ok {
		return m
	}
	m := "."
	if dir != "." {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir), "go.mod")); err == nil {
			m = dir
		} else {
			m = moduleOf(root, path.Dir(dir), seen)
		}
	}
	seen[dir] = m
	return m
}
