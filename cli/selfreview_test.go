package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// self-review over a crawled repository prints its ranked list and a note for every pass;
// with --write-tasks it files the list under one self-review task, and a second run adds
// nothing new.
func TestSelfReviewCommand(t *testing.T) {
	_, lakeDir, _ := lakeCLI(t)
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
		Repo  string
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
	t.Logf("%d items, notes %v", len(doc.Items), doc.Notes)
	for _, it := range doc.Items {
		if it.Key == "" || it.Call == "" || it.Rank < 1 {
			t.Errorf("item without a key, call or rank: %+v", it)
		}
	}
	if txt := run("self-review"); !strings.Contains(txt, "hotspot:") || !strings.Contains(txt, "risk:") {
		t.Errorf("text output has no pass notes:\n%s", txt)
	}

	first := run("self-review", "--write-tasks")
	if want := len(doc.Items); !strings.Contains(first, "tasks: ") || (want > 0 && !strings.Contains(first, "added")) {
		t.Errorf("first filing:\n%s", first)
	}
	if again := run("self-review", "--write-tasks"); strings.Contains(again, "tasks: ") && !strings.Contains(again, "0 added") {
		t.Errorf("a second run added tasks:\n%s", again)
	}
	if len(doc.Items) > 0 {
		epic := strings.Split(strings.Split(run("task", "list", "--label", "selfreview-epic", "-o", "csv"), "\n")[1], ",")[0]
		list := run("task", "list", epic, "-o", "csv")
		if !strings.Contains(list, doc.Items[0].Signal) {
			t.Errorf("task list lacks the top item %s:\n%s", doc.Items[0].Signal, list)
		}
	}
}
