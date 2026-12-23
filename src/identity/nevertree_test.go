package identity

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// taskRPC is a method of TaskService served under verb.
func taskRPC(t testing.TB, name, verb string) *transcode.Rpc {
	r := rpcOf(t, "task", taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods().ByName(protoreflect.Name(name)))
	r.Bindings = []transcode.Binding{{Verb: verb}}
	return r
}

// Trees of 60 tasks with random parents, repositories and issues: every read that serves tasks
// leaves out exactly those that a repository of their own, of their issue or of a task above bars.
// far adds a repository that is on the list and was never in this lake.
func TestNeverShareTaskTrees(t *testing.T) {
	for _, far := range []bool{false, true} {
		t.Run(fmt.Sprintf("far=%v", far), func(t *testing.T) {
			for seed := uint64(1); seed <= 6; seed++ {
				neverTree(t, seed, far)
			}
		})
	}
}

func neverTree(t *testing.T, seed uint64, far bool) {
	rnd := rand.New(rand.NewPCG(seed, 7))
	f, _, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	st, _ := neverStore(t, f)
	// Most names are empty: what is barred is barred for the whole subtree, and the rest must stay to see.
	repos := append(make([]string, 12), "1", "2", "3", "github.com/acme/x", "github.com/other/secret")
	bad := map[string]bool{"3": true, "github.com/other/secret": true, "github.com/other/far": true}
	issues := append(make([]string, 11), "github.com/acme/tracker", "github.com/other/secret")
	if far {
		repos = append(repos, "github.com/other/far")
		issues = append(issues, "github.com/other/far")
	}
	var ids []string
	barred := map[string]bool{}
	open := 0
	for i := range 60 {
		parent := ""
		if i > 3 {
			parent = ids[rnd.IntN(len(ids))]
		}
		repo, issue := repos[rnd.IntN(len(repos))], issues[rnd.IntN(len(issues))]
		if i == 0 {
			repo, issue = "1", ""
		}
		req := &taskv1.AddTaskRequest{ParentId: parent, Title: fmt.Sprintf("t%d", i), RepositoryId: repo, Hours: 1}
		if rnd.IntN(2) == 0 {
			req.Labels = []string{"x"}
		}
		if rnd.IntN(2) == 0 {
			req.DueOn = "2020-01-01"
		}
		if issue != "" {
			req.Issue = &taskv1.IssueRef{Kind: "github_issue", Repo: issue, Number: int64(i + 1)}
		}
		r, err := st.AddTask(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		id := r.GetTask().GetId()
		ids = append(ids, id)
		barred[id] = bad[repo] || bad[issue] || barred[parent]
		if !barred[id] {
			open++
		}
	}
	if open < 10 || open > 50 {
		t.Fatalf("seed %d: %d of 60 tasks are open, too few of one kind to tell", seed, open)
	}
	for who, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		check := func(name string, req, m proto.Message, err error, pick func() []string) {
			t.Helper()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			rpc := taskRPC(t, name, http.MethodGet)
			if _, err := f.svc.Authorize(c, rpc, req); err != nil {
				t.Errorf("seed %d %s %s refused: %v", seed, who, name, err)
				return
			}
			raw := pick()
			var want []string
			for _, id := range raw {
				if !barred[id] {
					want = append(want, id)
				}
			}
			if err := filterAnswer(t, f, c, rpc, m); err != nil {
				t.Errorf("seed %d %s %s filter: %v", seed, who, name, err)
				return
			}
			got := pick()
			leak, denied := 0, 0
			for _, id := range got {
				if barred[id] {
					leak++
				}
			}
			for _, id := range want {
				if !slices.Contains(got, id) {
					denied++
				}
			}
			if leak+denied > 0 {
				t.Errorf("seed %d %s %s: %d raw, want %d, got %d: %d leaked, %d wrongly left out", seed, who, name, len(raw), len(want), len(got), leak, denied)
			}
		}
		lists := []*taskv1.ListTasksRequest{{}, {Label: "x"}, {ParentId: ids[0]}, {PageSize: 7}}
		for _, req := range lists {
			m, err := st.ListTasks(t.Context(), req)
			check("ListTasks", req, m, err, func() (o []string) {
				for _, k := range m.GetTasks() {
					o = append(o, k.GetId())
				}
				return o
			})
		}
		tree, err := st.GetTree(t.Context(), &taskv1.GetTreeRequest{Id: ids[0]})
		check("GetTree", &taskv1.GetTreeRequest{Id: ids[0]}, tree, err, func() (o []string) {
			for _, k := range tree.GetNodes() {
				o = append(o, k.GetTask().GetId())
			}
			return o
		})
		next, err := st.ListNext(t.Context(), &taskv1.ListNextRequest{})
		check("ListNext", &taskv1.ListNextRequest{}, next, err, func() (o []string) {
			for _, k := range next.GetTasks() {
				o = append(o, k.GetId())
			}
			return o
		})
		late, err := st.ListLate(t.Context(), &taskv1.ListLateRequest{})
		check("ListLate", &taskv1.ListLateRequest{}, late, err, func() (o []string) {
			for _, k := range late.GetTasks() {
				o = append(o, k.GetTask().GetId())
			}
			return o
		})
		plan, err := st.PlanTasks(t.Context(), &taskv1.PlanTasksRequest{RootId: ids[0]})
		check("PlanTasks", &taskv1.PlanTasksRequest{RootId: ids[0]}, plan, err, func() (o []string) {
			for _, k := range plan.GetMisses() {
				o = append(o, k.GetTask().GetId())
			}
			for _, d := range plan.GetDays() {
				for _, k := range d.GetItems() {
					o = append(o, k.GetTaskId())
				}
			}
			return o
		})
		exp, err := st.Export(t.Context(), &taskv1.ExportRequest{})
		check("Export", &taskv1.ExportRequest{}, exp, err, func() (o []string) {
			for _, k := range exp.GetExport().GetOps() {
				o = append(o, k.GetTaskId())
			}
			return o
		})
		get := taskRPC(t, "GetTask", http.MethodGet)
		for _, id := range ids {
			req := &taskv1.GetTaskRequest{Id: id}
			_, err := f.svc.Authorize(c, get, req)
			if (err != nil) != barred[id] {
				t.Errorf("seed %d %s GetTask: refused=%v, barred=%v", seed, who, err != nil, barred[id])
				continue
			}
			if err != nil {
				continue
			}
			m, err := st.GetTask(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			n := len(m.GetPath())
			if err := filterAnswer(t, f, c, get, m); err != nil || m.GetTask().GetId() != id || len(m.GetPath()) != n {
				t.Errorf("seed %d %s GetTask of an open task: err %v, path %d of %d", seed, who, err, len(m.GetPath()), n)
			}
		}
	}
}
