package check

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

const prChecks = `{
  "groups": {"code": [".", ":!docs"]},
  "checks": [
    {"name": "code", "run": "true", "inputs": ["@code"], "needs": ["go"]},
    {"name": "docs", "run": "true", "inputs": ["docs"]},
    {"name": "marks", "run": "true", "inputs": ["a.go"], "salt": "commit"}
  ]
}`

// prFixture is what GitHub checks out for a pull request: main moves on (b.txt), the pull
// request edits docs/x.md, and HEAD is their merge commit, with main's tip as first parent.
func prFixture(t *testing.T) (*Repo, *File) {
	t.Helper()
	r, f := fixture(t, prChecks)
	gittest.Git(t, r.Dir, "switch", "-q", "-c", "pr")
	gittest.Commit(t, r.Dir, "docs/x.md", "# x edited\n", "docs edit")
	gittest.Git(t, r.Dir, "switch", "-q", "main")
	gittest.Commit(t, r.Dir, "b.txt", "b2\n", "main moves")
	gittest.Git(t, r.Dir, "switch", "-q", "-c", "merge")
	gittest.Git(t, r.Dir, "merge", "-q", "--no-ff", "-m", "merge pr", "pr")
	return r, f
}

func outcomes(t *testing.T, r *Repo, f *File) map[string]Result {
	t.Helper()
	return run(t, r, f)
}

func TestPullRequestSkipsUnchangedInputs(t *testing.T) {
	r, f := prFixture(t)
	if r.Base = r.PullRequestBase(t.Context()); r.Base != "HEAD^1" {
		t.Fatalf("base %q", r.Base)
	}
	p, err := r.Plan(t.Context(), f, f.Checks)
	if err != nil {
		t.Fatal(err)
	}
	if p.GitHubOutput(f) != "misses=docs marks\nneeds=\ndocs_only=false\nneed_go=false\n" {
		t.Fatalf("plan: %q", p.GitHubOutput(f))
	}
	// The pull request changed only docs/x.md: the code check reads nothing it changed.
	if got := outcomes(t, r, f); got["code"].Outcome != "skipped" {
		t.Fatalf("code: %+v", got["code"])
	}
}

func TestPullRequestRunsChangedInputs(t *testing.T) {
	r, f := prFixture(t)
	r.Base = r.PullRequestBase(t.Context())
	if got := outcomes(t, r, f); got["docs"].Outcome != "pass" {
		t.Fatalf("docs changed by the pull request: %+v", got["docs"])
	}
}

func TestPullRequestRunsSaltedChecks(t *testing.T) {
	r, f := prFixture(t)
	r.Base = r.PullRequestBase(t.Context())
	// a.go is the same at the base, yet a commit salt (it reads the history) always runs.
	got := outcomes(t, r, f)
	if got["marks"].Outcome != "pass" {
		t.Fatalf("marks: %+v", got["marks"])
	}
}

func TestPullRequestWithoutSecondParentRunsEverything(t *testing.T) {
	r, f := fixture(t, prChecks) // HEAD is a plain commit
	if base := r.PullRequestBase(t.Context()); base != "" {
		t.Fatalf("a plain commit gave base %q", base)
	}
	got := outcomes(t, r, f)
	for _, n := range []string{"code", "docs", "marks"} {
		if got[n].Outcome != "pass" {
			t.Fatalf("%s: %+v", n, got[n])
		}
	}
}

func TestPullRequestShallowMergeRunsEverything(t *testing.T) {
	r, _ := prFixture(t)
	// A shallow clone of the merge names parents it does not hold.
	shallow := t.TempDir() + "/s"
	gittest.Git(t, "", "clone", "-q", "--depth=1", "file://"+r.Dir, shallow)
	if base := (&Repo{Dir: shallow}).PullRequestBase(t.Context()); base != "" {
		t.Fatalf("a shallow merge gave base %q", base)
	}
}

func TestSkipBaseOnlyForPullRequestEvents(t *testing.T) {
	r, _ := prFixture(t)
	for _, ev := range []string{"", "push", "workflow_dispatch", "schedule"} {
		if base, why := r.SkipBase(t.Context(), ev); base != "" || why != "" {
			t.Fatalf("event %q: base %q why %q", ev, base, why)
		}
	}
	if base, why := r.SkipBase(t.Context(), "pull_request"); base != "HEAD^1" || why != "" {
		t.Fatalf("pull_request: base %q why %q", base, why)
	}
}

func TestSkipBaseGitErrorRunsEverything(t *testing.T) {
	r := &Repo{Dir: t.TempDir() + "/not-a-repo"}
	base, why := r.SkipBase(t.Context(), "pull_request")
	if base != "" || why == "" {
		t.Fatalf("base %q why %q", base, why)
	}
}

// A pull request that edits ci/checks.json changes what every check runs, yet the go-like
// group excludes ci/, so equal inputs must not skip anything.
func TestPullRequestChangingChecksFileRunsEverything(t *testing.T) {
	for _, path := range []string{"ci/checks.json", "ci/Dockerfile", ".github/workflows/ci.yml", "src/check/x.go"} {
		t.Run(path, func(t *testing.T) {
			r, f := fixture(t, `{
  "groups": {"code": [".", ":!docs", ":!ci", ":!.github"]},
  "checks": [
    {"name": "code", "run": "true", "inputs": ["@code"], "needs": ["go"]},
    {"name": "docs", "run": "true", "inputs": ["docs"]}
  ]
}`)
			gittest.Git(t, r.Dir, "switch", "-q", "-c", "pr")
			gittest.Commit(t, r.Dir, path, "changed\n", "edit infra")
			gittest.Git(t, r.Dir, "switch", "-q", "main")
			gittest.Commit(t, r.Dir, "b.txt", "b2\n", "main moves")
			gittest.Git(t, r.Dir, "switch", "-q", "-c", "merge")
			gittest.Git(t, r.Dir, "merge", "-q", "--no-ff", "-m", "merge pr", "pr")
			base, why := r.SkipBase(t.Context(), "pull_request")
			if base != "" || why == "" {
				t.Fatalf("base %q why %q", base, why)
			}
			r.Base = base
			got := outcomes(t, r, f)
			for _, n := range []string{"code", "docs"} {
				if got[n].Outcome == "skipped" {
					t.Fatalf("%s skipped", n)
				}
			}
		})
	}
}

// The go group excludes ui/ and .claude, yet some Go tests read files there (the API catalog
// the explorer ships, the skill folders agents read). A pull request that edits only such a
// file must still run those tests, so the repository's own checks file lists them.
func TestChecksFileCoversFilesGoTestsReadOutsideTheGoGroup(t *testing.T) {
	f, err := Load("../../ci/checks.json")
	if err != nil {
		t.Fatal(err)
	}
	var c Check
	for _, x := range f.Checks {
		if x.Name == "test:outside" {
			c = x
		}
	}
	if c.Name == "" {
		t.Fatal("ci/checks.json has no test:outside check")
	}
	r := &Repo{Dir: "../.."}
	out, err := r.git(t.Context(), append([]string{"ls-files", "--"}, f.pathspecs(c)...)...)
	if err != nil {
		t.Skipf("not a git checkout: %v", err)
	}
	for _, want := range []string{"ui/app/src/api-catalog.json", ".claude/skills/ahto-mcp", "skills/skills_test.go"} {
		if !strings.Contains(string(out), want+"\n") {
			t.Errorf("test:outside does not read %s", want)
		}
	}
}
