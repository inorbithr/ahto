package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Job is one command RunJobs runs: its arguments as given, never through a shell.
type Job struct {
	// Name prefixes each output line.
	Name string
	// Dir is relative to the repository root; "" is the root.
	Dir  string
	Args []string
}

// Line is the job as a line a POSIX shell runs the same way: `cd DIR && ` when it has
// a directory, then each argument, single-quoted when it holds anything a shell reads.
func (j Job) Line() string {
	var b strings.Builder
	if j.Dir != "" {
		b.WriteString("cd ")
		b.WriteString(shellQuote(j.Dir))
		b.WriteString(" && ")
	}
	for i, a := range j.Args {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(shellQuote(a))
	}
	return b.String()
}

// shellQuote leaves a word of letters, digits and -_./=:@+, as it is, and single-quotes
// anything else; a quote inside closes the quoting, is escaped and reopens it.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("-_./=:@+,", r)
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// errNoArgs is a job with nothing to run.
var errNoArgs = errors.New("the job has no command")

// RunJobs runs the jobs, up to n at a time, in the repository's check environment, each
// output line prefixed with the job's name. Nothing is stored: a job has no inputs to key
// a verdict on. The results are in the order given.
func (r *Repo) RunJobs(ctx context.Context, list []Job, n int, out io.Writer) []Result {
	if n < 1 {
		n = 1
	}
	w := &prefixed{out: out}
	results := make([]Result, len(list))
	slots := make(chan struct{}, n)
	var wg sync.WaitGroup
	for i, j := range list {
		if len(j.Args) == 0 {
			results[i] = Result{Name: j.Name, Outcome: "fail", Err: errNoArgs}
			w.line(j.Name, "FAIL: "+errNoArgs.Error())
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			start := r.now()
			cmd := exec.CommandContext(ctx, j.Args[0], j.Args[1:]...) //nolint:gosec // G204: a test runner the caller planned from the repository's own tests; no shell
			res := r.execute(w, j.Name, filepath.Join(r.Dir, j.Dir), cmd, start)
			if res.Err == nil {
				w.line(j.Name, fmt.Sprintf("pass in %s", res.Took.Round(time.Millisecond)))
			}
			results[i] = res
		}()
	}
	wg.Wait()
	return results
}

// execute runs cmd in dir with the check environment, its output prefixed with name, and
// says when it failed. It is the one place a check or a job is started.
func (r *Repo) execute(w *prefixed, name, dir string, cmd *exec.Cmd, start time.Time) Result {
	cmd.Dir = dir
	cmd.Env = r.environ()
	pw := w.writer(name)
	cmd.Stdout, cmd.Stderr = pw, pw
	err := cmd.Run()
	pw.flush()
	took := r.now().Sub(start)
	res := Result{Name: name, Outcome: "pass", Took: took}
	if err != nil {
		res.Outcome, res.Err = "fail", err
		w.line(name, fmt.Sprintf("FAIL after %s: %v", took.Round(time.Millisecond), err))
	}
	return res
}
