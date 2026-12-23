package task

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// The rules a write is checked against. The first four may be skipped with a
// force_reason, which the op keeps; the others keep the tree whole and never are.
const (
	ruleOpenChildren    = "open_children"     // done while a child is open
	ruleDependencies    = "dependencies_done" // doing while a dependency is open
	ruleEvidence        = "evidence"          // done without evidence or a pr
	ruleReason          = "reason"            // dropped, or leaving done, without a reason
	ruleMoveCycle       = "move_cycle"        // a move under its own subtree
	ruleDependencyCycle = "dependency_cycle"  // a dependency that closes a loop
	ruleMissing         = "missing"           // a task the write names is not there
	ruleState           = "state"             // a state a task cannot be added in
	ruleParentClosed    = "parent_closed"     // an open child added under a done or dropped parent
	ruleRoleHeld        = "role_held"         // a claim while another session's lease is live
	ruleRoleNotHolder   = "role_not_holder"   // a write to a role by a session that does not hold it
	ruleRoleStale       = "role_stale"        // a write at an epoch the role has left behind
	ruleTaskComplete    = "task_is_complete"  // work started or finished before the text says what done means
)

var forceable = map[string]bool{ruleOpenChildren: true, ruleDependencies: true, ruleEvidence: true, ruleReason: true}

// refusal is the FAILED_PRECONDITION of a rule.
func refusal(rule, msg string, ids ...string) error {
	return precondition(&taskv1.Refusal{Guard: rule, Message: msg, Forceable: forceable[rule], TaskIds: ids})
}

func precondition(r *taskv1.Refusal) error {
	st := status.New(codes.FailedPrecondition, r.Guard+": "+r.Message)
	if d, err := st.WithDetails(r); err == nil {
		st = d
	}
	return st.Err()
}

// incomplete is the refusal of task_is_complete. It names every point with its place, in the
// message too, so a caller that shows only the message gets them all at once.
func incomplete(points []*taskv1.FormPoint, hint string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "this task does not say what done means; %d to fix:", len(points))
	for _, p := range points {
		fmt.Fprintf(&b, " [%s %d] %s", p.Field, p.Line, p.Message)
	}
	b.WriteString(hint)
	return precondition(&taskv1.Refusal{Guard: ruleTaskComplete, Message: b.String(), Points: points})
}

// The values of a project's form setting; "" is off. A value this node does not know, from a
// newer one, holds nothing.
const (
	formTell   = "tell"
	formRefuse = "refuse"
)

// formMode is the form setting that counts for a task under id's project, or for id itself
// when it is a root: the root's, and "" when there is none.
func (w *writer) formMode(id string) (string, error) {
	if !w.st.formed {
		return "", nil
	}
	for seen := 0; id != "" && seen < 100000; seen++ {
		r, err := w.m.get(id)
		if err != nil || r == nil {
			return "", err
		}
		if r.ParentID == "" {
			if r.Form == formTell || r.Form == formRefuse {
				return r.Form, nil
			}
			return "", nil
		}
		id = r.ParentID
	}
	return "", nil
}

// group says the task has a child: a group says what done means through its children, so
// its own text is not held.
func (w *writer) group(id string) (bool, error) {
	kids, err := w.ids(`SELECT id FROM tasks WHERE parent_id = ? AND NOT deleted LIMIT 1`, id)
	return len(kids) > 0, err
}

// held says that going from a state to the next one starts work, which the form is checked
// before. Work already doing or in review is never stopped by it.
func held(from, next string) bool {
	switch next {
	case "ready":
		return from != "ready" && from != "doing" && from != "review"
	case "doing":
		return from == "backlog" || from == "ready"
	}
	return false
}

// startPoints are the points of r's text before it goes to next, and the refusal when its
// project refuses them. Nil and nil when the form does not look at this write.
func (w *writer) startPoints(r *row, next string) ([]*taskv1.FormPoint, error) {
	if !held(r.State, next) {
		return nil, nil
	}
	mode, err := w.formMode(r.ID)
	if err != nil || mode == "" {
		return nil, err
	}
	if group, err := w.group(r.ID); err != nil || group {
		return nil, err
	}
	points := checkForm(r.Title, r.Body, r.Acceptance)
	if bad := refusing(points); mode == formRefuse && len(bad) > 0 {
		return nil, incomplete(bad, "")
	}
	return points, nil
}

// endPoints are the points that hold a task back from review and done: it has no Must line,
// or no acceptance line. The rest of the form is a matter of starting. The issue sync is not
// held: it records what happened on the forge.
func (w *writer) endPoints(ctx context.Context, r *row, next string) ([]*taskv1.FormPoint, error) {
	if next != "review" && next != "done" || r.State == next || actorOf(ctx) == ActorForgeSync {
		return nil, nil
	}
	mode, err := w.formMode(r.ID)
	if err != nil || mode == "" {
		return nil, err
	}
	if group, err := w.group(r.ID); err != nil || group {
		return nil, err
	}
	points := slices.DeleteFunc(checkForm(r.Title, r.Body, r.Acceptance), func(p *taskv1.FormPoint) bool {
		return p.GetRule() != "must" && p.GetRule() != "acceptance"
	})
	if mode == formRefuse && len(points) > 0 {
		return nil, incomplete(points, "")
	}
	return points, nil
}

// editPoints are the points of r's text as b would leave it. A project that refuses does so
// only when the task is ready or doing, was complete before and would not be after: a thin
// old task stays editable.
func (w *writer) editPoints(r *row, b *body) ([]*taskv1.FormPoint, error) {
	if b.Title == nil && b.Body == nil && b.Acceptance == nil {
		return nil, nil
	}
	mode, err := w.formMode(r.ID)
	if err != nil || mode == "" {
		return nil, err
	}
	if group, err := w.group(r.ID); err != nil || group {
		return nil, err
	}
	after := *r
	b.setFields(&after)
	points := checkForm(after.Title, after.Body, after.Acceptance)
	if mode != formRefuse || r.State != "ready" && r.State != "doing" {
		return points, nil
	}
	if bad := refusing(points); len(bad) > 0 && len(refusing(checkForm(r.Title, r.Body, r.Acceptance))) == 0 {
		return nil, incomplete(bad, "")
	}
	return points, nil
}

// rules checks the rules of one write; with a force_reason it records the forceable
// ones it skips instead of refusing.
type rules struct {
	force  string
	forced []string
}

// check refuses with rule unless ok, or skips it when it may be forced.
func (g *rules) check(rule string, ok bool, msg string, ids ...string) error {
	if ok {
		return nil
	}
	if g.force != "" && forceable[rule] {
		g.forced = append(g.forced, rule)
		return nil
	}
	if forceable[rule] {
		msg += "; force_reason skips this rule"
	}
	return refusal(rule, msg, ids...)
}

// conflict is the ABORTED of a stale expected_version, with the task as it is.
func conflict(r *row, expected string) error {
	st := status.New(codes.Aborted, fmt.Sprintf("task %s changed since version %s; it is at %s: read it again and apply the change there", r.ID, expected, r.Version))
	if d, err := st.WithDetails(&taskv1.Conflict{Current: r.proto()}); err == nil {
		st = d
	}
	return st.Err()
}

// cas refuses a write made on an older version; empty skips the check.
func cas(r *row, expected string) error {
	if expected != "" && expected != r.Version {
		return conflict(r, expected)
	}
	return nil
}

func notFound(id string) error {
	return status.Errorf(codes.NotFound, "no task %q", id)
}

func invalid(format string, a ...any) error {
	return status.Errorf(codes.InvalidArgument, format, a...)
}

// checkDate refuses a day that is not empty or 2026-12-01.
func checkDate(field, s string) error {
	if s == "" {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return invalid("%s %q is not a day such as 2026-12-01", field, s)
	}
	return nil
}

func checkTitle(s string) error {
	if strings.TrimSpace(s) == "" {
		return invalid("title is empty")
	}
	return nil
}

func checkHours(h float64) error {
	if h < 0 {
		return invalid("hours %v is below 0", h)
	}
	return nil
}
