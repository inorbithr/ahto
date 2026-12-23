package task

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/internal/ulid"
)

// AddTask adds a task as the last child of its parent, or next to the sibling
// before_id or after_id names.
func (st *Store) AddTask(ctx context.Context, req *taskv1.AddTaskRequest) (*taskv1.AddTaskResponse, error) {
	if err := checkTitle(req.GetTitle()); err != nil {
		return nil, err
	}
	for f, v := range map[string]string{"start_on": req.GetStartOn(), "due_on": req.GetDueOn()} {
		if err := checkDate(f, v); err != nil {
			return nil, err
		}
	}
	if err := checkHours(req.GetHours()); err != nil {
		return nil, err
	}
	state := stateName(req.GetState())
	if state == "" {
		state = "backlog"
	}
	if isClosed(state) {
		return nil, refusal(ruleState, "a task is added open; add it, then set it "+state+" with SetState")
	}
	link, err := issueKey(req.GetIssue())
	if err != nil {
		return nil, err
	}
	folders, err := cleanFolders(req.GetFolders())
	if err != nil {
		return nil, err
	}
	var out *row
	var points []*taskv1.FormPoint
	err = st.write(ctx, func(w *writer) error {
		parent := req.GetParentId()
		if parent != "" {
			p, err := w.live(parent)
			if err != nil {
				return err
			}
			if p == nil {
				return refusal(ruleMissing, "there is no parent task "+parent, parent)
			}
			if err := openParent(p); err != nil {
				return err
			}
		}
		mode, err := w.formMode(parent)
		if err != nil {
			return err
		}
		if mode != "" {
			points = checkForm(req.GetTitle(), req.GetBody(), req.GetAcceptance())
			if bad := refusing(points); mode == formRefuse && state != "backlog" && len(bad) > 0 {
				return incomplete(bad, " A task is added as backlog whatever it says; a group is added as backlog first, then its children.")
			}
		}
		id := ulid.New(time.Now())
		rank, err := w.place(parent, id, req.GetBeforeId(), req.GetAfterId())
		if err != nil {
			return err
		}
		title, text, size, assignee, repo := req.GetTitle(), req.GetBody(), req.GetSize(), req.GetAssignee(), req.GetRepositoryId()
		start, due, hours := req.GetStartOn(), req.GetDueOn(), req.GetHours()
		labels, acceptance, evidence, pr := list(req.GetLabels()), list(req.GetAcceptance()), []string{}, ""
		cb := &body{
			ParentID: &parent, Rank: rank, State: state,
			Title: &title, Body: &text, Size: &size, Hours: &hours, StartOn: &start, DueOn: &due,
			Labels: &labels, Assignee: &assignee, RepositoryID: &repo, Acceptance: &acceptance,
			Evidence: &evidence, PR: &pr,
		}
		if link != "" {
			cb.Issue = &link
		}
		if len(folders) > 0 {
			cb.Folders = &folders
		}
		if _, err := w.append(id, "create", cb); err != nil {
			return err
		}
		out, err = w.m.get(id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &taskv1.AddTaskResponse{Task: out.proto(), Points: points}, nil
}

// openParent is the parent_closed guard: open work does not go under a done or dropped
// parent, whether it is added there (AddTask) or moved there (MoveTask).
func openParent(p *row) error {
	if isClosed(p.State) {
		return refusal(ruleParentClosed, "the parent task is "+p.State+"; open work under it would sit in a closed task: reopen the parent with SetState first", p.ID)
	}
	return nil
}

func list(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// UpdateTask changes the fields the mask names.
func (st *Store) UpdateTask(ctx context.Context, req *taskv1.UpdateTaskRequest) (*taskv1.UpdateTaskResponse, error) {
	t := req.GetTask()
	if t == nil {
		t = &taskv1.Task{}
	}
	paths := req.GetUpdateMask().GetPaths()
	if len(paths) == 0 {
		return nil, invalid("update_mask names no field; name the fields to change, such as title")
	}
	var b body
	for _, p := range paths {
		switch p {
		case "title":
			if err := checkTitle(t.GetTitle()); err != nil {
				return nil, err
			}
			b.Title = new(t.GetTitle())
		case "body":
			b.Body = new(t.GetBody())
		case "size":
			b.Size = new(t.GetSize())
		case "hours":
			if err := checkHours(t.GetHours()); err != nil {
				return nil, err
			}
			b.Hours = new(t.GetHours())
		case "start_on", "due_on":
			v := t.GetStartOn()
			if p == "due_on" {
				v = t.GetDueOn()
			}
			if err := checkDate(p, v); err != nil {
				return nil, err
			}
			if p == "start_on" {
				b.StartOn = &v
			} else {
				b.DueOn = &v
			}
		case "labels":
			b.Labels = new(list(t.GetLabels()))
		case "folders":
			folders, err := cleanFolders(t.GetFolders())
			if err != nil {
				return nil, err
			}
			b.Folders = &folders
		case "assignee":
			b.Assignee = new(t.GetAssignee())
		case "repository_id":
			b.RepositoryID = new(t.GetRepositoryId())
		case "acceptance":
			b.Acceptance = new(list(t.GetAcceptance()))
		case "evidence":
			b.Evidence = new(list(t.GetEvidence()))
		case "pr":
			b.PR = new(t.GetPr())
		case "issue":
			link, err := issueKey(t.GetIssue())
			if err != nil {
				return nil, err
			}
			b.Issue = &link
		case "form":
			v := t.GetForm()
			switch v {
			case "off":
				v = ""
			case "", formTell, formRefuse:
			default:
				return nil, invalid("form %q is not one of off, tell, refuse", v)
			}
			b.Form = &v
		default:
			return nil, invalid("update_mask path %q is not one of title, body, size, hours, start_on, due_on, labels, folders, assignee, repository_id, acceptance, evidence, pr, issue, form (the state, the parent and the place change with SetState and MoveTask)", p)
		}
	}
	var points []*taskv1.FormPoint
	out, err := st.change(ctx, req.GetId(), req.GetExpectedVersion(), func(w *writer, r *row) error {
		if b.Form != nil && *b.Form != "" && r.ParentID != "" {
			return invalid("form is a project's setting: set it on the root task, not on %s under %s", r.ID, r.ParentID)
		}
		var err error
		if points, err = w.editPoints(r, &b); err != nil {
			return err
		}
		_, err = w.append(r.ID, "set", &b)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &taskv1.UpdateTaskResponse{Task: out.proto(), Points: points}, nil
}

// change is a write on one live task at expected: fn checks its rules and appends;
// the answer is the task after it.
func (st *Store) change(ctx context.Context, id, expected string, fn func(w *writer, r *row) error) (*row, error) {
	var out *row
	err := st.write(ctx, func(w *writer) error {
		r, err := w.live(id)
		if err != nil {
			return err
		}
		if r == nil {
			return notFound(id)
		}
		if err := cas(r, expected); err != nil {
			return err
		}
		if err := fn(w, r); err != nil {
			return err
		}
		out, err = w.m.get(id)
		return err
	})
	return out, err
}

// MoveTask moves a task and its subtree under another parent and places it there.
func (st *Store) MoveTask(ctx context.Context, req *taskv1.MoveTaskRequest) (*taskv1.MoveTaskResponse, error) {
	out, err := st.change(ctx, req.GetId(), req.GetExpectedVersion(), func(w *writer, r *row) error {
		parent := req.GetParentId()
		if parent != "" {
			p, err := w.live(parent)
			if err != nil {
				return err
			}
			if p == nil {
				return refusal(ruleMissing, "there is no parent task "+parent, parent)
			}
			// A closed task may sit under a closed parent, and a reorder under the same parent is no new placement.
			if !isClosed(r.State) && parent != r.ParentID {
				if err := openParent(p); err != nil {
					return err
				}
			}
			cyc, err := under(w.m, parent, r.ID)
			if err != nil {
				return err
			}
			if cyc {
				return refusal(ruleMoveCycle, "task "+parent+" is "+r.ID+" or under it; a task cannot move into its own subtree", parent)
			}
		}
		rank, err := w.place(parent, r.ID, req.GetBeforeId(), req.GetAfterId())
		if err != nil {
			return err
		}
		_, err = w.append(r.ID, "move", &body{ParentID: &parent, Rank: rank})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &taskv1.MoveTaskResponse{Task: out.proto()}, nil
}

// SetState sets a task's state under the rules of the states.
func (st *Store) SetState(ctx context.Context, req *taskv1.SetStateRequest) (*taskv1.SetStateResponse, error) {
	next := stateName(req.GetState())
	if next == "" {
		return nil, invalid("state is not set; it is one of backlog, ready, doing, review, done, dropped")
	}
	g := &rules{force: strings.TrimSpace(req.GetForceReason())}
	reason := strings.TrimSpace(req.GetReason())
	var text body
	if v := req.GetBody(); v != "" {
		text.Body = &v
	}
	if a := req.GetAcceptance(); len(a) > 0 {
		text.Acceptance = new(list(a))
	}
	edits := text.Body != nil || text.Acceptance != nil
	var points []*taskv1.FormPoint
	out, err := st.change(ctx, req.GetId(), req.GetExpectedVersion(), func(w *writer, r *row) error {
		points = nil
		// A task that stays ready or doing may not lose its text on the way, as with UpdateTask.
		if edits && !held(r.State, next) && (next == "ready" || next == "doing") {
			told, err := w.editPoints(r, &text)
			if err != nil {
				return err
			}
			points = told
		}
		// The rules of the form read the task as this call leaves its text.
		after := *r
		text.setFields(&after)
		start, err := w.startPoints(&after, next)
		if err != nil {
			return err
		}
		points = append(points, start...)
		end, err := w.endPoints(ctx, &after, next)
		if err != nil {
			return err
		}
		points = append(points, end...)
		if next == "doing" {
			deps, err := w.ids(`SELECT l.to_id FROM task_links l JOIN tasks d ON d.id = l.to_id
				WHERE l.from_id = ? AND l.kind = 'depends_on' AND NOT d.deleted AND d.state NOT IN `+closed+`
				ORDER BY l.to_id`, r.ID)
			if err != nil {
				return err
			}
			if err := g.check(ruleDependencies, len(deps) == 0, "it depends on tasks that are not done: "+strings.Join(deps, ", "), deps...); err != nil {
				return err
			}
		}
		if next == "done" {
			kids, err := w.ids(`SELECT id FROM tasks WHERE parent_id = ? AND NOT deleted AND state NOT IN `+closed+` ORDER BY rank, id`, r.ID)
			if err != nil {
				return err
			}
			if err := g.check(ruleOpenChildren, len(kids) == 0, "it has children that are not done or dropped: "+strings.Join(kids, ", "), kids...); err != nil {
				return err
			}
			has := len(r.Evidence) > 0 || len(req.GetEvidence()) > 0 || r.PR != "" || req.GetPr() != ""
			if err := g.check(ruleEvidence, has, "done needs evidence or a pr: what shows it is done"); err != nil {
				return err
			}
		}
		if next == "dropped" {
			if err := g.check(ruleReason, reason != "", "dropping a task needs a reason"); err != nil {
				return err
			}
		}
		if r.State == "done" && next != "done" {
			if err := g.check(ruleReason, reason != "", "leaving done needs a reason"); err != nil {
				return err
			}
		}
		b := &body{State: next, Reason: reason, AddEvidence: req.GetEvidence(), ForceReason: g.force, Forced: g.forced}
		if req.GetPr() != "" {
			b.PR = new(req.GetPr())
		}
		if edits {
			if _, err := w.append(r.ID, "set", &text); err != nil {
				return err
			}
		}
		_, err = w.append(r.ID, "state", b)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &taskv1.SetStateResponse{Task: out.proto(), Points: points}, nil
}

// AddLink links two tasks; a link that is there already is answered as it is.
func (st *Store) AddLink(ctx context.Context, req *taskv1.AddLinkRequest) (*taskv1.AddLinkResponse, error) {
	kind := linkName(req.GetKind())
	if kind == "" {
		return nil, invalid("kind is not set; it is one of depends_on, relates, duplicates")
	}
	from, to := req.GetFromId(), req.GetToId()
	var out *taskv1.Link
	err := st.write(ctx, func(w *writer) error {
		f, err := w.live(from)
		if err != nil {
			return err
		}
		if f == nil {
			return notFound(from)
		}
		t, err := w.live(to)
		if err != nil {
			return err
		}
		if t == nil {
			return refusal(ruleMissing, "there is no task "+to+" to link to", to)
		}
		out = &taskv1.Link{FromId: from, ToId: to, Kind: req.GetKind(), Title: t.Title, State: stateOf(t.State)}
		if from == to {
			if kind == "depends_on" {
				return refusal(ruleDependencyCycle, "a task cannot depend on itself", from)
			}
			return invalid("a task cannot be linked to itself")
		}
		var n int
		if err := w.tx.QueryRowContext(ctx, `SELECT count(*) FROM task_links WHERE from_id = ? AND to_id = ? AND kind = ?`, from, to, kind).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		if kind == "depends_on" {
			// A loop: to already depends, at some remove, on from.
			loop, err := w.ids(`WITH RECURSIVE r(id) AS (
					SELECT ?::VARCHAR
					UNION
					SELECT l.to_id FROM task_links l JOIN r ON l.from_id = r.id WHERE l.kind = 'depends_on'
				) SELECT id FROM r WHERE id = ?`, to, from)
			if err != nil {
				return err
			}
			if len(loop) > 0 {
				return refusal(ruleDependencyCycle, to+" already depends on "+from+", so "+from+" cannot depend on it", to, from)
			}
		}
		_, err = w.append(from, "link", &body{ToID: to, LinkKind: kind})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &taskv1.AddLinkResponse{Link: out}, nil
}

// RemoveLink removes a link; one that is not there is left as it is.
func (st *Store) RemoveLink(ctx context.Context, req *taskv1.RemoveLinkRequest) (*taskv1.RemoveLinkResponse, error) {
	kind := linkName(req.GetKind())
	if kind == "" {
		return nil, invalid("kind is not set; it is one of depends_on, relates, duplicates")
	}
	err := st.write(ctx, func(w *writer) error {
		var n int
		if err := w.tx.QueryRowContext(ctx, `SELECT count(*) FROM task_links WHERE from_id = ? AND to_id = ? AND kind = ?`, req.GetFromId(), req.GetToId(), kind).Scan(&n); err != nil || n == 0 {
			return err
		}
		_, err := w.append(req.GetFromId(), "unlink", &body{ToID: req.GetToId(), LinkKind: kind})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &taskv1.RemoveLinkResponse{}, nil
}

// AddComment adds a comment op to a task.
func (st *Store) AddComment(ctx context.Context, req *taskv1.AddCommentRequest) (*taskv1.AddCommentResponse, error) {
	text := strings.TrimSpace(req.GetText())
	if text == "" {
		return nil, invalid("text is empty")
	}
	var out *op
	err := st.write(ctx, func(w *writer) error {
		r, err := w.live(req.GetTaskId())
		if err != nil {
			return err
		}
		if r == nil {
			return notFound(req.GetTaskId())
		}
		out, err = w.append(r.ID, "comment", &body{Text: text})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &taskv1.AddCommentResponse{Op: out.proto()}, nil
}

// RemoveTask marks a task and its subtree removed, one delete op each.
func (st *Store) RemoveTask(ctx context.Context, req *taskv1.RemoveTaskRequest) (*taskv1.RemoveTaskResponse, error) {
	reason := strings.TrimSpace(req.GetReason())
	var n int
	_, err := st.change(ctx, req.GetId(), req.GetExpectedVersion(), func(w *writer, r *row) error {
		ids, err := w.ids(`WITH RECURSIVE s(id, depth) AS (
				SELECT ?::VARCHAR, 0
				UNION ALL
				SELECT t.id, s.depth + 1 FROM tasks t JOIN s ON t.parent_id = s.id WHERE NOT t.deleted
			) SELECT id FROM s ORDER BY depth, id`, r.ID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := w.append(id, "delete", &body{Reason: reason}); err != nil {
				return err
			}
		}
		n = len(ids)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &taskv1.RemoveTaskResponse{Removed: int32(n)}, nil
}

// place is the rank of id among the children of parent: last, or just before or after
// the sibling named.
func (w *writer) place(parent, id, before, after string) (string, error) {
	if before != "" && after != "" {
		return "", invalid("name before_id or after_id, not both")
	}
	rows, err := w.tx.QueryContext(w.ctx, `SELECT id, rank FROM tasks WHERE COALESCE(parent_id, '') = ? AND id <> ? ORDER BY rank, id`, parent, id)
	if err != nil {
		return "", err
	}
	var ids, ranks []string
	for rows.Next() {
		var i, r string
		if err := rows.Scan(&i, &r); err != nil {
			return "", errors.Join(err, rows.Close())
		}
		ids, ranks = append(ids, i), append(ranks, r)
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	at := func(i int) string {
		if i < 0 || i >= len(ranks) {
			return ""
		}
		return ranks[i]
	}
	switch {
	case before != "":
		i := slices.Index(ids, before)
		if i < 0 {
			return "", invalid("before_id %q is not a child of the parent", before)
		}
		return rankBetween(at(i-1), ranks[i]), nil
	case after != "":
		i := slices.Index(ids, after)
		if i < 0 {
			return "", invalid("after_id %q is not a child of the parent", after)
		}
		return rankBetween(ranks[i], at(i+1)), nil
	}
	return rankBetween(at(len(ranks)-1), ""), nil
}

// ids runs a query of one string column in the write's transaction.
func (w *writer) ids(q string, args ...any) ([]string, error) {
	return queryIDs(w.ctx, w.tx, q, args...)
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryIDs(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
