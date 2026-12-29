package selfreview

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fake is a Caller that answers each built-in from fixture rows, and a SecuritySource.
type fake struct {
	rows  map[string][]Row
	errs  map[string]error
	sec   []Row
	calls []string
}

func (f *fake) Builtin(_ context.Context, name, _, _ string, args map[string]string) ([]Row, error) {
	f.calls = append(f.calls, name)
	if err := f.errs[name]; err != nil {
		return nil, err
	}
	if name == "explain_symbol" {
		// It refuses a param it does not have, as the real one does.
		for k := range args {
			if !slices.Contains([]string{"name", "container", "path", "section", "limit"}, k) {
				return nil, fmt.Errorf("explain_symbol: unknown param %q", k)
			}
		}
		if c := args["container"]; c != "" {
			return f.rows["explain:"+c+"."+args["name"]], nil
		}
		return f.rows["explain:"+args["name"]], nil
	}
	return f.rows[name], nil
}

func (f *fake) Findings(context.Context, string, string) ([]Row, error) { return f.sec, nil }

func fixture() *fake {
	return &fake{
		rows: map[string][]Row{
			"hot_files": {
				{"path": "src/a.go", "commits": int64(40)},
				{"path": "src/b.go", "commits": int64(5)},
				{"path": "src/none.go", "commits": int64(9)}, // no parsed function: skipped
			},
			"largest_functions": {
				{"path": "src/a.go", "name": "Big", "line": int64(10), "lines": int64(300)},
				{"path": "src/a.go", "name": "Small", "line": int64(400), "lines": int64(20)},
				{"path": "src/b.go", "name": "Tiny", "line": int64(3), "lines": int64(30)},
			},
			"duplicate_functions": {
				{"body_hash": "h1", "copies": int64(3), "lines": int64(20), "places": "src/x.go:5 Dup, src/y.go:9 Dup, src/z.go:1 Dup"},
				{"body_hash": "h2", "copies": int64(1), "lines": int64(50), "places": "src/q.go:1 Solo"}, // one copy: not a duplicate
			},
			"exported_api": {
				{"path": "src/a.go", "kind": "function", "name": "Untested", "line": int64(10)},
				{"path": "src/a.go", "kind": "function", "name": "Covered", "line": int64(50)},
				{"path": "src/a.go", "kind": "type", "name": "T", "line": int64(70)},
				{"path": "src/a_test.go", "kind": "function", "name": "TestHelper", "line": int64(1)},
			},
			"explain:Untested": {{"section": "caller", "name": "x"}, {"section": "caller", "name": "y"}},
			"explain:Covered":  {{"section": "test", "name": "TestCovered", "path": "src/a_test.go"}},
			"parse_errors":     {{"path": "src/broken.go", "errors": int64(2), "error": "unexpected }"}},
			"todo_comments": {
				{"path": "src/a.go", "line": int64(12), "tag": "FIXME", "text": "fix me"},
				{"path": "src/a.go", "line": int64(13), "tag": "TODO", "text": "left out"},
			},
		},
		sec: []Row{{"severity": "high", "rule": "G101", "path": "src/a.go", "line": int64(10), "title": "hardcoded secret"}},
	}
}

// TestWeakTestsAskPerType: a test of the one type's method does not cover the method of the same
// name of another type in the file.
func TestWeakTestsAskPerType(t *testing.T) {
	covered := []Row{{"section": "test", "name": "TestClose", "path": "src/a_test.go"}}
	f := &fake{rows: map[string][]Row{
		"exported_api": {
			{"path": "src/a.go", "kind": "method", "name": "Close", "container": "File", "line": int64(10)},
			{"path": "src/a.go", "kind": "method", "name": "Close", "container": "*Conn", "line": int64(50)},
		},
		"explain:Close": covered, "explain:File.Close": covered, "explain:Conn.Close": {{"section": "caller", "name": "x"}},
	}}
	got, _, complete, err := senseWeakTests(t.Context(), f, "repo", "", Options{})
	if err != nil || !complete {
		t.Fatal(complete, err)
	}
	if len(got) != 1 || got[0].Symbol != "Conn.Close" || got[0].Line != 50 {
		t.Errorf("weak tests = %+v, want only Conn.Close", got)
	}
}

func TestSenseRanksFourSignals(t *testing.T) {
	f := fixture()
	res, err := Sense(context.Background(), f, "repo", "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	bySig := map[Signal][]Ranked{}
	for _, r := range res.Ranked {
		bySig[r.Signal] = append(bySig[r.Signal], r)
		if len(r.Evidence) == 0 || r.Call == "" {
			t.Errorf("%s has no evidence or call", r.Key())
		}
	}
	if got := len(bySig[Hotspot]); got != 2 {
		t.Errorf("hotspots = %d, want 2 (the file without a parsed function is skipped)", got)
	}
	if got := len(bySig[Duplicate]); got != 1 || bySig[Duplicate][0].File != "src/x.go" {
		t.Errorf("duplicates = %+v, want one cluster anchored at src/x.go", bySig[Duplicate])
	}
	if got := len(bySig[WeakTest]); got != 1 || bySig[WeakTest][0].Symbol != "Untested" {
		t.Errorf("weak tests = %+v, want only Untested (types, tests and covered symbols skipped)", bySig[WeakTest])
	}
	if got := len(bySig[Risk]); got != 3 { // security + parse error + FIXME (TODO left out)
		t.Errorf("risk = %d, want 3", got)
	}
	// a.go:10 is the Big hotspot, the Untested function and the G101 finding: all three stack.
	var top Ranked
	for _, r := range res.Ranked {
		if r.File == "src/a.go" && r.Line == 10 && r.Signal == Hotspot {
			top = r
		}
	}
	if len(top.Related) != 2 {
		t.Errorf("hotspot at a.go:10 related = %v, want weak-test and risk", top.Related)
	}
	if res.Ranked[0].Key() != top.Key() {
		t.Errorf("top = %s, want the stacked hotspot %s", res.Ranked[0].Key(), top.Key())
	}
	for i := 1; i < len(res.Ranked); i++ {
		if res.Ranked[i].Score > res.Ranked[i-1].Score {
			t.Fatalf("not sorted at %d", i)
		}
	}
	if !strings.Contains(res.Notes[Risk], "1 security findings") {
		t.Errorf("risk note = %q", res.Notes[Risk])
	}
}

func TestSenseTopKeepsTheBest(t *testing.T) {
	res, err := Sense(context.Background(), fixture(), "repo", "", Options{Top: 2})
	if err != nil || len(res.Ranked) != 2 {
		t.Fatalf("top 2 gave %d, %v", len(res.Ranked), err)
	}
}

func TestSensePassErrorDoesNotSinkTheRun(t *testing.T) {
	f := fixture()
	f.errs = map[string]error{"hot_files": errors.New("boom")}
	res, err := Sense(context.Background(), f, "repo", "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Notes[Hotspot], "boom") {
		t.Errorf("hotspot note = %q, want the error", res.Notes[Hotspot])
	}
	if len(res.Ranked) == 0 {
		t.Error("other passes should still rank")
	}
}

func TestSenseNeedsARepo(t *testing.T) {
	if _, err := Sense(context.Background(), fixture(), "", "", Options{}); err == nil {
		t.Fatal("want an error without a repo")
	}
}

func TestRiskWithoutSecuritySourceSaysSo(t *testing.T) {
	c := &noSec{fixture()}
	res, err := Sense(context.Background(), c, "repo", "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Notes[Risk], "no security source wired") {
		t.Errorf("note = %q", res.Notes[Risk])
	}
}

// noSec hides the SecuritySource of fake.
type noSec struct{ f *fake }

func (n *noSec) Builtin(ctx context.Context, name, repo, at string, args map[string]string) ([]Row, error) {
	return n.f.Builtin(ctx, name, repo, at, args)
}

func TestWeakTestCap(t *testing.T) {
	res, err := Sense(context.Background(), fixture(), "repo", "", Options{TestCap: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Notes[WeakTest], "cap 1 reached") {
		t.Errorf("note = %q, want the cap said", res.Notes[WeakTest])
	}
}

func TestKeyIsStable(t *testing.T) {
	a := Finding{Signal: Hotspot, File: "x.go", Symbol: "F"}
	b := Finding{Signal: Hotspot, File: "x.go", Symbol: "F", Line: 99}
	if a.Key() != b.Key() || a.Key() != "selfreview:hotspot:x.go:F" {
		t.Errorf("key = %q / %q", a.Key(), b.Key())
	}
	if k := (Finding{Signal: Risk, File: "x.go", Line: 4}).Key(); k != "selfreview:risk:x.go:L4" {
		t.Errorf("line key = %q", k)
	}
}

func TestCompleteFlagsPerSignal(t *testing.T) {
	res := func(f Caller, opt Options) Result {
		r, err := Sense(context.Background(), f, "repo", "", opt)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := res(fixture(), Options{}); !r.Complete[Hotspot] || !r.Complete[Duplicate] || !r.Complete[WeakTest] || !r.Complete[Risk] {
		t.Errorf("clean run complete = %v", r.Complete)
	}
	// A list that comes back exactly at its limit may be cut short.
	if r := res(fixture(), Options{HotLimit: 3}); r.Complete[Hotspot] {
		t.Errorf("hot_files at its limit must be incomplete: %v", r.Complete)
	}
	// One explain_symbol failing leaves the weak-test pass incomplete.
	f := fixture()
	f.errs = map[string]error{"explain_symbol": errors.New("boom")}
	if r := res(f, Options{}); r.Complete[WeakTest] {
		t.Error("a failed explain_symbol must make weak-test incomplete")
	}
	// parse_errors failing leaves risk incomplete; so does no security source.
	f = fixture()
	f.errs = map[string]error{"parse_errors": errors.New("boom")}
	if r := res(f, Options{}); r.Complete[Risk] {
		t.Error("a failed parse_errors must make risk incomplete")
	}
	if r := res(&noSec{fixture()}, Options{}); r.Complete[Risk] {
		t.Error("risk without a security source must be incomplete")
	}
}

func TestCollidingKeysAreDisambiguated(t *testing.T) {
	f := fixture()
	// Two FIXMEs in one file, two security findings with one rule on one line, and one lone.
	f.rows["todo_comments"] = []Row{
		{"path": "src/a.go", "line": int64(12), "tag": "FIXME", "text": "one"},
		{"path": "src/a.go", "line": int64(40), "tag": "FIXME", "text": "two"},
	}
	f.sec = []Row{
		{"severity": "high", "rule": "G101", "path": "src/a.go", "line": int64(10), "title": "same"},
		{"severity": "high", "rule": "G101", "path": "src/a.go", "line": int64(10), "title": "same"},
	}
	res, err := Sense(context.Background(), f, "repo", "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range res.Ranked {
		if seen[r.Key()] {
			t.Errorf("duplicate key %s", r.Key())
		}
		seen[r.Key()] = true
	}
	// The untouched findings keep their plain key.
	if !seen["selfreview:weak-test:src/a.go:Untested"] {
		t.Error("a finding that does not collide must keep its plain key")
	}
	if len(res.Ranked) != 9 { // 2 hotspots, 1 duplicate, 1 weak test, 5 risks: nothing merged away
		t.Errorf("ranked %d, findings were lost", len(res.Ranked))
	}
}

// A vendored or generated path is dropped from the hotspot, duplicate and risk passes (parse
// errors, security, FIXME comments); a normal path stays (issue 519).
func TestPassesSkipVendoredAndGenerated(t *testing.T) {
	vendored := "third_party/treesitter/go/src/parser.c"
	f := fixture()
	f.rows["hot_files"] = append(f.rows["hot_files"],
		Row{"path": vendored, "commits": int64(99)},
		Row{"path": "src/gen.go", "role": "generated", "commits": int64(99)})
	f.rows["largest_functions"] = append(f.rows["largest_functions"],
		Row{"path": vendored, "name": "ts_parse", "line": int64(1), "lines": int64(900)},
		Row{"path": "src/gen.go", "name": "G", "line": int64(1), "lines": int64(900)})
	f.rows["duplicate_functions"] = append(f.rows["duplicate_functions"],
		Row{"body_hash": "h3", "copies": int64(9), "lines": int64(40), "places": "third_party/treesitter/c/src/array.h:7 _array__splice, third_party/treesitter/go/src/array.h:7 _array__splice"})
	f.rows["parse_errors"] = append(f.rows["parse_errors"], Row{"path": vendored, "errors": int64(9), "error": "x"})
	f.rows["todo_comments"] = append(f.rows["todo_comments"], Row{"path": "vendor/x/y.go", "line": int64(1), "tag": "FIXME", "text": "theirs"})
	f.sec = append(f.sec, Row{"severity": "high", "rule": "G101", "path": "node_modules/p/i.js", "line": int64(1), "title": "t"})
	res, err := Sense(context.Background(), f, "repo", "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	kept := map[Signal]int{}
	for _, r := range res.Ranked {
		kept[r.Signal]++
		for _, bad := range []string{"third_party/", "src/gen.go", "vendor/", "node_modules/"} {
			if strings.HasPrefix(r.File, bad) || r.File == bad {
				t.Errorf("%s finding on %s was not skipped", r.Signal, r.File)
			}
		}
	}
	for _, s := range []Signal{Hotspot, Duplicate, Risk} {
		if kept[s] == 0 {
			t.Errorf("no %s finding kept: a normal path must stay", s)
		}
	}
}
