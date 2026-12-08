package task

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/internal/repoglob"
	"github.com/inorbithr/ahto/src/internal/tick"
)

// IssueForge is what the issue sync asks of the forge: forge.Client, or a fake in tests.
type IssueForge interface {
	GetIssue(ctx context.Context, repo string, n int64) (*forge.Issue, error)
	CommentIssue(ctx context.Context, repo string, n int64, text string) error
	CloseIssueNotPlanned(ctx context.Context, repo string, n int64) error
}

// IssueSync keeps linked tasks and their forge issues in step (atlas/rfc/0046). A pass
// moves a task as its issue moved, and mirrors a dropped or done task back. It writes
// through the Store, in process, as the actor forge-sync, so every rule of the task
// store applies and the history shows who wrote.
type IssueSync struct {
	st    *Store
	forge IssueForge
	set   IssueSettings
	now   func() time.Time
}

// NewIssueSync makes the sync of st over f. With no repos in set it does nothing.
func NewIssueSync(st *Store, f IssueForge, set IssueSettings) *IssueSync {
	return &IssueSync{st: st, forge: f, set: set, now: time.Now}
}

// Enabled says whether any repository is allowed.
func (y *IssueSync) Enabled() bool { return len(y.set.Repos) > 0 }

// Run passes every sync_every until ctx ends. It returns at once when the sync is off.
func (y *IssueSync) Run(ctx context.Context) {
	if !y.Enabled() || y.set.SyncEvery <= 0 {
		return
	}
	tick.Every(ctx, y.set.SyncEvery, func(ctx context.Context) {
		res, err := y.Pass(ctx, "")
		switch {
		case err != nil:
			log.Warn().Err(err).Msg("task issue sync failed")
		case res.GetWritten() > 0 || len(res.GetErrors()) > 0:
			log.Info().Int32("read", res.GetRead()).Int32("written", res.GetWritten()).Int("errors", len(res.GetErrors())).Msg("task issue sync")
		}
	})
}

// Pass visits the linked tasks (one, when taskID is set) once.
func (y *IssueSync) Pass(ctx context.Context, taskID string) (*taskv1.SyncIssuesResponse, error) {
	if !y.Enabled() {
		return nil, status.Error(codes.FailedPrecondition, "the issue sync is off: list the repositories it may touch in tasks.issues.repos")
	}
	q := `SELECT ` + rowColumns + ` FROM tasks t WHERE t.issue <> '' AND NOT t.deleted`
	var args []any
	if taskID != "" {
		q += ` AND t.id = ?`
		args = append(args, taskID)
	}
	rows, err := y.st.rows(ctx, q+` ORDER BY t.id`, args...)
	if err != nil {
		return nil, err
	}
	res := &taskv1.SyncIssuesResponse{}
	for _, r := range rows {
		res.Visited++
		repo, _, _ := splitKey(r.Issue)
		if !repoglob.Any(y.set.Repos, repo) {
			res.Skipped++ // refused before any request is built
			continue
		}
		wrote, err := y.one(ctx, r)
		res.Written += int32(wrote)
		if err == nil {
			res.Read++
			continue
		}
		res.Errors = append(res.Errors, r.ID+": "+err.Error())
		if errors.Is(err, forge.ErrRateLimited) {
			break // the rest would be refused too
		}
	}
	return res, nil
}

// one syncs one task and records how it went. It returns how many writes it made.
func (y *IssueSync) one(ctx context.Context, r *row) (wrote int, err error) {
	repo, n, ok := splitKey(r.Issue)
	if !ok {
		return 0, fmt.Errorf("the link %q is not a GitHub issue", r.Issue)
	}
	prev, err := y.st.syncGet(ctx, r.ID)
	if err != nil {
		return 0, err
	}
	if prev != nil && prev.Issue != r.Issue {
		prev = nil // the link changed: start over
	}
	cur := &syncRow{Issue: r.Issue, State: "unknown"}
	if prev != nil {
		*cur = *prev
	}
	defer func() {
		cur.LastError = ""
		if err != nil {
			cur.LastError = sanitize(err)
		} else {
			cur.SyncedAt = y.now()
		}
		if perr := y.st.syncPut(ctx, r.ID, cur); perr != nil && err == nil {
			err = perr
		}
	}()

	is, err := y.forge.GetIssue(ctx, repo, n)
	if err != nil {
		return 0, err
	}
	cur.ReadAt = y.now()
	actx := WithActor(ctx, ActorForgeSync)

	// Issue to task.
	if ch := planFromIssue(prev, is, r); ch != nil {
		if err := y.apply(actx, r, ch); err != nil {
			return wrote, err
		}
		wrote++
	}
	cur.State, cur.PR = is.State, openPull(is)

	// Task to issue.
	last, err := y.st.lastStateOp(ctx, r.ID)
	if err != nil {
		return wrote, err
	}
	switch {
	case last == nil || last.ID == cur.MirroredOp:
	case prev == nil || last.actor() == ActorForgeSync:
		cur.MirroredOp = last.ID // the baseline, or our own write: nothing to say to the issue
	default:
		t, err := y.st.get(ctx, r.ID)
		if err != nil {
			return wrote, err
		}
		w, err := y.mirror(ctx, t, last, repo, n, is)
		if w {
			wrote++
		}
		if err != nil {
			return wrote, err
		}
		if t.State == "dropped" && is.State == "open" {
			cur.State = "closed_not_planned"
		}
		cur.MirroredOp = last.ID
	}
	if last != nil && cur.MirroredOp == "" {
		cur.MirroredOp = last.ID
	}
	return wrote, nil
}

// change is one write the sync makes to a task.
type change struct {
	state    string // "" keeps the state
	reason   string
	evidence []string
	pr       string // set when not empty
}

func openPull(is *forge.Issue) string {
	for _, p := range is.Pulls {
		if p.State == "open" {
			return p.URL
		}
	}
	return ""
}

func mergedPull(is *forge.Issue) string {
	for _, p := range is.Pulls {
		if p.State == "merged" {
			return p.URL
		}
	}
	return ""
}

// planFromIssue is the issue-to-task half of the matrix of RFC 0046 D3: from what the
// node last read (prev; nil is the first read), what it reads now (is) and the task, the
// one write to make, or nil. A link is a baseline, not a transition: the first read of a
// closed issue changes nothing. The one level rule is an open pull request.
func planFromIssue(prev *syncRow, is *forge.Issue, r *row) *change {
	open := r.State != "done" && r.State != "dropped"
	if pr := openPull(is); pr != "" && is.State == "open" {
		switch r.State {
		case "backlog", "ready", "doing":
			return &change{state: "review", pr: pr}
		case "review":
			if r.PR == "" {
				return &change{pr: pr}
			}
		}
		return nil
	}
	if prev == nil || prev.State == "unknown" {
		return nil
	}
	wasOpen := prev.State == "open"
	switch is.State {
	case "closed_completed":
		if !wasOpen || !open {
			return nil
		}
		if pr := mergedPull(is); pr != "" {
			return &change{state: "done", pr: pr, evidence: []string{"merged: " + pr}}
		}
		return &change{state: "done", evidence: []string{"closed as completed: " + is.URL}}
	case "closed_not_planned":
		if !wasOpen || r.State == "dropped" || r.State == "done" {
			return nil
		}
		return &change{state: "dropped", reason: "closed as not planned on GitHub: " + is.URL}
	case "open":
		if !wasOpen && (r.State == "done" || r.State == "dropped") {
			return &change{state: "doing", reason: "issue reopened: " + is.URL}
		}
	}
	return nil
}

// apply writes a change through the store, never forced, against the version read.
func (y *IssueSync) apply(ctx context.Context, r *row, ch *change) error {
	if ch.state == "" {
		_, err := y.st.UpdateTask(ctx, &taskv1.UpdateTaskRequest{Id: r.ID, ExpectedVersion: r.Version,
			Task: &taskv1.Task{Pr: ch.pr}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"pr"}}})
		return refusedAs(err)
	}
	pr := ch.pr
	if r.PR != "" {
		pr = "" // a pr a person set stays
	}
	_, err := y.st.SetState(ctx, &taskv1.SetStateRequest{Id: r.ID, ExpectedVersion: r.Version,
		State: stateOf(ch.state), Reason: ch.reason, Evidence: ch.evidence, Pr: pr})
	return refusedAs(err)
}

// refusedAs words a refusal of the store's rules as the reason the sync leaves the task
// alone; the next pass tries again.
func refusedAs(err error) error {
	if err == nil {
		return nil
	}
	if s, ok := status.FromError(err); ok && (s.Code() == codes.FailedPrecondition || s.Code() == codes.Aborted) {
		return fmt.Errorf("left the task as it is: %s", s.Message())
	}
	return err
}

// mirror is the task-to-issue half (RFC 0046 D3, rows 6 to 8): a task a person dropped
// closes its open issue as not planned, with the reason as a comment; a task a person set
// done with evidence adds one comment and leaves the issue open. It says whether it wrote.
func (y *IssueSync) mirror(ctx context.Context, t *row, last *op, repo string, n int64, is *forge.Issue) (bool, error) {
	if is.State != "open" {
		return false, nil
	}
	marker := fmt.Sprintf("<!-- ahto-task:%s op:%s -->", t.ID, last.ID)
	var b body
	_ = jsonUnmarshal(last.Body, &b)
	switch t.State {
	case "dropped":
		if err := y.forge.CommentIssue(ctx, repo, n, "Dropped in the task tree: "+b.Reason+"\n\n"+marker); err != nil {
			return false, err
		}
		return true, y.forge.CloseIssueNotPlanned(ctx, repo, n)
	case "done":
		ev := append(append([]string(nil), t.Evidence...), b.AddEvidence...)
		if t.PR != "" {
			ev = append(ev, t.PR)
		}
		if len(ev) == 0 {
			return false, nil
		}
		return true, y.forge.CommentIssue(ctx, repo, n, "Done in the task tree. Evidence:\n\n- "+strings.Join(ev, "\n- ")+"\n\n"+marker)
	}
	return false, nil
}

// sanitize is the words that may be stored and shown for an error: only what forge's
// errors carry (method, path, status), cut short.
func sanitize(err error) string {
	s := err.Error()
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// lastStateOp is the newest state op of the task, nil when there is none.
func (st *Store) lastStateOp(ctx context.Context, id string) (*op, error) {
	o, err := scanOp(st.db.QueryRowContext(ctx, `SELECT `+opColumns+` FROM task_ops
		WHERE task_id = ? AND kind = 'state' ORDER BY hlc DESC, peer_id DESC LIMIT 1`, id))
	if err != nil {
		if isNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return o, nil
}
