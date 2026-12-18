package task

import (
	"fmt"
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
)

var forceable = map[string]bool{ruleOpenChildren: true, ruleDependencies: true, ruleEvidence: true, ruleReason: true}

// refusal is the FAILED_PRECONDITION of a rule.
func refusal(rule, msg string, ids ...string) error {
	st := status.New(codes.FailedPrecondition, rule+": "+msg)
	if d, err := st.WithDetails(&taskv1.Refusal{Guard: rule, Message: msg, Forceable: forceable[rule], TaskIds: ids}); err == nil {
		st = d
	}
	return st.Err()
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
