package depwatch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/cas"
	"github.com/inorbithr/ahto/src/check"
	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/workspace"
)

// The train (atlas/rfc/0027, chunk 2): the updates Plan proposes past their cooldown,
// applied one commit each with the ecosystem's own tool in an export of the commit, and
// proved with the repository's own checks (ci/checks.json), only the ones an update
// changes. A failing batch is split in halves until the update that breaks it is found;
// the rest is the train. Nothing leaves the export: no push, no pull request.

// ApplyOptions is what Apply needs.
type ApplyOptions struct {
	// Repo names the repository in the report.
	Repo string
	// Source is the repository the export borrows its objects from (the lake's mirror),
	// and Commit the commit it checks out.
	Source string
	Commit git.OID
	// Updates are the plan's; pending ones are left out and majors are held.
	Updates []Update
	// Dir is the export: an empty or absent folder.
	Dir       string
	Workspace *workspace.Workspace
	// Checks is the checks file inside the export; ci/checks.json when empty. A
	// repository without one gets no checks: every update that applies goes in.
	Checks string
	// Jobs is how many checks run at once (1 when below).
	Jobs int
	// Each also tries every update alone before the batch, to measure them.
	Each bool
	// Out takes the checks' output; nil drops it.
	Out io.Writer
	// Exec runs git and the tools; nil is the real one.
	Exec Exec
	// Env is the environment the tools and the checks start from; nil is CleanEnv of the
	// process's.
	Env []string
	// ActionsBase is where the actions' repositories live; https://github.com when empty.
	ActionsBase string
	Now         func() time.Time
}

// ApplyReport is the train and how it was found.
type ApplyReport struct {
	Repo string `json:"repo"`
	// Base is the commit the export started from; Head the train's last commit in it.
	Base     string    `json:"base"`
	Head     string    `json:"head,omitempty"`
	Dir      string    `json:"dir"`
	Checks   string    `json:"checks,omitempty"`
	Train    []Update  `json:"train"`
	Breakers []Breaker `json:"breakers"`
	// Held are the majors: each is its own item (RFC 0027, step F).
	Held []Update `json:"held"`
	// Pending counts the updates still in their cooldown, left out.
	Pending int     `json:"pending"`
	Trials  []Trial `json:"trials"`
	// Diff is the train, base to Head, as git diff prints it.
	Diff    string  `json:"diff,omitempty"`
	Seconds float64 `json:"seconds"`
}

// Breaker is an update left out of the train, with why.
type Breaker struct {
	Update
	Reason string `json:"reason"`
}

// Trial is one try of a set of updates from the base: each applied and committed, then
// the checks whose inputs changed.
type Trial struct {
	Updates []string `json:"updates"`
	// Alone marks a try of one update made to measure it (ApplyOptions.Each).
	Alone   bool       `json:"alone,omitempty"`
	Applied []Applied  `json:"applied"`
	Checks  []CheckRun `json:"checks"`
	// Unchanged counts the checks whose inputs the updates left as they were: not run.
	Unchanged    int     `json:"unchanged"`
	ApplySeconds float64 `json:"apply_seconds"`
	CheckSeconds float64 `json:"check_seconds"`
	Pass         bool    `json:"pass"`
}

// Applied is one update in a trial.
type Applied struct {
	Update  string   `json:"update"`
	Seconds float64  `json:"seconds"`
	Files   []string `json:"files,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// CheckRun is one check in a trial.
type CheckRun struct {
	Name    string  `json:"name"`
	Outcome string  `json:"outcome"`
	Seconds float64 `json:"seconds"`
}

// Label names an update in a report: "Go golang.org/x/mod v0.20.0 to v0.21.0".
func (u Update) Label() string {
	return u.Ecosystem + " " + u.Name + " " + u.From + " to " + u.To
}

// envKeep are the variables CleanEnv keeps by name; envPrefixes by prefix.
var (
	envKeep     = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "TMP", "TEMP", "TERM", "LANG", "TZ", "CC", "CXX", "SYSTEMROOT", "COMSPEC", "PATHEXT"}
	envPrefixes = []string{"LC_", "XDG_", "GO", "CGO_", "MISE_"}
	envSecret   = []string{"TOKEN", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH", "COOKIE", "SESSION", "_KEY", "PRIVATE"}
)

// CleanEnv keeps of environ what a build needs (the path, home, locale, temp, Go, cgo,
// XDG and mise settings) and drops everything else, and any name that reads as a
// secret (MISE_GITHUB_TOKEN, GOAUTH): the export's tools and checks get no token.
func CleanEnv(environ []string) []string {
	var out []string
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		up := strings.ToUpper(k)
		keep := slices.Contains(envKeep, up)
		for _, p := range envPrefixes {
			keep = keep || strings.HasPrefix(up, p)
		}
		for _, s := range envSecret {
			keep = keep && !strings.Contains(up, s)
		}
		if keep {
			out = append(out, kv)
		}
	}
	return out
}

// trainer builds one train.
type trainer struct {
	o      ApplyOptions
	exec   Exec
	dir    string
	base   git.OID
	env    []string
	date   string
	mise   bool
	file   *check.File
	checks []check.Check
	repo   *check.Repo
	keys   map[string]string
	rep    *ApplyReport
	broken map[string]bool
	// failed are the checks that failed in the last trial.
	failed []string
}

// Apply exports the commit, builds the train and returns it. The export is left in
// o.Dir with the train committed on a detached HEAD; the caller removes it.
func Apply(ctx context.Context, o ApplyOptions) (*ApplyReport, error) {
	if o.Workspace == nil {
		return nil, errors.New("depwatch: apply needs a workspace")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	start := o.Now()
	base, err := o.Workspace.Export(ctx, o.Source, string(o.Commit), o.Dir)
	if err != nil {
		return nil, err
	}
	t := &trainer{o: o, exec: o.Exec, dir: o.Dir, base: base, broken: map[string]bool{},
		date: start.UTC().Format(time.RFC3339),
		rep:  &ApplyReport{Repo: o.Repo, Base: string(base), Dir: o.Dir, Train: []Update{}, Breakers: []Breaker{}, Held: []Update{}}}
	if t.exec == nil {
		t.exec = runIn
	}
	env := o.Env
	if env == nil {
		env = CleanEnv(os.Environ())
	}
	// CI is set as in CI: the repository's install hooks stay off. The export's own
	// mise.toml is trusted, as the checkout of a CI run is.
	t.env = append(slices.Clone(env), "CI=true", "GIT_TERMINAL_PROMPT=0", "MISE_YES=1", "MISE_TRUSTED_CONFIG_PATHS="+o.Dir)
	for _, n := range []string{"mise.toml", ".mise.toml"} {
		if _, err := os.Stat(filepath.Join(o.Dir, n)); err == nil {
			t.mise = true
		}
	}
	if err := t.loadChecks(ctx); err != nil {
		return nil, err
	}
	var cands []Update
	for _, u := range o.Updates {
		switch {
		case u.Pending:
			t.rep.Pending++
		case u.Kind == Major:
			t.rep.Held = append(t.rep.Held, u)
		default:
			cands = append(cands, u)
		}
	}
	if o.Each && len(cands) > 1 {
		for _, u := range cands {
			if _, err := t.trial(ctx, []Update{u}, true); err != nil {
				return nil, err
			}
		}
	}
	train, err := t.build(ctx, t.live(cands))
	if err != nil {
		return nil, err
	}
	t.rep.Train = append(t.rep.Train, train...)
	if len(train) > 0 {
		if last := t.rep.Trials[len(t.rep.Trials)-1]; !slices.Equal(last.Updates, labels(train)) || last.Alone {
			// The last try was a half: put the train back (its checks are stored).
			if _, err := t.trial(ctx, train, false); err != nil {
				return nil, err
			}
		}
	} else if err := t.reset(ctx); err != nil {
		return nil, err
	}
	head, err := t.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	if h := strings.TrimSpace(string(head)); h != string(base) {
		t.rep.Head = h
		diff, err := t.git(ctx, "diff", "--binary", "--no-color", "--no-ext-diff", string(base), h)
		if err != nil {
			return nil, err
		}
		t.rep.Diff = string(diff)
	}
	t.rep.Seconds = seconds(o.Now().Sub(start))
	return t.rep, nil
}

// build tries cands, and while the batch fails, takes out what breaks it.
func (t *trainer) build(ctx context.Context, cands []Update) ([]Update, error) {
	for round := 0; len(cands) > 0; round++ {
		pass, err := t.trial(ctx, cands, false)
		if err != nil {
			return nil, err
		}
		cands = t.live(cands)
		if pass || len(cands) == 0 {
			return cands, nil
		}
		if round > len(t.o.Updates) { // cannot happen: every round takes one out
			return nil, errors.New("depwatch: the train does not settle")
		}
		if _, err := t.isolate(ctx, cands); err != nil {
			return nil, err
		}
		cands = t.live(cands)
	}
	return nil, nil
}

// isolate finds the updates that break set, which just failed, by trying its halves:
// a half that fails is split again down to one update. When both halves pass alone, the
// set breaks only together and goes out whole.
func (t *trainer) isolate(ctx context.Context, set []Update) ([]Update, error) {
	if len(set) == 1 {
		t.breaker(set[0], "checks failed: "+strings.Join(t.failed, ", "))
		return set, nil
	}
	whole := strings.Join(t.failed, ", ")
	h := len(set) / 2
	var bad []Update
	failed := false
	for _, half := range [][]Update{set[:h], set[h:]} {
		half = t.live(half)
		if len(half) == 0 {
			continue
		}
		pass, err := t.trial(ctx, half, false)
		if err != nil {
			return nil, err
		}
		if half = t.live(half); pass || len(half) == 0 {
			continue
		}
		failed = true
		b, err := t.isolate(ctx, half)
		if err != nil {
			return nil, err
		}
		bad = append(bad, b...)
	}
	if !failed {
		for _, u := range t.live(set) {
			t.breaker(u, fmt.Sprintf("checks failed (%s) only with %d others together", whole, len(set)-1))
			bad = append(bad, u)
		}
	}
	return bad, nil
}

// trial applies set from the base, one commit per update, and runs the checks the
// updates changed. An update that does not apply is a breaker and is left out.
func (t *trainer) trial(ctx context.Context, set []Update, alone bool) (bool, error) {
	if err := t.reset(ctx); err != nil {
		return false, err
	}
	tr := Trial{Updates: labels(set), Alone: alone, Applied: []Applied{}, Checks: []CheckRun{}}
	start := t.o.Now()
	applied := 0
	for _, u := range set {
		at := t.o.Now()
		files, err := t.applyOne(ctx, u)
		a := Applied{Update: u.Label(), Seconds: seconds(t.o.Now().Sub(at)), Files: files}
		if err != nil {
			a.Error = err.Error()
			if !alone {
				t.breaker(u, "does not apply: "+err.Error())
			}
			if _, rerr := t.git(ctx, "reset", "-q", "--hard", "HEAD"); rerr != nil {
				return false, rerr
			}
			if _, rerr := t.git(ctx, "clean", "-fdq"); rerr != nil {
				return false, rerr
			}
		} else {
			applied++
		}
		tr.Applied = append(tr.Applied, a)
	}
	tr.ApplySeconds = seconds(t.o.Now().Sub(start))
	tr.Pass = true
	t.failed = nil
	if applied > 0 && t.file != nil {
		var run []check.Check
		for _, c := range t.checks {
			st, err := t.repo.State(ctx, t.file, c)
			if err != nil {
				return false, err
			}
			if st.Key == t.keys[c.Name] {
				tr.Unchanged++
				continue
			}
			run = append(run, c)
		}
		out := t.o.Out
		if out == nil {
			out = io.Discard
		}
		at := t.o.Now()
		res, err := t.repo.Run(ctx, t.file, run, max(t.o.Jobs, 1), out)
		if err != nil {
			return false, err
		}
		tr.CheckSeconds = seconds(t.o.Now().Sub(at))
		for _, r := range res {
			tr.Checks = append(tr.Checks, CheckRun{Name: r.Name, Outcome: r.Outcome, Seconds: seconds(r.Took)})
			if r.Outcome == "fail" {
				tr.Pass = false
				t.failed = append(t.failed, r.Name)
			}
		}
	}
	if applied == 0 && !alone {
		tr.Pass = len(set) == 0
	}
	t.rep.Trials = append(t.rep.Trials, tr)
	return tr.Pass, nil
}

// loadChecks reads the checks file and the base's keys, and opens the verdict store, in
// the export's git folder: a pass is stored by its inputs, so the same tree is not
// checked twice.
func (t *trainer) loadChecks(ctx context.Context) error {
	name := t.o.Checks
	if name == "" {
		name = path.Join("ci", "checks.json")
	}
	p := filepath.Join(t.dir, filepath.FromSlash(name))
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	f, err := check.Load(p)
	if err != nil {
		return err
	}
	cs, err := f.Select(nil)
	if err != nil {
		return err
	}
	store, err := cas.Open(filepath.Join(t.dir, ".git", "ahto-check"), cas.Options{})
	if err != nil {
		return err
	}
	t.file, t.checks, t.rep.Checks = f, cs, name
	t.repo = &check.Repo{Dir: t.dir, Store: store, Now: t.o.Now, Env: t.env}
	t.keys = map[string]string{}
	for _, c := range cs {
		st, err := t.repo.State(ctx, f, c)
		if err != nil {
			return err
		}
		t.keys[c.Name] = st.Key
	}
	return nil
}

// applyOne applies u to the export and commits it, and returns the files it changed.
func (t *trainer) applyOne(ctx context.Context, u Update) ([]string, error) {
	var err error
	switch u.Ecosystem {
	case deps.Go:
		dir := t.manifestDir(u, "go.mod")
		if _, err = t.tool(ctx, dir, "go", "get", u.Name+"@"+u.To); err == nil {
			_, err = t.tool(ctx, dir, "go", "mod", "tidy")
		}
	case deps.NPM:
		err = t.applyNPM(ctx, u)
	case deps.Mise:
		err = t.applyMise(ctx, u)
	case deps.Actions:
		err = t.applyActions(ctx, u)
	default:
		err = fmt.Errorf("ahto does not apply %s updates yet", u.Ecosystem)
	}
	if err != nil {
		return nil, err
	}
	if _, err := t.git(ctx, "add", "-A"); err != nil {
		return nil, err
	}
	files, err := t.git(ctx, "diff", "--cached", "--name-only", "-z")
	if err != nil {
		return nil, err
	}
	names := strings.Split(strings.TrimRight(string(files), "\x00"), "\x00")
	if len(files) == 0 {
		return nil, errors.New("it changed no file")
	}
	if _, err := t.git(ctx, "commit", "-q", "--no-verify", "-m", "deps: "+u.Label()); err != nil {
		return nil, err
	}
	return names, nil
}

// manifestDir is the export folder of the first of u's files named one of bases, else the
// root. A path that leads out of the export is skipped.
func (t *trainer) manifestDir(u Update, bases ...string) string {
	for _, p := range u.Paths {
		if slices.Contains(bases, path.Base(p)) && filepath.IsLocal(filepath.FromSlash(path.Dir(p))) {
			return filepath.Join(t.dir, filepath.FromSlash(path.Dir(p)))
		}
	}
	return t.dir
}

// applyNPM moves u in the pnpm lockfile and package.json next to its manifest, without
// installing anything and with no install script run.
func (t *trainer) applyNPM(ctx context.Context, u Update) error {
	dir := t.manifestDir(u, "package.json", "pnpm-lock.yaml") // the planner names the lockfile
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "pnpm-lock.yaml")); err == nil {
			break
		}
		if d == t.dir || !strings.HasPrefix(d, t.dir) {
			return errors.New("no pnpm-lock.yaml: ahto applies npm updates with pnpm only")
		}
	}
	_, err := t.tool(ctx, dir, "pnpm", "update", "--lockfile-only", "--ignore-scripts", u.Name+"@"+u.To)
	return err
}

// applyMise moves the tool in each mise.toml of u and locks it with `mise lock`, which
// resolves the version's checksums and URLs without installing the tool (`mise upgrade`
// installs it, and runs the repository's install hooks).
func (t *trainer) applyMise(ctx context.Context, u Update) error {
	n := 0
	for _, p := range u.Paths {
		k, err := t.edit(p, func(data []byte) ([]byte, int, error) {
			out, ok := deps.SetMise(data, u.Name, u.From, u.To)
			if !ok {
				return nil, 0, nil
			}
			return out, 1, nil
		})
		if err != nil {
			return err
		}
		if k == 0 {
			continue
		}
		n++
		f := filepath.Join(t.dir, filepath.FromSlash(p))
		if _, err := os.Stat(filepath.Join(filepath.Dir(f), "mise.lock")); err == nil {
			if _, err := t.exec(ctx, filepath.Dir(f), t.env, "mise", "lock", u.Name); err != nil {
				return err
			}
		}
	}
	if n == 0 {
		return fmt.Errorf("%s = %q is not in %s", u.Name, u.From, strings.Join(u.Paths, ", "))
	}
	return nil
}

// edit rewrites the file at the repository path p with fn, which says how many places it
// changed. The path comes from the lake, so it is opened under the export's root: a path
// that leads out of the export (.., a symlink) is refused.
func (t *trainer) edit(p string, fn func([]byte) ([]byte, int, error)) (int, error) {
	root, err := os.OpenRoot(t.dir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	name := filepath.FromSlash(p)
	data, err := root.ReadFile(name)
	if err != nil {
		return 0, err
	}
	out, n, err := fn(data)
	if err != nil || n == 0 {
		return 0, err
	}
	return n, root.WriteFile(name, out, 0o600)
}

// applyActions moves the action's `uses:` in each workflow of u. A commit pin moves to
// the commit the new tag names (git ls-remote, the annotated tag peeled).
func (t *trainer) applyActions(ctx context.Context, u Update) error {
	base := strings.TrimSuffix(t.o.ActionsBase, "/")
	if base == "" {
		base = "https://github.com"
	}
	var sha string
	resolve := func() (string, error) {
		if sha != "" {
			return sha, nil
		}
		ref := "refs/tags/" + u.To
		out, err := t.git(ctx, "ls-remote", "--tags", base+"/"+u.Name, ref, ref+"^{}")
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) != 2 {
				continue
			}
			switch f[1] {
			case ref + "^{}":
				sha = f[0]
			case ref:
				if sha == "" {
					sha = f[0]
				}
			}
		}
		if sha == "" {
			return "", fmt.Errorf("%s has no tag %s", u.Name, u.To)
		}
		return sha, nil
	}
	n := 0
	for _, p := range u.Paths {
		k, err := t.edit(p, func(data []byte) ([]byte, int, error) {
			return deps.RewriteUses(data, u.Name, u.From, u.To, resolve)
		})
		if err != nil {
			return err
		}
		n += k
	}
	if n == 0 {
		return fmt.Errorf("%s@%s is not in %s", u.Name, u.From, strings.Join(u.Paths, ", "))
	}
	return nil
}

// tool runs a tool the repository pins: through `mise exec` when the export has a
// mise.toml, so the versions it names run, else from the PATH.
func (t *trainer) tool(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if t.mise {
		return t.exec(ctx, dir, t.env, "mise", append([]string{"exec", "--", name}, args...)...)
	}
	return t.exec(ctx, dir, t.env, name, args...)
}

// git runs git in the export: no hooks, no signing, none of the user's or the system's
// git config (no credential helper, no url rewrite that carries a token), and commits
// whose author and dates are fixed for the run, so the same updates make the same commits.
func (t *trainer) git(ctx context.Context, args ...string) ([]byte, error) {
	env := append(slices.Clone(t.env), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=ahto", "GIT_AUTHOR_EMAIL=deps@ahto.invalid",
		"GIT_COMMITTER_NAME=ahto", "GIT_COMMITTER_EMAIL=deps@ahto.invalid",
		"GIT_AUTHOR_DATE="+t.date, "GIT_COMMITTER_DATE="+t.date)
	pre := []string{"-c", "core.hooksPath=" + filepath.Join(t.dir, ".git", "no-hooks"), "-c", "commit.gpgsign=false"}
	return t.exec(ctx, t.dir, env, "git", append(pre, args...)...)
}

// reset puts the export back at the base; ignored files (caches, node_modules) stay.
func (t *trainer) reset(ctx context.Context) error {
	if _, err := t.git(ctx, "reset", "-q", "--hard", string(t.base)); err != nil {
		return err
	}
	_, err := t.git(ctx, "clean", "-fdq")
	return err
}

func (t *trainer) breaker(u Update, why string) {
	if t.broken[u.Label()] {
		return
	}
	t.broken[u.Label()] = true
	t.rep.Breakers = append(t.rep.Breakers, Breaker{Update: u, Reason: why})
}

// live is set without the breakers found so far.
func (t *trainer) live(set []Update) []Update {
	var out []Update
	for _, u := range set {
		if !t.broken[u.Label()] {
			out = append(out, u)
		}
	}
	return out
}

func labels(set []Update) []string {
	out := make([]string, len(set))
	for i, u := range set {
		out[i] = u.Label()
	}
	return out
}

func seconds(d time.Duration) float64 { return d.Round(time.Millisecond).Seconds() }
