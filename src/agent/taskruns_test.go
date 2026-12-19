package agent

import (
	"context"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/inorbithr/ahto/src/protocol"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/runs"
	tasks "github.com/inorbithr/ahto/src/task"
)

// quickChat is a chat endpoint whose agent answers at once.
func quickChat(t *testing.T) string {
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		return []string{`{"choices":[{"delta":{"content":"ok"}}]}`, `{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`}
	}}
	return f.start(t)
}

// taskRunsServer is a server with a run table and a real task store, agents.task_runs as
// asked.
func taskRunsServer(t *testing.T, on bool) (agentv1.AgentServiceClient, *tasks.Store) {
	t.Helper()
	s := testSettings(quickChat(t))
	s.TaskRuns = on
	srv := NewServer(NewRegistry(s, Options{Version: "test"}))
	srv.SetRuns(Runs{Store: openRuns(t), Peer: "peer-a"})
	ts, err := tasks.Open(context.Background(), tasks.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, tasks.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ts.Close() })
	srv.SetTasks(func(ctx context.Context, id string) (bool, error) {
		_, err := ts.GetTask(ctx, &taskv1.GetTaskRequest{Id: id})
		return err == nil, nil
	})
	return dial(t, srv), ts
}

func addTask(t *testing.T, ts *tasks.Store, title string) string {
	t.Helper()
	r, err := ts.AddTask(context.Background(), &taskv1.AddTaskRequest{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return r.GetTask().GetId()
}

func askRun(t *testing.T, c agentv1.AgentServiceClient, req *agentv1.AskRequest) string {
	t.Helper()
	req.Prompt = "go"
	r, err := c.Ask(context.Background(), req)
	if err != nil {
		t.Fatalf("ask %v: %v", req, err)
	}
	return r.GetRunId()
}

// TestRunsTiedToTasks: a run started with task_id shows on the task's run summary, and
// parent_run_id links a child to its parent (RFC 0056 step 1).
func TestRunsTiedToTasks(t *testing.T) {
	ctx := context.Background()
	c, ts := taskRunsServer(t, true)
	id := addTask(t, ts, "ship it")
	other := addTask(t, ts, "another")

	parent := askRun(t, c, &agentv1.AskRequest{TaskId: id, Harness: "any-tool", Host: "tab 1"})
	child := askRun(t, c, &agentv1.AskRequest{ParentRunId: parent}) // takes its parent's task
	askRun(t, c, &agentv1.AskRequest{TaskId: other})
	askRun(t, c, &agentv1.AskRequest{}) // tied to nothing

	got, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{TaskId: id})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*agentv1.Run{}
	for _, r := range got.GetRuns() {
		byID[r.GetId()] = r
	}
	if len(byID) != 2 || byID[parent] == nil || byID[child] == nil {
		t.Fatalf("the task's runs are %v, want the parent %s and the child %s", got.GetRuns(), parent, child)
	}
	if p := byID[parent]; p.GetTaskId() != id || p.GetParentRunId() != "" || p.GetHarness() != "any-tool" || p.GetHost() != "tab 1" {
		t.Errorf("parent row %v", p)
	}
	if k := byID[child]; k.GetTaskId() != id || k.GetParentRunId() != parent {
		t.Errorf("child row %v: task and parent not recorded", k)
	}
	kids, err := c.ListRuns(ctx, &agentv1.ListRunsRequest{ParentRunId: parent})
	if err != nil || len(kids.GetRuns()) != 1 || kids.GetRuns()[0].GetId() != child {
		t.Errorf("children of the parent: %v, %v", kids.GetRuns(), err)
	}
}

func TestRunsRefuseUnknownTaskAndParent(t *testing.T) {
	c, ts := taskRunsServer(t, true)
	id := addTask(t, ts, "a")
	other := addTask(t, ts, "b")
	parent := askRun(t, c, &agentv1.AskRequest{TaskId: id})
	for _, tc := range []struct {
		name   string
		req    *agentv1.AskRequest
		code   codes.Code
		reason string
	}{
		{"unknown task", &agentv1.AskRequest{Prompt: "go", TaskId: "no-such-task"}, codes.NotFound, ReasonTaskNotFound},
		{"unknown parent", &agentv1.AskRequest{Prompt: "go", ParentRunId: "no-such-run"}, codes.NotFound, ReasonParentRunNotFound},
		{"parent on another task", &agentv1.AskRequest{Prompt: "go", TaskId: other, ParentRunId: parent}, codes.InvalidArgument, ReasonParentRunOtherTask},
	} {
		_, err := c.Ask(context.Background(), tc.req)
		if code(err) != tc.code {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.code)
			continue
		}
		if got, _ := reason(t, err); got != tc.reason {
			t.Errorf("%s: reason %q, want %q (%v)", tc.name, got, tc.reason, err)
		}
	}
	// A refused start leaves no row behind.
	all, err := c.ListRuns(context.Background(), &agentv1.ListRunsRequest{})
	if err != nil || len(all.GetRuns()) != 1 {
		t.Errorf("runs after three refusals: %v, %v; want only the parent", all.GetRuns(), err)
	}
}

// TestRunsTieNeedsWriteAndRead: a task the caller may not write is as missing as an unknown
// one, and a parent run the caller may not read is as missing as an unknown one, so neither
// refusal tells that the id exists (RFC 0056, RFC 0047).
func TestRunsTieNeedsWriteAndRead(t *testing.T) {
	const mine, also, theirs = "t-mine", "t-also", "t-theirs" // the caller may write the first two
	s := testSettings(quickChat(t))
	s.TaskRuns = true
	srv := NewServer(NewRegistry(s, Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "p"})
	srv.SetTasks(func(_ context.Context, id string) (bool, error) { return id == mine || id == also, nil })
	srv.SetStanding(func(ctx context.Context) (string, bool, error) {
		return protocol.FromGateway(ctx, protocol.MDPerson), false, nil
	})
	cl := dial(t, srv)
	other, err := st.Create(context.Background(), runs.New{Agent: Ollama, StartedBy: "p2", TaskID: mine})
	if err != nil {
		t.Fatal(err)
	}
	own, err := st.Create(context.Background(), runs.New{Agent: Ollama, StartedBy: "p1", TaskID: mine})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(req *agentv1.AskRequest) error {
		req.Prompt = "go"
		_, err := cl.Ask(asPerson(context.Background(), "p1"), req)
		return err
	}
	for _, tc := range []struct {
		name   string
		req    *agentv1.AskRequest
		code   codes.Code
		reason string
	}{
		{"task the caller may not write", &agentv1.AskRequest{TaskId: theirs}, codes.NotFound, ReasonTaskNotFound},
		{"unknown task", &agentv1.AskRequest{TaskId: "no-such-task"}, codes.NotFound, ReasonTaskNotFound},
		{"another person's run as parent", &agentv1.AskRequest{ParentRunId: other.ID}, codes.NotFound, ReasonParentRunNotFound},
		{"unknown parent", &agentv1.AskRequest{ParentRunId: "no-such-run"}, codes.NotFound, ReasonParentRunNotFound},
		{"readable parent on another task", &agentv1.AskRequest{TaskId: also, ParentRunId: own.ID}, codes.InvalidArgument, ReasonParentRunOtherTask},
	} {
		err := ask(tc.req)
		got, _ := reason(t, err)
		if code(err) != tc.code || got != tc.reason {
			t.Errorf("%s: %v (reason %q), want %v %q", tc.name, err, got, tc.code, tc.reason)
		}
	}
	if err := ask(&agentv1.AskRequest{TaskId: mine, ParentRunId: own.ID}); err != nil {
		t.Errorf("own task and own parent: %v", err)
	}
	if err := ask(&agentv1.AskRequest{ParentRunId: own.ID}); err != nil {
		t.Errorf("own parent hands its task down: %v", err)
	}
}

// TestRunsTaskRunsOff: with agents.task_runs off (the default) the fields are ignored and
// the run is tied to nothing, as before.
func TestRunsTaskRunsOff(t *testing.T) {
	c, _ := taskRunsServer(t, false)
	id := askRun(t, c, &agentv1.AskRequest{TaskId: "no-such-task", ParentRunId: "no-such-run", Harness: "x"})
	got, err := c.GetRun(context.Background(), &agentv1.GetRunRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	if r := got.GetRun(); r.GetTaskId() != "" || r.GetParentRunId() != "" || r.GetHarness() != "" {
		t.Errorf("setting off, the row still carries %v", r)
	}
}

// TestRunTaskLabelsNeedTheTaskStore: a server with no task store refuses a task_id rather
// than record an id nothing checked.
func TestRunTaskLabelsNeedTheTaskStore(t *testing.T) {
	s := testSettings(quickChat(t))
	s.TaskRuns = true
	srv := NewServer(NewRegistry(s, Options{Version: "test"}))
	srv.SetRuns(Runs{Store: openRuns(t), Peer: "p"})
	_, err := dial(t, srv).Ask(context.Background(), &agentv1.AskRequest{Prompt: "go", TaskId: "x"})
	if code(err) != codes.FailedPrecondition {
		t.Errorf("no task store: %v", err)
	}
}

func TestAssigneeKind(t *testing.T) {
	for in, want := range map[string]string{"": "", "ana@example.com": "person", "Ana": "person", "agent:reviewer": "agent"} {
		if got := tasks.AssigneeKind(in); got != want {
			t.Errorf("AssigneeKind(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestHarnessNeutral: the task, run-table and run-record code never compares a string
// against a harness or model name (RFC 0056, "the rule for everything here"). Only the
// harness adapters at the edge (claude.go, codex.go) know one; a task, a run and an app
// carry them as opaque text.
func TestHarnessNeutral(t *testing.T) {
	names := map[string]bool{"claude": true, "codex": true, "grok": true, "mistral": true, "ollama": true, "deepseek": true, "gpt": true, "opus": true, "sonnet": true, "haiku": true, "gemini": true}
	for _, n := range Names {
		names[n] = true
	}
	known := func(e ast.Expr) (string, bool) {
		l, ok := e.(*ast.BasicLit)
		if !ok || l.Kind != token.STRING {
			return "", false
		}
		v, _ := strconv.Unquote(l.Value)
		v = strings.ToLower(v)
		for n := range names {
			if v == n || strings.HasPrefix(v, n+"-") || strings.HasPrefix(v, n+":") {
				return v, true
			}
		}
		return "", false
	}
	var files []string
	for _, dir := range []string{"../task", "../runs"} {
		m, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(m) == 0 {
			t.Fatalf("no files in %s: %v", dir, err)
		}
		files = append(files, m...)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		tree, err := goparser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BinaryExpr:
				if x.Op == token.EQL || x.Op == token.NEQ {
					for _, e := range []ast.Expr{x.X, x.Y} {
						if v, ok := known(e); ok {
							t.Errorf("%s compares against %q", fset.Position(x.Pos()), v)
						}
					}
				}
			case *ast.CaseClause:
				for _, e := range x.List {
					if v, ok := known(e); ok {
						t.Errorf("%s switches on %q", fset.Position(e.Pos()), v)
					}
				}
			}
			return true
		})
	}
}

// BenchmarkRunStart is the run table's part of a run start: the row made and assigned.
func BenchmarkRunStart(b *testing.B) {
	srv := NewServer(NewRegistry(testSettings("http://127.0.0.1:1"), Options{Version: "test"}))
	st, err := runs.Open(b.Context(), runs.Settings{Path: filepath.Join(b.TempDir(), "runs", "runs.duckdb")}, runs.Options{})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	srv.SetRuns(Runs{Store: st, Peer: "p"})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := srv.begin(b.Context(), runs.New{Agent: Ollama}, "p", "m1"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkTie is the check a start makes of the task and parent it names: off is the
// gate alone, on names a task of the store and a parent run.
func BenchmarkTie(b *testing.B) {
	for _, on := range []bool{false, true} {
		name := "off"
		if on {
			name = "on"
		}
		b.Run(name, func(b *testing.B) {
			srv := NewServer(NewRegistry(func() Settings { s := testSettings("http://127.0.0.1:1"); s.TaskRuns = on; return s }(), Options{Version: "test"}))
			st, err := runs.Open(b.Context(), runs.Settings{Path: filepath.Join(b.TempDir(), "runs", "runs.duckdb")}, runs.Options{})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = st.Close() })
			srv.SetRuns(Runs{Store: st, Peer: "p"})
			srv.SetTasks(func(context.Context, string) (bool, error) { return true, nil })
			parent, err := st.Create(b.Context(), runs.New{Agent: Ollama, TaskID: "t1"})
			if err != nil {
				b.Fatal(err)
			}
			req := &agentv1.AskRequest{TaskId: "t1", ParentRunId: parent.ID}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := srv.tie(b.Context(), req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
