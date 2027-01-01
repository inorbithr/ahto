package task

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
	Commented(ctx context.Context, repo string, n int64, text string) (bool, error)
	CloseIssue(ctx context.Context, repo string, n int64, completed bool) error
	PullStates(ctx context.Context, owner, repo string, list bool, numbers []int, now time.Time) (forge.PullList, error)
	CreateIssue(ctx context.Context, repo string, in forge.NewIssue) (int64, string, error)
	FindIssue(ctx context.Context, repo, marker, term string, since time.Time) (int64, string, error)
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
	// resolve reads a task's repository_id; nil reads it as an identity key.
	resolve RepoResolver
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
		if !repoglob.AllowAny(y.set.Repos, repo) {
			res.Skipped++ // refused before any request is built
			continue
		}
		if why := y.crossRepo(r, repo); why != "" {
			log.Warn().Str("task", r.ID).Str("issue", r.Issue).Msg("task issue sync skipped: " + why)
			res.Skipped++ // an issue of another repository is never read, commented on or closed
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
		if is.State == "open" && slices.Contains(closedStates, t.State) {
			open, done, err := y.st.othersOnIssue(ctx, t.ID, r.Issue)
			if err != nil {
				return wrote, err
			}
			if open {
				break // the issue is about their work too: this op waits until the last of them ends
			}
			if len(done) > 0 && t.State == "dropped" || !namesPull(repo, t.PR) && slices.ContainsFunc(done, func(pr string) bool { return namesPull(repo, pr) }) {
				cur.MirroredOp = last.ID // the one that is done, or that names a pull request there, speaks for the issue
				break
			}
		}
		state, err := y.mirror(ctx, t, last, repo, n, is)
		if state != "" {
			wrote++
		}
		if err != nil {
			return wrote, err
		}
		if state != "" {
			cur.State = state
		}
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

// noteFinished is all an issue reads about a task done without a pull request.
const noteFinished = "The work on this is finished."

// mirror is the task-to-issue half (RFC 0046 D3, rows 6 to 8): a task a person dropped
// closes its open issue as not planned, a task a person set done with a merged pull request
// of the issue's repository closes it as completed, and one done without a pull request
// there leaves it open with one note. An issue may be public and a task's words are not
// written for it, so no reason, evidence, title or body goes out: only a fixed sentence and
// the pull request's number. It answers the issue's state after what it wrote, "" for nothing.
func (y *IssueSync) mirror(ctx context.Context, t *row, last *op, repo string, n int64, is *forge.Issue) (string, error) {
	if is.State != "open" {
		return "", nil
	}
	var text, state string
	switch t.State {
	case "dropped":
		text, state = "Dropped in the task tree: this is not planned any more.", "closed_not_planned"
	case "done":
		pull, err := y.mergedPull(ctx, repo, t.PR, is)
		if err != nil {
			return "", err
		}
		if pull == 0 {
			return y.sayFinished(ctx, t, last, repo, n, is)
		}
		text, state = fmt.Sprintf("Done with #%d.", pull), "closed_completed"
	default:
		return "", nil
	}
	// Closed first: a try after an error finds it closed and writes nothing. The other way
	// round, a close that keeps failing would leave a comment at every pass.
	if err := y.forge.CloseIssue(ctx, repo, n, t.State == "done"); err != nil {
		return "", err
	}
	return state, y.forge.CommentIssue(ctx, repo, n, text+opMarker(t, last))
}

// sayFinished says once on an issue that the work is finished and leaves it open: closing it
// is a person's word. It says nothing while a pull request of the issue's repository is not
// merged. The issue itself tells whether the note is there, so another gateway, another task
// of the issue and a try after an error write no second one.
func (y *IssueSync) sayFinished(ctx context.Context, t *row, last *op, repo string, n int64, is *forge.Issue) (string, error) {
	if namesPull(repo, t.PR) || openPull(is) != "" {
		return "", nil
	}
	if there, err := y.forge.Commented(ctx, repo, n, noteFinished+"\n\n"+opMarkerStart); err != nil || there {
		return "", err
	}
	return "open", y.forge.CommentIssue(ctx, repo, n, noteFinished+opMarker(t, last))
}

// opMarkerStart begins the marker of a comment of the sync.
const opMarkerStart = "<!-- ahto-task:"

// opMarker ends a comment of the sync, hidden: the task and the op it came from. issueMarker,
// the issue's own, names no op.
func opMarker(t *row, o *op) string {
	return fmt.Sprintf("\n\n%s%s op:%s -->", opMarkerStart, t.ID, o.ID)
}

// mergedPull is the number of the pull request url when it is one of repo and merged, else 0.
// It asks the forge only when the issue's own timeline does not say.
func (y *IssueSync) mergedPull(ctx context.Context, repo, url string, is *forge.Issue) (int, error) {
	n, ok := forge.PullNumber(repo, url)
	if !ok {
		return 0, nil
	}
	for _, p := range is.Pulls {
		if p.Number == int64(n) && p.State == forge.PullMerged {
			return n, nil
		}
	}
	owner, name, _ := forge.GitHubRepo(repo)
	l, err := y.forge.PullStates(ctx, owner, name, false, []int{n}, time.Now())
	if err != nil || l.Pulls[n].State != forge.PullMerged {
		return 0, err
	}
	return n, nil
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

// othersOnIssue looks at the other tasks linked to the same issue: whether one is still open,
// and the pull request ("" for none) of each that is done.
func (st *Store) othersOnIssue(ctx context.Context, id, issue string) (open bool, done []string, err error) {
	rows, err := st.db.QueryContext(ctx, `SELECT state, pr FROM tasks WHERE issue = ? AND id <> ? AND NOT deleted`, issue, id)
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var state, pr string
		if err := rows.Scan(&state, &pr); err != nil {
			return false, nil, err
		}
		if !slices.Contains(closedStates, state) {
			return true, nil, nil
		}
		if state == "done" {
			done = append(done, pr)
		}
	}
	return false, done, rows.Err()
}

// namesPull is whether url is a pull request of repo.
func namesPull(repo, url string) bool {
	_, ok := forge.PullNumber(repo, url)
	return ok
}

// RepoResolver names the identity key (host/owner/repo) of the repository a task's
// repository_id stands for: source.Server.ResolveRepo in `ahto serve`. Without one, the id
// is read as an identity key itself.
type RepoResolver func(name string) (key string, ok bool)

// SetResolver gives the sync the way to read a task's repository_id.
func (y *IssueSync) SetResolver(r RepoResolver) *IssueSync { y.resolve = r; return y }

// searchLag is how long a new issue may stay out of GitHub's search index; a retry inside
// it scans recent issues too, and an intent this young with nothing found is not retried.
const searchLag = 2 * time.Minute

// issueMarker is the line that ties an issue to its task, across retries and nodes.
func issueMarker(taskID string) string { return "<!-- ahto-task:" + taskID + " -->" }

// issueBody is the text filed for a task: its body, its acceptance lines as a checklist,
// and the marker.
func issueBody(r *row) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(r.Body))
	if len(r.Acceptance) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("Acceptance:\n\n")
		for _, a := range r.Acceptance {
			b.WriteString("- [ ] " + a + "\n")
		}
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	b.WriteString(issueMarker(r.ID))
	return b.String()
}

// crossRepo says why the issue in repository issueRepo may not be touched for task r: the
// task belongs to a repository, and the issue is in another. A grant scoped to the task's
// repository must not reach an issue elsewhere through the node's credentials. "" when the
// issue is the task's own repository's, or the task has no repository (only a network-wide
// writer can make such a task).
func (y *IssueSync) crossRepo(r *row, issueRepo string) string {
	if r.RepositoryID == "" {
		return ""
	}
	key := ""
	if y.resolve != nil {
		key, _ = y.resolve(r.RepositoryID)
	}
	if key == "" {
		key = repoglob.TrimGit(r.RepositoryID)
	}
	if strings.EqualFold(key, issueRepo) {
		return ""
	}
	return "the issue is in " + issueRepo + ", not in the task's repository " + key
}

// repoKey is the identity key of the repository of r, or why there is none.
func (y *IssueSync) repoKey(r *row) (string, error) {
	if r.RepositoryID == "" {
		return "", errors.New("the task has no repository_id: say which repository the issue goes to")
	}
	key := ""
	if y.resolve != nil {
		key, _ = y.resolve(r.RepositoryID)
	}
	if key == "" {
		key = repoglob.TrimGit(r.RepositoryID)
	}
	if _, _, ok := forge.GitHubRepo(key); !ok {
		return "", fmt.Errorf("the repository %q is not a GitHub repository ahto can name; only GitHub issues can be filed", r.RepositoryID)
	}
	if !repoglob.AllowAny(y.set.Repos, key) {
		return "", fmt.Errorf("issues on %s are not allowed: list it in tasks.issues.repos", key)
	}
	return key, nil
}

// Create files the issue of a task on request and links it, and says whether this call
// filed it (false: it found the one an earlier try filed). Before any request it checks
// that the sync is on and the repository is allowed. The marker in the body, a search and
// a scan of recent issues, and a note written before the create call, make a retry, a
// restart or a search lag file nothing twice.
func (y *IssueSync) Create(ctx context.Context, id string) (r *row, created bool, err error) {
	if !y.Enabled() {
		return nil, false, errors.New("issue filing is off: list the repositories it may touch in tasks.issues.repos")
	}
	r, err = y.st.get(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if r.Deleted {
		return nil, false, notFound(id)
	}
	if r.Issue != "" {
		return nil, false, fmt.Errorf("the task is already linked to %s", r.Issue)
	}
	repo, err := y.repoKey(r)
	if err != nil {
		return nil, false, err
	}
	marker := issueMarker(id)
	since := y.now().Add(-time.Hour)
	var started time.Time
	if err := y.st.db.QueryRowContext(ctx, `SELECT started_at FROM task_issue_intent WHERE task_id = ?`, id).Scan(&started); err == nil {
		since = started.Add(-time.Minute)
	}
	n, _, err := y.forge.FindIssue(ctx, repo, marker, id, since)
	if err != nil {
		return nil, false, err
	}
	if n == 0 {
		if !started.IsZero() && y.now().Sub(started) < searchLag {
			return nil, false, errors.New("an earlier try is still filing the issue; try again in a minute")
		}
		if _, err := y.st.db.ExecContext(ctx, `INSERT OR REPLACE INTO task_issue_intent VALUES (?, ?, ?)`, id, repo, y.now()); err != nil {
			return nil, false, err
		}
		if n, _, err = y.forge.CreateIssue(ctx, repo, forge.NewIssue{Title: r.Title, Body: issueBody(r), Labels: r.Labels}); err != nil {
			return nil, false, err
		}
		created = true
	}
	link := &taskv1.IssueRef{Kind: kindGitHubIssue, Repo: repo, Number: n}
	if _, err := y.st.UpdateTask(ctx, &taskv1.UpdateTaskRequest{Id: id, Task: &taskv1.Task{Issue: link},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"issue"}}}); err != nil {
		return nil, false, fmt.Errorf("the issue %s#%d is filed but linking it failed (a retry links it): %w", repo, n, err)
	}
	ctx, cancel := afterWrite(ctx) // the link is written: a caller that left is still answered
	defer cancel()
	if _, err := y.st.db.ExecContext(ctx, `DELETE FROM task_issue_intent WHERE task_id = ?`, id); err != nil {
		return nil, false, err
	}
	r, err = y.st.get(ctx, id)
	return r, created, err
}
