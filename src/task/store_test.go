package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/ulid"
)

// schemaFile is a store file with the schema and nothing in it: no peer id yet, which Open writes.
var schemaFile = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "ahto-task-schema")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "tasks.duckdb")
	db, _, err := duckdb.OpenStore(context.Background(), duckdb.StoreFile{Name: "task", Migrations: "tasks", Key: "tasks.path", Path: path})
	if err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil { // writes everything into the one file
		return nil, err
	}
	return os.ReadFile(path)
})

// newPath is the path of a new store whose file has the schema already. Making it runs every
// migration, each one waits for the disk, and most tests need one store or more.
func newPath(t testing.TB) string {
	t.Helper()
	b, err := schemaFile()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tasks.duckdb")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A store from a copy is the one Open makes from nothing, and two copies are two nodes.
func TestNewPathIsANewStore(t *testing.T) {
	t.Parallel()
	open := func(path string) (peer string, schema []string) {
		st, err := Open(t.Context(), Settings{Path: path}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = st.Close() }()
		rows, err := st.db.QueryContext(t.Context(), `SELECT sql FROM duckdb_tables() UNION ALL SELECT sql FROM duckdb_indexes() ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			schema = append(schema, s)
		}
		if err := rows.Err(); err != nil || len(schema) == 0 {
			t.Fatalf("%d tables: %v", len(schema), err)
		}
		return st.PeerID(), schema
	}
	made, want := open(filepath.Join(t.TempDir(), "made.duckdb"))
	one, got := open(newPath(t))
	two, _ := open(newPath(t))
	if !slices.Equal(got, want) {
		t.Errorf("a copy's schema is not the one Open makes:\n%q\n%q", got, want)
	}
	if one == two || one == made {
		t.Errorf("the stores have the peer ids %q, %q and %q", made, one, two)
	}
}

func openStore(t testing.TB) *Store {
	t.Helper()
	st, err := Open(t.Context(), Settings{Path: newPath(t)}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func add(t testing.TB, st *Store, parent, title string, opts ...func(*taskv1.AddTaskRequest)) *taskv1.Task {
	t.Helper()
	req := &taskv1.AddTaskRequest{ParentId: parent, Title: title}
	for _, o := range opts {
		o(req)
	}
	resp, err := st.AddTask(t.Context(), req)
	if err != nil {
		t.Fatalf("add %s: %v", title, err)
	}
	return resp.GetTask()
}

func link(t testing.TB, st *Store, from, to string) error {
	t.Helper()
	_, err := st.AddLink(t.Context(), &taskv1.AddLinkRequest{FromId: from, ToId: to, Kind: taskv1.LinkKind_LINK_KIND_DEPENDS_ON})
	return err
}

func setState(st *Store, ctx context.Context, id string, s taskv1.State, mod ...func(*taskv1.SetStateRequest)) (*taskv1.Task, error) {
	req := &taskv1.SetStateRequest{Id: id, State: s}
	for _, m := range mod {
		m(req)
	}
	resp, err := st.SetState(ctx, req)
	return resp.GetTask(), err
}

// guardOf is the rule a refusal names, "?" for a FAILED_PRECONDITION that names none, else "".
func guardOf(err error) string {
	s := status.Convert(err)
	for _, d := range s.Details() {
		if r, ok := d.(*taskv1.Refusal); ok {
			return r.GetGuard()
		}
	}
	if s.Code() == codes.FailedPrecondition {
		return "?"
	}
	return ""
}

// lastBody is the body of the task's newest op.
func lastBody(t *testing.T, st *Store, id string) body {
	t.Helper()
	h, err := st.ListHistory(t.Context(), &taskv1.ListHistoryRequest{TaskId: id, PageSize: 1})
	if err != nil || len(h.GetOps()) == 0 {
		t.Fatalf("history of %s: %v", id, err)
	}
	var b body
	if err := json.Unmarshal([]byte(h.GetOps()[0].GetBody()), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// TestGuards walks every state rule: refused with its name, then forced, the force kept in the op.
func TestGuards(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	project := add(t, st, "", "project")
	child := add(t, st, project.GetId(), "child")
	dep := add(t, st, "", "dependency")
	if err := link(t, st, child.GetId(), dep.GetId()); err != nil {
		t.Fatal(err)
	}

	evidence := func(r *taskv1.SetStateRequest) { r.Evidence = []string{"tests pass"} }
	tests := []struct {
		name  string
		id    string
		state taskv1.State
		mod   func(*taskv1.SetStateRequest)
		guard string
	}{
		{"doing with an open dependency", child.GetId(), taskv1.State_STATE_DOING, nil, ruleDependencies},
		{"done with an open child", project.GetId(), taskv1.State_STATE_DONE, evidence, ruleOpenChildren},
		{"done without evidence", dep.GetId(), taskv1.State_STATE_DONE, nil, ruleEvidence},
		{"dropped without a reason", dep.GetId(), taskv1.State_STATE_DROPPED, nil, ruleReason},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mods := []func(*taskv1.SetStateRequest){}
			if tc.mod != nil {
				mods = append(mods, tc.mod)
			}
			_, err := setState(st, ctx, tc.id, tc.state, mods...)
			if g := guardOf(err); g != tc.guard {
				t.Fatalf("guard = %q (%v), want %q", g, err, tc.guard)
			}
			if !forceable[tc.guard] {
				t.Fatalf("%s is not forceable", tc.guard)
			}
		})
	}

	// Forced: the op keeps why.
	got, err := setState(st, ctx, child.GetId(), taskv1.State_STATE_DOING, func(r *taskv1.SetStateRequest) { r.ForceReason = "the dependency is done elsewhere" })
	if err != nil || got.GetState() != taskv1.State_STATE_DOING {
		t.Fatalf("forced doing: %v %v", got.GetState(), err)
	}
	if b := lastBody(t, st, child.GetId()); b.ForceReason != "the dependency is done elsewhere" || len(b.Forced) != 1 || b.Forced[0] != ruleDependencies {
		t.Fatalf("forced op body = %+v", b)
	}

	// The happy path: evidence, then done; leaving done needs a reason.
	if _, err := setState(st, ctx, dep.GetId(), taskv1.State_STATE_DONE, evidence); err != nil {
		t.Fatal(err)
	}
	if _, err := setState(st, ctx, dep.GetId(), taskv1.State_STATE_DOING); guardOf(err) != ruleReason {
		t.Fatalf("leaving done: %v", err)
	}
	if _, err := setState(st, ctx, dep.GetId(), taskv1.State_STATE_DOING, func(r *taskv1.SetStateRequest) { r.Reason = "found a bug" }); err != nil {
		t.Fatal(err)
	}
	if _, err := setState(st, ctx, project.GetId(), taskv1.State_STATE_DONE, evidence, func(r *taskv1.SetStateRequest) { r.ForceReason = "closing the project early" }); err != nil {
		t.Fatal(err)
	}
	if b := lastBody(t, st, project.GetId()); len(b.Forced) != 1 || b.Forced[0] != ruleOpenChildren {
		t.Fatalf("forced done body = %+v", b)
	}

	// A task is not added done, and the structural rules are not forced.
	if _, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "x", State: taskv1.State_STATE_DONE}); guardOf(err) != ruleState {
		t.Fatalf("add done: %v", err)
	}
	if _, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "x", ParentId: ulid.New(time.Now())}); guardOf(err) != ruleMissing {
		t.Fatalf("add under a missing parent: %v", err)
	}
	// A done parent takes no new open child; reopening it first does.
	if _, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "late", ParentId: project.GetId()}); guardOf(err) != ruleParentClosed || forceable[ruleParentClosed] {
		t.Fatalf("add under a done parent: %v", err)
	}
	// The same guard holds a move: an open task does not go under a done parent, and nothing forces it.
	loose := add(t, st, "", "loose")
	if _, err := st.MoveTask(ctx, &taskv1.MoveTaskRequest{Id: loose.GetId(), ParentId: project.GetId()}); guardOf(err) != ruleParentClosed {
		t.Fatalf("move under a done parent: %v", err)
	}
	if got, err := st.GetTask(ctx, &taskv1.GetTaskRequest{Id: loose.GetId()}); err != nil || got.GetTask().GetParentId() != "" {
		t.Fatalf("a refused move changed the task: %v %v", got, err)
	}
	// A done task may be filed under a done parent.
	if _, err := setState(st, ctx, loose.GetId(), taskv1.State_STATE_DONE, evidence); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MoveTask(ctx, &taskv1.MoveTaskRequest{Id: loose.GetId(), ParentId: project.GetId()}); err != nil {
		t.Fatalf("move a done task under a done parent: %v", err)
	}
	if forceable[ruleMoveCycle] || forceable[ruleDependencyCycle] {
		t.Fatal("cycle rules must not be forceable")
	}
}

// TestCycles refuses a move into the task's own subtree and a dependency loop.
func TestCycles(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	a := add(t, st, "", "a")
	b := add(t, st, a.GetId(), "b")
	c := add(t, st, b.GetId(), "c")

	for _, to := range []string{a.GetId(), b.GetId(), c.GetId()} {
		_, err := st.MoveTask(ctx, &taskv1.MoveTaskRequest{Id: a.GetId(), ParentId: to})
		if guardOf(err) != ruleMoveCycle {
			t.Fatalf("move a under %s: %v", to, err)
		}
	}
	// A move out and back is fine, and the subtree moves with it.
	moved, err := st.MoveTask(ctx, &taskv1.MoveTaskRequest{Id: b.GetId()})
	if err != nil || moved.GetTask().GetParentId() != "" {
		t.Fatalf("move b to the top: %v", err)
	}
	got, err := st.GetTask(ctx, &taskv1.GetTaskRequest{Id: c.GetId()})
	if err != nil || len(got.GetPath()) != 1 || got.GetPath()[0].GetId() != b.GetId() {
		t.Fatalf("path of c after the move = %v, %v", got.GetPath(), err)
	}

	x := add(t, st, "", "x")
	y := add(t, st, "", "y")
	z := add(t, st, "", "z")
	if err := link(t, st, x.GetId(), y.GetId()); err != nil {
		t.Fatal(err)
	}
	if err := link(t, st, y.GetId(), z.GetId()); err != nil {
		t.Fatal(err)
	}
	if err := link(t, st, z.GetId(), x.GetId()); guardOf(err) != ruleDependencyCycle {
		t.Fatalf("z depends on x: %v", err)
	}
	if err := link(t, st, x.GetId(), x.GetId()); guardOf(err) != ruleDependencyCycle && status.Code(err) != codes.InvalidArgument {
		t.Fatalf("x depends on x: %v", err)
	}
	// A relates link may close a loop: only depends_on orders work.
	if _, err := st.AddLink(ctx, &taskv1.AddLinkRequest{FromId: z.GetId(), ToId: x.GetId(), Kind: taskv1.LinkKind_LINK_KIND_RELATES}); err != nil {
		t.Fatal(err)
	}
}

// TestConcurrentCAS lets many writers race on one version: one wins, the rest see the task as it is.
func TestConcurrentCAS(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	task := add(t, st, "", "contested")
	const n = 16
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			_, errs[i] = st.UpdateTask(ctx, &taskv1.UpdateTaskRequest{
				Id: task.GetId(), ExpectedVersion: task.GetVersion(),
				Task:       &taskv1.Task{Title: fmt.Sprintf("writer %d", i)},
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"title"}},
			})
		})
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		s := status.Convert(err)
		if s.Code() != codes.Aborted {
			t.Fatalf("loser: %v", err)
		}
		var cur *taskv1.Task
		for _, d := range s.Details() {
			if c, ok := d.(*taskv1.Conflict); ok {
				cur = c.GetCurrent()
			}
		}
		if cur == nil || cur.GetVersion() == task.GetVersion() {
			t.Fatalf("conflict without the current task: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d writers won, want 1", won)
	}
	// No expected version: last writer wins.
	if _, err := st.UpdateTask(ctx, &taskv1.UpdateTaskRequest{Id: task.GetId(), Task: &taskv1.Task{Title: "blind"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"title"}}}); err != nil {
		t.Fatal(err)
	}
}

// fakeLog is an op log of another node, made the way Export writes one.
type fakeLog struct {
	peer string
	seq  int64
	ms   int64
	ops  []*taskv1.Op
}

func (l *fakeLog) op(t testing.TB, task, kind string, b *body) {
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	l.seq++
	l.ms++
	o := &op{Peer: l.peer, Seq: l.seq, HLC: fmt.Sprintf(hlcFormat, l.ms, 0), Task: task, Kind: kind, Body: string(raw)}
	o.ID = o.hash()
	l.ops = append(l.ops, o.proto())
}

func (l *fakeLog) create(t testing.TB, parent, rank, title string, hours float64, due string) string {
	id := ulid.New(time.UnixMilli(l.ms))
	l.op(t, id, "create", &body{ParentID: &parent, Rank: rank, State: "ready", Title: &title, Hours: &hours, DueOn: &due})
	return id
}

// TestLargeTree times the tree and rollup reads of 10k tasks (target: under 300 ms). A
// rollup counts the subtree under a task, the task left out.
func TestLargeTree(t *testing.T) {
	if testing.Short() {
		t.Skip("10k tasks")
	}
	st := openStore(t)
	ctx := t.Context()
	l := &fakeLog{peer: "test-peer", ms: time.Now().UnixMilli()}
	var projects []string
	rank := func(prev *string) string { *prev = rankAfter(*prev); return *prev }
	var pr string
	total := 0
	for p := range 10 {
		pid := l.create(t, "", rank(&pr), fmt.Sprintf("project %d", p), 0, "")
		projects = append(projects, pid)
		total++
		var er string
		for e := range 10 {
			eid := l.create(t, pid, rank(&er), fmt.Sprintf("epic %d.%d", p, e), 0, "")
			total++
			var tr string
			for i := range 100 {
				due := fmt.Sprintf("2026-12-%02d", 1+i%28)
				l.create(t, eid, rank(&tr), fmt.Sprintf("task %d.%d.%d", p, e, i), 1.5, due)
				total++
			}
		}
	}
	start := time.Now()
	imp, err := st.Import(ctx, &taskv1.ImportRequest{Export: &taskv1.TaskExport{Format: Format, PeerId: l.peer, Ops: l.ops}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("import of %d ops: %v", len(l.ops), time.Since(start))
	if int(imp.GetTasks()) != total {
		t.Fatalf("imported %d tasks, want %d", imp.GetTasks(), total)
	}

	start = time.Now()
	tree, err := st.GetTree(ctx, &taskv1.GetTreeRequest{Id: projects[0], PageSize: 1000})
	if err != nil {
		t.Fatal(err)
	}
	one := time.Since(start)
	if tree.GetTotal() != 1011 || tree.GetNodes()[0].GetRollup().GetTotal() != 1010 || tree.GetNodes()[0].GetRollup().GetHours() != 1500 {
		t.Fatalf("project tree: total %d, rollup %v", tree.GetTotal(), tree.GetNodes()[0].GetRollup())
	}

	start = time.Now()
	all, err := st.GetTree(ctx, &taskv1.GetTreeRequest{Depth: 1, PageSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	whole := time.Since(start)
	var sum int32
	for _, n := range all.GetNodes() {
		if n.GetDepth() == 0 {
			sum += n.GetRollup().GetTotal()
		}
	}
	if sum != int32(total-len(projects)) {
		t.Fatalf("rollups of the roots add up to %d, want %d", sum, total-len(projects))
	}

	start = time.Now()
	got, err := st.GetTask(ctx, &taskv1.GetTaskRequest{Id: projects[9]})
	if err != nil || got.GetRollup().GetTotal() != 1010 || got.GetRollup().GetLatestDueOn() != "2026-12-28" {
		t.Fatalf("project rollup = %v, %v", got.GetRollup(), err)
	}
	task := time.Since(start)
	t.Logf("10k tree: one project (1011 nodes) %v, whole tree with rollups %v, GetTask with rollup %v", one, whole, task)
	// The target holds for a normal build. Under -race the times are only logged, because the
	// detector made this test 13 to 28 times slower on a 2-core CI runner.
	if whole > 300*time.Millisecond && !raceDetector {
		t.Errorf("whole-tree rollup took %v, target 300ms", whole)
	}

	// The plan of the whole node: 10k tasks, 15k hours at 8 a day.
	start = time.Now()
	plan, err := st.PlanTasks(ctx, &taskv1.PlanTasksRequest{StartOn: "2026-12-01", PageSize: 1000})
	if err != nil || plan.GetPlanned() != 10000 || plan.GetEndsOn() != "2032-01-18" {
		t.Fatalf("plan of 10k tasks: planned %d, ends %s, %v", plan.GetPlanned(), plan.GetEndsOn(), err)
	}
	planned := time.Since(start)
	t.Logf("10k plan: %v", planned)
	if planned > 500*time.Millisecond && !raceDetector {
		t.Errorf("plan of 10k tasks took %v, target 500ms", planned)
	}
}

// TestExportImport moves a whole tree to an empty store and back.
func TestExportImport(t *testing.T) {
	t.Parallel()
	src := openStore(t)
	ctx := t.Context()
	p := add(t, src, "", "project", func(r *taskv1.AddTaskRequest) { r.Labels = []string{"x"} })
	a := add(t, src, p.GetId(), "a", func(r *taskv1.AddTaskRequest) { r.DueOn = "2026-12-01"; r.Hours = 2 })
	b := add(t, src, p.GetId(), "b", func(r *taskv1.AddTaskRequest) { r.BeforeId = a.GetId() })
	if err := link(t, src, b.GetId(), a.GetId()); err != nil {
		t.Fatal(err)
	}
	if _, err := src.AddComment(ctx, &taskv1.AddCommentRequest{TaskId: a.GetId(), Text: "looks right"}); err != nil {
		t.Fatal(err)
	}
	if _, err := setState(src, ctx, a.GetId(), taskv1.State_STATE_DONE, func(r *taskv1.SetStateRequest) { r.Pr = "#12" }); err != nil {
		t.Fatal(err)
	}
	gone := add(t, src, p.GetId(), "gone")
	if _, err := src.RemoveTask(ctx, &taskv1.RemoveTaskRequest{Id: gone.GetId(), Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	ex, err := src.Export(ctx, &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}

	dst := openStore(t)
	imp, err := dst.Import(ctx, &taskv1.ImportRequest{Export: ex.GetExport()})
	if err != nil {
		t.Fatal(err)
	}
	if imp.GetAdded() != int32(len(ex.GetExport().GetOps())) || imp.GetSkipped() != 0 || imp.GetTasks() != 3 {
		t.Fatalf("import = %v", imp)
	}
	for _, id := range []string{p.GetId(), a.GetId(), b.GetId()} {
		x, err1 := src.GetTask(ctx, &taskv1.GetTaskRequest{Id: id})
		y, err2 := dst.GetTask(ctx, &taskv1.GetTaskRequest{Id: id})
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if !proto.Equal(x, y) {
			t.Fatalf("task %s differs after import:\n%v\n%v", id, x, y)
		}
	}
	tree, err := dst.GetTree(ctx, &taskv1.GetTreeRequest{Id: p.GetId()})
	if err != nil || len(tree.GetNodes()) != 3 || tree.GetNodes()[1].GetTask().GetId() != b.GetId() {
		t.Fatalf("tree after import = %v, %v", tree.GetNodes(), err)
	}
	h1, _ := src.ListHistory(ctx, &taskv1.ListHistoryRequest{TaskId: p.GetId(), Subtree: true, PageSize: 100})
	h2, _ := dst.ListHistory(ctx, &taskv1.ListHistoryRequest{TaskId: p.GetId(), Subtree: true, PageSize: 100})
	if len(h1.GetOps()) == 0 || len(h1.GetOps()) != len(h2.GetOps()) {
		t.Fatalf("history: %d ops, then %d", len(h1.GetOps()), len(h2.GetOps()))
	}

	// Again: nothing new. Back into the source: nothing new either.
	again, err := dst.Import(ctx, &taskv1.ImportRequest{Export: ex.GetExport()})
	if err != nil || again.GetAdded() != 0 || again.GetSkipped() != imp.GetAdded() {
		t.Fatalf("second import = %v, %v", again, err)
	}
	// The destination writes on; its ops go back to the source.
	if _, err := dst.AddTask(ctx, &taskv1.AddTaskRequest{ParentId: p.GetId(), Title: "from the copy"}); err != nil {
		t.Fatal(err)
	}
	back, _ := dst.Export(ctx, &taskv1.ExportRequest{})
	ret, err := src.Import(ctx, &taskv1.ImportRequest{Export: back.GetExport()})
	if err != nil || ret.GetAdded() != 1 || ret.GetTasks() != 4 {
		t.Fatalf("import back = %v, %v", ret, err)
	}

	// A changed op is refused, and so is another format.
	bad := proto.Clone(ex.GetExport()).(*taskv1.TaskExport)
	bad.GetOps()[0].Body = `{"title":"changed"}`
	if _, err := openStore(t).Import(ctx, &taskv1.ImportRequest{Export: bad}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("tampered op: %v", err)
	}
	bad.Format = "something.else"
	if _, err := dst.Import(ctx, &taskv1.ImportRequest{Export: bad}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("other format: %v", err)
	}
}

// TestReadsAndNext covers ListNext order, ListTasks filters, history and watch.
func TestReadsAndNext(t *testing.T) {
	st := openStore(t)
	ctx := t.Context()
	ready := func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_READY }
	p := add(t, st, "", "project")
	late := add(t, st, p.GetId(), "late", ready, func(r *taskv1.AddTaskRequest) { r.DueOn = "2026-12-20" })
	soon := add(t, st, p.GetId(), "soon", ready, func(r *taskv1.AddTaskRequest) { r.DueOn = "2026-12-02" })
	undated := add(t, st, p.GetId(), "undated", ready)
	blocked := add(t, st, p.GetId(), "blocked", ready, func(r *taskv1.AddTaskRequest) { r.DueOn = "2026-12-01" })
	add(t, st, p.GetId(), "backlog")
	if err := link(t, st, blocked.GetId(), late.GetId()); err != nil {
		t.Fatal(err)
	}

	watchCtx, stop := context.WithCancel(ctx)
	defer stop()
	seen := make(chan *taskv1.Op, 16)
	go func() {
		_ = st.Watch(watchCtx, &taskv1.WatchTasksRequest{TaskId: p.GetId()}, func(m *taskv1.WatchTasksResponse) error { seen <- m.GetOp(); return nil })
	}()

	next, err := st.ListNext(ctx, &taskv1.ListNextRequest{ParentId: p.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{soon.GetId(), late.GetId(), undated.GetId()}
	if got := ids(next.GetTasks()); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("next = %v, want %v", got, want)
	}

	list, err := st.ListTasks(ctx, &taskv1.ListTasksRequest{ParentId: p.GetId(), States: []taskv1.State{taskv1.State_STATE_READY}, PageSize: 2})
	if err != nil || list.GetTotal() != 4 || len(list.GetTasks()) != 2 || list.GetNextPageToken() == "" {
		t.Fatalf("list = %v, %v", list, err)
	}
	rest, err := st.ListTasks(ctx, &taskv1.ListTasksRequest{ParentId: p.GetId(), States: []taskv1.State{taskv1.State_STATE_READY}, PageSize: 2, PageToken: list.GetNextPageToken()})
	if err != nil || len(rest.GetTasks()) != 2 || rest.GetNextPageToken() != "" {
		t.Fatalf("second page = %v, %v", rest, err)
	}

	// A change under the project reaches the watcher.
	time.Sleep(50 * time.Millisecond)
	if _, err := st.AddComment(ctx, &taskv1.AddCommentRequest{TaskId: soon.GetId(), Text: "on it"}); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-seen:
		if o.GetTaskId() != soon.GetId() || o.GetKind() != taskv1.OpKind_OP_KIND_COMMENT {
			t.Fatalf("watched op = %v", o)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher saw nothing")
	}

	h, err := st.ListHistory(ctx, &taskv1.ListHistoryRequest{TaskId: soon.GetId(), Kinds: []taskv1.OpKind{taskv1.OpKind_OP_KIND_COMMENT}})
	if err != nil || len(h.GetOps()) != 1 {
		t.Fatalf("comment history = %v, %v", h, err)
	}
}

func ids(ts []*taskv1.Task) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.GetId()
	}
	return out
}

// TestServer answers UNAVAILABLE without a store and PERMISSION_DENIED in public mode.
func TestServer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	down := NewServer(nil, errors.New("held by another process"))
	if _, err := down.ListTasks(ctx, &taskv1.ListTasksRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("no store: %v", err)
	}
	s := NewServer(openStore(t), nil)
	if _, err := s.AddTask(ctx, &taskv1.AddTaskRequest{Title: "t"}); err != nil {
		t.Fatal(err)
	}
	s.SetPublic(true)
	if _, err := s.ListTasks(ctx, &taskv1.ListTasksRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("public: %v", err)
	}
	if _, err := s.Local(); err != nil {
		t.Fatal(err)
	}
}

// A plan miss carries its hours, and an answer over no open task says so in its hint.
func TestMissHoursAndAllDoneHint(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	root := add(t, st, "", "project").GetId()
	late := add(t, st, root, "late", func(r *taskv1.AddTaskRequest) { r.Hours, r.DueOn = 4, "2026-12-01" }).GetId()
	l, err := st.ListLate(ctx, &taskv1.ListLateRequest{RootId: root, StartOn: "2026-12-02"})
	if err != nil || len(l.GetTasks()) != 1 || l.GetTasks()[0].GetTask().GetHours() != 4 || l.GetHint() != "" {
		t.Fatalf("late = %v, %v; want one miss with 4 hours and no hint", l, err)
	}
	for _, id := range []string{late, root} {
		if _, err := setState(st, ctx, id, taskv1.State_STATE_DONE, func(r *taskv1.SetStateRequest) { r.Evidence = []string{"done"} }); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.ListNext(ctx, &taskv1.ListNextRequest{}); err != nil || n.GetHint() != allDoneHint {
		t.Errorf("next hint = %q, %v", n.GetHint(), err)
	}
	if c, err := st.GetChain(ctx, &taskv1.GetChainRequest{RootId: root}); err != nil || c.GetHint() != allDoneHint {
		t.Errorf("chain hint = %q, %v", c.GetHint(), err)
	}
	if l, err := st.ListLate(ctx, &taskv1.ListLateRequest{RootId: root}); err != nil || l.GetHint() != allDoneHint {
		t.Errorf("late hint = %q, %v", l.GetHint(), err)
	}
	if p, err := st.PlanTasks(ctx, &taskv1.PlanTasksRequest{RootId: root}); err != nil || p.GetHint() != allDoneHint {
		t.Errorf("plan hint = %q, %v", p.GetHint(), err)
	}
}
