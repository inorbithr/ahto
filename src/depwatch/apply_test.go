package depwatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/workspace"
)

const (
	oldPin = "0123456789abcdef0123456789abcdef01234567"
	newPin = "2222222222222222222222222222222222222222"
)

// trainRepo is a bare repository like the lake's mirrors: a go.mod, a mise.toml with its
// lock, a workflow pinned by commit, a README and the checks in ci/checks.json.
func trainRepo(t *testing.T, checks string) (string, git.OID) {
	t.Helper()
	dir := gittest.Init(t)
	for name, content := range map[string]string{
		"go.mod":                   "module example.com/m\n\ngo 1.27\n\nrequire (\n\texample.com/a v1.0.0\n\texample.com/bad v1.0.0\n\texample.com/c v1.0.0\n)\n",
		"mise.toml":                "[tools]\ngo = \"1.27.3\"\n",
		"mise.lock":                "[tools.go]\nversion = \"1.27.3\"\n",
		".github/workflows/ci.yml": "jobs:\n  c:\n    steps:\n      - uses: actions/checkout@" + oldPin + " # v4.1.0\n",
		"README.md":                "# m\n",
		"ci/checks.json":           checks,
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "base")
	return gittest.Bare(t, dir), git.OID(gittest.Git(t, dir, "rev-parse", "HEAD"))
}

// fakeTools stands in for go, pnpm, mise and git ls-remote; the rest of git is real. It
// records each call and the environment it got.
func fakeTools(calls *[]string, envs *[][]string) Exec {
	return func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
		if name == "mise" && len(args) > 2 && args[0] == "exec" && args[1] == "--" {
			name, args = args[2], args[3:]
		}
		*calls = append(*calls, name+" "+strings.Join(args, " "))
		*envs = append(*envs, env)
		switch {
		case name == "go" && args[0] == "get":
			mod, v, _ := strings.Cut(args[1], "@")
			f := filepath.Join(dir, "go.mod")
			data, err := os.ReadFile(f) //nolint:gosec // the test's export
			if err != nil {
				return nil, err
			}
			data = regexp.MustCompile(regexp.QuoteMeta(mod)+` v\S+`).ReplaceAll(data, []byte(mod+" "+v))
			return nil, os.WriteFile(f, data, 0o600)
		case name == "go" || name == "mise" && args[0] == "lock":
			if name == "mise" {
				return nil, os.WriteFile(filepath.Join(dir, "mise.lock"), []byte("[tools.go]\nversion = \"1.27.4\"\n"), 0o600)
			}
			return nil, nil
		case name == "pnpm":
			return nil, errors.New("pnpm: not here")
		case name == "git" && slices.Contains(args, "ls-remote"):
			return []byte("1111111111111111111111111111111111111111\trefs/tags/v4.2.0\n" + newPin + "\trefs/tags/v4.2.0^{}\n"), nil
		case name == "git":
			return runIn(ctx, dir, env, name, args...)
		}
		return nil, errors.New("unexpected " + name)
	}
}

func upd(eco, name, from, to, kind string, paths ...string) Update {
	return Update{Ecosystem: eco, Name: name, From: from, To: to, Kind: kind, Paths: paths}
}

func newWorkspace(t *testing.T) *workspace.Workspace {
	t.Helper()
	var s git.Settings
	s.SetDefaults()
	r, err := git.NewRunner(s, git.Target{})
	if err != nil {
		t.Fatal(err)
	}
	return workspace.New(r, 0)
}

// TestApply builds a train of four updates and a major: one breaks the go check and is
// found by halves, one does not apply, the major is held, the pending one is counted.
// The checks run without the token the process has, with CI set.
func TestApply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the checks are sh")
	}
	t.Setenv("GITHUB_TOKEN", "ghs_secret")
	bare, base := trainRepo(t, `{"checks": [
	  {"name": "go", "run": "! grep -q 'example.com/bad v1.2.0' go.mod", "inputs": ["go.mod"]},
	  {"name": "env", "run": "test -z \"$GITHUB_TOKEN\" && test \"$CI\" = true", "inputs": ["go.mod", ".github"]},
	  {"name": "docs", "run": "true", "inputs": ["README.md"]}
	]}`)
	var calls []string
	var envs [][]string
	pending := upd(deps.Go, "example.com/c", "v1.0.0", "v1.0.1", Patch, "go.mod")
	pending.Pending = true
	dir := filepath.Join(t.TempDir(), "export")
	rep, err := Apply(t.Context(), ApplyOptions{
		Repo: "m", Source: bare, Commit: base, Dir: dir, Workspace: newWorkspace(t), Jobs: 2, Each: true,
		Exec: fakeTools(&calls, &envs), Now: func() time.Time { return now },
		Updates: []Update{
			upd(deps.Go, "example.com/a", "v1.0.0", "v1.0.1", Patch, "go.mod"),
			upd(deps.Go, "example.com/bad", "v1.0.0", "v1.2.0", Minor, "go.mod"),
			upd(deps.Mise, "go", "1.27.3", "1.27.4", Patch, "mise.toml"),
			upd(deps.Actions, "actions/checkout", "v4.1.0", "v4.2.0", Minor, ".github/workflows/ci.yml"),
			upd(deps.NPM, "left-pad", "1.0.0", "1.0.1", Patch, "ui/package.json"),
			upd(deps.Go, "example.com/a", "v1.0.0", "v2.0.0", Major, "go.mod"),
			pending,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := labels(rep.Train); !slices.Equal(got, []string{
		"Go example.com/a v1.0.0 to v1.0.1", "mise go 1.27.3 to 1.27.4", "GitHub Actions actions/checkout v4.1.0 to v4.2.0"}) {
		t.Errorf("train %q", got)
	}
	var broke []string
	for _, b := range rep.Breakers {
		broke = append(broke, b.Name+": "+b.Reason)
	}
	if len(broke) != 2 || !strings.HasPrefix(broke[0], "left-pad: does not apply: no pnpm-lock.yaml") ||
		broke[1] != "example.com/bad: checks failed: go" {
		t.Errorf("breakers %q", broke)
	}
	if len(rep.Held) != 1 || rep.Held[0].To != "v2.0.0" || rep.Pending != 1 {
		t.Errorf("held %+v, %d pending", rep.Held, rep.Pending)
	}
	alone := 0
	for _, tr := range rep.Trials {
		if tr.Alone {
			alone++
		}
		for _, c := range tr.Checks {
			if c.Name == "docs" {
				t.Errorf("trial %q ran docs, whose inputs no update changes", tr.Updates)
			}
			if c.Name == "env" && c.Outcome == "fail" {
				t.Errorf("the checks saw the token or no CI")
			}
		}
	}
	if alone != 5 {
		t.Errorf("%d updates tried alone", alone)
	}
	// The export is at the train: three commits on the base, the files moved.
	if n := gittest.Git(t, dir, "rev-list", "--count", string(base)+"..HEAD"); n != "3" || rep.Head == "" {
		t.Errorf("%s commits, head %q", n, rep.Head)
	}
	if s := gittest.Git(t, dir, "status", "--porcelain"); s != "" {
		t.Errorf("the export is dirty: %s", s)
	}
	for _, want := range []string{"+\texample.com/a v1.0.1", "-go = \"1.27.3\"", "+version = \"1.27.4\"",
		"+      - uses: actions/checkout@" + newPin + " # v4.2.0"} {
		if !strings.Contains(rep.Diff, want) {
			t.Errorf("the diff has no %q:\n%s", want, rep.Diff)
		}
	}
	if strings.Contains(rep.Diff, "example.com/bad v1.2.0") {
		t.Error("the breaker is in the train")
	}
	for i, env := range envs {
		for _, kv := range env {
			if strings.Contains(kv, "ghs_secret") {
				t.Errorf("%s got the token", calls[i])
			}
		}
	}
	if !slices.Contains(calls, "go get example.com/a@v1.0.1") || !slices.Contains(calls, "go mod tidy") {
		t.Errorf("calls %q", calls)
	}
}

// TestApplyTogether: two updates that pass alone and fail together both go out.
func TestApplyTogether(t *testing.T) {
	bare, base := trainRepo(t, `{"checks": [
	  {"name": "go", "run": "! { grep -q 'example.com/a v1.0.1' go.mod && grep -q 'example.com/c v1.0.1' go.mod; }", "inputs": ["go.mod"]}
	]}`)
	var calls []string
	var envs [][]string
	rep, err := Apply(t.Context(), ApplyOptions{
		Repo: "m", Source: bare, Commit: base, Dir: filepath.Join(t.TempDir(), "export"), Workspace: newWorkspace(t),
		Exec: fakeTools(&calls, &envs), Now: func() time.Time { return now },
		Updates: []Update{
			upd(deps.Go, "example.com/a", "v1.0.0", "v1.0.1", Patch, "go.mod"),
			upd(deps.Go, "example.com/c", "v1.0.0", "v1.0.1", Patch, "go.mod"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Train) != 0 || len(rep.Breakers) != 2 || !strings.Contains(rep.Breakers[0].Reason, "only with 1 others together") {
		t.Errorf("train %+v, breakers %+v", rep.Train, rep.Breakers)
	}
	if rep.Head != "" || rep.Diff != "" {
		t.Errorf("an empty train left head %q", rep.Head)
	}
}

// TestManifestDir finds the folder of an npm update the planner names by its lockfile
// alone, and keeps a path that leads out of the export at the root.
func TestManifestDir(t *testing.T) {
	tr := &trainer{dir: filepath.FromSlash("/x")}
	for _, c := range []struct {
		paths []string
		want  string
	}{
		{[]string{"ui/app/pnpm-lock.yaml"}, "/x/ui/app"},
		{[]string{"pnpm-lock.yaml"}, "/x"},
		{[]string{"../out/pnpm-lock.yaml"}, "/x"},
		{[]string{"ui/package.json", "ui/app/pnpm-lock.yaml"}, "/x/ui"},
	} {
		if got := tr.manifestDir(upd(deps.NPM, "p", "1", "2", Patch, c.paths...), "package.json", "pnpm-lock.yaml"); got != filepath.FromSlash(c.want) {
			t.Errorf("%q: %s, want %s", c.paths, got, c.want)
		}
	}
}

// TestApplyRefusesOptionLikeNames: a name or version from a manifest that reads as an option
// is not passed to go, pnpm or mise; the update is a breaker and no tool ran with it.
func TestApplyRefusesOptionLikeNames(t *testing.T) {
	bare, base := trainRepo(t, `{"checks": []}`)
	var calls []string
	var envs [][]string
	rep, err := Apply(t.Context(), ApplyOptions{
		Repo: "m", Source: bare, Commit: base, Dir: filepath.Join(t.TempDir(), "export"), Workspace: newWorkspace(t), Jobs: 1, Each: true,
		Exec: fakeTools(&calls, &envs), Now: func() time.Time { return now },
		Updates: []Update{
			upd(deps.Go, "-modfile=/tmp/x", "v1.0.0", "v1.0.1", Patch, "go.mod"),
			upd(deps.Go, "example.com/a", "v1.0.0", "v1.0.1 -u", Patch, "go.mod"),
			upd(deps.Mise, "--config", "1.0.0", "1.0.1", Patch, "mise.toml"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Train) != 0 || len(rep.Breakers) != 3 {
		t.Errorf("train %q, breakers %+v", labels(rep.Train), rep.Breakers)
	}
	for _, c := range calls {
		if strings.Contains(c, "modfile") || strings.Contains(c, "--config") || strings.Contains(c, " -u") {
			t.Errorf("a tool ran with a hostile value: %s", c)
		}
	}
}
