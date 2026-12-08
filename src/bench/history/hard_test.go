package history

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/bench/history/historytest"
)

// TestHardAndHeldOutSets: the two sets are in their own files, the held-out set is marked by
// its family and its ids, and it uses at least one repository no other set uses.
func TestHardAndHeldOutSets(t *testing.T) {
	ts, err := LoadTasks("")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{} // repositories of the tuned sets and the hard set
	for _, task := range ts {
		if task.Family != HeldOut {
			used[task.Repo] = true
		}
	}
	var hard, held int
	newRepo := false
	for _, task := range ts {
		switch task.Family {
		case Hard:
			hard++
			if !slices.Contains(HardKinds, task.Kind) {
				t.Errorf("%s: kind %q", task.ID, task.Kind)
			}
		case HeldOut:
			held++
			if !strings.HasPrefix(task.ID, "held_out-") || !slices.Contains(HeldKinds, task.Kind) {
				t.Errorf("%s: kind %q", task.ID, task.Kind)
			}
			newRepo = newRepo || !used[task.Repo]
		}
	}
	if hard < 8 || hard > 12 || held < 8 || held > 12 || !newRepo {
		t.Errorf("hard %d, held out %d, held out on a new repository %t", hard, held, newRepo)
	}
}

func TestReachedBy(t *testing.T) {
	decls := []goDecl{
		{"a", map[string]bool{"b": true}},
		{"b", map[string]bool{"c": true, "x": true}},
		{"c", map[string]bool{}},
		{"d", map[string]bool{"c": true, "a": true}},
		{"e", map[string]bool{"c": true}},
		{"lone", map[string]bool{}},
	}
	if n, err := reachedBy(decls, "c"); err != nil || n != 4 { // b, e, a, d
		t.Fatalf("got %d, %v", n, err)
	}
	if _, err := reachedBy(decls, "lone"); err == nil {
		t.Error("a function nothing calls has no impact question")
	}
	decls = append(decls, goDecl{"b", map[string]bool{}}) // a second b: a name the count cannot pin down
	if _, err := reachedBy(decls, "c"); err == nil {
		t.Error("a repeated name on the way must be refused")
	}
}

// TestHardAndHeldTruth builds a small repository and checks each new kind against answers
// worked out by hand.
func TestHardAndHeldTruth(t *testing.T) {
	ctx := context.Background()
	r := historytest.New(t)
	ada, bob := "Ada|ada@example.com", "Bob|bob@example.com"
	r.Write("p/a.go", "package p\n\nfunc A() { B() }\nfunc B() { c() }\nfunc c() {}\nfunc D() { x.B() }\n")
	r.Write("p/a_test.go", "package p\n\nfunc TestE() { c() }\n")
	r.Write("old/n.txt", "unique-phrase one\n")
	r.Write("q/q.go", "package q\n")
	first := r.CommitAt("2024-01-02T12:00:00Z", ada, "start", "p/a.go", "p/a_test.go", "old/n.txt", "q/q.go")
	r.Write("p/a.go", "package p\n\nfunc A() { B() }\nfunc B() { c() }\nfunc c() {}\nfunc D() { x.B() }\n// more\n")
	r.Write("q/q.go", "package q\n\nvar v = 1\n")
	r.Write("w/w.go", "package w\n")
	r.CommitAt("2025-06-01T12:00:00Z", bob, "later", "p/a.go", "q/q.go", "w/w.go")
	r.Write("q/q.go", "package q\n\nvar v = 2\n")
	r.Write("w/w.go", "package w\n\nvar w = 1\n")
	r.Write("p/a.go", "package p\n\nfunc A() { B() }\nfunc B() { c() }\nfunc c() {}\nfunc D() { x.B() }\n// more\n// again\n")
	r.CommitAt("2025-07-01T12:00:00Z", bob, "again: the PHRASE here", "p/a.go", "q/q.go", "w/w.go")
	r.Write("n/n.txt", "unique-phrase one\n") // a move, not a new text
	if err := os.Remove(filepath.Join(r.Dir, "old", "n.txt")); err != nil {
		t.Fatal(err)
	}
	r.CommitAt("2025-08-01T12:00:00Z", ada, "move", "n/n.txt", "old/n.txt")
	r.Write("p/a.go", "package p\n\nfunc A() { B() }\nfunc B() { c() }\nfunc c() {}\nfunc D() { x.B() }\n// more\n// again\n// end\n")
	pin := r.CommitAt("2025-09-01T12:00:00Z", ada, "end", "p/a.go")
	lake := t.TempDir()
	r.Mirror(lake, "0a0b0c0d-0000-7000-8000-000000000009")
	task := func(family, kind string, f func(*Task)) Task {
		tk := Task{ID: kind, Family: family, Kind: kind, RepoID: "0a0b0c0d-0000-7000-8000-000000000009", Commit: pin}
		f(&tk)
		return tk
	}
	cases := []struct {
		task   Task
		accept string
	}{
		{task(Hard, Impact, func(t *Task) { t.Path, t.Text = "p", "c" }), "3"}, // B, A, D; the test file is left out
		{task(Hard, Introduced, func(t *Task) { t.Text = "unique-phrase" }), first},
		{task(Hard, WhoToAsk, func(t *Task) { t.Path, t.Since = "p", "2024-06-01T00:00:00Z" }), "bob"},
		{task(Hard, CoChange, func(t *Task) { t.Path, t.Max = "p", 5 }), "q"},
		{task(HeldOut, CommitCount, func(t *Task) { t.Path = "q/q.go" }), "3"},
		{task(HeldOut, FileDeleted, func(t *Task) { t.Path = "old/n.txt" }), ""},
		{task(HeldOut, LastAuthor, func(t *Task) { t.Path = "p/a.go" }), "ada"},
		{task(HeldOut, LineAuthor, func(t *Task) { t.Path, t.Line = "p/a.go", 7 }), "bob"},
		{task(HeldOut, ContribSince, func(t *Task) { t.Since = "2025-01-01T00:00:00Z" }), "2"},
		{task(HeldOut, TopFileIn, func(t *Task) { t.Path, t.Since = ".", "2025-01-01T00:00:00Z" }), "p/a.go"},
		{task(HeldOut, MessageFind, func(t *Task) { t.Text = "phrase here" }), ""},
	}
	for _, c := range cases {
		tr, err := TruthOf(ctx, lake, c.task)
		if err != nil {
			t.Errorf("%s: %v", c.task.Kind, err)
			continue
		}
		if c.accept != "" && !slices.Contains(tr.Accept, c.accept) {
			t.Errorf("%s: accepts %v, want %s", c.task.Kind, tr.Accept, c.accept)
		}
		if c.task.Question() == "" || !strings.Contains(c.task.Prompt(), "ANSWER:") {
			t.Errorf("%s: no question", c.task.Kind)
		}
	}
	// a directory answer takes a trailing slash and a leading ./
	if !acceptsField("dir", []string{"src/os"}, "./src/os/") {
		t.Error("dir answer")
	}
}
