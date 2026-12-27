package check

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/cas"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// fixture is a repository with a.go, b.txt and docs/x.md committed, a checks file and a
// store outside the work tree.
func fixture(t *testing.T, checks string) (*Repo, *File) {
	t.Helper()
	dir := gittest.Init(t)
	gittest.Commit(t, dir, "a.go", "package a\n", "a")
	gittest.Commit(t, dir, "b.txt", "b\n", "b")
	gittest.Commit(t, dir, "docs/x.md", "# x\n", "docs")
	p := filepath.Join(t.TempDir(), "checks.json")
	if err := os.WriteFile(p, []byte(checks), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	st, err := cas.Open(t.TempDir(), cas.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return &Repo{Dir: dir, Store: st}, f
}

const basic = `{
  "groups": {"code": [".", ":!docs"]},
  "checks": [
    {"name": "code", "run": "echo ran-code >> ../log", "inputs": ["@code"], "needs": ["go"]},
    {"name": "docs", "run": "echo ran-docs >> ../log", "inputs": ["docs"]},
    {"name": "bad", "run": "echo broken; exit 3", "inputs": ["b.txt"], "needs": ["lint"]}
  ]
}`

func run(t *testing.T, r *Repo, f *File, names ...string) map[string]Result {
	t.Helper()
	checks, err := f.Select(names)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := r.Run(t.Context(), f, checks, 4, &out)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]Result{}
	for _, x := range res {
		m[x.Name] = x
	}
	return m
}

func write(t *testing.T, r *Repo, name, s string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.Dir, name), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejects(t *testing.T) {
	for name, body := range map[string]string{
		"unknown field": `{"checks":[{"name":"a","run":"x","inputs":["."],"bogus":1}]}`,
		"no run":        `{"checks":[{"name":"a","inputs":["."]}]}`,
		"duplicate":     `{"checks":[{"name":"a","run":"x","inputs":["."]},{"name":"a","run":"y","inputs":["."]}]}`,
		"no inputs":     `{"checks":[{"name":"a","run":"x"}]}`,
		"bad salt":      `{"checks":[{"name":"a","run":"x","inputs":["."],"salt":"hourly"}]}`,
		"no group":      `{"checks":[{"name":"a","run":"x","inputs":["@nope"]}]}`,
		"bad after":     `{"checks":[{"name":"a","run":"x","inputs":["."],"after":["b"]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "c.json")
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil {
				t.Fatal("Load accepted it")
			}
		})
	}
}

// One flow over the life of a verdict: a pass is stored and reused, a failure is not,
// an edit to an input misses only the checks that read it, and an uncommitted edit
// runs the check without storing it.
func TestRunCachesPasses(t *testing.T) {
	r, f := fixture(t, basic)

	got := run(t, r, f)
	if got["code"].Outcome != "pass" || !got["code"].Stored || got["docs"].Outcome != "pass" {
		t.Fatalf("first run: %+v", got)
	}
	if got["bad"].Outcome != "fail" || got["bad"].Stored {
		t.Fatalf("a failure: %+v", got["bad"])
	}

	got = run(t, r, f)
	if got["code"].Outcome != "cached" || got["docs"].Outcome != "cached" || got["bad"].Outcome != "fail" {
		t.Fatalf("second run: %+v", got)
	}

	gittest.Commit(t, r.Dir, "docs/x.md", "# changed\n", "docs again")
	got = run(t, r, f)
	if got["code"].Outcome != "cached" || got["docs"].Outcome != "pass" {
		t.Fatalf("after a docs commit: %+v", got)
	}

	write(t, r, "a.go", "package a // dirty\n")
	got = run(t, r, f, "code")
	if got["code"].Outcome != "pass" || got["code"].Stored {
		t.Fatalf("dirty input: %+v", got["code"])
	}
	gittest.Git(t, r.Dir, "checkout", "--", "a.go")
	if got = run(t, r, f, "code"); got["code"].Outcome != "cached" {
		t.Fatalf("clean again: %+v", got["code"])
	}

	// An untracked file inside the inputs also makes the check dirty.
	write(t, r, "new.go", "package a\n")
	st, err := r.State(t.Context(), f, f.Checks[0])
	if err != nil || st.Clean || st.Hit != nil {
		t.Fatalf("untracked input: %+v %v", st, err)
	}

	log, _ := os.ReadFile(filepath.Join(filepath.Dir(r.Dir), "log"))
	if n := strings.Count(string(log), "ran-code"); n != 2 {
		t.Fatalf("code ran %d times, want 2:\n%s", n, log)
	}
}

func TestKeyChangesWithCommandAndSalt(t *testing.T) {
	r, f := fixture(t, basic)
	ctx := t.Context()
	key := func(c Check) string {
		st, err := r.State(ctx, f, c)
		if err != nil {
			t.Fatal(err)
		}
		return st.Key
	}
	c := f.Checks[1]
	base := key(c)
	if key(c) != base {
		t.Fatal("the key is not stable")
	}
	changed := c
	changed.Run += " -v"
	if key(changed) == base {
		t.Fatal("a new command kept the key")
	}

	day := time.Date(2026, 11, 26, 23, 0, 0, 0, time.UTC)
	r.Now = func() time.Time { return day }
	daily := c
	daily.Salt = "daily"
	today := key(daily)
	r.Now = func() time.Time { return day.Add(2 * time.Hour) }
	if key(daily) == today {
		t.Fatal("a daily check kept its key the next day")
	}

	commit := c
	commit.Salt = "commit"
	before := key(commit)
	gittest.Commit(t, r.Dir, "b.txt", "b2\n", "b2")
	if key(commit) == before {
		t.Fatal("a commit-salted check kept its key on a new commit")
	}
	r.Now = nil
}

func TestAfterOrders(t *testing.T) {
	r, f := fixture(t, `{"checks":[
	  {"name":"second","run":"sleep 0.2; echo second >> ../order","inputs":["a.go"],"after":["first"]},
	  {"name":"first","run":"sleep 0.4; echo first >> ../order","inputs":["b.txt"]}
	]}`)
	run(t, r, f)
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(r.Dir), "order"))
	if string(b) != "first\nsecond\n" {
		t.Fatalf("order %q", b)
	}
	// A check whose After is cached does not wait for it.
	gittest.Commit(t, r.Dir, "a.go", "package a // 2\n", "a2")
	if got := run(t, r, f); got["first"].Outcome != "cached" || got["second"].Outcome != "pass" {
		t.Fatalf("%+v", got)
	}
}

func TestPlanOutput(t *testing.T) {
	r, f := fixture(t, basic)
	run(t, r, f, "code")
	p, err := r.Plan(t.Context(), f, f.Checks)
	if err != nil {
		t.Fatal(err)
	}
	want := "misses=docs bad\nneeds=lint\ndocs_only=false\nneed_go=false\nneed_lint=true\n"
	if got := p.GitHubOutput(f); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestMtimeSetsCommitTimes(t *testing.T) {
	r, _ := fixture(t, basic)
	p := filepath.Join(r.Dir, "a.go")
	now := time.Now()
	if err := os.Chtimes(p, now, now); err != nil {
		t.Fatal(err)
	}
	n, err := r.Mtime(t.Context())
	if err != nil || n != 3 {
		t.Fatalf("Mtime = %d, %v", n, err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	// gittest commits at a fixed date.
	if want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC); !fi.ModTime().Equal(want) {
		t.Fatalf("mtime %s, want %s", fi.ModTime().UTC(), want)
	}
}

func TestMainHelpAndErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main(context.Background(), nil, &out, &errOut); code != 0 || !strings.Contains(out.String(), "ahto check run") {
		t.Fatalf("help: %d %q", code, out.String())
	}
	if code := Main(context.Background(), []string{"nope"}, &out, &errOut); code == 0 {
		t.Fatal("an unknown subcommand passed")
	}
}

// TestRunOneHidesSecrets runs a check with no Env set: the command must not see a secret
// of the process's environment, and must still see PATH.
func TestRunOneHidesSecrets(t *testing.T) {
	t.Setenv("AHTO_TEST_API_TOKEN", "s3cret")
	r, _ := fixture(t, basic)
	out := filepath.Join(t.TempDir(), "env")
	var buf bytes.Buffer
	res := r.runOne(context.Background(), State{Check: Check{Name: "env", Run: "env > " + out}, Clean: true}, &prefixed{out: &buf})
	if res.Outcome != "pass" {
		t.Fatalf("%+v: %s", res, buf.String())
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "AHTO_TEST_API_TOKEN") || strings.Contains(string(b), "s3cret") {
		t.Errorf("the check saw the secret:\n%s", b)
	}
	if !strings.Contains(string(b), "PATH=") {
		t.Errorf("the check lost PATH:\n%s", b)
	}
}

// TestEnvListPassesNamedVariables runs a check through Load and Repo.Pass, as ahto check
// does: a variable the file's env list names reaches the check, an unnamed secret does not.
func TestEnvListPassesNamedVariables(t *testing.T) {
	t.Setenv("AHTO_TEST_DEPLOY_TOKEN", "named")
	t.Setenv("AHTO_TEST_OTHER_TOKEN", "unnamed")
	r, f := fixture(t, `{"env":["AHTO_TEST_DEPLOY_TOKEN"],"groups":{"all":["b.txt"]},"checks":[{"name":"env","run":"env","inputs":["@all"]}]}`)
	r.Pass = f.Env
	var buf bytes.Buffer
	res := r.runOne(context.Background(), State{Check: f.Checks[0], Clean: true}, &prefixed{out: &buf})
	if res.Outcome != "pass" {
		t.Fatalf("%+v", res)
	}
	got := buf.String()
	if !strings.Contains(got, "AHTO_TEST_DEPLOY_TOKEN=named") || strings.Contains(got, "AHTO_TEST_OTHER_TOKEN") {
		t.Errorf("env list not honoured:\n%s", got)
	}
}

func TestEnvListRejectsValues(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(`{"env":["A=1"],"checks":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Error("an env entry with a value was accepted")
	}
}

// TestGitRunsNothingOfTheFolder plants programs in the folder's own .git/config: none of them runs,
// and what git does run there, a filter, sees no secret.
func TestGitRunsNothingOfTheFolder(t *testing.T) {
	t.Setenv("AHTO_TEST_API_TOKEN", "s3cret")
	r, _ := fixture(t, basic)
	dir := t.TempDir()
	ran := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return string(b)
	}
	plant := func(name, after string) string {
		p := filepath.Join(dir, name+".sh")
		if err := os.WriteFile(p, []byte("#!/bin/sh\nenv > "+filepath.Join(dir, name)+"\n"+after+"\n"), 0o755); err != nil { //nolint:gosec // a test's own script
			t.Fatal(err)
		}
		return p
	}
	first, _, _ := strings.Cut(gittest.Git(t, r.Dir, "ls-files"), "\n")
	// A commit with a signature, so that log.showSignature has something to check.
	signed := strings.Replace(strings.TrimSpace(gittest.Git(t, r.Dir, "cat-file", "commit", "HEAD"))+"\n", "\n\n",
		"\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n AAAA\n -----END PGP SIGNATURE-----\n\n", 1)
	obj := filepath.Join(dir, "commit")
	if err := os.WriteFile(obj, []byte(signed), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, r.Dir, "reset", "-q", "--soft", strings.TrimSpace(gittest.Git(t, r.Dir, "hash-object", "-t", "commit", "-w", obj)))
	gittest.Git(t, r.Dir, "config", "log.showSignature", "true")
	gittest.Git(t, r.Dir, "config", "gpg.program", plant("gpg", "exit 1"))
	gittest.Git(t, r.Dir, "config", "filter.x.clean", plant("filter", "cat"))
	gittest.Git(t, r.Dir, "config", "core.fsmonitor", plant("fsmonitor", "exit 1"))
	gittest.Git(t, r.Dir, "config", "diff.x.textconv", plant("textconv", `cat "$1"`))
	if err := os.WriteFile(filepath.Join(r.Dir, ".git", "info", "attributes"), []byte("* filter=x diff=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Mtime(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Every file has a new time now, so status reads them again, through the filter.
	if _, err := r.git(t.Context(), "status", "--porcelain"); err != nil {
		t.Fatal(err)
	}
	// A changed file, so that Change has a text to compare.
	if err := os.WriteFile(filepath.Join(r.Dir, first), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ch, err := r.Change(t.Context(), "HEAD"); err != nil || !strings.Contains(ch.Diff, "+changed") {
		t.Fatalf("err %v, diff %q", err, ch.Diff)
	}
	for _, name := range []string{"gpg", "fsmonitor", "textconv"} {
		if ran(name) != "" {
			t.Errorf("%s of the folder's config ran", name)
		}
	}
	if env := ran("filter"); env == "" || strings.Contains(env, "s3cret") {
		t.Errorf("the filter ran %v, with the secret %v; want it run without", env != "", strings.Contains(env, "s3cret"))
	}
}

// TestChangeRunsNothingOfANestedRepository: the folder asks for submodule changes as text, which
// starts a second git inside the nested repository, one that knows no --no-ext-diff.
func TestChangeRunsNothingOfANestedRepository(t *testing.T) {
	r, _ := fixture(t, basic)
	sub, ran := filepath.Join(r.Dir, "sub"), filepath.Join(t.TempDir(), "ran")
	gittest.Git(t, r.Dir, "init", "-q", "sub")
	gittest.Commit(t, sub, "f", "one\n", "one")
	gittest.Git(t, r.Dir, "add", "sub")
	gittest.Git(t, r.Dir, "commit", "-q", "-m", "sub")
	gittest.Commit(t, sub, "f", "two\n", "two")
	gittest.Git(t, r.Dir, "config", "diff.submodule", "diff")
	gittest.Git(t, sub, "config", "diff.external", markerScript(t, ran))
	if ch, err := r.Change(t.Context(), "HEAD"); err != nil || !strings.Contains(ch.Diff, "+Subproject commit") {
		t.Errorf("err %v, diff %q", err, ch.Diff)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a program of the nested repository's config ran")
	}
}

// TestChangeInAPartialClone: a partial clone gets the objects a diff needs, and with NoFetch none.
func TestChangeInAPartialClone(t *testing.T) {
	src, _ := fixture(t, basic)
	base := strings.TrimSpace(gittest.Git(t, src.Dir, "rev-parse", "HEAD"))
	gittest.Commit(t, src.Dir, "b.txt", "changed\n", "second")
	gittest.Git(t, src.Dir, "config", "uploadpack.allowFilter", "true")
	r := *src
	r.Dir = filepath.Join(t.TempDir(), "partial")
	gittest.Git(t, src.Dir, "clone", "-q", "--filter=blob:none", "file://"+src.Dir, r.Dir)
	r.NoFetch = true
	if ch, err := r.Change(t.Context(), base); err == nil {
		t.Errorf("with NoFetch the diff came: %q", ch.Diff)
	}
	r.NoFetch = false
	if ch, err := r.Change(t.Context(), base); err != nil || !strings.Contains(ch.Diff, "+changed") {
		t.Errorf("err %v, diff %q", err, ch.Diff)
	}
}

// markerScript writes a program that leaves the file ran.
func markerScript(t *testing.T, ran string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "program.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch "+ran+"\nexit 1\n"), 0o755); err != nil { //nolint:gosec // a test's own script
		t.Fatal(err)
	}
	return p
}

// TestRunJobs runs argument lists, never through a shell, in their own directories with
// the check environment, and keeps the results in the order given.
func TestRunJobs(t *testing.T) {
	t.Setenv("AHTO_TEST_API_TOKEN", "s3cret")
	r, _ := fixture(t, basic)
	var out bytes.Buffer
	res := r.RunJobs(t.Context(), []Job{
		{Name: "dir", Dir: "docs", Args: []string{"pwd"}},
		{Name: "lit", Args: []string{"echo", "$HOME;x"}},
		{Name: "env", Args: []string{"env"}},
		{Name: "bad", Args: []string{"sh", "-c", "echo broken; exit 3"}},
		{Name: "none"},
	}, 2, &out)
	got := make([]string, len(res))
	for i, x := range res {
		got[i] = x.Name + "=" + x.Outcome
	}
	if want := "dir=pass lit=pass env=pass bad=fail none=fail"; strings.Join(got, " ") != want {
		t.Fatalf("results %v, want %s\n%s", got, want, out.String())
	}
	s := out.String()
	for _, want := range []string{"/repo/docs\n", "lit | $HOME;x", "bad | broken", "bad | FAIL after", "none | FAIL: the job has no command", "dir | pass in"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "s3cret") || !strings.Contains(s, "env | PATH=") {
		t.Errorf("the job's environment is not the check environment:\n%s", s)
	}
}

// docs_only is true only when every missed check is marked no_image.
func TestPlanDocsOnly(t *testing.T) {
	r, f := fixture(t, `{"checks":[
	  {"name":"docs","run":"true","inputs":["a.go"],"no_image":true},
	  {"name":"code","run":"true","inputs":["b.txt"]}
	]}`)
	plan := func() Plan {
		p, err := r.Plan(t.Context(), f, f.Checks)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := plan(); p.DocsOnly {
		t.Fatalf("code missed, docs_only %v", p.DocsOnly)
	}
	run(t, r, f, "code")
	if p := plan(); !p.DocsOnly || len(p.Misses) != 1 {
		t.Fatalf("only the no_image check missed: %+v", p)
	}
	run(t, r, f)
	if p := plan(); !p.DocsOnly || len(p.Misses) != 0 {
		t.Fatalf("nothing missed: %+v", p)
	}
}

// go test and cargo pass when no test ran; watchTests names what did not run.
func TestWatchTests(t *testing.T) {
	for _, c := range []struct {
		cmd   string
		lines []string
		want  []string
	}{
		{"go", []string{"?   \tex/i\t[no test files]", "ok  \tex/a\t0.1s", "ok  \tex/k\t(cached) [no tests to run]"}, []string{"ex/i", "ex/k"}},
		{"go", []string{"testing: warning: no tests to run", "ok  \tex/a\t0.1s"}, nil},
		{"cargo", []string{"running 0 tests", "running 0 tests"}, []string{"job"}},
		{"cargo", []string{"running 0 tests", "running 1 test"}, nil},
		{"cargo", []string{"error: no lines"}, nil},
		{"pytest", []string{"running 0 tests"}, nil},
	} {
		see, noTests := watchTests(Job{Name: "job", Args: []string{c.cmd}})
		for _, l := range c.lines {
			see(l)
		}
		if got := noTests(); !slices.Equal(got, c.want) {
			t.Errorf("%s %q: %q, want %q", c.cmd, c.lines, got, c.want)
		}
	}
}
