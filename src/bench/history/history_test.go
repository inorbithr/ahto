package history

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/bench/history/historytest"
)

func TestWinners(t *testing.T) {
	top, n, next := winners(map[string]int{"a": 3, "b": 5, "c": 5, "d": 4})
	if strings.Join(top, ",") != "b,c" || n != 5 || next != 4 {
		t.Fatalf("got %v %d %d", top, n, next)
	}
	if top, n, next := winners(map[string]int{"x": 1}); len(top) != 1 || n != 1 || next != 0 {
		t.Fatalf("one key: got %v %d %d", top, n, next)
	}
}

func TestAcceptsAndGrade(t *testing.T) {
	commit := Task{Family: Regression}
	file := Task{Family: HotSpot}
	author := Task{Family: Ownership}
	id := "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		t      Task
		accept []string
		answer string
		want   bool
	}{
		{commit, []string{id}, "0123456", true},
		{commit, []string{id}, "012345", false}, // too short to be one commit
		{commit, []string{id}, strings.ToUpper(id), true},
		{commit, []string{id}, "1234567", false},
		{file, []string{"src/net/http/server.go"}, "./src/net/http/server.go", true},
		{file, []string{"src/net/http/server.go"}, "server.go", false},
		{author, []string{"ada lovelace", "ada@example.com"}, "Ada Lovelace", true},
		{author, []string{"ada lovelace", "ada@example.com"}, "Someone <ADA@example.com>", true},
		{author, []string{"ada lovelace", "ada@example.com"}, "Ada", false},
		{author, []string{"ada lovelace"}, "", false},
	}
	for _, c := range cases {
		if got := Accepts(c.t, Truth{Accept: c.accept}, c.answer); got != c.want {
			t.Errorf("%s %q: got %t", c.t.Family, c.answer, got)
		}
	}

	tr := Truth{Accept: []string{id}}
	reply := "I looked.\nANSWER: {\"commit\": \"ffffff1\"}\nOn second thought:\n**ANSWER:** {\"commit\": \"0123456789\"}\n"
	if g := GradeReply(commit, tr, reply); !g.Pass || g.Answer != "0123456789" {
		t.Fatalf("the last ANSWER line counts: %+v", g)
	}
	if g := GradeReply(commit, tr, "it is 0123456789"); g.Pass || g.Answer != "" {
		t.Fatalf("no ANSWER line: %+v", g)
	}
	if g := GradeReply(commit, tr, `ANSWER: {"file": "0123456789"}`); g.Pass {
		t.Fatalf("the wrong field: %+v", g)
	}
}

func TestPassHatK(t *testing.T) {
	s := &armStats{tasks: map[string][]bool{
		"a": {true, true, true, true, true},
		"b": {true, true, true, true, false},
		"c": {true},
	}}
	if got, ok := s.passHatK(5); !ok || got != 0.5 {
		t.Fatalf("pass^5: got %v %v", got, ok) // c has too few runs; a is 1, b is 0
	}
	near := func(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }
	if got, ok := s.passHatK(1); !ok || !near(got, 2.8/3) {
		t.Fatalf("pass^1: got %v %v", got, ok)
	}
	if got, ok := s.passHatK(6); ok {
		t.Fatalf("pass^6 with at most 5 runs a task: got %v, want n/a", got)
	}
	if got := s.passAt1(); !near(got, 2.8/3) {
		t.Fatalf("pass@1: got %v", got)
	}
}

// TestReportJSON sums a few synthetic runs up as the site's file: arms in report order with
// the empty one left out, families that ran in Families order, questions in the tasks' order, and a
// run of an unknown task counted in arms and families but given no question.
func TestReportJSON(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 3, 10, 417733000, time.UTC)
	run := func(task, family, arm string, seed int, pass bool, secs, usd float64, in, out, cached int64, calls int, when time.Time) Record {
		return Record{Task: task, Family: family, Arm: arm, Seed: seed, Model: "sonnet", At: when, Seconds: secs, Calls: calls, Pass: pass,
			Usage: agent.Usage{InputTokens: in, OutputTokens: out, CachedTokens: cached, CostUSD: usd}}
	}
	tasks := []Task{
		{ID: "hot-1", Family: HotSpot, Repo: "o/r", Commit: "0123456789abcdef0123", Since: "2025-01-01T00:00:00Z", Until: "2025-02-01T00:00:00Z"},
		{ID: "own-1", Family: Ownership, Kind: ByLines, Repo: "o/r", Commit: "0123456789abcdef0123", Path: "src/make.bat"},
		{ID: "own-2", Family: Ownership, Kind: ByCommits, Repo: "o/r", Commit: "0123456789abcdef0123", Path: "a.go"},
	}
	cases := []struct {
		name string
		recs []Record
		want string
	}{
		{"one arm, one task", []Record{
			run("own-1", Ownership, AhtoOnly, 1, true, 7.0, 0.01, 1000, 100, 5000, 1, at),
		}, `{"schema":"ahto.bench.history/v1","measured_at":"2026-12-01T03:03:10Z","model":"sonnet","runs":1,"tasks":1,"seeds":1,
			"arms":[{"arm":"ahto_only","runs":1,"tasks":1,"pass_at_1":1,"usd_per_run":0.01,"seconds_mean":7,"seconds_median":7,"seconds_p50":7,"seconds_p95":7,"seconds_p99":7,"calls_mean":1,"tokens_in_mean":1000,"tokens_out_mean":100,"tokens_cached_mean":5000}],
			"families":[{"family":"ownership","ahto_only":{"pass_at_1":1,"usd_per_run":0.01,"seconds_mean":7,"seconds_p50":7,"seconds_p95":7,"seconds_p99":7}}],
			"questions":[{"id":"own-1","family":"ownership","repo":"o/r","commit":"0123456789ab","question":"Who is the author of the most lines of the file src/make.bat as it is at that commit, by git blame?",
				"ahto_only":{"passed":1,"runs":1,"usd_per_run":0.01,"seconds_mean":7}}]}`},
		{"two arms, an unknown task, rounding", []Record{
			run("own-1", Ownership, AhtoOnly, 1, true, 8, 0.00005, 1, 3, 0, 1, at),
			run("own-1", Ownership, FilesGit, 1, false, 10, 0.02, 2, 0, 0, 2, at.Add(-time.Hour)),
			run("own-1", Ownership, FilesGit, 2, true, 11, 0.03, 3, 0, 0, 3, at.Add(time.Minute)),
			run("hot-1", HotSpot, FilesGit, 1, true, 20, 0.04, 4, 0, 0, 1, at),
			run("gone-1", HotSpot, FilesGit, 2, true, 1, 0.01, 0, 0, 0, 0, at),
		}, `{"schema":"ahto.bench.history/v1","measured_at":"2026-12-01T03:04:10Z","model":"sonnet","runs":5,"tasks":3,"seeds":2,
			"arms":[
				{"arm":"files_git","runs":4,"tasks":3,"pass_at_1":0.8333,"usd_per_run":0.025,"seconds_mean":10.5,"seconds_median":10.5,"seconds_p50":10,"seconds_p95":20,"seconds_p99":20,"calls_mean":1.5,"tokens_in_mean":2,"tokens_out_mean":0,"tokens_cached_mean":0},
				{"arm":"ahto_only","runs":1,"tasks":1,"pass_at_1":1,"usd_per_run":0.0001,"seconds_mean":8,"seconds_median":8,"seconds_p50":8,"seconds_p95":8,"seconds_p99":8,"calls_mean":1,"tokens_in_mean":1,"tokens_out_mean":3,"tokens_cached_mean":0}],
			"families":[
				{"family":"ownership","files_git":{"pass_at_1":0.5,"usd_per_run":0.025,"seconds_mean":10.5,"seconds_p50":10,"seconds_p95":11,"seconds_p99":11},"ahto_only":{"pass_at_1":1,"usd_per_run":0.0001,"seconds_mean":8,"seconds_p50":8,"seconds_p95":8,"seconds_p99":8}},
				{"family":"hot_spot","files_git":{"pass_at_1":1,"usd_per_run":0.025,"seconds_mean":10.5,"seconds_p50":1,"seconds_p95":20,"seconds_p99":20}}],
			"questions":[
				{"id":"hot-1","family":"hot_spot","repo":"o/r","commit":"0123456789ab","question":"Which file was changed by the most non-merge commits committed from 2025-01-01T00:00:00Z up to 2025-02-01T00:00:00Z?",
					"files_git":{"passed":1,"runs":1,"usd_per_run":0.04,"seconds_mean":20}},
				{"id":"own-1","family":"ownership","repo":"o/r","commit":"0123456789ab","question":"Who is the author of the most lines of the file src/make.bat as it is at that commit, by git blame?",
					"files_git":{"passed":1,"runs":2,"usd_per_run":0.025,"seconds_mean":10.5},"ahto_only":{"passed":1,"runs":1,"usd_per_run":0.0001,"seconds_mean":8}}]}`},
	}
	for _, c := range cases {
		got, err := json.Marshal(summarize(c.recs).document(tasks))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var want bytes.Buffer
		if err := json.Compact(&want, []byte(c.want)); err != nil {
			t.Fatalf("%s: the want: %v", c.name, err)
		}
		if string(got) != want.String() {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, want.String())
		}
	}
}

// TestPercentile checks the nearest-rank seconds percentiles by hand on 20 known run times
// (listed out of order), on 1 run, on 48 runs (p99 is the slowest) and on an arm with none.
func TestPercentile(t *testing.T) {
	stats := func(v ...float64) *armStats { return &armStats{secs: v, runs: len(v)} }
	// sorted 1..20: p50 is rank 10, p95 rank 19, p99 rank 20
	s := stats(13, 2, 20, 7, 1, 16, 9, 4, 18, 11, 6, 15, 3, 19, 8, 12, 5, 17, 10, 14)
	for pct, want := range map[int]float64{50: 10, 95: 19, 99: 20, 1: 1, 100: 20} {
		if got := s.percentile(pct); got != want {
			t.Errorf("20 runs p%d: got %v, want %v", pct, got, want)
		}
	}
	if got := s.median(); got != 10.5 {
		t.Errorf("median keeps the mean of the two middle runs: got %v", got)
	}
	if got := stats(7).percentile(99); got != 7 {
		t.Errorf("one run p99: got %v", got)
	}
	v := make([]float64, 48)
	for i := range v {
		v[i] = float64(48 - i)
	}
	big := stats(v...)
	if big.percentile(99) != 48 || big.percentile(95) != 46 || big.percentile(50) != 24 {
		t.Errorf("48 runs: p50 %v p95 %v p99 %v", big.percentile(50), big.percentile(95), big.percentile(99))
	}
	if got := newStats().percentile(99); got != 0 {
		t.Errorf("no runs: got %v, want 0", got)
	}
}

// TestPromptAsksQuestion: every family's prompt asks its Question word for word, so the
// site shows what the agents were asked.
func TestPromptAsksQuestion(t *testing.T) {
	ts, err := LoadTasks("")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, task := range ts {
		q := task.Question()
		if q == "" || strings.Contains(q, "\n") || !strings.Contains(task.Prompt(), q) {
			t.Errorf("%s: question %q is not one line of the prompt", task.ID, q)
		}
		seen[task.Family+task.Kind] = true
	}
	// ownership has two kinds, lookup one per LookupKinds, cross_repo one per CrossKinds, hard
	// one per HardKinds and held_out one per HeldKinds
	if len(seen) != len(Families)+1+len(LookupKinds)-1+len(CrossKinds)-1+len(HardKinds)-1+len(HeldKinds)-1 {
		t.Errorf("the embedded tasks cover %v", seen)
	}
}

// TestTruth builds a small repository, mirrors it bare as the lake does, and checks each
// family's truth against answers worked out by hand.
func TestTruth(t *testing.T) {
	ctx := context.Background()
	r := historytest.New(t)
	ada, adaOld, bob := "Ada|ada@new.example", "ada l|ada@old.example", "Bob|bob@example"
	r.Write(".mailmap", "Ada <ada@new.example> <ada@old.example>\n")
	r.Write("a.go", "one\n")
	r.Write("b.go", "x\n")
	r.Commit(bob, "start", ".mailmap", "a.go", "b.go") // 01
	r.Write("a.go", "one\ntwo\n")
	r.Write("b.go", "y\n")
	r.Commit(adaOld, "two", "a.go", "b.go") // 02
	r.Write("a.go", "one\ntwo\nthree marker\n")
	r.Write("c.go", "c\n")
	added := r.Commit(ada, "three", "a.go", "c.go") // 03
	r.Write("a.go", "one\ntwo\nthree marker\nfour\n")
	r.Write("b.go", "z\n")
	fix := r.Commit(bob, "net: fix CVE-2025-0001 in parsing", "a.go", "b.go") // 04
	r.Write("c.go", "cc\n")
	r.Commit(bob, "c", "c.go") // 05
	r.Write("c.go", "ccc\n")
	pin := r.Commit(bob, "c again", "c.go") // 06

	lake := t.TempDir()
	id := "repo-id"
	r.Mirror(lake, id)
	base := Task{RepoID: id, Commit: pin}
	at := func(f func(*Task)) Task { t := base; f(&t); return t }
	cases := []struct {
		name string
		task Task
		want []string
	}{
		// a.go: Ada has two commits (one under her old address, which .mailmap joins), Bob two.
		{"commits, a tie joined by the mailmap", at(func(t *Task) { t.Family, t.Kind, t.Path = Ownership, ByCommits, "a.go" }),
			[]string{"ada", "ada l", "ada@new.example", "ada@old.example", "bob", "bob@example"}},
		// c.go at the pin is one line, Bob's.
		{"lines", at(func(t *Task) { t.Family, t.Kind, t.Path = Ownership, ByLines, "c.go" }),
			[]string{"bob", "bob@example"}},
		// b.go changes in 01, 02, 04 next to a.go each time; .mailmap only in 01.
		{"blast radius", at(func(t *Task) { t.Family, t.Path = BlastRadius, "b.go" }), []string{"a.go"}},
		{"regression", at(func(t *Task) { t.Family, t.Path, t.Text = Regression, "a.go", "three marker" }), []string{added}},
		{"security fix", at(func(t *Task) { t.Family, t.Text = SecurityFix, "cve-2025-0001" }), []string{fix}},
		// Days 03 to 06: c.go in three commits, a.go in two, b.go in one.
		{"hot spot", at(func(t *Task) {
			t.Family, t.Since, t.Until = HotSpot, "2025-01-03T00:00:00Z", "2025-01-06T23:00:00Z"
		}), []string{"c.go"}},
	}
	for _, c := range cases {
		tr, err := TruthOf(ctx, lake, c.task)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if strings.Join(tr.Accept, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: got %q, want %q", c.name, tr.Accept, c.want)
		}
	}
	if _, err := TruthOf(ctx, lake, at(func(t *Task) { t.Family, t.Text = SecurityFix, "CVE-1999-0000" })); !errors.Is(err, ErrNoTruth) {
		t.Errorf("an unknown CVE: got %v", err)
	}
}

// Both ahto arms get every read-only ahto tool and function_call, and no tool that writes;
// the arm with git adds them to its git tools and is told to reach for ahto first.
func TestArmsAhtoTools(t *testing.T) {
	b := &bench{
		clones:    map[string]string{"r": "/clone"},
		ahtoTools: []string{"source_search", "source_add_repository", "function_call", "function_add"},
		readOnly:  map[string]bool{"source_search": true},
		lakeAbs:   "lake",
	}
	tk := Task{ID: "t", RepoID: "r"}
	want := []string{"mcp__ahto__source_add_repository", "mcp__ahto__function_add"}
	for _, arm := range []string{FilesGitAhto, AhtoOnly} {
		at, _ := b.task(tk, arm)
		if !slices.Contains(at.Allow, "mcp__ahto") {
			t.Errorf("%s allows %v", arm, at.Allow)
		}
		for _, d := range want {
			if !slices.Contains(at.Deny, d) {
				t.Errorf("%s does not deny %s: %v", arm, d, at.Deny)
			}
		}
		for _, d := range at.Deny {
			if d == "mcp__ahto__source_search" || d == "mcp__ahto__function_call" {
				t.Errorf("%s denies %s", arm, d)
			}
		}
	}
	at, _ := b.task(tk, FilesGitAhto)
	if at.System != bothSystem || !slices.Contains(at.Allow, "Bash") || at.Dir != "/clone" {
		t.Errorf("files_git_ahto: %+v", at)
	}
	if at, _ := b.task(tk, FilesGit); slices.ContainsFunc(at.Allow, func(s string) bool { return strings.HasPrefix(s, "mcp__") }) {
		t.Errorf("files_git reaches ahto: %v", at.Allow)
	}
}

// A tasks file's repo_id, commits and test paths reach a mirror path, git's command line and
// a copy under a clone: a value that is an option or climbs out is refused when it is read.
func TestLoadTasksRefusesValuesThatEscape(t *testing.T) {
	const ok = "528b6f774c2b2dee6e5b25ab302774b530ae6bd0"
	for name, task := range map[string]string{
		"repo id climbs":   `{"id":"a","family":"ownership","repo_id":"../x"}`,
		"repo id option":   `{"id":"a","family":"ownership","repo_id":"-x"}`,
		"fix is an option": `{"id":"a","family":"fix","repo_id":"r","commit":"` + ok + `","fix":"--upload-pack=x","tests":["a_test.go"]}`,
		"commit short":     `{"id":"a","family":"fix","repo_id":"r","commit":"abc","fix":"` + ok + `","tests":["a_test.go"]}`,
		"test path climbs": `{"id":"a","family":"fix","repo_id":"r","commit":"` + ok + `","fix":"` + ok + `","tests":["../../etc/x"]}`,
		"test path abs":    `{"id":"a","family":"fix","repo_id":"r","commit":"` + ok + `","fix":"` + ok + `","tests":["/etc/x"]}`,
	} {
		f := filepath.Join(t.TempDir(), "tasks.json")
		if err := os.WriteFile(f, []byte("["+task+"]"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTasks(f); err == nil {
			t.Errorf("%s: LoadTasks took %s", name, task)
		}
	}
	f := filepath.Join(t.TempDir(), "tasks.json")
	good := `[{"id":"a","family":"fix","repo_id":"r","commit":"` + ok + `","fix":"` + ok + `","tests":["pkg/a_test.go"],"test_cmd":"go test ./..."}]`
	if err := os.WriteFile(f, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTasks(f); err != nil {
		t.Errorf("a good fix task: %v", err)
	}
}
