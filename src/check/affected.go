package check

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/inorbithr/ahto/src/filerole"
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
	// Paths are the changed paths that still exist, and Untracked the new files git
	// does not track yet (the diff does not show them).
	Paths     []string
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
		diff, err = r.git(gctx, "diff", "--no-ext-diff", "--no-color", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", "-U0", c.MergeBase)
		return err
	})
	g.Go(func() (err error) {
		names, err = r.git(gctx, "diff", "--no-renames", "--name-only", "--diff-filter=d", "-z", c.MergeBase)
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
	c.Paths = splitZ(names)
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
// why it answers, and the command it gives (empty when it has no runner).
type Hit struct {
	Path, Test, Why, Command string
}

const notFound = "not_found: "

// PlanTests turns relevant_tests rows and the changed paths into the jobs to run under
// root, and notes on what it cannot run. Go tests group per package, in the module that
// holds it, as one `go test -run '^(A|B)$'`; a package with a whole-package row, or a
// changed test file, runs whole. Python tests run as one pytest with their node ids; a
// whole file wins over its tests. A changed test file runs whole, since the lake read
// the merge base and does not know its new tests.
func PlanTests(root string, hits []Hit, changed []string) (jobs []Job, notes []string) {
	pkgs := map[string][]string{} // a package dir to its test names; nil runs it whole
	var order []string
	py := map[string][]string{} // a file to its node ids; nil runs it whole
	var pyOrder []string
	var noRunner []string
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
		case strings.HasPrefix(h.Command, "go test "):
			test := ""
			if strings.Contains(h.Command, " -run ") {
				test = h.Test
			}
			addPkg(path.Dir(h.Path), test)
		case strings.HasPrefix(h.Command, "pytest "):
			id := strings.TrimPrefix(h.Command, "pytest ")
			if id == h.Path {
				id = ""
			}
			addPy(h.Path, id)
		case h.Command == "":
			noRunner = append(noRunner, h.Path)
		case cargo.addCargo(h):
		case npx.addNpx(h):
		default:
			// A command ahto gives but does not run (gradle, mvn, dotnet test, ctest or a runner this planner does not know):
			// the row is a note.
			noRunner = append(noRunner, h.Path+" (run: "+h.Command+")")
		}
	}
	for _, p := range changed {
		switch filerole.TestRunner(p) {
		case filerole.RunnerGo:
			addPkg(path.Dir(p), "")
		case filerole.RunnerPython:
			addPy(p, "")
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
	for _, p := range slices.Compact(noRunner) {
		notes = append(notes, "no runner for "+p)
	}
	return jobs, notes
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
	f := strings.Fields(h.Command)
	if len(f) < 2 || f[0] != "cargo" || f[1] != "test" {
		return false
	}
	dir, stem, name := "", "", ""
	for i := 2; i < len(f); i++ {
		switch {
		case f[i] == "--manifest-path" && i+1 < len(f):
			i++
			if d := path.Dir(f[i]); d != "." {
				dir = d
			}
		case f[i] == "--test" && i+1 < len(f):
			i++
			stem = f[i]
		default:
			name = f[i]
		}
	}
	label := "cargo"
	if dir != "" {
		label += " " + dir
	}
	head := []string{"cargo", "test"}
	if stem != "" {
		label += " --test " + stem
		head = append(head, "--test", stem)
	}
	t := g.group(dir+"\x00"+stem, func() *testGroup { return &testGroup{dir: dir, name: label, head: head} })
	switch {
	case t.whole:
	case name == "":
		t.whole, t.args = true, nil
	case !slices.Contains(t.args, name):
		t.args = append(t.args, name)
	}
	return true
}

// addNpx takes a hit whose command is [cd <pkg> && ]npx <runner> <file>; one job per
// package and runner, with its files. The job runs `npx --no-install`, so it never downloads a package.
func (g *testGroups) addNpx(h Hit) bool {
	f := strings.Fields(h.Command)
	dir := ""
	if len(f) >= 4 && f[0] == "cd" && f[2] == "&&" {
		dir, f = f[1], f[3:]
	}
	if len(f) < 3 || f[0] != "npx" {
		return false
	}
	runner, file := f[1:len(f)-1], f[len(f)-1]
	label := "npx " + strings.Join(runner, " ")
	if dir != "" {
		label += " in " + dir
	}
	t := g.group(dir+"\x00"+label, func() *testGroup {
		return &testGroup{dir: dir, name: label, head: append([]string{"npx", "--no-install"}, runner...)}
	})
	if !slices.Contains(t.args, file) {
		t.args = append(t.args, file)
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
