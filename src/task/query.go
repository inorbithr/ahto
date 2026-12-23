package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
)

// maxDepth caps the depth a read may ask for.
const maxDepth = 100

// subtree is the WITH RECURSIVE of a subtree in tree order: sub(id, depth, path), the
// path made of "rank id" steps joined by '/', so that ordering by it puts each task
// after its parent and siblings by rank. The rank digits sort after ' ' and '/'.
//
// The top rows are the children of the task in the first argument, or, when it is
// empty, every root (and any task whose parent is not there); when the second argument
// is true, the top row is that task itself. The third includes removed tasks; the fourth
// caps the depth (0 is every level). A removed task leaves its subtree out with it.
// subtreeArgs and selfTreeArgs give the arguments.
const subtree = `WITH RECURSIVE sub(id, depth, path) AS (
	SELECT t.id, 1, t.rank || ' ' || t.id FROM tasks t, (SELECT ?::VARCHAR AS top, ?::BOOLEAN AS self, ?::BOOLEAN AS del, ?::INTEGER AS lim) a
	WHERE (a.del OR NOT t.deleted) AND CASE WHEN a.self THEN t.id = a.top
		WHEN a.top = '' THEN t.parent_id IS NULL OR NOT EXISTS (SELECT 1 FROM tasks p WHERE p.id = t.parent_id)
		ELSE t.parent_id = a.top END
	UNION ALL
	SELECT t.id, s.depth + 1, s.path || '/' || t.rank || ' ' || t.id
	FROM tasks t JOIN sub s ON t.parent_id = s.id, (SELECT ?::BOOLEAN AS del, ?::INTEGER AS lim) a
	WHERE (a.del OR NOT t.deleted) AND (a.lim = 0 OR s.depth < a.lim)
)`

// subtreeArgs are the arguments of subtree under top, top left out.
func subtreeArgs(top string, deleted bool, depth int) []any {
	return []any{top, false, deleted, depth, deleted, depth}
}

// selfTreeArgs are the arguments of subtree from top, top included; depth still counts
// the levels under top.
func selfTreeArgs(top string, deleted bool, depth int) []any {
	if depth > 0 {
		depth++
	}
	return []any{top, true, deleted, depth, deleted, depth}
}

func checkDepth(d int32) (int, error) {
	if d < 0 || d > maxDepth {
		return 0, invalid("depth %d is not 0 to %d", d, maxDepth)
	}
	return int(d), nil
}

// ListTasks lists tasks in tree order, filtered and paged.
func (st *Store) ListTasks(ctx context.Context, req *taskv1.ListTasksRequest) (*taskv1.ListTasksResponse, error) {
	size, offset, err := paging.Args(req, 200, 1000)
	if err != nil {
		return nil, err
	}
	depth, err := checkDepth(req.GetDepth())
	if err != nil {
		return nil, err
	}
	if req.GetRoots() {
		if req.GetParentId() != "" {
			return nil, invalid("roots lists the projects; it takes no parent_id")
		}
		depth = 1
	}
	if req.GetFolder() != "" && (req.GetParentId() != "" || req.GetRoots()) {
		return nil, invalid("folder lists the project bound to the folder; it takes no parent_id or roots")
	}
	if p := req.GetParentId(); p != "" {
		if ok, err := st.exists(ctx, p); err != nil || !ok {
			return nil, errors.Join(err, notFoundIf(!ok && err == nil, p))
		}
	}
	top, hint, err := st.folderScope(ctx, req.GetFolder())
	if err != nil {
		return nil, err
	}
	if hint != "" {
		return &taskv1.ListTasksResponse{Hint: hint}, nil
	}
	args := subtreeArgs(req.GetParentId(), req.GetIncludeDeleted(), depth)
	if top != "" {
		args = selfTreeArgs(top, req.GetIncludeDeleted(), depth)
	}
	var where []string
	if states := req.GetStates(); len(states) > 0 {
		var in []string
		for _, s := range states {
			if n := stateName(s); n != "" {
				in = append(in, "?")
				args = append(args, n)
			}
		}
		if len(in) > 0 {
			where = append(where, "t.state IN ("+strings.Join(in, ", ")+")")
		}
	}
	for col, v := range map[string]string{"t.repository_id": req.GetRepositoryId(), "t.assignee": req.GetAssignee()} {
		if v != "" {
			where, args = append(where, col+" = ?"), append(args, v)
		}
	}
	if l := req.GetLabel(); l != "" {
		where, args = append(where, "list_contains(t.labels, ?)"), append(args, l)
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	q := subtree + ` SELECT ` + columns(req.GetView()) + `, count(*) OVER () FROM sub JOIN tasks t ON t.id = sub.id` + cond + ` ORDER BY sub.path LIMIT ? OFFSET ?`
	rows, err := st.db.QueryContext(ctx, q, append(args, size, offset)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	resp := &taskv1.ListTasksResponse{}
	total := 0
	for rows.Next() {
		r, err := scanRow(rows, &total)
		if err != nil {
			return nil, err
		}
		resp.Tasks = append(resp.Tasks, r.proto())
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if req.GetView() != taskv1.TaskView_TASK_VIEW_SHORT { // a short answer has no issue
		if err := st.observe(ctx, resp.Tasks...); err != nil {
			return nil, err
		}
	}
	if len(resp.Tasks) == 0 && offset > 0 {
		// Past the end: count(*) OVER () had no row to ride on.
		if err := st.db.QueryRowContext(ctx, subtree+` SELECT count(*) FROM sub JOIN tasks t ON t.id = sub.id`+cond, args...).Scan(&total); err != nil {
			return nil, err
		}
	}
	resp.Total = int32(total)
	resp.NextPageToken = paging.Next(req, offset, size, total)
	return resp, nil
}

func notFoundIf(missing bool, id string) error {
	if missing {
		return notFound(id)
	}
	return nil
}

func (st *Store) exists(ctx context.Context, id string) (bool, error) {
	var n int
	err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

func (st *Store) get(ctx context.Context, id string) (*row, error) {
	r, err := scanRow(st.db.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM tasks t WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound(id)
	}
	return r, err
}

// GetTask reads one task, removed ones included, with its path, its children, the
// rollup of its subtree, its links and how many comments it has.
func (st *Store) GetTask(ctx context.Context, req *taskv1.GetTaskRequest) (*taskv1.GetTaskResponse, error) {
	r, err := st.get(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	resp := &taskv1.GetTaskResponse{Task: r.proto()}
	if err := st.observe(ctx, resp.Task); err != nil {
		return nil, err
	}
	path, err := st.rows(ctx, `WITH RECURSIVE up(id, n) AS (
			SELECT parent_id, 1 FROM tasks WHERE id = ? AND parent_id IS NOT NULL
			UNION ALL
			SELECT t.parent_id, up.n + 1 FROM tasks t JOIN up ON t.id = up.id WHERE t.parent_id IS NOT NULL AND up.n < 100000
		) SELECT `+rowColumns+` FROM up JOIN tasks t ON t.id = up.id ORDER BY up.n DESC`, r.ID)
	if err != nil {
		return nil, err
	}
	for _, p := range path {
		resp.Path = append(resp.Path, p.proto())
	}
	var children, open int
	if err := st.db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE state NOT IN `+closed+`)
		FROM tasks WHERE parent_id = ? AND NOT deleted`, r.ID).Scan(&children, &open); err != nil {
		return nil, err
	}
	resp.Children, resp.OpenChildren = int32(children), int32(open)
	nodes, err := st.tree(ctx, rowColumns, r.ID, false, 0)
	if err != nil {
		return nil, err
	}
	resp.Rollup = rollupOf(nodes)
	if resp.Links, err = st.links(ctx, r.ID); err != nil {
		return nil, err
	}
	var comments int
	if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM task_ops WHERE task_id = ? AND kind = 'comment'`, r.ID).Scan(&comments); err != nil {
		return nil, err
	}
	resp.Comments = int32(comments)
	return resp, nil
}

// links are the links from id, then the ones to it, with the task at the other end.
func (st *Store) links(ctx context.Context, id string) ([]*taskv1.Link, error) {
	rows, err := st.db.QueryContext(ctx, `
		SELECT l.from_id, l.to_id, l.kind, COALESCE(o.title, ''), COALESCE(o.state, ''), 0 AS side
		FROM task_links l LEFT JOIN tasks o ON o.id = l.to_id WHERE l.from_id = ?
		UNION ALL
		SELECT l.from_id, l.to_id, l.kind, COALESCE(o.title, ''), COALESCE(o.state, ''), 1 AS side
		FROM task_links l LEFT JOIN tasks o ON o.id = l.from_id WHERE l.to_id = ?
		ORDER BY side, kind, from_id, to_id`, id, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*taskv1.Link
	for rows.Next() {
		var from, to, kind, title, state string
		var side int
		if err := rows.Scan(&from, &to, &kind, &title, &state, &side); err != nil {
			return nil, err
		}
		out = append(out, &taskv1.Link{FromId: from, ToId: to, Kind: linkOf(kind), Title: title, State: stateOf(state)})
	}
	return out, rows.Err()
}

// node is a task of a tree read, with its depth under the top (1 for the top rows).
type node struct {
	r     *row
	depth int
}

// tree reads the subtree under top (every tree when empty), in tree order.
func (st *Store) tree(ctx context.Context, cols, top string, deleted bool, depth int) ([]node, error) {
	rows, err := st.db.QueryContext(ctx, subtree+` SELECT `+cols+`, sub.depth FROM sub JOIN tasks t ON t.id = sub.id ORDER BY sub.path`, subtreeArgs(top, deleted, depth)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []node
	for rows.Next() {
		var d int
		r, err := scanRow(rows, &d)
		if err != nil {
			return nil, err
		}
		out = append(out, node{r, d})
	}
	return out, rows.Err()
}

// addTo adds a task into a rollup; removed tasks never are, and dropped ones count
// only in dropped.
func addTo(ru *taskv1.Rollup, r *row) {
	if r.Deleted {
		return
	}
	if r.State == "dropped" {
		ru.Dropped++
		return
	}
	ru.Total++
	if r.State == "done" {
		ru.Done++
	}
	ru.Hours += r.Hours
	if r.DueOn > ru.LatestDueOn {
		ru.LatestDueOn = r.DueOn
	}
}

func merge(ru, o *taskv1.Rollup) {
	ru.Total += o.Total
	ru.Done += o.Done
	ru.Dropped += o.Dropped
	ru.Hours += o.Hours
	if o.LatestDueOn > ru.LatestDueOn {
		ru.LatestDueOn = o.LatestDueOn
	}
}

// rollupOf is the rollup of a whole subtree read.
func rollupOf(nodes []node) *taskv1.Rollup {
	ru := &taskv1.Rollup{}
	for _, n := range nodes {
		addTo(ru, n.r)
	}
	return ru
}

// rollups works out the rollup under each node of a tree read, in one pass from the
// last node back: in tree order every task comes after its parent.
func rollups(nodes []node) map[string]*taskv1.Rollup {
	out := make(map[string]*taskv1.Rollup, len(nodes))
	for i := len(nodes) - 1; i >= 0; i-- {
		r := nodes[i].r
		ru := out[r.ID]
		if ru == nil {
			ru = &taskv1.Rollup{}
			out[r.ID] = ru
		}
		if r.Deleted {
			continue // its subtree is not counted under its parent either
		}
		if r.ParentID == "" {
			continue
		}
		p := out[r.ParentID]
		if p == nil {
			p = &taskv1.Rollup{}
			out[r.ParentID] = p
		}
		merge(p, ru)
		addTo(p, r)
	}
	return out
}

// GetTree reads a subtree in tree order with the rollup of each node, paged.
func (st *Store) GetTree(ctx context.Context, req *taskv1.GetTreeRequest) (*taskv1.GetTreeResponse, error) {
	size, offset, err := paging.Args(req, 1000, 10000)
	if err != nil {
		return nil, err
	}
	depth, err := checkDepth(req.GetDepth())
	if err != nil {
		return nil, err
	}
	var nodes []node
	if id := req.GetId(); id != "" {
		r, err := st.get(ctx, id)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node{r, 0})
		under, err := st.tree(ctx, columns(req.GetView()), id, req.GetIncludeDeleted(), 0)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, under...)
	} else {
		all, err := st.tree(ctx, columns(req.GetView()), "", req.GetIncludeDeleted(), 0)
		if err != nil {
			return nil, err
		}
		for _, n := range all {
			n.depth-- // the roots are the tops
			nodes = append(nodes, n)
		}
	}
	// The rollups cover the whole subtree; depth only cuts what is answered.
	ru := rollups(nodes)
	if depth > 0 {
		kept := nodes[:0]
		for _, n := range nodes {
			if n.depth <= depth {
				kept = append(kept, n)
			}
		}
		nodes = kept
	}
	resp := &taskv1.GetTreeResponse{Total: int32(len(nodes)), NextPageToken: paging.Next(req, offset, size, len(nodes))}
	for _, n := range paging.Slice(nodes, offset, size) {
		resp.Nodes = append(resp.Nodes, &taskv1.TreeNode{Task: n.r.proto(), Depth: int32(n.depth), Rollup: ru[n.r.ID]})
	}
	return resp, nil
}

// ListNext lists what to work on next: ready tasks whose dependencies are all done
// (or dropped), soonest due first, then by rank.
func (st *Store) ListNext(ctx context.Context, req *taskv1.ListNextRequest) (*taskv1.ListNextResponse, error) {
	size, offset, err := paging.Args(req, 20, 1000)
	if err != nil {
		return nil, err
	}
	if req.GetFolder() != "" && req.GetParentId() != "" {
		return nil, invalid("folder scopes to the project bound to the folder; it takes no parent_id")
	}
	var args []any
	prefix, from := "", `tasks t`
	if p := req.GetParentId(); p != "" {
		if ok, err := st.exists(ctx, p); err != nil || !ok {
			return nil, errors.Join(err, notFoundIf(!ok && err == nil, p))
		}
		prefix, from = subtree+" ", `sub JOIN tasks t ON t.id = sub.id`
		args = subtreeArgs(p, false, 0)
	}
	top, hint, err := st.folderScope(ctx, req.GetFolder())
	if err != nil {
		return nil, err
	}
	if hint != "" {
		return &taskv1.ListNextResponse{Hint: hint}, nil
	}
	if top != "" {
		prefix, from = subtree+" ", `sub JOIN tasks t ON t.id = sub.id`
		args = selfTreeArgs(top, false, 0)
	}
	q := prefix + `SELECT ` + columns(req.GetView()) + `, count(*) OVER () FROM ` + from
	where := []string{`t.state = 'ready'`, `NOT t.deleted`}
	for col, v := range map[string]string{"t.repository_id": req.GetRepositoryId(), "t.assignee": req.GetAssignee()} {
		if v != "" {
			where, args = append(where, col+" = ?"), append(args, v)
		}
	}
	if l := req.GetLabel(); l != "" {
		where, args = append(where, "list_contains(t.labels, ?)"), append(args, l)
	}
	// The hint below counts without this guard, as PlanTasks does: it plans a blocked task too.
	ready := append(slices.Clone(where), `NOT EXISTS (
		SELECT 1 FROM task_links l JOIN tasks d ON d.id = l.to_id
		WHERE l.from_id = t.id AND l.kind = 'depends_on' AND NOT d.deleted AND d.state NOT IN `+closed+`)`)
	q += ` WHERE ` + strings.Join(ready, " AND ") + ` ORDER BY t.due_on NULLS LAST, t.rank, t.id LIMIT ? OFFSET ?`
	rows, err := st.db.QueryContext(ctx, q, append(args, size, offset)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	resp := &taskv1.ListNextResponse{}
	total := 0
	for rows.Next() {
		r, err := scanRow(rows, &total)
		if err != nil {
			return nil, err
		}
		resp.Tasks = append(resp.Tasks, r.proto())
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	resp.NextPageToken = paging.Next(req, offset, size, total)
	if total == 0 && offset == 0 {
		// Nothing is ready: say what is open instead, so an agent knows to set a task ready,
		// or that nothing is open at all.
		count := func(state string) (n int, err error) {
			hold := append([]string{state}, where[1:]...)
			err = st.db.QueryRowContext(ctx, prefix+`SELECT count(*) FROM `+from+` WHERE `+strings.Join(hold, " AND "), args...).Scan(&n)
			return n, err
		}
		n, err := count(`t.state = 'backlog'`)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			noun := "open tasks are"
			if n == 1 {
				noun = "open task is"
			}
			resp.Hint = fmt.Sprintf("No task is ready. %d %s in backlog (PlanTasks counts them): set one ready with SetState to list it here.", n, noun)
		} else if open, err := count(`t.state NOT IN ` + closed); err != nil {
			return nil, err
		} else if open == 0 {
			resp.Hint = allDoneHint
		}
	}
	return resp, nil
}

// ListHistory lists the ops of a task, of its subtree or of every task, newest first.
func (st *Store) ListHistory(ctx context.Context, req *taskv1.ListHistoryRequest) (*taskv1.ListHistoryResponse, error) {
	size, offset, err := paging.Args(req, 100, 1000)
	if err != nil {
		return nil, err
	}
	var args []any
	where := []string{taskOps}
	q := `SELECT ` + opColumns + ` FROM task_ops`
	if id := req.GetTaskId(); id != "" {
		if req.GetSubtree() {
			q = subtree + q
			args = subtreeArgs(id, true, 0)
			where, args = append(where, "(task_id = ? OR task_id IN (SELECT id FROM sub))"), append(args, id)
		} else {
			where, args = append(where, "task_id = ?"), append(args, id)
		}
	} else if req.GetSubtree() {
		return nil, invalid("subtree needs a task_id")
	}
	if kinds := req.GetKinds(); len(kinds) > 0 {
		var in []string
		for _, k := range kinds {
			if n := opName(k); n != "" {
				in, args = append(in, "?"), append(args, n)
			}
		}
		if len(in) > 0 {
			where = append(where, "kind IN ("+strings.Join(in, ", ")+")")
		}
	}
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	q += ` ORDER BY hlc DESC, peer_id DESC, seq DESC LIMIT ? OFFSET ?`
	ops, err := st.ops(ctx, q, append(args, size+1, offset)...)
	if err != nil {
		return nil, err
	}
	resp := &taskv1.ListHistoryResponse{NextPageToken: paging.Next(req, offset, size, offset+len(ops))}
	resp.Ops, resp.LessonsWithheld = opsProto(paging.Slice(ops, 0, size), req.GetIncludePrivate())
	return resp, nil
}

func (st *Store) ops(ctx context.Context, q string, args ...any) ([]*op, error) {
	return opsOf(ctx, st.db, q, args...)
}

// opsOf runs a query of op columns on x: the database, or a write's transaction.
func opsOf(ctx context.Context, x querier, q string, args ...any) ([]*op, error) {
	rows, err := x.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*op
	for rows.Next() {
		o, err := scanOp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (st *Store) rows(ctx context.Context, q string, args ...any) ([]*row, error) {
	rows, err := st.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*row
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Watch sends each op as it is written (imports included), after the ops past
// after_hlc when it is set. With task_id it sends only the ops of that task and of the
// tasks under it at the time. It returns when ctx ends or send fails. Artifact ops are not
// task ops: WatchArtifacts sends them, to the callers who may see them. A role's lesson is not
// sent unless the call asks for them; the next op says how many were left out before it.
func (st *Store) Watch(ctx context.Context, req *taskv1.WatchTasksRequest, send func(*taskv1.WatchTasksResponse) error) error {
	top := req.GetTaskId()
	if top != "" {
		if ok, err := st.exists(ctx, top); err != nil || !ok {
			return errors.Join(err, notFoundIf(!ok && err == nil, top))
		}
	}
	in := func(task string) (bool, error) {
		if top == "" || task == top {
			return true, nil
		}
		var n int
		err := st.db.QueryRowContext(ctx, `WITH RECURSIVE up(id) AS (
				SELECT ?::VARCHAR
				UNION
				SELECT t.parent_id FROM tasks t JOIN up ON t.id = up.id WHERE t.parent_id IS NOT NULL
			) SELECT count(*) FROM up WHERE id = ?`, task, top).Scan(&n)
		return n > 0, err
	}
	var withheld int32
	return st.follow(ctx, follow{after: req.GetAfterHlc(), where: taskOps}, func(o *op) error {
		ok, err := in(o.Task)
		if err != nil || !ok {
			return err
		}
		if !req.GetIncludePrivate() && o.lesson() {
			withheld++
			return nil
		}
		m := &taskv1.WatchTasksResponse{Op: o.proto(), LessonsWithheld: withheld}
		withheld = 0
		return send(m)
	})
}

// follow is the one fan-out of the op log: the watchers wait on st.changed and read what the
// writers appended, so a write pays one Notify and nothing per watcher. It sends the ops
// matching where past after first (in hlc order), then each new op by rowid. Past after are the
// ops with a later hlc and those that reached this node after the op of that hlc: another node's
// op can arrive late and carry an older hlc. The rowid is read before the replay, so a stream
// sends an op once: replayed or live, never both, never neither. A client that resumes from an
// hlc below the newest it saw is sent some ops again; op_id names them.
type follow struct {
	after string // resume after this hlc; empty is only new ops
	where string // an extra SQL condition on task_ops, "" for none
	args  []any
	// replayMax and lagMax bound a stream; 0 is no bound. More than replayMax ops past the
	// cursor is errCursorTooOld; more than lagMax unsent new ops is errWatchLagged.
	replayMax, lagMax int
	moved             func(cursor int64) // tests: called with the cursor after each wake
}

// Stable refusals of a stream: the first needs a fresh list, the second a resume.
var (
	errCursorTooOld = status.Error(codes.FailedPrecondition, "cursor_too_old: the cursor is older than the log keeps for a watch; list again, then watch from the newest hlc")
	errWatchLagged  = status.Error(codes.ResourceExhausted, "watch_lagged: the client fell too far behind and was cut; resume from the last hlc it saw")
)

func (st *Store) follow(ctx context.Context, f follow, send func(*op) error) error {
	and := ""
	if f.where != "" {
		and = " AND (" + f.where + ")"
	}
	c := st.changed.C()
	var cursor int64
	if err := st.db.QueryRowContext(ctx, `SELECT COALESCE(max(rowid), -1) FROM task_ops`).Scan(&cursor); err != nil {
		return err
	}
	if f.after != "" {
		var seen sql.NullInt64 // where the client's last op is; NULL when this node does not hold it
		if err := st.db.QueryRowContext(ctx, `SELECT min(rowid) FROM task_ops WHERE hlc = ?`, f.after).Scan(&seen); err != nil {
			return err
		}
		if !seen.Valid {
			seen.Int64 = cursor
		}
		q := `SELECT ` + opColumns + ` FROM task_ops WHERE (hlc > ? OR rowid > ?) AND rowid <= ?` + and + ` ORDER BY hlc, peer_id, seq`
		if f.replayMax > 0 {
			q += ` LIMIT ` + strconv.Itoa(f.replayMax+1)
		}
		ops, err := st.ops(ctx, q, append([]any{f.after, seen.Int64, cursor}, f.args...)...)
		if err != nil {
			return err
		}
		if f.replayMax > 0 && len(ops) > f.replayMax {
			return errCursorTooOld
		}
		for _, o := range ops {
			if err := send(o); err != nil {
				return err
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c:
		}
		c = st.changed.C()
		// The cursor moves to a snapshot of the newest rowid on every wake, matching rows or
		// not, so rows a watcher's filter skips are scanned once and never again.
		var snap int64
		if err := st.db.QueryRowContext(ctx, `SELECT COALESCE(max(rowid), -1) FROM task_ops`).Scan(&snap); err != nil {
			return err
		}
		if snap <= cursor {
			continue
		}
		q := `SELECT ` + opColumns + ` FROM task_ops WHERE rowid > ? AND rowid <= ?` + and + ` ORDER BY rowid`
		if f.lagMax > 0 {
			q += ` LIMIT ` + strconv.Itoa(f.lagMax+1)
		}
		ops, err := st.ops(ctx, q, append([]any{cursor, snap}, f.args...)...)
		if err != nil {
			return err
		}
		cursor = snap
		if f.moved != nil {
			f.moved(cursor)
		}
		if f.lagMax > 0 && len(ops) > f.lagMax {
			return errWatchLagged
		}
		for _, o := range ops {
			if err := send(o); err != nil {
				return err
			}
		}
	}
}
