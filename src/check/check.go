// Package check runs a repository's checks (format, vet, lint, tests, ...) and remembers
// each pass, so a check whose inputs did not change is not run again (atlas/studies/0018).
//
// A check names a command and the git pathspecs it reads. Its key is the sha256 of the
// check itself, the platform, an optional salt and `git ls-files -s` over those pathspecs,
// so the key changes exactly when a tracked input changes. A pass is stored as a small
// JSON verdict in a content-addressed store (src/cas) and bound to the key. A failure is
// never stored, and a check whose inputs hold uncommitted or untracked changes runs
// without being stored, so a verdict always describes committed files.
package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/cas"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/digest"
)

// keyVersion changes when the key's parts change, so old verdicts stop matching.
const keyVersion = "ahto-check/1"

// File is a checks definitions file (ci/checks.json).
type File struct {
	// Groups are named pathspec lists; an input "@name" stands for the group.
	Groups map[string][]string `json:"groups,omitempty"`
	Checks []Check             `json:"checks"`
	// Env names the variables of the caller's environment the checks need beyond the
	// build basics (PATH, HOME, Go and mise settings): a token a check reads, say.
	// Names only; the values come from the caller's environment.
	Env []string `json:"env,omitempty"`
}

// Check is one command and the inputs it reads.
type Check struct {
	Name string `json:"name"`
	// Run is the command, run with `sh -c` in the repository root.
	Run string `json:"run"`
	// Inputs are git pathspecs, relative to the repository root, or "@group".
	Inputs []string `json:"inputs"`
	// Salt adds to the key: "daily" (the UTC date, for checks against data that changes
	// on its own, such as the vulnerability database) or "commit" (HEAD, for checks that
	// read the history, such as a secrets scan of every commit).
	Salt string `json:"salt,omitempty"`
	// After names checks that start first when both run (they share a cache).
	After []string `json:"after,omitempty"`
	// Needs names the caches a run of this check uses, for `plan` ("go", "lint").
	Needs []string `json:"needs,omitempty"`
	// NoImage marks a check that runs without the CI image (it needs node, pnpm, gitleaks or
	// nothing). `plan` writes docs_only=true when every missed check has it.
	NoImage bool `json:"no_image,omitempty"`
}

// Verdict is what a pass stores.
type Verdict struct {
	Check   string    `json:"check"`
	Key     string    `json:"key"`
	Commit  string    `json:"commit"`
	Ran     time.Time `json:"ran"`
	Seconds float64   `json:"seconds"`
}

// Load reads and validates a definitions file.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, n := range f.Env {
		if n == "" || strings.ContainsAny(n, "=*") {
			return nil, fmt.Errorf("%s: env names variables, not %q", path, n)
		}
	}
	seen := map[string]bool{}
	for _, c := range f.Checks {
		switch {
		case c.Name == "" || c.Run == "":
			return nil, fmt.Errorf("%s: a check needs a name and a run command", path)
		case seen[c.Name]:
			return nil, fmt.Errorf("%s: check %q is defined twice", path, c.Name)
		case len(c.Inputs) == 0:
			return nil, fmt.Errorf("%s: check %q has no inputs", path, c.Name)
		case c.Salt != "" && c.Salt != "daily" && c.Salt != "commit":
			return nil, fmt.Errorf("%s: check %q: salt is daily or commit, not %q", path, c.Name, c.Salt)
		}
		seen[c.Name] = true
		for _, in := range c.Inputs {
			if g, ok := strings.CutPrefix(in, "@"); ok && f.Groups[g] == nil {
				return nil, fmt.Errorf("%s: check %q: no group %q", path, c.Name, g)
			}
		}
	}
	for _, c := range f.Checks {
		for _, a := range c.After {
			if !seen[a] {
				return nil, fmt.Errorf("%s: check %q runs after %q, which is not defined", path, c.Name, a)
			}
		}
	}
	return &f, nil
}

// Select is the named checks in file order, or all of them when names is empty.
func (f *File) Select(names []string) ([]Check, error) {
	if len(names) == 0 {
		return slices.Clone(f.Checks), nil
	}
	var out []Check
	for _, n := range names {
		i := slices.IndexFunc(f.Checks, func(c Check) bool { return c.Name == n })
		if i < 0 {
			return nil, fmt.Errorf("no check %q", n)
		}
		if !slices.ContainsFunc(out, func(c Check) bool { return c.Name == n }) {
			out = append(out, f.Checks[i])
		}
	}
	return out, nil
}

// pathspecs is the check's inputs with groups expanded.
func (f *File) pathspecs(c Check) []string {
	var out []string
	for _, in := range c.Inputs {
		if g, ok := strings.CutPrefix(in, "@"); ok {
			out = append(out, f.Groups[g]...)
			continue
		}
		out = append(out, in)
	}
	return out
}

// Repo is a git work tree and the store of its verdicts.
type Repo struct {
	// Dir is the root of the work tree.
	Dir string
	// Store holds the verdicts; nil runs every check and stores nothing.
	Store *cas.Store
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Env is the environment a check runs in; nil is childenv.Tools of the process's
	// with the variables Pass names.
	Env []string
	// Pass are the extra variable names a check gets from the process's environment
	// (the checks file's env list).
	Pass []string
	// Base is the commit a pull request's merge commit started from (its first parent,
	// the base branch tip). When set, a check whose inputs are the same at Base and at HEAD
	// is skipped: main's own run owns it. See PullRequestBase.
	Base string
	// Procs, when above 0, is the GOMAXPROCS each check gets unless its environment sets
	// one. ShareMachine sets it off CI.
	Procs int
	// NoFetch keeps git from asking a remote for a missing object: the export of an update
	// train is complete.
	NoFetch bool
}

// PullRequestBase is "HEAD^1" when HEAD is a merge commit with two parents, which is what
// GitHub checks out for a pull_request event (refs/pull/N/merge: the base tip, then the
// head), and "" when it is not, or when the parents cannot be read (a shallow fetch, a
// plain commit). The empty answer runs every check, as before.
func (r *Repo) PullRequestBase(ctx context.Context) string {
	out, err := r.git(ctx, "rev-list", "--parents", "-n", "1", "HEAD")
	if err != nil || len(strings.Fields(string(out))) != 3 {
		return ""
	}
	// A shallow fetch can name a parent it does not hold; the parent must be readable.
	for _, p := range []string{"HEAD^1^{commit}", "HEAD^2^{commit}"} {
		if _, err := r.git(ctx, "rev-parse", "--verify", "--quiet", p); err != nil {
			return ""
		}
	}
	return "HEAD^1"
}

// pullRequestInfra are the paths that define how checks run: the checks file, the image, the
// cache script, the workflows and this package. A pull request that touches any of them
// changes what every check means, so no check is skipped (the go group excludes ci/ and
// .github, so path equality alone would miss them).
var pullRequestInfra = []string{"ci", ".github/workflows", "src/check", "entrypoint/check"}

// SkipBase is the base commit for skipping on this run, and a line for stderr saying why
// there is none. Only a pull_request event gets one; the event is the caller's, so tests
// pass it. It is empty, and everything runs, when HEAD has no readable merge parents, when
// the pull request changes how checks run (pullRequestInfra), or when git cannot say.
func (r *Repo) SkipBase(ctx context.Context, event string) (base, why string) {
	if event != "pull_request" {
		return "", ""
	}
	base = r.PullRequestBase(ctx)
	if base == "" {
		return "", "ahto check: pull request without readable merge parents: running every check"
	}
	out, err := r.git(ctx, append([]string{"diff", "--name-only", "-z", base, "HEAD", "--"}, pullRequestInfra...)...)
	if err != nil {
		return "", "ahto check: cannot compare the pull request with its base: running every check"
	}
	if len(out) != 0 {
		return "", "ahto check: the pull request changes how checks run (ci/, .github/workflows, src/check): running every check"
	}
	return base, ""
}

// skipUnchanged is the reason a check does not run on a pull request: its inputs are the
// same at the base as at HEAD. A check with a commit salt reads the history, so it always
// runs. An error means "cannot tell", never "skip".
func (r *Repo) skipUnchanged(ctx context.Context, f *File, c Check) string {
	if r.Base == "" || c.Salt == "commit" {
		return ""
	}
	out, err := r.git(ctx, append([]string{"diff", "--name-only", "-z", r.Base, "HEAD", "--"}, f.pathspecs(c)...)...)
	if err != nil || len(out) != 0 {
		return ""
	}
	return "unchanged from base; main's CI owns it"
}

// environ is the environment of a check, and of the git commands that read the work tree.
func (r *Repo) environ() []string {
	if r.Env != nil {
		return withProcs(r.Env, r.Procs)
	}
	return withProcs(childenv.Tools(os.Environ(), r.Pass...), r.Procs)
}

func (r *Repo) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Repo) git(ctx context.Context, args ...string) ([]byte, error) {
	cmd := r.gitCmd(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// gitCmd is git in the repository, without the programs its config names and without secrets in
// its environment.
func (r *Repo) gitCmd(ctx context.Context, args ...string) *exec.Cmd {
	pre := append([]string{"-C", r.Dir, "-c", "core.quotepath=off"}, git.QuietArgs...)
	cmd := exec.CommandContext(ctx, "git", append(pre, args...)...) //nolint:gosec // G204: git with arguments this package writes
	cmd.Env = childenv.Tools(os.Environ())
	if r.NoFetch {
		cmd.Env = append(cmd.Env, git.NoLazyFetch)
	}
	return cmd
}

// State is a check's key and whether its inputs match the commit.
type State struct {
	Check Check
	Key   string
	// Clean is false when an input has uncommitted or untracked changes: the check runs
	// and nothing is stored.
	Clean bool
	// Hit is the stored pass for Key, if any.
	Hit *Verdict
	// Skip is why the check does not run on this pull request, when its inputs are the
	// same as the base's; empty otherwise. A skipped check stores nothing.
	Skip string
}

// State works out a check's key and looks up its verdict.
func (r *Repo) State(ctx context.Context, f *File, c Check) (State, error) {
	specs := append([]string{"--"}, f.pathspecs(c)...)
	listed, err := r.git(ctx, append([]string{"ls-files", "-s", "-z"}, specs...)...)
	if err != nil {
		return State{}, err
	}
	status, err := r.git(ctx, append([]string{"status", "--porcelain=v1", "-z", "--untracked-files=all"}, specs...)...)
	if err != nil {
		return State{}, err
	}
	salt := ""
	switch c.Salt {
	case "daily":
		salt = r.now().UTC().Format(time.DateOnly)
	case "commit":
		head, err := r.git(ctx, "rev-parse", "HEAD")
		if err != nil {
			return State{}, err
		}
		salt = strings.TrimSpace(string(head))
	}
	head, err := json.Marshal(struct {
		Version, Name, Run, Salt, Platform string
		Inputs                             []string
	}{keyVersion, c.Name, c.Run, salt, runtime.GOOS + "/" + runtime.GOARCH, f.pathspecs(c)})
	if err != nil {
		return State{}, err
	}
	st := State{Check: c, Key: digest.Hex(digest.Full, head, []byte{0}, listed), Clean: len(status) == 0}
	if st.Clean {
		if st.Skip = r.skipUnchanged(ctx, f, c); st.Skip != "" {
			return st, nil
		}
	}
	if r.Store == nil || !st.Clean {
		return st, nil
	}
	d, err := r.Store.Lookup(ctx, st.Key)
	if errors.Is(err, cas.ErrNotFound) {
		return st, nil
	}
	if err != nil {
		return State{}, err
	}
	rc, _, err := r.Store.Get(ctx, d)
	if errors.Is(err, cas.ErrNotFound) || errors.Is(err, cas.ErrCorrupt) {
		return st, nil
	}
	if err != nil {
		return State{}, err
	}
	defer func() { _ = rc.Close() }()
	var v Verdict
	if err := json.NewDecoder(io.LimitReader(rc, 1<<16)).Decode(&v); err != nil || v.Key != st.Key {
		return st, nil // an unreadable verdict is a miss, never a pass
	}
	st.Hit = &v
	return st, nil
}

// Record stores a pass of a clean check. A second pass of the same key keeps the first.
func (r *Repo) Record(ctx context.Context, st State, ran time.Time, took time.Duration) error {
	if r.Store == nil || !st.Clean {
		return nil
	}
	commit, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	b, err := json.Marshal(Verdict{Check: st.Check.Name, Key: st.Key, Commit: strings.TrimSpace(string(commit)),
		Ran: ran.UTC().Truncate(time.Second), Seconds: took.Round(time.Millisecond).Seconds()})
	if err != nil {
		return err
	}
	d, _, err := r.Store.Put(ctx, bytes.NewReader(b))
	if err != nil {
		return err
	}
	if err := r.Store.Bind(ctx, st.Key, d); err != nil && !errors.Is(err, cas.ErrConflict) {
		return err
	}
	return nil
}
