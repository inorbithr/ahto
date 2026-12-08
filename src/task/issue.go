package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/forge"
)

// kindGitHubIssue is IssueRef.kind of a GitHub issue, the only kind linked so far.
const kindGitHubIssue = "github_issue"

// ActorForgeSync is the actor of the ops the issue sync writes, so the history shows them
// and the sync never mirrors its own change back.
const ActorForgeSync = "forge-sync"

type actorKey struct{}

// WithActor makes the store's writes through ctx name actor in their ops.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

func actorOf(ctx context.Context) string {
	a, _ := ctx.Value(actorKey{}).(string)
	return a
}

// actor is the actor the op's body names, or "".
func (o *op) actor() string {
	var b struct {
		Actor string `json:"actor"`
	}
	_ = json.Unmarshal([]byte(o.Body), &b)
	return b.Actor
}

// issueKey is the canonical form of a link as the tasks table keeps it:
// github.com/owner/repo#123. A nil or empty ref is "", no link. The node derives the url,
// so a url and the observed state on input are ignored.
func issueKey(r *taskv1.IssueRef) (string, error) {
	if r == nil || (r.GetKind() == "" && r.GetRepo() == "" && r.GetNumber() == 0) {
		return "", nil
	}
	if k := r.GetKind(); k != "" && k != kindGitHubIssue {
		return "", invalid("issue.kind %q is not github_issue: only GitHub issues can be linked", k)
	}
	if _, _, ok := forge.GitHubRepo(r.GetRepo()); !ok || r.GetNumber() <= 0 {
		return "", invalid("issue needs repo as github.com/owner/repo and a number above 0")
	}
	return r.GetRepo() + "#" + strconv.FormatInt(r.GetNumber(), 10), nil
}

// splitKey is the repository key and number of a canonical link.
func splitKey(key string) (repo string, n int64, ok bool) {
	repo, num, found := strings.Cut(key, "#")
	n, err := strconv.ParseInt(num, 10, 64)
	return repo, n, found && err == nil
}

// issueRef is the link of a canonical key; nil for none.
func issueRef(key string) *taskv1.IssueRef {
	repo, n, ok := splitKey(key)
	if !ok {
		return nil
	}
	return &taskv1.IssueRef{Kind: kindGitHubIssue, Repo: repo, Number: n, Url: forge.IssueURL(repo, n)}
}

// syncRow is what this node last read about a task's linked issue.
type syncRow struct {
	Issue, State, PR, LastError, MirroredOp string
	ReadAt, SyncedAt                        time.Time
}

func (st *Store) syncGet(ctx context.Context, id string) (*syncRow, error) {
	var r syncRow
	var read, synced sql.NullTime
	err := st.db.QueryRowContext(ctx, `SELECT issue, state, pr, read_at, synced_at, last_error, mirrored_op
		FROM task_issue_sync WHERE task_id = ?`, id).Scan(&r.Issue, &r.State, &r.PR, &read, &synced, &r.LastError, &r.MirroredOp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	r.ReadAt, r.SyncedAt = read.Time, synced.Time
	return &r, err
}

func (st *Store) syncPut(ctx context.Context, id string, r *syncRow) error {
	nul := func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t
	}
	_, err := st.db.ExecContext(ctx, `INSERT OR REPLACE INTO task_issue_sync VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, r.Issue, r.State, r.PR, nul(r.ReadAt), nul(r.SyncedAt), r.LastError, r.MirroredOp)
	return err
}

// observe fills Task.issue.observed of each task that has a link, from the node-local
// table. A link never read says unknown.
func (st *Store) observe(ctx context.Context, tasks ...*taskv1.Task) error {
	for _, t := range tasks {
		if t.GetIssue() == nil {
			continue
		}
		o := &taskv1.IssueObserved{State: "unknown"}
		t.Issue.Observed = o
		r, err := st.syncGet(ctx, t.GetId())
		if err != nil {
			return err
		}
		if r == nil || r.Issue != issueKeyOf(t.Issue) {
			continue
		}
		o.State, o.Pr, o.LastError = r.State, r.PR, r.LastError
		if !r.ReadAt.IsZero() {
			o.ReadAt = timestamppb.New(r.ReadAt)
		}
		if !r.SyncedAt.IsZero() {
			o.SyncedAt = timestamppb.New(r.SyncedAt)
		}
	}
	return nil
}

func issueKeyOf(r *taskv1.IssueRef) string {
	return r.GetRepo() + "#" + strconv.FormatInt(r.GetNumber(), 10)
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
