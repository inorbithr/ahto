package check

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
)

// Result is what happened to one check in a run.
type Result struct {
	Name string
	// Outcome is "cached", "skipped" (unchanged from the pull request's base), "pass" or "fail".
	Outcome string
	Took    time.Duration
	// Stored is true when a pass was recorded.
	Stored bool
	Err    error
	// NoTests names what a passing test job says it ran no test of: Go packages, or the
	// job itself for a cargo run whose targets all ran 0.
	NoTests []string
}

// Run runs the checks that have no stored pass, up to jobs at a time, and records the
// clean passes. A check starts after the checks it names in After that also run. Each
// output line is prefixed with the check's name. The results are in the order given.
func (r *Repo) Run(ctx context.Context, f *File, checks []Check, jobs int, out io.Writer) ([]Result, error) {
	states := make([]State, len(checks))
	for i, c := range checks {
		st, err := r.State(ctx, f, c)
		if err != nil {
			return nil, fmt.Errorf("check %s: %w", c.Name, err)
		}
		states[i] = st
	}
	if jobs < 1 {
		jobs = 1
	}
	w := &prefixed{out: out}
	results := make([]Result, len(checks))
	done := map[string]chan struct{}{}
	for _, st := range states {
		if st.Hit == nil && st.Skip == "" {
			done[st.Check.Name] = make(chan struct{})
		}
	}
	slots := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	for i, st := range states {
		if st.Skip != "" {
			results[i] = Result{Name: st.Check.Name, Outcome: "skipped"}
			w.line(st.Check.Name, "skipped: "+st.Skip)
			continue
		}
		if st.Hit != nil {
			results[i] = Result{Name: st.Check.Name, Outcome: "cached"}
			w.line(st.Check.Name, fmt.Sprintf("cached: passed at %s in %s (%.1fs)",
				st.Hit.Ran.Format(time.RFC3339), short(st.Hit.Commit), st.Hit.Seconds))
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done[st.Check.Name])
			for _, a := range st.Check.After {
				if ch, ok := done[a]; ok {
					<-ch
				}
			}
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = r.runOne(ctx, st, w)
		}()
	}
	wg.Wait()
	return results, nil
}

func (r *Repo) runOne(ctx context.Context, st State, w *prefixed) Result {
	name := st.Check.Name
	if !st.Clean {
		w.line(name, "inputs have uncommitted changes: running, the result is not stored")
	}
	start := r.now()
	cmd := exec.CommandContext(ctx, "sh", "-c", st.Check.Run) //nolint:gosec // G204: the command a check names in the repository's own checks file
	res := r.execute(w, name, r.Dir, cmd, start, nil)
	if res.Err != nil {
		return res
	}
	took := res.Took
	if err := r.Record(ctx, st, start, took); err != nil {
		w.line(name, fmt.Sprintf("passed, but the verdict was not stored: %v", err))
	} else {
		res.Stored = st.Clean && r.Store != nil
	}
	w.line(name, fmt.Sprintf("pass in %s", took.Round(time.Millisecond)))
	return res
}

// Plan is the states of the checks, and the misses' names and needs.
type Plan struct {
	States []State
	Misses []string
	Needs  []string
	// DocsOnly is true when no missed check needs the CI image (Check.NoImage on each).
	DocsOnly bool
}

// Plan looks up every check without running any.
func (r *Repo) Plan(ctx context.Context, f *File, checks []Check) (Plan, error) {
	p := Plan{DocsOnly: true}
	needs := map[string]bool{}
	for _, c := range checks {
		st, err := r.State(ctx, f, c)
		if err != nil {
			return Plan{}, fmt.Errorf("check %s: %w", c.Name, err)
		}
		p.States = append(p.States, st)
		if st.Hit == nil && st.Skip == "" {
			p.Misses = append(p.Misses, c.Name)
			if !c.NoImage {
				p.DocsOnly = false
			}
			for _, n := range c.Needs {
				needs[n] = true
			}
		}
	}
	for n := range needs {
		p.Needs = append(p.Needs, n)
	}
	sort.Strings(p.Needs)
	return p, nil
}

// GitHubOutput is the plan as GITHUB_OUTPUT lines: misses, needs, and need_<x>=true or
// false for each cache any check names.
func (p Plan) GitHubOutput(f *File) string {
	var b strings.Builder
	fmt.Fprintf(&b, "misses=%s\n", strings.Join(p.Misses, " "))
	fmt.Fprintf(&b, "needs=%s\n", strings.Join(p.Needs, " "))
	fmt.Fprintf(&b, "docs_only=%t\n", p.DocsOnly)
	var all []string
	for _, c := range f.Checks {
		for _, n := range c.Needs {
			if !slices.Contains(all, n) {
				all = append(all, n)
			}
		}
	}
	sort.Strings(all)
	for _, n := range all {
		fmt.Fprintf(&b, "need_%s=%t\n", n, slices.Contains(p.Needs, n))
	}
	return b.String()
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// prefixed writes whole lines from several checks to one writer, each with its name.
type prefixed struct {
	mu  sync.Mutex
	out io.Writer
}

func (p *prefixed) line(name, s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintf(p.out, "%s | %s\n", name, s)
}

func (p *prefixed) writer(name string) *lineWriter {
	return &lineWriter{p: p, name: name}
}

// lineWriter buffers a partial line until its newline, so lines never interleave.
type lineWriter struct {
	p    *prefixed
	name string
	mu   sync.Mutex
	buf  []byte
	// see, when set, is shown each line.
	see func(string)
}

func (l *lineWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, b...)
	for {
		i := slices.Index(l.buf, '\n')
		if i < 0 {
			break
		}
		l.line(string(l.buf[:i]))
		l.buf = l.buf[i+1:]
	}
	return len(b), nil
}

func (l *lineWriter) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) > 0 {
		l.line(string(l.buf))
		l.buf = nil
	}
}

func (l *lineWriter) line(s string) {
	if l.see != nil {
		l.see(s)
	}
	l.p.line(l.name, s)
}

// Mtime sets the modification time of every tracked regular file to the time of the last
// commit that changed it, so a fresh clone of a commit gives every file the same time on
// every machine. Go's test cache keys the files a test opens by time and size, so without
// this a fresh checkout misses every cached test that reads a file. Files the history walk
// does not reach keep their time. It returns the number of files set.
func (r *Repo) Mtime(ctx context.Context) (int, error) {
	listed, err := r.git(ctx, "ls-files", "-z")
	if err != nil {
		return 0, err
	}
	left := map[string]bool{}
	for p := range strings.SplitSeq(strings.TrimSuffix(string(listed), "\x00"), "\x00") {
		if p != "" {
			left[p] = true
		}
	}
	cmd := exec.CommandContext(ctx, "git", "-C", r.Dir, "-c", "core.quotepath=off", //nolint:gosec // G204: git with fixed arguments
		"log", "--format=@@%ct", "--name-only", "--no-renames", "HEAD")
	cmd.Env = childenv.Strip(os.Environ())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	n := 0
	var when time.Time
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for len(left) > 0 && sc.Scan() {
		line := sc.Text()
		if ts, ok := strings.CutPrefix(line, "@@"); ok {
			var sec int64
			if _, err := fmt.Sscan(ts, &sec); err == nil {
				when = time.Unix(sec, 0)
			}
			continue
		}
		if !left[line] {
			continue
		}
		delete(left, line)
		p := r.Dir + string(os.PathSeparator) + line
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if err := os.Chtimes(p, when, when); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return n, err
		}
		n++
	}
	// Stopping early leaves git writing to a closed pipe; that end is expected.
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err := sc.Err(); err != nil {
		return n, err
	}
	return n, nil
}
