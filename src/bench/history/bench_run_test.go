package history

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/bench/history/historytest"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/protocol"
)

// Answers is a stub's reply to each task's prompt: the truth's first answer, or a wrong
// one for the tasks in wrong.
func answers(ctx context.Context, t *testing.T, lake string, ts []Task, wrong map[string]bool) func(string) string {
	t.Helper()
	truths, err := Truths(ctx, lake, ts)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]string{}
	for _, task := range ts {
		a := truths[task.ID].Accept[0]
		if wrong[task.ID] {
			a = "nobody"
		}
		b, _ := json.Marshal(map[string]string{task.Field(): a})
		by[task.Prompt()] = "ANSWER: " + string(b)
	}
	return func(prompt string) string { return by[prompt] }
}

// TestBenchOnARepository picks questions from a small repository at run time, as ahto
// bench run does, runs both default arms with a stub agent, and checks the estimate, the
// runs file, the table and the closing line.
func TestBenchOnARepository(t *testing.T) {
	ctx := context.Background()
	r, pin := historytest.Sample(t)
	lake := t.TempDir()
	id := "0a0b0c0d-0000-7000-8000-000000000001"
	r.Mirror(lake, id)

	// Every family has a question; Lenient takes the two files ownership has, not three.
	p := Pin{Repo: "local/sample", ID: id, Commit: pin, Share: 3, Security: 3, Lenient: true}
	ts, err := MakeTasks(ctx, lake, p, DefaultSeed)
	if err != nil {
		t.Fatal(err)
	}
	per := map[string]int{}
	for _, task := range ts {
		per[task.Family]++
		if !strings.HasPrefix(task.ID, task.Family+"-sample-") {
			t.Errorf("task id %s", task.ID)
		}
	}
	want := map[string]int{Ownership: 2, BlastRadius: 2, Regression: 1, SecurityFix: 1, HotSpot: 1}
	if fmt.Sprint(per) != fmt.Sprint(want) {
		t.Fatalf("tasks per family: got %v, want %v", per, want)
	}
	truths, err := Truths(ctx, lake, ts)
	if err != nil {
		t.Fatalf("every task has a truth: %v", err)
	}
	for _, task := range ts {
		switch task.Family {
		case Regression:
			if task.Text != historytest.Parse {
				t.Errorf("regression line %q", task.Text)
			}
		case SecurityFix:
			if task.Text != "CVE-2025-1234" || truths[task.ID].Count != 1 {
				t.Errorf("security_fix %q, truth %+v", task.Text, truths[task.ID])
			}
		case HotSpot:
			if truths[task.ID].Accept[0] != "core.go" {
				t.Errorf("hot spot %+v", truths[task.ID])
			}
		}
	}
	// Not lenient, three ownership questions are too many for two files.
	p.Lenient = false
	if _, err := MakeTasks(ctx, lake, p, DefaultSeed); err == nil || !strings.Contains(err.Error(), "ownership: found 2 of 3") {
		t.Errorf("strict pick: %v", err)
	}
	// No CVE in any message: security_fix is empty, and that is not an error.
	r2, pin2 := historytest.New(t), ""
	for i := range 5 {
		r2.Write("a.go", strings.Repeat("x\n", i+1))
		pin2 = r2.Commit("Ada|ada@example.com", "a", "a.go")
	}
	r2.Mirror(lake, "0a0b0c0d-0000-7000-8000-000000000002")
	none, err := MakeTasks(ctx, lake, Pin{Repo: "two", ID: "0a0b0c0d-0000-7000-8000-000000000002", Commit: pin2, Share: 1, Security: 1, Lenient: true, Families: []string{SecurityFix}}, DefaultSeed)
	if err != nil || len(none) != 0 {
		t.Errorf("no CVE: %v %v", none, err)
	}

	out := filepath.Join(t.TempDir(), "runs.jsonl")
	o := RunOptions{Lake: lake, Out: out, Arms: []string{FilesGit, AhtoOnly}, Seeds: 1, Parallel: 2, Model: "sonnet", Quiet: true,
		MCPURL: historytest.MCP(t, profile...)}

	est, err := EstimateRuns(o, ts)
	if err != nil {
		t.Fatal(err)
	}
	if est.Runs != 2*len(ts) || fmt.Sprintf("%.3f", est.USD) != fmt.Sprintf("%.3f", float64(len(ts))*(0.023+0.060)) {
		t.Errorf("estimate before any run: %+v", est)
	}

	// files+git gets the regression wrong and costs more; ahto alone gets it all right.
	wrongs := map[string]bool{}
	for _, task := range ts {
		if task.Family == Regression {
			wrongs[task.ID] = true
		}
	}
	plain := &historytest.Agent{Answer: answers(ctx, t, lake, ts, wrongs), Cost: 0.04}
	ahto := &historytest.Agent{Answer: answers(ctx, t, lake, ts, nil), Cost: 0.01}
	o.WriteToken = "t0k"
	var urls []string
	o.NewAgent = func(servers map[string]agent.MCPServer) (agent.Agent, error) {
		if servers == nil {
			return plain, nil
		}
		urls = append(urls, servers["ahto"].URL)
		// function_call is a write: ahto's arms carry the gateway's write token.
		if h := servers["ahto"].Headers[protocol.WriteHeader]; h != "t0k" {
			t.Errorf("ahto's MCP sends write token %q, want the gateway's", h)
		}
		return ahto, nil
	}
	var stderr bytes.Buffer
	if err := Run(ctx, o, ts, &bytes.Buffer{}, &stderr); err != nil {
		t.Fatalf("run: %v\n%s", err, stderr.String())
	}
	if len(plain.Tasks) != len(ts) || len(ahto.Tasks) != len(ts) {
		t.Fatalf("runs: files+git %d, ahto alone %d, want %d each", len(plain.Tasks), len(ahto.Tasks), len(ts))
	}
	// The ahto arms of a task on one repository read that repository when a call names none.
	if !slices.ContainsFunc(urls, func(u string) bool { return strings.Contains(u, "repo="+ts[0].RepoID) }) {
		t.Errorf("no ahto MCP URL is scoped to %s: %q", ts[0].RepoID, urls)
	}
	if d := plain.Tasks[0].Dir; !strings.Contains(d, "sample-"+pin[:12]) {
		t.Errorf("files+git ran in %s, not a clone at the pin", d)
	}

	// Run again: nothing is left to do, and the estimate says so.
	if est, _ = EstimateRuns(o, ts); est.Runs != 0 {
		t.Errorf("estimate after the run: %+v", est)
	}
	if err := Run(ctx, o, ts, &bytes.Buffer{}, &stderr); err != nil || len(plain.Tasks) != len(ts) {
		t.Errorf("a second run ran again: %v", err)
	}
	// With a third seed asked, the estimate prices it from the runs on file.
	o.Seeds = 2
	if est, _ = EstimateRuns(o, ts); est.Runs != 2*len(ts) || fmt.Sprintf("%.2f", est.USD) != fmt.Sprintf("%.2f", float64(len(ts))*0.05) || !strings.Contains(est.From, out) {
		t.Errorf("estimate from the runs on file: %+v", est)
	}

	recs, err := ReadRecords(out)
	if err != nil {
		t.Fatal(err)
	}
	recs = Select(recs, ts, []string{FilesGit, AhtoOnly}, 1)
	var table bytes.Buffer
	Compare(&table, recs, Families, nil)
	got := table.String()
	for _, w := range []string{
		"family", "ownership", "regression", "all",
		"files+git", "ahto alone", "0/1", "7/7", "6/7",
		"ahto alone vs files+git: 4.0× cheaper",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("the table has no %q:\n%s", w, got)
		}
	}

	// A family with no question says why.
	table.Reset()
	Compare(&table, Select(recs, ts[:1], []string{FilesGit, AhtoOnly}, 1), []string{Ownership, SecurityFix}, map[string]string{SecurityFix: "no commit message names a CVE"})
	if !strings.Contains(table.String(), "security_fix  none: no commit message names a CVE") {
		t.Errorf("a family with none:\n%s", table.String())
	}

	doc := filepath.Join(t.TempDir(), "bench.json")
	if err := WriteDocument(doc, recs, ts); err != nil {
		t.Fatal(err)
	}
	var d struct {
		Schema string `json:"schema"`
	}
	b, _ := os.ReadFile(doc)
	if err := json.Unmarshal(b, &d); err != nil || d.Schema != docSchema {
		t.Errorf("the document: %v %s", err, b)
	}
}

// The write token comes from the options, then $AHTO_WRITE_TOKEN, then the file the gateway
// keeps beside the lake; with none the ahto arms send no header.
func TestWriteToken(t *testing.T) {
	lake := filepath.Join(t.TempDir(), "lake")
	t.Setenv("AHTO_WRITE_TOKEN", "")
	if got := writeToken(RunOptions{Lake: lake}); got != "" {
		t.Errorf("no token anywhere: %q", got)
	}
	if err := os.WriteFile(lakedir.WriteToken(lake), []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := writeToken(RunOptions{Lake: lake}); got != "from-file" {
		t.Errorf("the gateway's file: %q", got)
	}
	t.Setenv("AHTO_WRITE_TOKEN", "from-env")
	if got := writeToken(RunOptions{Lake: lake}); got != "from-env" {
		t.Errorf("the environment: %q", got)
	}
	if got := writeToken(RunOptions{Lake: lake, WriteToken: "given"}); got != "given" {
		t.Errorf("the options: %q", got)
	}
}

// TestCap stops before a run that could take the runs file past MaxUSD: the first run is
// priced at the arm's estimate, the later ones at its mean so far, and runs already on file
// count toward the cap.
func TestCap(t *testing.T) {
	ctx := context.Background()
	r, pin := historytest.Sample(t)
	lake := t.TempDir()
	id := "0a0b0c0d-0000-7000-8000-000000000003"
	r.Mirror(lake, id)
	ts, err := MakeTasks(ctx, lake, Pin{Repo: "local/sample", ID: id, Commit: pin, Share: 3, Security: 3, Lenient: true}, DefaultSeed)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "runs.jsonl")
	plain := &historytest.Agent{Answer: answers(ctx, t, lake, ts, nil), Cost: 0.04}
	// A relative work folder is made absolute, or the cross_repo links would dangle.
	t.Chdir(t.TempDir())
	o := RunOptions{Lake: lake, Out: out, Arms: []string{FilesGit}, Seeds: 1, Parallel: 1, Model: "sonnet", Quiet: true,
		Work: "work", MaxUSD: 0.1, NewAgent: func(map[string]agent.MCPServer) (agent.Agent, error) { return plain, nil }}
	var stderr bytes.Buffer
	if err := Run(ctx, o, ts, &bytes.Buffer{}, &stderr); !errors.Is(err, ErrCap) {
		t.Fatalf("run under a cap: %v\n%s", err, stderr.String())
	}
	// 0.023 estimated, then 0.04 + 0.04 = 0.08; a third at 0.12 would cross 0.10.
	if len(plain.Tasks) != 2 || !strings.Contains(stderr.String(), "past the $0.10 cap") {
		t.Fatalf("%d runs under the cap:\n%s", len(plain.Tasks), stderr.String())
	}
	// The runs on file count: a raised cap leaves room for one more run, not three.
	o.MaxUSD, o.RunUSD = 0.15, 0.05
	if err := Run(ctx, o, ts, &bytes.Buffer{}, &stderr); !errors.Is(err, ErrCap) || len(plain.Tasks) != 3 {
		t.Fatalf("second run: %v, %d runs", err, len(plain.Tasks))
	}
	if d := plain.Tasks[0].Dir; !filepath.IsAbs(d) {
		t.Errorf("a run's folder is relative: %s", d)
	}
	if b := plain.Tasks[2].BudgetUSD; b != 0.05 {
		t.Errorf("a run's own budget: %v", b)
	}
	recs, _ := ReadRecords(out)
	usd := 0.0
	for _, rec := range recs {
		usd += rec.Usage.CostUSD
	}
	if len(recs) != 3 || usd > 0.15 {
		t.Errorf("runs file: %d runs, $%.2f", len(recs), usd)
	}
}

func TestWithParam(t *testing.T) {
	for _, c := range []struct {
		in, key, value string
		keep           bool
		want           string
	}{
		{"http://127.0.0.1:1/mcp", "tools", ahtoGroups, true, "http://127.0.0.1:1/mcp?tools=core"},
		{"http://127.0.0.1:1/mcp?tools=full", "tools", ahtoGroups, true, "http://127.0.0.1:1/mcp?tools=full"},
		{"http://127.0.0.1:1/mcp?tools=core", "repo", "r1", false, "http://127.0.0.1:1/mcp?repo=r1&tools=core"},
		{"http://127.0.0.1:1/mcp?repo=r0", "repo", "r1", false, "http://127.0.0.1:1/mcp?repo=r1"},
	} {
		if got, err := withParam(c.in, c.key, c.value, c.keep); err != nil || got != c.want {
			t.Errorf("withParam(%q, %q, %q, %v) = %q, %v; want %q", c.in, c.key, c.value, c.keep, got, err, c.want)
		}
	}
}

func TestRatio(t *testing.T) {
	for _, c := range []struct {
		a, b float64
		want string
	}{
		{1, 2, "2.0× cheaper"}, {3, 1.5, "2.0× more expensive"}, {1, 1, "the same cost"}, {0, 1, "no cost to compare"},
	} {
		if got := ratio(c.a, c.b, "cheaper", "more expensive", "the same cost"); got != c.want {
			t.Errorf("ratio(%v, %v) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}
