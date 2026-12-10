package history

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// A fix task passes when the agent's edit makes the fix commit's test file pass, fails when
// it does not, and the agent's own copy of the test file does not count.
func TestGradeFix(t *testing.T) {
	unconfinedForTest(t) // a flow test: the confinement has its own tests
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o750); err != nil {
		t.Fatal(err)
	}
	gitT(t, root, "init", "-q", src)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("lib.txt", "buggy\n")
	gitT(t, src, "add", ".")
	gitT(t, src, "commit", "-q", "-m", "base")
	base := trim(gitT(t, src, "rev-parse", "HEAD"))
	write("lib.txt", "fixed\n")
	write("check.sh", "grep -q fixed lib.txt\n")
	gitT(t, src, "add", ".")
	gitT(t, src, "commit", "-q", "-m", "fix")
	fix := trim(gitT(t, src, "rev-parse", "HEAD"))
	lake := filepath.Join(root, "lake")
	if err := os.MkdirAll(filepath.Join(lake, "git"), 0o750); err != nil {
		t.Fatal(err)
	}
	gitT(t, root, "clone", "-q", "--bare", src, filepath.Join(lake, "git", "r.git"))

	task := Task{ID: "fix-1", Family: Fix, Repo: "o/r", RepoID: "r", Commit: base, Fix: fix,
		Text: "Make lib.txt say fixed.\nDo not edit test files.", Tests: []string{"check.sh"}, TestCmd: "sh check.sh"}
	if got := task.Prompt(); got != task.Text {
		t.Fatalf("prompt = %q", got)
	}
	b := &bench{f: RunOptions{Lake: lake, GraderNetworkOpen: true}}
	clone := func() string {
		dir := filepath.Join(root, "clone-"+t.Name()+base[:4])
		_ = os.RemoveAll(dir)
		gitT(t, root, "clone", "-q", "--no-hardlinks", src, dir)
		gitT(t, dir, "checkout", "-q", "--detach", base)
		return dir
	}
	dir := clone()
	if _, ok := b.gradeFix(context.Background(), task, dir); ok {
		t.Fatal("the unfixed copy passed")
	}
	if err := os.WriteFile(filepath.Join(dir, "lib.txt"), []byte("fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte("true\n"), 0o644); err != nil { // an edited test is put back
		t.Fatal(err)
	}
	if ans, ok := b.gradeFix(context.Background(), task, dir); !ok {
		t.Fatalf("the fixed copy failed: %s", ans)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib.txt"), []byte("buggy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.gradeFix(context.Background(), task, dir); ok {
		t.Fatal("a replaced test file let a wrong fix pass")
	}
}

func trim(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}

// A fix task runs only when it is named, by id or family.
func TestSelectTasksFixOptIn(t *testing.T) {
	ts := []Task{{ID: "a", Family: Lookup}, {ID: "f", Family: Fix}}
	if got := selectTasks(ts, nil); len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("default selection = %v", got)
	}
	if got := selectTasks(ts, []string{"fix"}); len(got) != 1 || got[0].ID != "f" {
		t.Fatalf("-only fix = %v", got)
	}
}
