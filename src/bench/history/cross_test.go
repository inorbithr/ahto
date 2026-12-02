package history

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/bench/history/historytest"
)

// crossFixture is two repositories mirrored into one lake. Ada writes under an old address
// in a, which a's .mailmap joins to her new one; Bob is in both; Cy only in a, Dan only in b.
//
//	a: ada 2 (one under the old address), bob 1, cy 4 (merge-free)   b: ada 1, bob 3, dan 5
//
// Shared people are Ada (3 commits in all) and Bob (4): Bob is the top, and there are two.
func crossFixture(t *testing.T) (lake string, task Task) {
	t.Helper()
	a, b := historytest.New(t), historytest.New(t)
	a.Write(".mailmap", "Ada <ada@new.example> <ada@old.example>\n")
	a.Write("f", "1\n")
	a.Commit("ada l|ada@old.example", "a1", ".mailmap", "f")
	for i, who := range []string{"Ada|ada@new.example", "Bob|bob@example.com", "Cy|cy@example.com", "Cy|cy@example.com", "Cy|cy@example.com", "Cy|cy@example.com"} {
		a.Write("f", strings.Repeat("x\n", i+2))
		a.Commit(who, "a", "f")
	}
	a.Write("f", "last\n")
	pinA := a.Commit("Cy|cy@example.com", "last", "f")
	b.Write("g", "1\n")
	b.Commit("Ada|ada@new.example", "b1", "g")
	for i, who := range []string{"Bob|bob@example.com", "Bob|bob@example.com", "Bob|bob@example.com", "Dan|dan@example.com", "Dan|dan@example.com"} {
		b.Write("g", strings.Repeat("y\n", i+2))
		b.Commit(who, "b", "g")
	}
	b.Write("g", "last\n")
	pinB := b.Commit("Dan|dan@example.com", "last", "g")
	lake = t.TempDir()
	a.Mirror(lake, "id-a")
	b.Mirror(lake, "id-b")
	return lake, Task{
		ID: "cross_repo-a-b-01", Family: Cross, Kind: SharedTop,
		Repo: "o/a", RepoID: "id-a", Commit: pinA, Date: "2025-01-09T12:00:00Z",
		With: []RepoAt{{Repo: "o/b", RepoID: "id-b", Commit: pinB, Date: "2025-01-07T12:00:00Z"}},
	}
}

// TestCrossTruth: the shared people, their totals, the mailmap of each repository, and a
// repository with nobody in common.
func TestCrossTruth(t *testing.T) {
	ctx := context.Background()
	lake, task := crossFixture(t)

	tr, err := TruthOf(ctx, lake, task)
	if err != nil {
		t.Fatal(err)
	}
	// Bob: 1 in a, 3 in b = 4. Ada: 2 in a (the mailmap joins her old address), 1 in b = 3.
	want := []string{"bob", "bob@example.com"}
	if !slices.Equal(tr.Accept, want) || tr.Count != 4 || tr.Next != 3 {
		t.Errorf("shared_top: got %v count %d next %d, want %v 4 3", tr.Accept, tr.Count, tr.Next, want)
	}
	if !Accepts(task, tr, "Bob <bob@example.com>") || Accepts(task, tr, "cy") || Accepts(task, tr, "dan") {
		t.Error("shared_top grades Bob right and Cy and Dan, who are in one repository each, wrong")
	}

	task.Kind = SharedPeople
	tr, err = TruthOf(ctx, lake, task)
	if err != nil || !slices.Equal(tr.Accept, []string{"2"}) {
		t.Errorf("shared_people: got %v, %v; want [2]", tr.Accept, err)
	}
	if g := GradeReply(task, tr, "two people\nANSWER: {\"count\": 2}"); !g.Pass {
		t.Errorf("shared_people answer 2: %+v", g)
	}
	if g := GradeReply(task, tr, "ANSWER: {\"count\": \"3\"}"); g.Pass {
		t.Errorf("shared_people answer 3 passed")
	}

	// A repository nobody wrote in both has no truth.
	other := historytest.New(t)
	other.Write("h", "1\n")
	pin := other.Commit("Zed|zed@example.com", "z", "h")
	other.Mirror(lake, "id-c")
	task.With = []RepoAt{{Repo: "o/c", RepoID: "id-c", Commit: pin}}
	if _, err := TruthOf(ctx, lake, task); err == nil || !strings.Contains(err.Error(), "no truth") {
		t.Errorf("no people in common: got %v", err)
	}
}

// TestMakeCross picks both kinds from a pair with two shared people and none from a pair
// with one, and the tasks are the ones TruthOf answers.
func TestMakeCross(t *testing.T) {
	ctx := context.Background()
	lake, task := crossFixture(t)
	ps := []Pin{
		{Repo: "o/a", ID: "id-a", Commit: task.Commit},
		{Repo: "o/b", ID: "id-b", Commit: task.With[0].Commit},
	}
	ts, err := MakeCross(ctx, lake, ps)
	if err != nil {
		t.Fatal(err)
	}
	// a has a .mailmap and b none.
	if len(ts) != 2 || ts[0].ID != "cross_repo-a-b-01" || ts[1].Kind != SharedPeople || len(ts[0].With) != 1 || ts[0].Date == "" ||
		ts[0].NoMailmap || !ts[0].With[0].NoMailmap {
		t.Fatalf("got %+v", ts)
	}
	if _, err := MakeCross(ctx, lake, ps[:1]); err == nil {
		t.Error("one repository made a cross_repo task")
	}
}

// TestCrossPrompt: the prompt names every repository with its pin and folder, asks the
// question word for word, and a task without With reads as it always did.
func TestCrossPrompt(t *testing.T) {
	_, task := crossFixture(t)
	p := task.Prompt()
	for _, w := range []string{"o/a, as of commit " + task.Commit, "o/b, as of commit " + task.With[0].Commit, "folder a", "folder b", task.Question(), `ANSWER: {"author": "..."}`} {
		if !strings.Contains(p, w) {
			t.Errorf("the prompt lacks %q:\n%s", w, p)
		}
	}
	if strings.Contains(p, "no .mailmap") {
		t.Errorf("a pin with a .mailmap is said to have none:\n%s", p)
	}
	task.With[0].NoMailmap = true
	if !strings.Contains(task.Prompt(), "folder b; it has no .mailmap") || strings.Contains(task.Prompt(), "folder a; it has no") {
		t.Errorf("the pin without a .mailmap:\n%s", task.Prompt())
	}
	task.Kind = SharedPeople
	if !strings.Contains(task.Prompt(), `ANSWER: {"count": "..."}`) {
		t.Errorf("shared_people asks for a count:\n%s", task.Prompt())
	}

	old := Task{ID: "x", Family: Ownership, Kind: ByCommits, Repo: "o/a", RepoID: "i", Commit: "c", Date: "d", Path: "f"}
	b, _ := json.Marshal(old)
	if strings.Contains(string(b), "with") {
		t.Errorf("a one-repository task writes with: %s", b)
	}
	if !strings.HasPrefix(old.Prompt(), "Repository: o/a. Answer as of commit c (committed d)") {
		t.Errorf("an old task's prompt changed:\n%s", old.Prompt())
	}
}

// TestLoadOldTasks: a task file written before With existed loads.
func TestLoadOldTasks(t *testing.T) {
	f := filepath.Join(t.TempDir(), "t.json")
	old := `[{"id":"o-1","family":"ownership","kind":"commits","repo":"o/a","repo_id":"i","commit":"c","date":"d","path":"f"}]`
	if err := os.WriteFile(f, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	ts, err := LoadTasks(f)
	if err != nil || len(ts) != 1 || len(ts[0].With) != 0 || len(ts[0].Pins()) != 1 {
		t.Errorf("got %+v, %v", ts, err)
	}
}

// TestLinkClones: one folder per cross_repo task, a link per repository named as the
// prompt names it, and none for a one-repository task.
func TestLinkClones(t *testing.T) {
	_, task := crossFixture(t)
	work := t.TempDir()
	clones := map[string]string{"id-a": filepath.Join(work, "a-clone"), "id-b": filepath.Join(work, "b-clone")}
	for _, d := range clones {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	one := Task{ID: "one", Family: Ownership, RepoID: "id-a"}
	dirs, err := linkClones(work, []Task{one, task}, clones)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("got %v, %v", dirs, err)
	}
	for name, want := range map[string]string{"a": clones["id-a"], "b": clones["id-b"]} {
		if got, err := os.Readlink(filepath.Join(dirs[task.ID], name)); err != nil || got != want {
			t.Errorf("link %s: got %q, %v; want %q", name, got, err, want)
		}
	}
}

// A full run of the embedded cross tasks is priced like any other: runs = tasks x arms x
// seeds, dollars by the per-arm prices of the bench's full run.
func TestEstimateCross(t *testing.T) {
	all, err := LoadTasks("")
	if err != nil {
		t.Fatal(err)
	}
	var cross []Task
	for _, k := range all {
		if k.Family == Cross {
			cross = append(cross, k)
		}
	}
	if len(cross) == 0 {
		t.Fatal("no embedded cross tasks")
	}
	o := RunOptions{Out: filepath.Join(t.TempDir(), "none.jsonl"), Arms: Arms, Seeds: 5}
	e, err := EstimateRuns(o, cross)
	if err != nil {
		t.Fatal(err)
	}
	if want := len(cross) * len(Arms) * 5; e.Runs != want {
		t.Fatalf("runs = %d, want %d", e.Runs, want)
	}
	t.Logf("%d tasks, %d runs, about $%.2f, %.0f agent seconds", len(cross), e.Runs, e.USD, e.Seconds)
}
