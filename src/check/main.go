package check

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/cas"
)

// Usage is the help text of `ahto check`.
const Usage = `ahto check: run a repository's checks and skip the ones whose inputs did not change.

  ahto check run [flags] [NAME...]    run the checks with no stored pass (all when no NAME)
  ahto check plan [flags] [NAME...]   say which checks would run; with GITHUB_OUTPUT set,
                                      also write misses=, needs=, docs_only= and need_<cache>= there
  ahto check key [flags] NAME...      print each check's key and whether it is stored
  ahto check mtime                    set each tracked file's time to its last commit
  ahto check jobs                     print the -j default (mise.toml caps mise's jobs with it)
  ahto check affected [flags]         run the tests the change since the base can reach
                                      (ahto check affected --help for its flags)

Flags (before the names):
  -f FILE     the checks file (default ci/checks.json in the repository root)
  -cache DIR  the verdict store (default .cache/ahto-check in the repository root)
  -j N        checks run at once (default the number of CPUs in CI, a quarter of
              them elsewhere, where each check also gets its share of the CPUs)
`

// Main is `ahto check` with args after "check". It returns the exit code.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprint(stdout, Usage)
		return 0
	}
	if args[0] == "jobs" {
		_, _ = fmt.Fprintln(stdout, DefaultJobs())
		return 0
	}
	if err := dispatch(ctx, args[0], args[1:], stdout, stderr); err != nil {
		_, _ = fmt.Fprintln(stderr, "ahto check:", err)
		return 1
	}
	return 0
}

func dispatch(ctx context.Context, sub string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("ahto check "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", "", "the checks file")
	cacheDir := fs.String("cache", "", "the verdict store")
	jobs := fs.Int("j", DefaultJobs(), "checks run at once")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if sub == "affected" {
		return errors.New("affected reads the lake, so it needs the ahto binary: ahto check affected")
	}
	root, err := TopLevel(ctx)
	if err != nil {
		return err
	}
	r := &Repo{Dir: root}
	if sub == "mtime" {
		start := time.Now()
		n, err := r.Mtime(ctx)
		if err == nil {
			_, _ = fmt.Fprintf(stdout, "ahto check mtime: %d files set in %s\n", n, time.Since(start).Round(time.Millisecond))
		}
		return err
	}
	if *file == "" {
		*file = filepath.Join(root, "ci", "checks.json")
	}
	if *cacheDir == "" {
		*cacheDir = filepath.Join(root, ".cache", "ahto-check")
	}
	f, err := Load(*file)
	if err != nil {
		return err
	}
	checks, err := f.Select(fs.Args())
	if err != nil {
		return err
	}
	r.Pass = f.Env
	r.ShareMachine(*jobs)
	// A pull request's checks that read nothing the pull request changed belong to main's
	// own run, which saves their verdicts; a push to main runs them all as before.
	var why string
	if r.Base, why = r.SkipBase(ctx, os.Getenv("GITHUB_EVENT_NAME")); why != "" {
		_, _ = fmt.Fprintln(stderr, why)
	}
	r.Store, err = cas.Open(*cacheDir, cas.Options{MaxBytes: 64 << 20})
	if err != nil {
		return err
	}
	switch sub {
	case "run":
		return runCmd(ctx, r, f, checks, *jobs, stdout)
	case "plan":
		p, err := r.Plan(ctx, f, checks)
		if err != nil {
			return err
		}
		for _, st := range p.States {
			_, _ = fmt.Fprintf(stdout, "%-14s %s\n", st.Check.Name, describe(st))
		}
		_, _ = fmt.Fprintf(stdout, "%d of %d checks would run; caches needed: %s\n", len(p.Misses), len(p.States), orNone(p.Needs))
		if out := os.Getenv("GITHUB_OUTPUT"); out != "" {
			return appendFile(out, p.GitHubOutput(f))
		}
		return nil
	case "key":
		for _, c := range checks {
			st, err := r.State(ctx, f, c)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(stdout, "%s %s %s\n", st.Key, c.Name, describe(st))
		}
		return nil
	}
	return fmt.Errorf("unknown subcommand %q (run, plan, key, mtime, affected)", sub)
}

func runCmd(ctx context.Context, r *Repo, f *File, checks []Check, jobs int, stdout io.Writer) error {
	start := time.Now()
	results, err := r.Run(ctx, f, checks, jobs, stdout)
	if err != nil {
		return err
	}
	var failed []string
	count := map[string]int{}
	var b strings.Builder
	b.WriteString("| check | outcome | seconds |\n|---|---|---|\n")
	for _, res := range results {
		count[res.Outcome]++
		if res.Outcome == "fail" {
			failed = append(failed, res.Name)
		}
		fmt.Fprintf(&b, "| %s | %s | %.1f |\n", res.Name, res.Outcome, res.Took.Seconds())
	}
	_, _ = fmt.Fprintf(stdout, "ahto check: %d cached, %d skipped, %d passed, %d failed in %s\n",
		count["cached"], count["skipped"], count["pass"], count["fail"], time.Since(start).Round(time.Millisecond))
	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		_ = appendFile(p, fmt.Sprintf("### ahto check\n\n%d cached, %d skipped, %d passed, %d failed\n\n%s\n",
			count["cached"], count["skipped"], count["pass"], count["fail"], b.String()))
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

func describe(st State) string {
	switch {
	case st.Skip != "":
		return "skipped (" + st.Skip + ")"
	case st.Hit != nil:
		return fmt.Sprintf("cached (passed at %s in %s)", st.Hit.Ran.Format(time.RFC3339), short(st.Hit.Commit))
	case !st.Clean:
		return "runs (inputs have uncommitted changes)"
	default:
		return "runs"
	}
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, " ")
}

func appendFile(path, s string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G703: the file GitHub names in GITHUB_OUTPUT or GITHUB_STEP_SUMMARY
	if err != nil {
		return err
	}
	if _, err := f.WriteString(s); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
