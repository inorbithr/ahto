package history

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
)

// TestFitRates: the rates that price the runs come back from the runs' own tokens and costs.
func TestFitRates(t *testing.T) {
	var recs []Record
	for i, u := range [][3]int64{{1000, 100, 9000}, {4000, 400, 20000}, {300, 900, 5000}, {50, 20, 70000}} {
		in, out, cached := u[0], u[1], u[2]
		cost := float64(in)*4e-6 + float64(out)*10e-6 + float64(cached)*0.1e-6
		recs = append(recs, Record{Task: "t", Arm: FilesGit, Seed: i, Usage: agent.Usage{InputTokens: in, OutputTokens: out, CachedTokens: cached, CostUSD: cost}})
	}
	f := FitRates(recs)
	if f == nil || f.Input != 4 || f.Output != 10 || f.CacheRead != 0.1 || f.MaxErrorUS > 1e-6 {
		t.Fatalf("fit %+v", f)
	}
	if FitRates(recs[:2]) != nil {
		t.Error("two runs cannot pin three rates")
	}
}

// TestConfigFromCode: the published baseline names each arm's tools and appended prompt as the
// code sets them, and shows the prompt of the reworded question.
func TestConfigFromCode(t *testing.T) {
	c := BuildConfig(nil, []ToolDef{{Name: "source_run_query", Description: "Runs SQL.", ReadOnly: true}}, "ahto answers questions.")
	md := c.Markdown()
	for _, want := range []string{FilesGit, FilesGitAhto, AhtoOnly, bothSystem, "`Bash`", "?tools=core", "`source_run_query`: Runs SQL.", "ahto answers questions.", agent.ClaudeSonnet, "letter case"} {
		if !strings.Contains(md, want) {
			t.Errorf("the configuration lacks %q:\n%s", want, md)
		}
	}
	if len(c.Arms) != len(Arms) || len(c.Arms[2].BuiltinTools) != 0 {
		t.Errorf("arms %+v", c.Arms)
	}
}

// TestSupersededTask: the reworded question replaces the old one in new runs; the old task
// stays loadable, listed in the report with its runs, and its wording does not change.
func TestSupersededTask(t *testing.T) {
	ts, err := LoadTasks("")
	if err != nil {
		t.Fatal(err)
	}
	by := SupersededBy(ts)
	if by["cross_repo-go-tokio-02"] != "cross_repo-go-tokio-03" {
		t.Fatalf("superseded: %v", by)
	}
	for _, only := range [][]string{nil, {Cross}} {
		for _, k := range selectTasks(ts, only) {
			if k.ID == "cross_repo-go-tokio-02" {
				t.Errorf("only=%v runs the superseded task", only)
			}
		}
	}
	if got := selectTasks(ts, []string{"cross_repo-go-tokio-02"}); len(got) != 1 {
		t.Errorf("a named superseded task: %d", len(got))
	}
	var oldT, newT Task
	for _, k := range ts {
		switch k.ID {
		case "cross_repo-go-tokio-02":
			oldT = k
		case "cross_repo-go-tokio-03":
			newT = k
		}
	}
	if strings.Contains(oldT.Question(), "letter case") || !strings.Contains(newT.Question(), "differ only in letter case") {
		t.Errorf("wording: %q / %q", oldT.Question(), newT.Question())
	}
	if strings.TrimSuffix(newT.Question(), " Count two author emails that differ only in letter case as the same person.") != oldT.Question() {
		t.Error("the reworded question changes more than the identity rule")
	}
	at := Record{Task: oldT.ID, Family: Cross, Arm: FilesGit, Seed: 1, Model: "m"}
	var out bytes.Buffer
	if _, err := out.WriteString(mustDoc(t, summarize([]Record{at}), ts)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"superseded_by":"cross_repo-go-tokio-03"`) {
		t.Errorf("the old question is not marked: %s", out.String())
	}
}

func mustDoc(t *testing.T, s summary, ts []Task) string {
	t.Helper()
	b, err := json.Marshal(s.document(ts))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestBaselineDocMatchesCode: docs/bench-baseline.md carries the arms' sections and limits as
// the code writes them; regenerate the page with `bench history config` when this fails.
func TestBaselineDocMatchesCode(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/bench-baseline.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	c := BuildConfig(nil, nil, "")
	for _, want := range []string{c.ArmsMarkdown(), c.Prompt, fmt.Sprintf("(`--max-turns`): %d", c.MaxTurns), fmt.Sprintf("Time per run: %d s", c.TimeoutSeconds), "`" + c.Model + "`"} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/bench-baseline.md is out of date; it lacks:\n%s", want)
		}
	}
}

// TestDiagnose: from saved runs alone, the prompt every call carries is found from the runs
// with one short result, and the tries are told apart by the tools they used.
func TestDiagnose(t *testing.T) {
	var recs []Record
	for i := range 3 {
		recs = append(recs, Record{Task: "t", Arm: FilesGitAhto, Seed: i, Calls: 1, Tools: map[string]int{"mcp__ahto__source_run_query": 1},
			Usage: agent.Usage{InputTokens: 300, CachedTokens: 19700, Turns: 2},
			Trace: []Step{{Tool: "mcp__ahto__source_run_query", Input: strings.Repeat("a", 100), Output: "ok"}}})
	}
	recs = append(recs, Record{Task: "u", Arm: FilesGitAhto, Seed: 1, Calls: 2, Tools: map[string]int{"Bash": 1, "mcp__ahto__source_run_query": 1},
		Usage: agent.Usage{InputTokens: 900, CachedTokens: 30000, Turns: 3}, Trace: []Step{{Tool: "Bash"}, {Tool: "mcp__ahto__source_run_query"}}})
	f := t.TempDir() + "/runs.jsonl"
	var raw []string
	for _, r := range recs {
		b, _ := json.Marshal(r)
		raw = append(raw, string(b))
	}
	if err := os.WriteFile(f, []byte(strings.Join(raw, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cmdDiagnose([]string{"-in", f}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"files_git_ahto", "9977", "ahto:3", "both:1", "source_run_query 4"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the diagnosis lacks %q:\n%s", want, out.String())
		}
	}
}
