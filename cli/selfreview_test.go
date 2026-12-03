package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// reviewFixture is a repository with several things to report: two churned files with long
// functions, a function copied into two files, FIXME and HACK comments, and an exported
// function no test reaches.
func reviewFixture(t *testing.T) string {
	t.Helper()
	w := gittest.Init(t)
	dup := "func Copy(a int) int {\n\tx := a + 1\n\ty := x * 2\n\tz := y - 3\n\tw := z + a\n\tv := w * w\n\treturn v + x + y + z\n}\n"
	body := func(name string, n int) string {
		var b strings.Builder
		fmt.Fprintf(&b, "func %s() int {\n\ttotal := 0\n", name)
		for i := range n {
			fmt.Fprintf(&b, "\ttotal += %d\n", i)
		}
		b.WriteString("\treturn total\n}\n")
		return b.String()
	}
	gittest.Commit(t, w, "a.go", "package p\n\n"+dup+body("Big", 40)+"// FIXME: split this\n", "a one")
	gittest.Commit(t, w, "b.go", "package p\n\n"+dup+body("Other", 25)+"// HACK: temporary\n", "b one")
	for i := range 4 {
		gittest.Commit(t, w, "a.go", fmt.Sprintf("package p\n\n%s%s// FIXME: split this\nvar v%d = %d\n", dup, body("Big", 40), i, i), fmt.Sprintf("a %d", i))
		gittest.Commit(t, w, "b.go", fmt.Sprintf("package p\n\n%s%s// HACK: temporary\nvar w%d = %d\n", dup, body("Other", 25), i, i), fmt.Sprintf("b %d", i))
	}
	return w
}

// self-review over a crawled repository prints its ranked list and a note for every pass;
// with --write-tasks it files the list under one self-review task, a second run adds nothing,
// and every filed item is a task under the epic.
func TestSelfReviewCommand(t *testing.T) {
	duckdbtest.NeedArrow(t)
	lakeDir := filepath.Join(t.TempDir(), "lake")
	ahtoOn(t, lakeDir)("crawl", "--all-branches", reviewFixture(t))
	conf := "tasks:\n  path: " + filepath.Join(t.TempDir(), "t.duckdb") + "\n"
	run := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, conf, append([]string{"--lake", lakeDir}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}

	var doc struct {
		Items []struct {
			Rank   int
			Signal string
			Key    string
			Call   string
		}
		Notes map[string]string
	}
	out := run("self-review", "-o", "json")
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	for _, s := range []string{"hotspot", "duplicate", "weak-test", "risk"} {
		if doc.Notes[s] == "" {
			t.Errorf("no note for the %s pass: %v", s, doc.Notes)
		}
	}
	signals := map[string]bool{}
	keys := map[string]bool{}
	for _, it := range doc.Items {
		if it.Key == "" || it.Call == "" || it.Rank < 1 {
			t.Errorf("item without a key, call or rank: %+v", it)
		}
		if keys[it.Key] {
			t.Errorf("duplicate key %s", it.Key)
		}
		keys[it.Key], signals[it.Signal] = true, true
	}
	if len(doc.Items) < 3 || len(signals) < 2 {
		t.Fatalf("fixture gave %d items over signals %v, notes %v; want several items", len(doc.Items), signals, doc.Notes)
	}
	if txt := run("self-review"); !strings.Contains(txt, "hotspot:") || !strings.Contains(txt, "risk:") {
		t.Errorf("text output has no pass notes:\n%s", txt)
	}

	want := fmt.Sprintf("tasks: %d added, 0 updated, 0 closed, 0 unchanged", len(doc.Items))
	if first := run("self-review", "--write-tasks", "--top", "0"); !strings.Contains(first, want) {
		t.Errorf("first filing lacks %q:\n%s", want, first)
	}
	again := fmt.Sprintf("tasks: 0 added, 0 updated, 0 closed, %d unchanged", len(doc.Items))
	if second := run("self-review", "--write-tasks", "--top", "0"); !strings.Contains(second, again) {
		t.Errorf("second run lacks %q:\n%s", again, second)
	}

	epic := strings.Split(strings.Split(run("task", "list", "--label", "selfreview-epic", "-o", "csv"), "\n")[1], ",")[0]
	list := run("task", "list", epic, "-o", "csv")
	if rows := len(strings.Split(strings.TrimSpace(list), "\n")) - 1; rows != len(doc.Items) {
		t.Errorf("epic holds %d tasks, want %d:\n%s", rows, len(doc.Items), list)
	}
}

// The nightly run is off by default and files nothing; with self_review.nightly on it runs as
// --write-tasks (RFC 0040 rollout step 3, issue 514).
func TestSelfReviewNightly(t *testing.T) {
	duckdbtest.NeedArrow(t)
	lakeDir := filepath.Join(t.TempDir(), "lake")
	ahtoOn(t, lakeDir)("crawl", "--all-branches", reviewFixture(t))
	tasks := "tasks:\n  path: " + filepath.Join(t.TempDir(), "t.duckdb") + "\n"
	run := func(conf string, args ...string) string {
		t.Helper()
		out, err := runCLI(t, conf, append([]string{"--lake", lakeDir}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}

	if out := run(tasks, "self-review", "--nightly"); !strings.Contains(out, "off") || strings.Contains(out, "tasks:") || strings.Contains(out, "RANK") {
		t.Errorf("default run is not a no-op:\n%s", out)
	}
	if out := run(tasks+"self_review:\n  nightly: false\n", "self-review", "--nightly"); strings.Contains(out, "tasks:") {
		t.Errorf("nightly false filed tasks:\n%s", out)
	}
	on := run(tasks+"self_review:\n  nightly: true\n", "self-review", "--nightly", "--top", "0")
	if !strings.Contains(on, "tasks:") || strings.Contains(on, "tasks: 0 added") {
		t.Errorf("nightly on did not file tasks:\n%s", on)
	}
	if again := run(tasks+"self_review:\n  nightly: true\n", "self-review", "--nightly", "--top", "0"); !strings.Contains(again, "tasks: 0 added, 0 updated, 0 closed") {
		t.Errorf("second nightly run is not idempotent:\n%s", again)
	}
	// A repo named in config is the one reviewed; a name the lake lacks is refused.
	if _, err := runCLI(t, tasks+"self_review:\n  nightly: true\n  repo: no-such-repo\n", "--lake", lakeDir, "self-review", "--nightly"); err == nil {
		t.Errorf("self_review.repo naming a missing repository was accepted")
	}
}
