package agent

import (
	"context"
	"strings"
	"testing"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/sandbox"
)

const (
	asst1 = `{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":10,"cache_creation_input_tokens":5,"cache_read_input_tokens":7,"output_tokens":1},"content":[{"type":"text","text":"a"}]}}`
	// the same API message again (a parallel tool call): counted once
	asst1b = `{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":10,"cache_creation_input_tokens":5,"cache_read_input_tokens":7,"output_tokens":1},"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`
	asst2  = `{"type":"assistant","message":{"id":"m2","usage":{"input_tokens":20,"cache_read_input_tokens":3,"output_tokens":1},"content":[{"type":"text","text":"b"}]}}`
)

// The CLI's assistant lines carry message.usage: the parser sends a running total per
// message id (final false), and the result line's total (final true) replaces it. The
// price is known only when the CLI gave one and the route is Anthropic's.
func TestClaudeParserRunningUsage(t *testing.T) {
	p := &claudeParser{names: map[string]string{}}
	evs := parseLines(p, asst1, asst1b, asst2,
		`{"type":"result","subtype":"success","result":"ok","num_turns":2,"total_cost_usd":0.02,"usage":{"input_tokens":30,"output_tokens":9}}`)
	var us []Usage
	for _, e := range evs {
		if e.Kind == EventUsage {
			us = append(us, *e.Usage)
		}
	}
	want := []Usage{
		{InputTokens: 15, OutputTokens: 1, CachedTokens: 7, Turns: 1},
		{InputTokens: 35, OutputTokens: 2, CachedTokens: 10, Turns: 2},
		{InputTokens: 30, OutputTokens: 9, CostUSD: 0.02, Turns: 2, Final: true, CostKnown: true},
	}
	if len(us) != len(want) {
		t.Fatalf("usage events %+v", us)
	}
	for i := range want {
		if us[i] != want[i] {
			t.Errorf("usage %d: %+v, want %+v", i, us[i], want[i])
		}
	}

	// a non-Anthropic route, and a result without a price: 0 and unknown
	for name, p := range map[string]*claudeParser{
		"other route": {names: map[string]string{}, noCost: true},
		"no price":    {names: map[string]string{}},
	} {
		line := `{"type":"result","result":"ok","num_turns":1,"total_cost_usd":0.5,"usage":{"input_tokens":1}}`
		if name == "no price" {
			line = `{"type":"result","result":"ok","num_turns":1,"usage":{"input_tokens":1}}`
		}
		u := parseLines(p, line)[0].Usage
		if !u.Final || u.CostKnown || u.CostUSD != 0 {
			t.Errorf("%s: %+v", name, u)
		}
	}
}

// usageBox is a box whose agent prints the lines, then (when stay is set) waits for its run to end.
func usageBox(stay bool, lines ...string) (*fakeBox, <-chan struct{}) {
	started := make(chan struct{})
	return &fakeBox{agent: func(ctx context.Context, emit func(sandbox.Event)) (int, error) {
		for _, l := range lines {
			emit(sandbox.Event{Type: sandbox.EventStdout, Data: []byte(l + "\n")})
		}
		close(started)
		if stay {
			<-ctx.Done()
			return 1, ctx.Err()
		}
		return 0, nil
	}}, started
}

// A peer's running and final usage ride the Dispatch stream unchanged to the caller's
// client, final is set once, on the last one, and the caller's table keeps every usage row
// and the final total in the run's columns.
func TestDispatchUsageForwardedAndStored(t *testing.T) {
	ctx := context.Background()
	box, _ := usageBox(false, asst1, asst1b, asst2,
		`{"type":"result","subtype":"success","result":"done","num_turns":2,"total_cost_usd":0.02,"usage":{"input_tokens":30,"output_tokens":9}}`)
	peer, _ := newPeer(t, peerSettings(), box)
	caller, cst := newCaller(t, peer, 0)
	c := dial(t, caller)
	stream, err := c.Run(asPerson(ctx, "p-admin"), &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := drain[*agentv1.RunResponse](stream)
	if err != nil {
		t.Fatal(err)
	}
	var us []*agentv1.Usage
	for _, m := range msgs {
		if u := m.GetEvent().GetUsage(); u != nil {
			us = append(us, u)
		}
	}
	if len(us) != 3 || us[0].GetFinal() || us[1].GetFinal() || !us[2].GetFinal() || us[0].GetInputTokens() != 15 || us[1].GetInputTokens() != 35 {
		t.Fatalf("usage on the stream %v", us)
	}
	if !us[2].GetCostKnown() || us[2].GetCostUsd() != 0.02 || us[0].GetCostKnown() {
		t.Errorf("cost flags %v", us)
	}
	id := msgs[0].GetRunId()
	_, evs := eventKinds(t, c, id)
	var rows []string
	for _, e := range evs {
		if e.GetKind() == EventUsage {
			rows = append(rows, e.GetText())
		}
	}
	if len(rows) != 3 || !strings.HasPrefix(rows[0], "running:") || !strings.HasPrefix(rows[2], "final:") || !strings.Contains(rows[2], "$0.0200") {
		t.Errorf("usage rows %q", rows)
	}
	if r, err := cst.Get(ctx, id); err != nil || r.Usage.InputTokens != 30 || r.Usage.OutputTokens != 9 || !r.Usage.CostKnown || r.Usage.CostUSD != 0.02 {
		t.Errorf("row columns %+v %v", r.Usage, err)
	}
	// GetRun and ListRuns carry the flag, so a client tells a price from an unknown.
	if got, err := c.GetRun(asPerson(ctx, "p-admin"), &agentv1.GetRunRequest{Id: id}); err != nil || !got.GetRun().GetCostKnown() || got.GetRun().GetCostUsd() != 0.02 {
		t.Errorf("GetRun %v %v", got.GetRun(), err)
	}
	if list, err := c.ListRuns(asPerson(ctx, "p-admin"), &agentv1.ListRunsRequest{}); err != nil || len(list.GetRuns()) == 0 || !list.GetRuns()[0].GetCostKnown() {
		t.Errorf("ListRuns %v %v", list.GetRuns(), err)
	}
}

// A run whose final usage carries no price stores cost_known false and returns it false
// on the row, GetRun and ListRuns: $0 there means unknown, not free.
func TestDispatchUnknownPriceStoredUnknown(t *testing.T) {
	ctx := context.Background()
	box, _ := usageBox(false, asst1,
		`{"type":"result","subtype":"success","result":"done","num_turns":1,"usage":{"input_tokens":30,"output_tokens":9}}`)
	peer, _ := newPeer(t, peerSettings(), box)
	caller, cst := newCaller(t, peer, 0)
	c := dial(t, caller)
	stream, err := c.Run(asPerson(ctx, "p-admin"), &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := drain[*agentv1.RunResponse](stream)
	if err != nil {
		t.Fatal(err)
	}
	id := msgs[0].GetRunId()
	if r, err := cst.Get(ctx, id); err != nil || r.Usage.InputTokens != 30 || r.Usage.CostKnown || r.Usage.CostUSD != 0 {
		t.Errorf("row %+v %v", r.Usage, err)
	}
	if got, err := c.GetRun(asPerson(ctx, "p-admin"), &agentv1.GetRunRequest{Id: id}); err != nil || got.GetRun().GetCostKnown() {
		t.Errorf("GetRun %v %v", got.GetRun(), err)
	}
	if list, err := c.ListRuns(asPerson(ctx, "p-admin"), &agentv1.ListRunsRequest{}); err != nil || len(list.GetRuns()) == 0 || list.GetRuns()[0].GetCostKnown() {
		t.Errorf("ListRuns %v %v", list.GetRuns(), err)
	}
}

// A cancelled run has no end-of-run total, because the CLI's result line never came: its
// row keeps the last running total, no usage event says final, and the price is unknown.
func TestCancelledRunKeepsRunningUsage(t *testing.T) {
	box, started := usageBox(true, asst1, asst2)
	cst, _, id, msgs, c, _ := cancelDispatched(t, box, started)
	r, err := cst.Get(context.Background(), id)
	if err != nil || r.State != runs.Cancelled {
		t.Fatalf("row %+v %v", r, err)
	}
	if r.Usage.InputTokens != 35 || r.Usage.CachedTokens != 10 || r.Usage.CostUSD != 0 {
		t.Errorf("row usage %+v: want the running total", r.Usage)
	}
	for _, m := range msgs {
		if u := m.GetEvent().GetUsage(); u != nil && u.GetFinal() {
			t.Errorf("a cancelled run sent a final usage: %v", u)
		}
	}
	_, evs := eventKinds(t, c, id)
	n := 0
	for _, e := range evs {
		if e.GetKind() == EventUsage {
			n++
			if !strings.HasPrefix(e.GetText(), "running:") || !strings.Contains(e.GetText(), "cost unknown") {
				t.Errorf("usage row %q", e.GetText())
			}
		}
	}
	if n != 2 {
		t.Errorf("%d usage rows, want 2", n)
	}
}
