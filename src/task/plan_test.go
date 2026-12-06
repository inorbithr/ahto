package task

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
)

// spec is a task of a planning case: a title, its hours, due day and start day, and
// the titles it depends on. A title with a '/' is a child: "p/a" is a under p.
type spec struct {
	title      string
	hours      float64
	due, start string
	deps       []string
}

// build adds the specs under one project and answers its id and the ids by title.
func build(t *testing.T, st *Store, specs []spec) (string, map[string]string) {
	t.Helper()
	root := add(t, st, "", "project").GetId()
	ids := map[string]string{"project": root}
	for _, s := range specs {
		parent, title := root, s.title
		if i := strings.LastIndex(title, "/"); i >= 0 {
			parent, title = ids[title[:i]], title[i+1:]
		}
		ids[title] = add(t, st, parent, title, func(r *taskv1.AddTaskRequest) {
			r.Hours, r.DueOn, r.StartOn = s.hours, s.due, s.start
		}).GetId()
	}
	for _, s := range specs {
		for _, d := range s.deps {
			from := ids[s.title[strings.LastIndex(s.title, "/")+1:]]
			if err := link(t, st, from, ids[d]); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root, ids
}

// days writes a plan as "12-01 a 6* b 2 | 12-02 b 2*": the day, then each task's hours,
// a star where it ends.
func days(ds []*taskv1.PlanDay) string {
	var out []string
	for _, d := range ds {
		s := d.GetDay()[5:]
		for _, it := range d.GetItems() {
			s += fmt.Sprintf(" %s %g", it.GetTitle(), it.GetHours())
			if it.GetEnds() {
				s += "*"
			}
		}
		out = append(out, s)
	}
	return strings.Join(out, " | ")
}

// misses writes misses as "b after_due 12-05, c dependency_cycle".
func misses(ms []*taskv1.Miss) string {
	var out []string
	for _, m := range ms {
		s := m.GetTask().GetTitle() + " " + m.GetReason()
		if e := m.GetEndsOn(); e != "" {
			s += " " + e[5:]
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func TestPlan(t *testing.T) {
	cases := []struct {
		name        string
		specs       []spec
		perDay      float64
		cycle       [2]string // a depends_on link written past the guard
		days        string
		misses      string
		late        string
		chain       string
		unestimated int32
	}{{
		name: "dependencies first, soonest due first",
		specs: []spec{
			{title: "a", hours: 6},
			{title: "b", hours: 4, due: "2026-12-02", deps: []string{"a"}},
			{title: "c", hours: 3, due: "2026-12-01"},
		},
		days:  "12-01 c 3* a 5 | 12-02 a 1* b 4*",
		chain: "a b",
	}, {
		name: "no estimate takes no time, no due day goes last and is never late",
		specs: []spec{
			{title: "free", hours: 2},
			{title: "check", due: "2026-12-01"},
			{title: "dated", hours: 2, due: "2026-12-01"},
		},
		days:        "12-01 check 0* dated 2* free 2*",
		chain:       "free",
		unestimated: 1,
	}, {
		name:   "capacity overflow ends after the due day",
		perDay: 2,
		specs: []spec{
			{title: "big", hours: 7, due: "2026-12-02"},
			{title: "after", hours: 1, due: "2026-12-10", deps: []string{"big"}},
		},
		days:   "12-01 big 2 | 12-02 big 2 | 12-03 big 2 | 12-04 big 1* after 1*",
		misses: "big after_due 12-04",
		late:   "big after_due 12-04",
		chain:  "big after",
	}, {
		name: "a dependency cycle cannot be ordered",
		specs: []spec{
			{title: "x", hours: 1, deps: []string{"y"}},
			{title: "y", hours: 1},
			{title: "z", hours: 1, deps: []string{"x"}},
			{title: "ok", hours: 1},
		},
		cycle:  [2]string{"y", "x"},
		days:   "12-01 ok 1*",
		misses: "project dependency_cycle, x dependency_cycle, y dependency_cycle, z dependency_cycle",
		chain:  "ok",
	}, {
		name: "overdue, a parent after its children, a start day",
		specs: []spec{
			{title: "old", hours: 1, due: "2026-11-20"},
			{title: "plan", hours: 1, due: "2026-12-01"},
			{title: "plan/step", hours: 8},
			{title: "later", hours: 2, start: "2026-12-04"},
		},
		days:   "12-01 old 1* step 7 | 12-02 step 1* plan 1* | 12-04 later 2*",
		misses: "old overdue 12-01, plan after_due 12-02",
		late:   "old overdue 12-01, plan after_due 12-02",
		chain:  "step plan",
	}, {
		name:   "past the horizon",
		perDay: 1,
		specs: []spec{
			{title: "huge", hours: 5000},
			{title: "next", hours: 1, deps: []string{"huge"}},
			{title: "small", hours: 1},
		},
		days:   "12-01 small 1*",
		misses: "project beyond_horizon, huge beyond_horizon, next beyond_horizon",
		chain:  "huge next",
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := openStore(t)
			ctx := t.Context()
			root, ids := build(t, st, c.specs)
			if c.cycle[0] != "" {
				if _, err := st.db.ExecContext(ctx, `INSERT INTO task_links VALUES (?, ?, 'depends_on')`, ids[c.cycle[0]], ids[c.cycle[1]]); err != nil {
					t.Fatal(err)
				}
			}
			p, err := st.PlanTasks(ctx, &taskv1.PlanTasksRequest{RootId: root, HoursPerDay: c.perDay, StartOn: "2026-12-01"})
			if err != nil {
				t.Fatal(err)
			}
			if got := days(p.GetDays()); got != c.days {
				t.Errorf("days\n got %s\nwant %s", got, c.days)
			}
			if got := misses(p.GetMisses()); got != c.misses {
				t.Errorf("misses\n got %s\nwant %s", got, c.misses)
			}
			if p.GetUnestimated() != c.unestimated {
				t.Errorf("unestimated %d, want %d", p.GetUnestimated(), c.unestimated)
			}
			l, err := st.ListLate(ctx, &taskv1.ListLateRequest{RootId: root, HoursPerDay: c.perDay, StartOn: "2026-12-01"})
			if err != nil {
				t.Fatal(err)
			}
			if got := misses(l.GetTasks()); got != c.late {
				t.Errorf("late\n got %s\nwant %s", got, c.late)
			}
			ch, err := st.GetChain(ctx, &taskv1.GetChainRequest{RootId: root})
			if err != nil {
				t.Fatal(err)
			}
			var titles []string
			for _, tk := range ch.GetTasks() {
				titles = append(titles, tk.GetTitle())
			}
			if got := strings.Join(titles, " "); got != c.chain {
				t.Errorf("chain %q, want %q", got, c.chain)
			}
			if c.cycle[0] != "" && len(ch.GetCycleIds()) != 4 {
				t.Errorf("cycle ids %v, want the project, x, y and z", ch.GetCycleIds())
			}
		})
	}
}

// TestPlanReads checks the guards and the paging of the planning reads.
func TestPlanReads(t *testing.T) {
	st := openStore(t)
	ctx := t.Context()
	root, ids := build(t, st, []spec{
		{title: "a", hours: 8, due: "2026-11-01"},
		{title: "b", hours: 8},
		{title: "c", hours: 8},
	})
	for _, req := range []*taskv1.PlanTasksRequest{
		{RootId: root, HoursPerDay: 25},
		{RootId: root, HoursPerDay: -1},
		{RootId: root, StartOn: "12/01/2026"},
		{RootId: root, PageSize: -1},
	} {
		if _, err := st.PlanTasks(ctx, req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("PlanTasks(%v) = %v, want InvalidArgument", req, err)
		}
	}
	// An oversized page is the largest one (AIP-158), not an error.
	if _, err := st.PlanTasks(ctx, &taskv1.PlanTasksRequest{RootId: root, PageSize: 1001}); err != nil {
		t.Errorf("PlanTasks(page_size 1001): %v", err)
	}
	if _, err := st.GetChain(ctx, &taskv1.GetChainRequest{RootId: "missing"}); status.Code(err) != codes.NotFound {
		t.Errorf("chain of a missing root: %v", err)
	}
	// Paged by day; the misses come on the first page only.
	var seen []string
	tok := ""
	for page := 0; ; page++ {
		p, err := st.PlanTasks(ctx, &taskv1.PlanTasksRequest{RootId: root, StartOn: "2026-12-01", PageSize: 2, PageToken: tok})
		if err != nil {
			t.Fatal(err)
		}
		if (page == 0) != (len(p.GetMisses()) == 1) {
			t.Errorf("page %d misses %v", page, p.GetMisses())
		}
		if p.GetPlanned() != 3 || p.GetEndsOn() != "2026-12-03" {
			t.Errorf("page %d planned %d, ends %s", page, p.GetPlanned(), p.GetEndsOn())
		}
		seen = append(seen, days(p.GetDays()))
		if tok = p.GetNextPageToken(); tok == "" {
			break
		}
	}
	if got := strings.Join(seen, " / "); got != "12-01 a 8* | 12-02 b 8* / 12-03 c 8*" {
		t.Errorf("pages %s", got)
	}
	// A done task is not planned; the whole node plans when no root is given; the
	// root itself is planned with its subtree.
	if _, err := setState(st, ctx, ids["a"], taskv1.State_STATE_DONE, func(r *taskv1.SetStateRequest) { r.Evidence = []string{"ran it"} }); err != nil {
		t.Fatal(err)
	}
	all, err := st.PlanTasks(ctx, &taskv1.PlanTasksRequest{StartOn: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	if got := days(all.GetDays()); got != "12-01 b 8* | 12-02 c 8*" {
		t.Errorf("every task: %s", got)
	}
	// A parent without hours ends with its last child, and is late after its due day.
	if _, err := st.UpdateTask(ctx, &taskv1.UpdateTaskRequest{Id: root, Task: &taskv1.Task{DueOn: "2026-12-01"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"due_on"}}}); err != nil {
		t.Fatal(err)
	}
	if l, err := st.ListLate(ctx, &taskv1.ListLateRequest{StartOn: "2026-12-01"}); err != nil || misses(l.GetTasks()) != "project after_due 12-02" {
		t.Errorf("late project: %v, %v", l, err)
	}
	// Today is the store's clock when no start_on is given.
	if p, err := st.PlanTasks(ctx, &taskv1.PlanTasksRequest{RootId: ids["b"]}); err != nil || len(p.GetDays()) != 1 {
		t.Errorf("plan from today: %v, %v", p, err)
	}
}

// ListNext lists ready tasks only; PlanTasks counts every open task. When they differ,
// ListNext says why instead of answering an empty list.
func TestNextAgreesWithPlan(t *testing.T) {
	st := openStore(t)
	ctx := t.Context()
	p := add(t, st, "", "project")
	a := add(t, st, p.GetId(), "a")
	add(t, st, p.GetId(), "b")

	plan, err := st.PlanTasks(ctx, &taskv1.PlanTasksRequest{RootId: p.GetId(), StartOn: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	next, err := st.ListNext(ctx, &taskv1.ListNextRequest{ParentId: p.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	if len(next.GetTasks()) != 0 || plan.GetPlanned() != 2 || !strings.Contains(next.GetHint(), "2 open tasks are in backlog") {
		t.Fatalf("next = %v (hint %q), planned = %d: an empty list must say that the plan counts the backlog", next.GetTasks(), next.GetHint(), plan.GetPlanned())
	}

	if _, err := setState(st, ctx, a.GetId(), taskv1.State_STATE_READY); err != nil {
		t.Fatal(err)
	}
	next, err = st.ListNext(ctx, &taskv1.ListNextRequest{ParentId: p.GetId()})
	if err != nil || len(next.GetTasks()) != 1 || next.GetHint() != "" {
		t.Fatalf("next = %v (hint %q), %v; want the ready task and no hint", next.GetTasks(), next.GetHint(), err)
	}

	// A page past the last one is empty too, but the list is not: no hint there.
	add(t, st, p.GetId(), "c") // a backlog task, so the hint would fire if it were not guarded
	past := paging.Encode(paging.KindOffset, "5", paging.Of(&taskv1.ListNextRequest{ParentId: p.GetId()}))
	next, err = st.ListNext(ctx, &taskv1.ListNextRequest{ParentId: p.GetId(), PageSize: 1, PageToken: past})
	if err != nil || len(next.GetTasks()) != 0 || next.GetHint() != "" {
		t.Fatalf("next past the last page = %v (hint %q), %v; want an empty page and no hint", next.GetTasks(), next.GetHint(), err)
	}
}

// A backlog task that waits on an open one is planned, so the hint counts it too.
func TestNextHintCountsBlocked(t *testing.T) {
	st := openStore(t)
	p := add(t, st, "", "project")
	a := add(t, st, p.GetId(), "a")
	b := add(t, st, p.GetId(), "b")
	if err := link(t, st, b.GetId(), a.GetId()); err != nil {
		t.Fatal(err)
	}
	plan, err := st.PlanTasks(t.Context(), &taskv1.PlanTasksRequest{RootId: p.GetId(), StartOn: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	next, err := st.ListNext(t.Context(), &taskv1.ListNextRequest{ParentId: p.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	if plan.GetPlanned() != 2 || !strings.Contains(next.GetHint(), "2 open tasks are in backlog") {
		t.Fatalf("planned = %d, hint %q: the blocked task must count in both", plan.GetPlanned(), next.GetHint())
	}
}

// A miss names its task by id and title; the plan reads the rest.
func TestMissNamesTask(t *testing.T) {
	st := openStore(t)
	root, _ := build(t, st, []spec{{title: "a", hours: 8, due: "2026-11-01"}})
	plan, err := st.PlanTasks(t.Context(), &taskv1.PlanTasksRequest{RootId: root, StartOn: "2026-12-01"})
	if err != nil || len(plan.GetMisses()) != 1 {
		t.Fatalf("misses = %v, %v", plan.GetMisses(), err)
	}
	m := plan.GetMisses()[0]
	if got := m.GetTask(); got.GetId() == "" || !proto.Equal(got, &taskv1.Task{Id: got.GetId(), Title: "a"}) || m.GetDueOn() != "2026-11-01" {
		t.Fatalf("miss = %v, want the task's id and title only, and its due day beside it", m)
	}
}

// A page token is made for the request that gave it: with another filter it is refused.
func TestPageTokenBoundToRequest(t *testing.T) {
	st := openStore(t)
	ctx := t.Context()
	p := add(t, st, "", "project")
	for _, n := range []string{"a", "b", "c"} {
		add(t, st, p.GetId(), n)
	}
	first, err := st.ListTasks(ctx, &taskv1.ListTasksRequest{ParentId: p.GetId(), PageSize: 1})
	if err != nil || first.GetNextPageToken() == "" {
		t.Fatalf("first page %v, %v; want a next token", first, err)
	}
	tok := first.GetNextPageToken()
	// The same filter with another page size takes the token.
	if _, err := st.ListTasks(ctx, &taskv1.ListTasksRequest{ParentId: p.GetId(), PageSize: 2, PageToken: tok}); err != nil {
		t.Fatalf("same filter, new size: %v", err)
	}
	// Another filter refuses it with the one paging error.
	_, err = st.ListTasks(ctx, &taskv1.ListTasksRequest{ParentId: p.GetId(), States: []taskv1.State{taskv1.State_STATE_READY}, PageSize: 1, PageToken: tok})
	if !errors.Is(err, paging.ErrToken) {
		t.Fatalf("other filter with the old token: %v, want %v", err, paging.ErrToken)
	}
}
