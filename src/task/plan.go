package task

import (
	"container/heap"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
)

// The planning reads: PlanTasks, GetChain and ListLate all read one plan, made from
// one graph of the open tasks under a root.

const (
	// dayHours is the hours a day holds when the caller does not say.
	dayHours = 8.0
	// horizon is how many days a plan may run; a task that would end later is a miss.
	horizon = 3660
	// The reasons of a miss, besides ruleDependencyCycle.
	reasonOverdue  = "overdue"
	reasonAfterDue = "after_due"
	reasonBeyond   = "beyond_horizon"
	// eps absorbs the rounding of hours split across days.
	eps = 1e-9
)

// closed are the states of a task with no work left in it, as a SQL list. Every
// reader of the open tasks (plans, chains, the next list, the rules) uses it.
var closed = "('" + strings.Join(closedStates, "', '") + "')"

// closedStates are the states of a task with no work left in it; closed and isClosed derive from them.
var closedStates = []string{"done", "dropped"}

// isClosed is whether a state has no work left in it.
func isClosed(state string) bool { return slices.Contains(closedStates, state) }

// open is whether a task still has work in it.
func (r *row) open() bool {
	return !r.Deleted && !isClosed(r.State)
}

// job is an open task in a plan.
type job struct {
	r     *row
	order int
	// waitsOn are the jobs that must end before it: its dependencies and its open
	// children. waiters are the jobs that wait on it.
	waitsOn, waiters []int
	// due is the soonest due day of it and of every job that waits on it: a task is as
	// urgent as the most urgent task waiting on it.
	due string
	// start is the first day it may be worked on; end the day the plan ends it, -1
	// when it is not planned.
	start, end int
	cycle      bool // its dependencies loop, or it waits on a job in such a loop
	beyond     bool // it would end after the horizon
	parent     bool // it has open children
}

// milestone is a parent without hours of its own: it takes no day, and ends when the
// last job it waits on does.
func (j *job) milestone() bool { return j.parent && j.r.Hours <= 0 }

// plan is the open tasks under a root, ordered and placed into days.
type plan struct {
	short       bool // the answer is short, so a miss names its task with what that keeps
	first       time.Time
	jobs        []*job // in tree order
	topo        []int  // the jobs not in a cycle, each after what it waits on
	days        []*taskv1.PlanDay
	planned     int
	unestimated int
}

func (p *plan) day(i int) string { return p.first.AddDate(0, 0, i).Format(time.DateOnly) }

// checkDayHours is the hours a day holds: 0 means dayHours.
func checkDayHours(h float64) (float64, error) {
	switch {
	case h == 0:
		return dayHours, nil
	case !(h > 0 && h <= 24):
		return 0, invalid("hours_per_day %v is not above 0 and at most 24", h)
	}
	return h, nil
}

// firstDay is the day a plan starts: start_on, or today (UTC) on the store's clock.
func (st *Store) firstDay(startOn string) (time.Time, error) {
	if startOn == "" {
		now := time.Now
		if st.clock.nowFunc != nil {
			now = st.clock.nowFunc
		}
		startOn = now().UTC().Format(time.DateOnly)
	}
	if err := checkDate("start_on", startOn); err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.DateOnly, startOn)
}

// jobs reads root and its open subtree (every open task when root is empty) as jobs,
// each waiting on its open children and on its open dependencies among them.
func (st *Store) jobs(ctx context.Context, cols, root string) ([]*job, error) {
	var rows []*row
	if root != "" {
		r, err := st.get(ctx, root)
		if err != nil {
			return nil, err
		}
		if r.Deleted {
			return nil, notFound(root)
		}
		rows = append(rows, r)
	}
	nodes, err := st.tree(ctx, cols, root, false, 0)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		rows = append(rows, n.r)
	}
	var jobs []*job
	at := map[string]int{}
	for _, r := range rows {
		if r.open() {
			at[r.ID] = len(jobs)
			jobs = append(jobs, &job{r: r, order: len(jobs), end: -1})
		}
	}
	wait := func(j, on int) {
		if !slices.Contains(jobs[j].waitsOn, on) {
			jobs[j].waitsOn = append(jobs[j].waitsOn, on)
			jobs[on].waiters = append(jobs[on].waiters, j)
		}
	}
	for i, j := range jobs {
		if p, ok := at[j.r.ParentID]; ok {
			wait(p, i)
			jobs[p].parent = true
		}
	}
	links, err := st.db.QueryContext(ctx, `SELECT from_id, to_id FROM task_links WHERE kind = 'depends_on' ORDER BY from_id, to_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = links.Close() }()
	for links.Next() {
		var from, to string
		if err := links.Scan(&from, &to); err != nil {
			return nil, err
		}
		f, okf := at[from]
		t, okt := at[to]
		if okf && okt {
			wait(f, t)
		}
	}
	return jobs, links.Err()
}

// order sorts the jobs so each comes after what it waits on, and marks the ones that
// cannot be: a loop of dependencies, and every job waiting on one. Then it works out
// each job's due day from the jobs waiting on it.
func (p *plan) order() {
	left := make([]int, len(p.jobs))
	var queue []int
	for i, j := range p.jobs {
		if left[i] = len(j.waitsOn); left[i] == 0 {
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		p.topo = append(p.topo, i)
		for _, w := range p.jobs[i].waiters {
			if left[w]--; left[w] == 0 {
				queue = append(queue, w)
			}
		}
	}
	for i, j := range p.jobs {
		j.cycle = left[i] > 0
	}
	for _, i := range slices.Backward(p.topo) {
		j := p.jobs[i]
		j.due = j.r.DueOn
		for _, w := range j.waiters {
			if d := p.jobs[w].due; d != "" && (j.due == "" || d < j.due) {
				j.due = d
			}
		}
	}
}

// queue is a heap of jobs.
type queue struct {
	jobs []*job
	idx  []int
	less func(a, b *job) bool
}

func (q *queue) Len() int           { return len(q.idx) }
func (q *queue) Less(a, b int) bool { return q.less(q.jobs[q.idx[a]], q.jobs[q.idx[b]]) }
func (q *queue) Swap(a, b int)      { q.idx[a], q.idx[b] = q.idx[b], q.idx[a] }
func (q *queue) Push(x any)         { q.idx = append(q.idx, x.(int)) }
func (q *queue) Pop() any {
	n := len(q.idx) - 1
	x := q.idx[n]
	q.idx = q.idx[:n]
	return x
}
func (q *queue) top() *job { return q.jobs[q.idx[0]] }

// sooner orders jobs by due day, the ones without one last, then in tree order.
func sooner(a, b *job) bool {
	if a.due != b.due {
		return b.due == "" || (a.due != "" && a.due < b.due)
	}
	return a.order < b.order
}

// place lays the jobs into days, one after another, at capacity hours a day: of the
// jobs whose waits are over, the soonest due first, none before its start day.
func (p *plan) place(capacity float64) {
	for _, j := range p.jobs {
		if j.r.StartOn != "" {
			if s, err := time.Parse(time.DateOnly, j.r.StartOn); err == nil {
				j.start = max(0, int(s.Sub(p.first).Hours()/24))
			}
		}
	}
	ready := &queue{jobs: p.jobs, less: sooner}
	later := &queue{jobs: p.jobs, less: func(a, b *job) bool {
		if a.start != b.start {
			return a.start < b.start
		}
		return sooner(a, b)
	}}
	cur, used := 0, 0.0
	add := func(i int) {
		if p.jobs[i].start > cur {
			heap.Push(later, i)
		} else {
			heap.Push(ready, i)
		}
	}
	left := make([]int, len(p.jobs))
	for i, j := range p.jobs {
		if left[i] = len(j.waitsOn); left[i] == 0 && !j.cycle {
			add(i)
		}
	}
	for ready.Len()+later.Len() > 0 {
		for later.Len() > 0 && later.top().start <= cur {
			heap.Push(ready, heap.Pop(later))
		}
		if ready.Len() == 0 {
			cur, used = later.top().start, 0
			continue
		}
		i := heap.Pop(ready).(int)
		j := p.jobs[i]
		if !j.beyond {
			cur, used = p.put(j, cur, used, capacity)
		}
		for _, w := range j.waiters {
			p.jobs[w].beyond = p.jobs[w].beyond || j.beyond
			if left[w]--; left[w] == 0 {
				add(w)
			}
		}
	}
}

// put places one job from day cur, used hours of it gone, and answers where the next
// one starts. A job that would end after the horizon is marked and takes no time.
func (p *plan) put(j *job, cur int, used, capacity float64) (int, float64) {
	h := j.r.Hours
	if j.milestone() {
		for _, k := range j.waitsOn {
			j.end = max(j.end, p.jobs[k].end)
		}
		return cur, used
	}
	if h <= 0 {
		if cur >= horizon {
			j.beyond = true
			return cur, used
		}
		p.planned++
		p.unestimated++
		p.item(cur, j, 0, true)
		j.end = cur
		return cur, used
	}
	if used >= capacity-eps {
		cur, used = cur+1, 0
	}
	end := cur
	if rest := h - (capacity - used); rest > eps {
		end += int(math.Ceil(rest/capacity - eps))
	}
	if end >= horizon {
		j.beyond = true
		return cur, used
	}
	p.planned++
	for h > eps {
		if used >= capacity-eps {
			cur, used = cur+1, 0
		}
		take := min(h, capacity-used)
		h -= take
		used += take
		p.item(cur, j, take, h <= eps)
	}
	j.end = cur
	return cur, used
}

func (p *plan) item(day int, j *job, hours float64, ends bool) {
	d := p.day(day)
	if n := len(p.days); n == 0 || p.days[n-1].GetDay() != d {
		p.days = append(p.days, &taskv1.PlanDay{Day: d})
	}
	pd := p.days[len(p.days)-1]
	pd.Hours += hours
	pd.Items = append(pd.Items, &taskv1.PlanItem{TaskId: j.r.ID, Title: j.r.Title, Hours: hours, Ends: ends, DueOn: j.r.DueOn})
}

// planOf makes the plan of root from startOn at hoursPerDay.
func (st *Store) planOf(ctx context.Context, root string, hoursPerDay float64, startOn string) (*plan, error) {
	capacity, err := checkDayHours(hoursPerDay)
	if err != nil {
		return nil, err
	}
	first, err := st.firstDay(startOn)
	if err != nil {
		return nil, err
	}
	jobs, err := st.jobs(ctx, shortColumns, root)
	if err != nil {
		return nil, err
	}
	p := &plan{first: first, jobs: jobs}
	p.order()
	p.place(capacity)
	return p, nil
}

// late is why a job is late, or "": its due day is before the plan starts, or the
// plan ends it after its due day.
func (p *plan) late(j *job) string {
	switch due := j.r.DueOn; {
	case due == "":
		return ""
	case due < p.day(0):
		return reasonOverdue
	case j.end >= 0 && p.day(j.end) > due:
		return reasonAfterDue
	}
	return ""
}

// allDoneHint is the hint of an answer over tasks when none is open.
const allDoneHint = "No open task here: every task is done or dropped, or there are none."

// miss is the miss of a job, or nil when it fits.
func (p *plan) miss(j *job, reason string) *taskv1.Miss {
	if reason == "" {
		return nil
	}
	// A miss names its task with its hours and everything the never_share filter judges it by:
	// its parent, its repository and its issue. The plan already holds the rest.
	m := &taskv1.Miss{Task: &taskv1.Task{Id: j.r.ID, ParentId: j.r.ParentID, Title: j.r.Title, Hours: j.r.Hours, RepositoryId: j.r.RepositoryID, Issue: issueRef(j.r.Issue)}, DueOn: j.r.DueOn, Reason: reason}
	if j.end >= 0 {
		m.EndsOn = p.day(j.end)
	}
	if p.short {
		m.Task.State, m.Task.Assignee = stateOf(j.r.State), j.r.Assignee
	}
	if reason == ruleDependencyCycle {
		for _, k := range j.waitsOn {
			if p.jobs[k].cycle {
				m.TaskIds = append(m.TaskIds, p.jobs[k].r.ID)
			}
		}
	}
	return m
}

// misses are the misses of the plan, soonest due first, then in tree order. With
// lateOnly, only the late ones.
func (p *plan) misses(lateOnly bool) []*taskv1.Miss {
	type pair struct {
		due string
		m   *taskv1.Miss
	}
	var found []pair
	for _, j := range p.jobs {
		reason := p.late(j)
		if !lateOnly {
			switch {
			case j.cycle:
				reason = ruleDependencyCycle
			case j.beyond:
				reason = reasonBeyond
			}
		}
		if m := p.miss(j, reason); m != nil {
			found = append(found, pair{j.r.DueOn, m})
		}
	}
	slices.SortStableFunc(found, func(a, b pair) int {
		switch {
		case a.due == b.due:
			return 0
		case b.due == "" || (a.due != "" && a.due < b.due):
			return -1
		}
		return 1
	})
	out := make([]*taskv1.Miss, len(found))
	for i, f := range found {
		out[i] = f.m
	}
	return out
}

// PlanTasks plans the open tasks under a root into days.
func (st *Store) PlanTasks(ctx context.Context, req *taskv1.PlanTasksRequest) (*taskv1.PlanTasksResponse, error) {
	size, offset, err := paging.Args(req, 100, 1000)
	if err != nil {
		return nil, err
	}
	p, err := st.planOf(ctx, req.GetRootId(), req.GetHoursPerDay(), req.GetStartOn())
	if err != nil {
		return nil, err
	}
	resp := &taskv1.PlanTasksResponse{
		Days:          paging.Slice(p.days, offset, size),
		Planned:       int32(p.planned),
		Unestimated:   int32(p.unestimated),
		NextPageToken: paging.Next(req, offset, size, len(p.days)),
	}
	if n := len(p.days); n > 0 {
		resp.EndsOn = p.days[n-1].GetDay()
	}
	if offset == 0 {
		p.short = req.GetView() == taskv1.TaskView_TASK_VIEW_SHORT
		resp.Misses = p.misses(false)
	}
	if len(p.jobs) == 0 {
		resp.Hint = allDoneHint
	}
	return resp, nil
}

// GetChain finds the longest chain of open tasks under a root by hours.
func (st *Store) GetChain(ctx context.Context, req *taskv1.GetChainRequest) (*taskv1.GetChainResponse, error) {
	size, offset, err := paging.Args(req, 100, 1000)
	if err != nil {
		return nil, err
	}
	jobs, err := st.jobs(ctx, columns(req.GetView()), req.GetRootId())
	if err != nil {
		return nil, err
	}
	p := &plan{jobs: jobs}
	p.order()
	// The longest chain ending at each job.
	hours := make([]float64, len(jobs))
	count := make([]int, len(jobs))
	prev := make([]int, len(jobs))
	// longer is whether the chain at a is longer in hours than the one at b, or as
	// long in fewer tasks: a parent without hours does not lengthen a chain.
	longer := func(a, b int) bool {
		if d := hours[a] - hours[b]; math.Abs(d) > eps {
			return d > 0
		}
		return count[a] < count[b]
	}
	last := -1
	for _, i := range p.topo {
		prev[i] = -1
		for _, k := range jobs[i].waitsOn {
			if prev[i] < 0 || longer(k, prev[i]) {
				prev[i] = k
			}
		}
		hours[i], count[i] = max(jobs[i].r.Hours, 0), 1
		if k := prev[i]; k >= 0 {
			hours[i] += hours[k]
			count[i] += count[k]
		}
		if last < 0 || longer(i, last) {
			last = i
		}
	}
	resp := &taskv1.GetChainResponse{}
	var chain []*taskv1.Task
	if last >= 0 {
		resp.Hours = hours[last]
		for i := last; i >= 0; i = prev[i] {
			chain = append(chain, jobs[i].r.proto())
		}
		slices.Reverse(chain)
	}
	for _, j := range jobs {
		if j.cycle {
			resp.CycleIds = append(resp.CycleIds, j.r.ID)
		}
	}
	resp.Tasks = paging.Slice(chain, offset, size)
	resp.NextPageToken = paging.Next(req, offset, size, len(chain))
	if len(jobs) == 0 {
		resp.Hint = allDoneHint
	}
	return resp, nil
}

// ListLate lists the open tasks past their due day or planned to end after it.
func (st *Store) ListLate(ctx context.Context, req *taskv1.ListLateRequest) (*taskv1.ListLateResponse, error) {
	size, offset, err := paging.Args(req, 100, 1000)
	if err != nil {
		return nil, err
	}
	p, err := st.planOf(ctx, req.GetRootId(), req.GetHoursPerDay(), req.GetStartOn())
	if err != nil {
		return nil, err
	}
	p.short = req.GetView() == taskv1.TaskView_TASK_VIEW_SHORT
	late := p.misses(true)
	resp := &taskv1.ListLateResponse{Tasks: paging.Slice(late, offset, size), NextPageToken: paging.Next(req, offset, size, len(late))}
	if len(p.jobs) == 0 {
		resp.Hint = allDoneHint
	}
	return resp, nil
}
