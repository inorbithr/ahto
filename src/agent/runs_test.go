package agent

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
)

func openRuns(t *testing.T) *runs.Store {
	t.Helper()
	st, err := runs.Open(context.Background(), runs.Settings{Path: filepath.Join(t.TempDir(), "runs", "runs.duckdb")}, runs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// eventKinds is the run's log as kind or kind:to for a state change.
func eventKinds(t *testing.T, c agentv1.AgentServiceClient, id string) (string, []*agentv1.RunEvent) {
	t.Helper()
	return eventKindsAs(t, c, "", id)
}

// eventKindsAs is eventKinds for a call made as person ("" sends none).
func eventKindsAs(t *testing.T, c agentv1.AgentServiceClient, person, id string) (string, []*agentv1.RunEvent) {
	t.Helper()
	ctx := context.Background()
	if person != "" {
		ctx = asPerson(ctx, person)
	}
	resp, err := c.ListRunEvents(ctx, &agentv1.ListRunEventsRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	var k []string
	for _, e := range resp.GetEvents() {
		if e.GetKind() == runs.KindState {
			k = append(k, "state:"+e.GetTo())
		} else {
			k = append(k, e.GetKind())
		}
	}
	return strings.Join(k, ","), resp.GetEvents()
}

// TestRunsAreRecorded: every Run and Ask is a row of the run table with its events, and
// ListRuns, GetRun and ListRunEvents read them back.
func TestRunsAreRecorded(t *testing.T) {
	ctx := context.Background()
	f := &fakeChat{models: []string{"m1"}, answer: func(turn int, _ map[string]any) []string {
		if turn%2 == 1 {
			return []string{
				`{"choices":[{"delta":{"tool_calls":[{"id":"c1","function":{"name":"ls","arguments":"{\"dir\":\".\"}"}}]}}]}`,
				`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`,
			}
		}
		return []string{
			`{"choices":[{"delta":{"content":"Done."}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":1}}`,
		}
	}}
	srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
	var logged []error
	srv.SetRuns(Runs{Store: openRuns(t), Peer: "peer-a", Log: func(_ string, err error) { logged = append(logged, err) }})
	c := dial(t, srv)

	stream, err := c.Run(ctx, &agentv1.RunRequest{Name: "default", Prompt: "list the files", Model: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for {
		m, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if m.GetRunId() == "" || id != "" && m.GetRunId() != id {
			t.Fatalf("run id %q, then %q", id, m.GetRunId())
		}
		id = m.GetRunId()
	}

	// The stream ended after the row did: it is final at once.
	got, err := c.GetRun(ctx, &agentv1.GetRunRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	r := got.GetRun()
	if r.GetState() != string(runs.Finished) || r.GetAgent() != Ollama || r.GetPeer() != "peer-a" ||
		r.ExitCode == nil || r.GetExitCode() != 0 || r.GetEndedAt() == nil || r.GetStartedAt() == nil {
		t.Fatalf("run %v", r)
	}
	if r.GetModel() != "m1" || r.GetInputTokens() != 8 || r.GetOutputTokens() != 3 {
		t.Errorf("model and usage on the row: %q %d %d", r.GetModel(), r.GetInputTokens(), r.GetOutputTokens())
	}
	if r.GetToolCalls() != 1 || r.GetFailedToolCalls() != 1 {
		t.Errorf("tool calls on the row: %d, failed %d", r.GetToolCalls(), r.GetFailedToolCalls())
	}
	kinds, evs := eventKinds(t, c, id)
	want := "state:queued,state:assigned,state:running,prompt,usage,tool_call,tool_result,usage,text,answer,state:finished"
	if kinds != want {
		t.Fatalf("events %s\nwant   %s", kinds, want)
	}
	for _, e := range evs {
		switch e.GetKind() {
		case EventToolCall:
			if e.GetText() != `ls {"dir":"."}` {
				t.Errorf("tool call %q", e.GetText())
			}
		case EventToolResult:
			if !strings.HasPrefix(e.GetText(), "ls failed: ") {
				t.Errorf("tool result %q", e.GetText())
			}
		case RunEventAnswer:
			if e.GetText() != "Done." {
				t.Errorf("answer %q", e.GetText())
			}
		case RunEventPrompt:
			if e.GetText() != "list the files" {
				t.Errorf("prompt %q", e.GetText())
			}
		case runs.KindState:
			if e.GetTo() == string(runs.Running) && e.GetText() != "agent ollama" {
				t.Errorf("running %q", e.GetText())
			}
		}
	}
	page, err := c.ListRunEvents(ctx, &agentv1.ListRunEventsRequest{Id: id, AfterSeq: 3, Limit: 2})
	if err != nil || len(page.GetEvents()) != 2 || page.GetEvents()[0].GetSeq() != 4 {
		t.Errorf("events after 3: %v %v", page, err)
	}

	// Ask gives the run id too.
	ask, err := c.Ask(ctx, &agentv1.AskRequest{Name: Ollama, Prompt: "again"})
	if err != nil || ask.GetRunId() == "" || ask.GetRunId() == id {
		t.Fatalf("ask %v %v", ask, err)
	}

	// A run that fails is failed, with the error and no exit code of a program.
	f.status, f.body = 500, `{"error":{"message":"model crashed"}}`
	_, err = c.Ask(ctx, &agentv1.AskRequest{Prompt: "x"})
	if code(err) != codes.Aborted || !strings.Contains(err.Error(), "model crashed") || !strings.Contains(err.Error(), "run ") {
		t.Fatalf("failed ask %v", err)
	}
	f.status = 0
	failed, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{States: []string{string(runs.Failed)}})
	if err != nil || len(failed.GetRuns()) != 1 {
		t.Fatalf("failed runs %v %v", failed, err)
	}
	if fr := failed.GetRuns()[0]; !strings.Contains(fr.GetError(), "model crashed") || fr.GetExitCode() != runs.NoExitCode {
		t.Errorf("failed run %v", fr)
	}

	// An agent that does not start is a failed row too: Mistral is disabled.
	if _, err := c.Ask(ctx, &agentv1.AskRequest{Name: Mistral, Prompt: "x"}); code(err) != codes.FailedPrecondition {
		t.Fatalf("disabled ask %v", err)
	}
	all, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{})
	if err != nil || len(all.GetRuns()) != 4 || all.GetNextPageToken() != "" {
		t.Fatalf("all runs %v %v", all, err)
	}
	if m := all.GetRuns()[0]; m.GetAgent() != Mistral || m.GetState() != string(runs.Failed) || !strings.Contains(m.GetError(), "disabled") {
		t.Errorf("newest run %v", m)
	}

	// Pages, newest first, and the agent filter.
	p1, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{PageSize: 3})
	if err != nil || len(p1.GetRuns()) != 3 || p1.GetNextPageToken() == "" {
		t.Fatalf("page 1 %v %v", p1, err)
	}
	p2, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{PageSize: 3, PageToken: p1.GetNextPageToken()})
	if err != nil || len(p2.GetRuns()) != 1 || p2.GetNextPageToken() != "" || p2.GetRuns()[0].GetId() != id {
		t.Fatalf("page 2 %v %v", p2, err)
	}
	// A full walk at page size 1 returns every run once, and a token is tied to its request:
	// one made under the ollama filter is refused under none, with the shared error.
	seen := map[string]bool{}
	var walkTok string
	for range 10 {
		pg, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{PageSize: 1, PageToken: walkTok})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range pg.GetRuns() {
			if seen[r.GetId()] {
				t.Errorf("run %s listed twice", r.GetId())
			}
			seen[r.GetId()] = true
		}
		if walkTok = pg.GetNextPageToken(); walkTok == "" {
			break
		}
	}
	if len(seen) != len(all.GetRuns()) || walkTok != "" {
		t.Errorf("walk saw %d of %d runs, next %q", len(seen), len(all.GetRuns()), walkTok)
	}
	olp, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{Agent: Ollama, PageSize: 1})
	if err != nil || olp.GetNextPageToken() == "" {
		t.Fatalf("ollama page %v %v", olp, err)
	}
	for _, req := range []*agentv1.ListRunsRequest{{PageToken: olp.GetNextPageToken()}, {Agent: Mistral, PageToken: olp.GetNextPageToken()}, {PageToken: id}} {
		if _, err := c.ListRuns(ctx, req); code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "page_token is not one this server gave") {
			t.Errorf("token %q under %v: %v", req.GetPageToken(), req, err)
		}
	}
	// A negative page_size is the shared InvalidArgument, like every other list rpc.
	if _, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{PageSize: -1}); code(err) != codes.InvalidArgument || status.Convert(err).Message() != "page_size -1 is not 0 or more" {
		t.Errorf("negative page_size: %v", err)
	}
	ol, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{Agent: Ollama})
	if err != nil || len(ol.GetRuns()) != 3 {
		t.Errorf("ollama runs %v %v", ol, err)
	}
	// The peer filter: this server's peer id holds every run here; no other peer holds one.
	mine, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{Peer: "peer-a"})
	if err != nil || len(mine.GetRuns()) != len(all.GetRuns()) {
		t.Errorf("runs of peer-a %v %v", mine, err)
	}
	none, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{Peer: "elsewhere"})
	if err != nil || len(none.GetRuns()) != 0 {
		t.Errorf("runs of another peer %v %v", none, err)
	}

	for _, tc := range []struct {
		name string
		err  error
		code codes.Code
	}{
		{"bad state", func() error {
			_, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{States: []string{"done"}})
			return err
		}(), codes.InvalidArgument},
		{"unknown run", func() error { _, err := c.GetRun(ctx, &agentv1.GetRunRequest{Id: "nope"}); return err }(), codes.NotFound},
		{"unknown run events", func() error {
			_, err := c.ListRunEvents(ctx, &agentv1.ListRunEventsRequest{Id: "nope"})
			return err
		}(), codes.NotFound},
		{"negative after", func() error {
			_, err := c.ListRunEvents(ctx, &agentv1.ListRunEventsRequest{Id: id, AfterSeq: -1})
			return err
		}(), codes.InvalidArgument},
	} {
		if code(tc.err) != tc.code {
			t.Errorf("%s: %v, want %s", tc.name, tc.err, tc.code)
		}
	}
	if len(logged) > 0 {
		t.Errorf("table writes failed: %v", logged)
	}
}

// TestRunsPermissions: the run table answers only where Run does.
func TestRunsPermissions(t *testing.T) {
	ctx := context.Background()
	f := &fakeChat{models: []string{"m1"}}
	srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
	srv.SetRuns(Runs{Store: openRuns(t), Peer: "p"})
	c := dial(t, srv)
	calls := map[string]func() error{
		"ListRuns": func() error { _, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{}); return err },
		"GetRun":   func() error { _, err := c.GetRun(ctx, &agentv1.GetRunRequest{Id: "x"}); return err },
		"ListRunEvents": func() error {
			_, err := c.ListRunEvents(ctx, &agentv1.ListRunEventsRequest{Id: "x"})
			return err
		},
	}
	for _, mode := range []struct {
		name string
		set  func(bool)
	}{{"public", srv.SetPublic}, {"remote", srv.AllowRemote}} {
		mode.set(true)
		for name, call := range calls {
			if err := call(); code(err) != codes.PermissionDenied {
				t.Errorf("%s %s: %v, want PermissionDenied", mode.name, name, err)
			}
		}
		mode.set(false)
	}
}

// TestRunsTableDown: a server whose table did not open runs no agent, so no run goes
// unrecorded; a server with no table at all (a library user) runs them unrecorded.
func TestRunsTableDown(t *testing.T) {
	ctx := context.Background()
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		return []string{`{"choices":[{"delta":{"content":"ok"}}]}`}
	}}
	base := f.start(t)

	down := NewServer(NewRegistry(testSettings(base), Options{Version: "test"}))
	down.SetRuns(Runs{Down: errors.New("the file is locked")})
	c := dial(t, down)
	if _, err := c.Ask(ctx, &agentv1.AskRequest{Prompt: "x"}); code(err) != codes.Unavailable || !strings.Contains(err.Error(), "locked") {
		t.Errorf("ask with the table down: %v", err)
	}
	if _, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{}); code(err) != codes.Unavailable {
		t.Errorf("list with the table down: %v", err)
	}
	if len(f.requests) != 0 {
		t.Errorf("the agent ran %d times with the table down", len(f.requests))
	}

	none := dial(t, NewServer(NewRegistry(testSettings(base), Options{Version: "test"})))
	ask, err := none.Ask(ctx, &agentv1.AskRequest{Prompt: "x"})
	if err != nil || ask.GetText() != "ok" || ask.GetRunId() != "" {
		t.Errorf("ask with no table: %v %v", ask, err)
	}
	if _, err := none.GetRun(ctx, &agentv1.GetRunRequest{Id: "x"}); code(err) != codes.Unavailable {
		t.Errorf("get with no table: %v", err)
	}
}

// TestRunsReaderLeaves: a caller that stops reading does not leave the run running.
func TestRunsReaderLeaves(t *testing.T) {
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		out := make([]string, 200)
		for i := range out {
			out[i] = `{"choices":[{"delta":{"content":"word "}}]}`
		}
		return out
	}}
	srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "p"})
	ctx, cancel := context.WithCancel(context.Background())
	ch, id, err := srv.start(ctx, &agentv1.AskRequest{Prompt: "x"}, JobAsk, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-ch
	cancel()
	for range ch { // the channel still ends, after the row
	}
	r, err := st.Get(context.Background(), id)
	if err != nil || !r.State.Final() {
		t.Fatalf("run after the reader left: %+v %v", r, err)
	}
}

// TestRunsAssignFails: a run the table could not assign ends failed, not queued for ever.
func TestRunsAssignFails(t *testing.T) {
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		return []string{`{"choices":[{"delta":{"content":"ok"}}]}`}
	}}
	srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st}) // no peer: Assign refuses
	if _, err := dial(t, srv).Ask(context.Background(), &agentv1.AskRequest{Prompt: "x"}); code(err) != codes.Unavailable {
		t.Fatalf("ask with no peer: %v", err)
	}
	all, err := st.List(context.Background(), runs.Filter{})
	if err != nil || len(all) != 1 {
		t.Fatalf("runs %+v %v", all, err)
	}
	if r := all[0]; r.State != runs.Failed || !strings.Contains(r.Error, "not assigned") || r.EndedAt.IsZero() {
		t.Fatalf("the unassigned run: %+v", r)
	}
	if len(f.requests) != 0 {
		t.Errorf("the agent ran %d times", len(f.requests))
	}
}

// TestRunsLateFinish: a run marked lost while it still ran (the machine slept past its
// lease) stays lost, and its log keeps how it ended.
func TestRunsLateFinish(t *testing.T) {
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		out := make([]string, 200)
		for i := range out {
			out[i] = `{"choices":[{"delta":{"content":"word "}}]}`
		}
		return out
	}}
	srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
	st := openRuns(t)
	var logged []error
	srv.SetRuns(Runs{Store: st, Peer: "p", Log: func(_ string, err error) { logged = append(logged, err) }})
	ctx := context.Background()
	ch, id, err := srv.start(ctx, &agentv1.AskRequest{Prompt: "x"}, JobAsk, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-ch // running, and held: the recorder waits on this reader
	if _, err := st.Transition(ctx, id, runs.Change{From: runs.Running, To: runs.Lost, Error: "the lease ran out"}); err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	r, err := st.Get(ctx, id)
	if err != nil || r.State != runs.Lost {
		t.Fatalf("run %+v %v", r, err)
	}
	evs, err := st.Events(ctx, id, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	last := evs[len(evs)-1]
	if last.Kind != RunEventLateFinish || last.Text != "finished after it was marked lost, exit 0" {
		t.Fatalf("last event %+v", last)
	}
	if len(logged) != 0 {
		t.Errorf("logged %v", logged)
	}
}

// A run with three tool calls, one of them failed, keeps tool_calls=3 and failed=1 on its
// row, with or without a usage event, and the list shows them.
func TestRunsCountToolCalls(t *testing.T) {
	ctx := context.Background()
	for _, withUsage := range []bool{true, false} {
		srv := NewServer(NewRegistry(testSettings(""), Options{Version: "test"}))
		srv.SetRuns(Runs{Store: openRuns(t), Peer: "p"})
		rec, err := srv.begin(ctx, runs.New{Agent: Claude}, "p", "m1")
		if err != nil {
			t.Fatal(err)
		}
		in := make(chan Event, 16)
		call := func(id string, failed bool) {
			in <- Event{Kind: EventToolCall, Tool: &ToolCall{ID: id, Name: "ls"}}
			in <- Event{Kind: EventToolResult, Tool: &ToolCall{ID: id, Name: "ls", IsError: failed}}
		}
		call("a", false)
		call("b", true)
		call("c", false)
		if withUsage {
			in <- Event{Kind: EventUsage, Usage: &Usage{InputTokens: 4, OutputTokens: 2, Turns: 3}}
		}
		in <- Event{Kind: EventDone, Text: "ok", ExitCode: new(int)}
		close(in)
		for range rec.follow(ctx, Task{}, Claude, in) {
		}
		c := dial(t, srv)
		got, err := c.GetRun(ctx, &agentv1.GetRunRequest{Id: rec.ID()})
		if err != nil {
			t.Fatal(err)
		}
		r := got.GetRun()
		if r.GetToolCalls() != 3 || r.GetFailedToolCalls() != 1 {
			t.Errorf("usage %v: row has tool_calls=%d failed=%d", withUsage, r.GetToolCalls(), r.GetFailedToolCalls())
		}
		if withUsage && (r.GetTurns() != 3 || r.GetInputTokens() != 4) {
			t.Errorf("usage kept with the counts: %v", r)
		}
		list, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{})
		if err != nil || len(list.GetRuns()) != 1 || list.GetRuns()[0].GetToolCalls() != 3 || list.GetRuns()[0].GetFailedToolCalls() != 1 {
			t.Errorf("list %v %v", list, err)
		}
	}
}

// TestRunsRecordRefusedPaths: a patch that changes a path outside the run's declared edit
// paths gets a refused_paths event; without declared paths, or inside them, it gets none.
func TestRunsRecordRefusedPaths(t *testing.T) {
	ctx := context.Background()
	patch := func() *Patch {
		return &Patch{Patch: runs.Patch{BaseCommit: testCommit, Files: []string{"pkg/a/x.go", "pkg/ab/y.go", "z.go"}}}
	}
	for _, c := range []struct {
		name  string
		paths []string
		want  string // the event's text; "" for no event
	}{
		{"none declared", nil, ""},
		{"all inside", []string{"pkg", "z.go"}, ""},
		{"some outside", []string{"pkg/a"}, "pkg/ab/y.go, z.go"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := NewServer(NewRegistry(testSettings(""), Options{Version: "test"}))
			srv.SetRuns(Runs{Store: openRuns(t), Peer: "p"})
			rec, err := srv.begin(ctx, runs.New{Agent: Claude}, "p", "m1")
			if err != nil {
				t.Fatal(err)
			}
			in := make(chan Event, 4)
			in <- Event{Kind: EventPatch, Patch: patch()}
			in <- Event{Kind: EventDone, Text: "ok", ExitCode: new(int)}
			close(in)
			for range rec.follow(ctx, Task{EditPaths: c.paths}, Claude, in) {
			}
			_, evs := eventKinds(t, dial(t, srv), rec.ID())
			got, n := "", 0
			for _, e := range evs {
				if e.GetKind() == RunEventRefusedPaths {
					got, n = e.GetText(), n+1
				}
			}
			if got != c.want || (c.want == "") != (n == 0) {
				t.Errorf("refused_paths = %q (%d events); want %q", got, n, c.want)
			}
		})
	}
}

// TestRunsReadOnlyOwn: with a standing function (identity on), a caller that is not an admin
// reads the runs it started and no others, in ListRuns, GetRun and ListRunEvents; a run of
// another person, and one that records no starter, is NotFound to it, which does not tell the
// run exists. An admin reads every run (atlas/rfc/0047, "Runs").
func TestRunsReadOnlyOwn(t *testing.T) {
	f := &fakeChat{models: []string{"m1"}}
	srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "p"})
	as := func(person string) context.Context {
		return metadata.NewIncomingContext(context.Background(), metadata.Pairs(protocol.MDPerson, person))
	}
	srv.SetStanding(func(ctx context.Context) (string, bool, error) {
		p := protocol.FromGateway(ctx, protocol.MDPerson)
		switch p {
		case "":
			return "", false, status.Error(codes.Unauthenticated, "no session")
		case "root":
			return p, true, nil
		}
		return p, false, nil
	})
	id := map[string]string{}
	for _, by := range []string{"ann", "bob", ""} {
		r, err := st.Create(context.Background(), runs.New{Agent: "claude", StartedBy: by})
		if err != nil {
			t.Fatal(err)
		}
		id[by] = r.ID
	}
	list := func(person string) (n int, only string) {
		resp, err := srv.ListRuns(as(person), &agentv1.ListRunsRequest{})
		if err != nil {
			t.Fatalf("ListRuns as %s: %v", person, err)
		}
		for _, r := range resp.GetRuns() {
			only = r.GetId()
		}
		return len(resp.GetRuns()), only
	}
	if n, only := list("ann"); n != 1 || only != id["ann"] {
		t.Errorf("ann lists %d runs (last %s), want hers only (%s)", n, only, id["ann"])
	}
	if n, _ := list("bob"); n != 1 {
		t.Errorf("bob lists %d runs, want 1", n)
	}
	if n, _ := list("root"); n != 3 {
		t.Errorf("an admin lists %d runs, want 3, the one with no starter too", n)
	}
	for _, c := range []struct {
		by, run string
		want    codes.Code
	}{
		{"ann", id["ann"], codes.OK}, {"ann", id["bob"], codes.NotFound}, {"ann", id[""], codes.NotFound},
		{"root", id["bob"], codes.OK}, {"root", id[""], codes.OK},
	} {
		_, err := srv.GetRun(as(c.by), &agentv1.GetRunRequest{Id: c.run})
		if code(err) != c.want {
			t.Errorf("GetRun %s as %s: %v, want %v", c.run, c.by, err, c.want)
		}
		_, err = srv.ListRunEvents(as(c.by), &agentv1.ListRunEventsRequest{Id: c.run})
		if code(err) != c.want {
			t.Errorf("ListRunEvents %s as %s: %v, want %v", c.run, c.by, err, c.want)
		}
	}
	// A caller whose standing cannot be read gets the error and no run.
	if _, err := srv.ListRuns(context.Background(), &agentv1.ListRunsRequest{}); code(err) != codes.Unauthenticated {
		t.Errorf("no session: %v", err)
	}
	// With no standing function (identity off) every run is read, as before.
	srv.SetStanding(nil)
	if resp, err := srv.ListRuns(context.Background(), &agentv1.ListRunsRequest{}); err != nil || len(resp.GetRuns()) != 3 {
		t.Errorf("identity off: %v %v, want 3 runs", resp.GetRuns(), err)
	}
}
