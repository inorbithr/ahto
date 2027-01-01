package task

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/fieldmaskpb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/forge"
)

const testRepo = "github.com/acme/app"

// fakeForge is the issue of one repository: what GetIssue answers, and what the sync wrote.
type fakeForge struct {
	issue    forge.Issue
	err      error
	requests int
	comments []string
	closed   int
	pulls    map[int]string // the state of each pull request PullStates knows
	// failClose and failComment are how many of the next such calls fail.
	failClose, failComment int
	// filed are the issues CreateIssue made; FindIssue looks through them.
	filed []forge.NewIssue
}

func (f *fakeForge) GetIssue(_ context.Context, _ string, n int64) (*forge.Issue, error) {
	f.requests++
	if f.err != nil {
		return nil, f.err
	}
	is := f.issue
	is.Number, is.URL = n, forge.IssueURL(testRepo, n)
	return &is, nil
}

func (f *fakeForge) CommentIssue(_ context.Context, _ string, _ int64, text string) error {
	f.requests++
	if f.failComment > 0 {
		f.failComment--
		return errors.New("the comment failed")
	}
	f.comments = append(f.comments, text)
	return nil
}

func (f *fakeForge) Commented(_ context.Context, _ string, _ int64, text string) (bool, error) {
	f.requests++
	return slices.ContainsFunc(f.comments, func(c string) bool { return strings.Contains(c, text) }), nil
}

// stoppedForge is a forge whose comment arrives while the gateway is being stopped.
type stoppedForge struct {
	*fakeForge
	stop context.CancelFunc
}

func (f *stoppedForge) CommentIssue(ctx context.Context, repo string, n int64, text string) error {
	_ = f.fakeForge.CommentIssue(ctx, repo, n, text)
	f.stop()
	return ctx.Err()
}

func (f *fakeForge) CreateIssue(_ context.Context, _ string, in forge.NewIssue) (int64, string, error) {
	f.requests++
	f.filed = append(f.filed, in)
	n := int64(100 + len(f.filed))
	return n, forge.IssueURL(testRepo, n), nil
}

func (f *fakeForge) FindIssue(_ context.Context, _, marker, _ string, _ time.Time) (int64, string, error) {
	f.requests++
	for i, in := range f.filed {
		if strings.Contains(in.Body, marker) {
			return int64(101 + i), forge.IssueURL(testRepo, int64(101+i)), nil
		}
	}
	return 0, "", nil
}

func (f *fakeForge) CloseIssue(_ context.Context, _ string, _ int64, completed bool) error {
	f.requests++
	if f.failClose > 0 {
		f.failClose--
		return errors.New("the close failed")
	}
	f.closed++
	f.issue.State = "closed_not_planned"
	if completed {
		f.issue.State = "closed_completed"
	}
	return nil
}

func (f *fakeForge) PullStates(_ context.Context, _, _ string, _ bool, numbers []int, _ time.Time) (forge.PullList, error) {
	f.requests++
	l := forge.PullList{Pulls: map[int]forge.PullStatus{}}
	for _, n := range numbers {
		if s := f.pulls[n]; s != "" {
			l.Pulls[n] = forge.PullStatus{Number: n, State: s}
		}
	}
	return l, nil
}

func linked(t testing.TB, st *Store, state taskv1.State) *taskv1.Task {
	t.Helper()
	k := add(t, st, "", "ship it", func(r *taskv1.AddTaskRequest) {
		r.Issue = &taskv1.IssueRef{Kind: "github_issue", Repo: testRepo, Number: 7}
	})
	if state != taskv1.State_STATE_BACKLOG {
		if _, err := setState(st, t.Context(), k.GetId(), state); err != nil {
			t.Fatal(err)
		}
	}
	return k
}

func syncer(st *Store, f IssueForge) *IssueSync {
	return NewIssueSync(st, f, IssueSettings{Repos: []string{"github.com/acme/*"}})
}

func pass(t testing.TB, y *IssueSync, id string) *taskv1.SyncIssuesResponse {
	t.Helper()
	res, err := y.Pass(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.GetErrors()) > 0 {
		t.Fatalf("errors: %v", res.GetErrors())
	}
	return res
}

func get(t testing.TB, st *Store, id string) *taskv1.Task {
	t.Helper()
	r, err := st.GetTask(t.Context(), &taskv1.GetTaskRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	return r.GetTask()
}

func TestIssueLinkIsTaskData(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	k := linked(t, st, taskv1.State_STATE_BACKLOG)
	is := get(t, st, k.GetId()).GetIssue()
	if is.GetRepo() != testRepo || is.GetNumber() != 7 || is.GetUrl() != "https://github.com/acme/app/issues/7" {
		t.Fatalf("link = %v", is)
	}
	if is.GetObserved().GetState() != "unknown" {
		t.Errorf("a link never read is %q, want unknown", is.GetObserved().GetState())
	}
	// A bad link is refused and makes no task.
	for _, bad := range []*taskv1.IssueRef{
		{Repo: "gitlab.com/a/b", Number: 1}, {Repo: testRepo}, {Kind: "gerrit_change", Repo: testRepo, Number: 1},
	} {
		if _, err := st.AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "x", Issue: bad}); err == nil {
			t.Errorf("link %v was accepted", bad)
		}
	}
	// Update replaces it; an unset issue clears it.
	up := func(is *taskv1.IssueRef) {
		t.Helper()
		_, err := st.UpdateTask(t.Context(), &taskv1.UpdateTaskRequest{Id: k.GetId(), Task: &taskv1.Task{Issue: is},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"issue"}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	up(&taskv1.IssueRef{Repo: testRepo, Number: 9})
	if n := get(t, st, k.GetId()).GetIssue().GetNumber(); n != 9 {
		t.Errorf("replaced link = %d, want 9", n)
	}
	up(nil)
	if get(t, st, k.GetId()).GetIssue() != nil {
		t.Error("the link was not cleared")
	}
}

func TestIssueLinkSurvivesRebuild(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	k := linked(t, st, taskv1.State_STATE_BACKLOG)
	if err := st.rebuild(t.Context()); err != nil {
		t.Fatal(err)
	}
	if get(t, st, k.GetId()).GetIssue().GetNumber() != 7 {
		t.Error("the link is not in the op log")
	}
}

// TestIssueToTask is the issue-to-task matrix of RFC 0046 D3: each row, run through a
// real store and two passes (the first read is the baseline).
func TestIssueToTask(t *testing.T) {
	t.Parallel()
	open := forge.Issue{State: "open"}
	withPR := func(state string) forge.Issue {
		return forge.Issue{State: "open", Pulls: []forge.Pull{{Number: 8, URL: "https://github.com/acme/app/pull/8", State: state}}}
	}
	merged := forge.Issue{State: "closed_completed", Pulls: []forge.Pull{{Number: 8, URL: "https://github.com/acme/app/pull/8", State: "merged"}}}
	cases := []struct {
		name  string
		start taskv1.State
		first forge.Issue // the baseline read
		then  forge.Issue // the read that follows
		want  taskv1.State
		check func(*testing.T, *taskv1.Task)
	}{
		{"1 open pull request moves ready to review", taskv1.State_STATE_READY, open, withPR("open"), taskv1.State_STATE_REVIEW,
			func(t *testing.T, k *taskv1.Task) {
				if k.GetPr() != "https://github.com/acme/app/pull/8" {
					t.Errorf("pr = %q", k.GetPr())
				}
			}},
		{"1 holds at the baseline too", taskv1.State_STATE_DOING, withPR("open"), withPR("open"), taskv1.State_STATE_REVIEW, nil},
		{"2 a merged pull request closes it as done", taskv1.State_STATE_REVIEW, open, merged, taskv1.State_STATE_DONE,
			func(t *testing.T, k *taskv1.Task) {
				if k.GetPr() == "" || len(k.GetEvidence()) == 0 {
					t.Errorf("done without the merged pr as evidence: %v", k)
				}
			}},
		{"2b closed as completed, no pull request", taskv1.State_STATE_DOING, open, forge.Issue{State: "closed_completed"}, taskv1.State_STATE_DONE, nil},
		{"3 not planned drops it", taskv1.State_STATE_READY, open, forge.Issue{State: "closed_not_planned"}, taskv1.State_STATE_DROPPED, nil},
		{"4b a reopen leaves an open task", taskv1.State_STATE_READY, forge.Issue{State: "closed_completed"}, open, taskv1.State_STATE_READY, nil},
		{"link is a baseline: a closed issue changes nothing", taskv1.State_STATE_BACKLOG, merged, merged, taskv1.State_STATE_BACKLOG, nil},
		{"5 nothing happened", taskv1.State_STATE_DOING, open, open, taskv1.State_STATE_DOING, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := openStore(t)
			k := linked(t, st, c.start)
			f := &fakeForge{issue: c.first}
			y := syncer(st, f)
			pass(t, y, "")
			f.issue = c.then
			pass(t, y, "")
			got := get(t, st, k.GetId())
			if got.GetState() != c.want {
				t.Errorf("state = %v, want %v", got.GetState(), c.want)
			}
			if c.check != nil {
				c.check(t, got)
			}
			if f.closed+len(f.comments) != 0 {
				t.Errorf("the issue was written: %d closes, %v", f.closed, f.comments)
			}
		})
	}
}

// done needs evidence, so the rows that start from done set it first.
func TestIssueToTaskFromDone(t *testing.T) {
	t.Parallel()
	open := forge.Issue{State: "open"}
	pr := forge.Issue{State: "open", Pulls: []forge.Pull{{Number: 8, URL: "https://github.com/acme/app/pull/8", State: "open"}}}
	for name, c := range map[string]struct {
		first, then forge.Issue
		want        taskv1.State
	}{
		"1c an open pull request does not reopen done work": {open, pr, taskv1.State_STATE_DONE},
		"3b not planned leaves done work done":              {open, forge.Issue{State: "closed_not_planned"}, taskv1.State_STATE_DONE},
		"4 reopened reopens a done task":                    {forge.Issue{State: "closed_completed"}, open, taskv1.State_STATE_DOING},
	} {
		t.Run(name, func(t *testing.T) {
			st := openStore(t)
			k := linked(t, st, taskv1.State_STATE_BACKLOG)
			if _, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_DONE, func(r *taskv1.SetStateRequest) { r.Evidence = []string{"by hand"} }); err != nil {
				t.Fatal(err)
			}
			f := &fakeForge{issue: c.first}
			y := syncer(st, f)
			pass(t, y, "")
			f.issue = c.then
			pass(t, y, "")
			if got := get(t, st, k.GetId()).GetState(); got != c.want {
				t.Errorf("state = %v, want %v", got, c.want)
			}
		})
	}
}

func TestSyncWritesAsForgeSyncAndNeverForces(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	k := linked(t, st, taskv1.State_STATE_READY)
	f := &fakeForge{issue: forge.Issue{State: "open"}}
	y := syncer(st, f)
	pass(t, y, "")
	f.issue = forge.Issue{State: "open", Pulls: []forge.Pull{{Number: 8, URL: "https://github.com/acme/app/pull/8", State: "open"}}}
	pass(t, y, "")
	h, err := st.ListHistory(t.Context(), &taskv1.ListHistoryRequest{TaskId: k.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	var last *taskv1.Op
	for _, o := range h.GetOps() {
		if o.GetKind() == taskv1.OpKind_OP_KIND_STATE && o.GetActor() == ActorForgeSync {
			last = o
		}
	}
	if last == nil {
		t.Fatalf("no state op by %s in %d ops", ActorForgeSync, len(h.GetOps()))
	}
	if last.GetActor() != ActorForgeSync || last.GetKind() != taskv1.OpKind_OP_KIND_STATE {
		t.Errorf("last op = %v actor %q", last.GetKind(), last.GetActor())
	}
	if strings.Contains(last.GetBody(), "force_reason") {
		t.Error("the sync forced a rule")
	}
	// The sync's own change is not mirrored back, and a second pass writes nothing.
	f.requests = 0
	if res := pass(t, y, ""); res.GetWritten() != 0 || f.closed+len(f.comments) != 0 {
		t.Errorf("second pass wrote %d, issue writes %d", res.GetWritten(), f.closed+len(f.comments))
	}
}

func TestSyncLeavesTaskWhenARuleRefuses(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	k := linked(t, st, taskv1.State_STATE_BACKLOG)
	add(t, st, k.GetId(), "open child")
	f := &fakeForge{issue: forge.Issue{State: "open"}}
	y := syncer(st, f)
	pass(t, y, "")
	f.issue = forge.Issue{State: "closed_completed"}
	res, err := y.Pass(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.GetErrors()) != 1 || !strings.Contains(res.GetErrors()[0], "open_children") {
		t.Fatalf("errors = %v, want the open_children refusal", res.GetErrors())
	}
	if got := get(t, st, k.GetId()); got.GetState() != taskv1.State_STATE_BACKLOG {
		t.Errorf("state = %v, want unchanged", got.GetState())
	} else if !strings.Contains(got.GetIssue().GetObserved().GetLastError(), "open_children") {
		t.Errorf("last_error = %q", got.GetIssue().GetObserved().GetLastError())
	}
}

// TestMirror is rows 6 to 8: a dropped task closes the issue as not planned with its
// reason; done with evidence comments and leaves it open; the echo is not mirrored.
func TestMirror(t *testing.T) {
	t.Parallel()
	t.Run("6 dropped closes as not planned", func(t *testing.T) {
		st := openStore(t)
		k := linked(t, st, taskv1.State_STATE_BACKLOG)
		f := &fakeForge{issue: forge.Issue{State: "open"}}
		y := syncer(st, f)
		pass(t, y, "")
		if _, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_DROPPED, func(r *taskv1.SetStateRequest) { r.Reason = "no longer needed" }); err != nil {
			t.Fatal(err)
		}
		pass(t, y, "")
		if f.closed != 1 || len(f.comments) != 1 || !strings.HasPrefix(f.comments[0], "Dropped in the task tree: this is not planned any more.\n") {
			t.Fatalf("closes %d comments %v", f.closed, f.comments)
		}
		pass(t, y, "") // a retry or a second node: the issue is closed now and the op is mirrored
		if f.closed != 1 || len(f.comments) != 1 {
			t.Errorf("mirrored twice: closes %d comments %d", f.closed, len(f.comments))
		}
		if got := get(t, st, k.GetId()).GetState(); got != taskv1.State_STATE_DROPPED {
			t.Errorf("state = %v: the echo of the close moved the task", got)
		}
	})
	const pull = "https://github.com/acme/app/pull/12"
	for name, c := range map[string]struct {
		pr     string
		listed string // the state the issue's own timeline gives for the pull request
		pulls  map[int]string
		closes bool
	}{
		"7 done with a merged pull request closes as completed": {pr: pull, pulls: map[int]string{12: "merged"}, closes: true},
		"7 the issue names the merged pull request":             {pr: pull, listed: "merged", closes: true},
		"7b done with an open pull request says nothing":        {pr: pull, listed: "open", pulls: map[int]string{12: "open"}},
		"7b a closed one":                {pr: pull, pulls: map[int]string{12: "closed"}},
		"7b one the forge does not know": {pr: pull},
	} {
		t.Run(name, func(t *testing.T) {
			st := openStore(t)
			k := linked(t, st, taskv1.State_STATE_BACKLOG)
			f := &fakeForge{issue: forge.Issue{State: "open"}, pulls: c.pulls}
			y := syncer(st, f)
			pass(t, y, "")
			if c.listed == "merged" { // the merge is there by the time the person sets the state
				f.issue.Pulls = []forge.Pull{{Number: 12, URL: pull, State: c.listed}}
			}
			if _, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_DONE, func(r *taskv1.SetStateRequest) {
				r.Evidence, r.Pr = []string{"planted-evidence"}, c.pr
			}); err != nil {
				t.Fatal(err)
			}
			pass(t, y, "")
			pass(t, y, "")
			if !c.closes {
				if f.closed+len(f.comments) != 0 {
					t.Fatalf("closes %d comments %v", f.closed, f.comments)
				}
				return
			}
			want := "Done with #12.\n\n<!-- ahto-task:" + k.GetId() + " op:"
			if f.closed != 1 || f.issue.State != "closed_completed" || len(f.comments) != 1 || !strings.HasPrefix(f.comments[0], want) {
				t.Fatalf("closes %d as %s, comments %v", f.closed, f.issue.State, f.comments)
			}
			if got := get(t, st, k.GetId()).GetState(); got != taskv1.State_STATE_DONE {
				t.Errorf("state = %v: the echo of the close moved the task", got)
			}
		})
	}
	for name, c := range map[string]struct{ failClose, failComment, comments int }{
		"a close that fails twice leaves one comment":            {failClose: 2, comments: 1},
		"a comment that fails leaves the issue closed and quiet": {failComment: 1},
	} {
		for _, state := range []taskv1.State{taskv1.State_STATE_DONE, taskv1.State_STATE_DROPPED} {
			t.Run(name+", "+state.String(), func(t *testing.T) {
				st := openStore(t)
				k := linked(t, st, taskv1.State_STATE_BACKLOG)
				f := &fakeForge{issue: forge.Issue{State: "open"}, pulls: map[int]string{12: "merged"}}
				y := syncer(st, f)
				pass(t, y, "")
				if _, err := setState(st, t.Context(), k.GetId(), state, func(r *taskv1.SetStateRequest) { r.Reason, r.Pr = "r", pull }); err != nil {
					t.Fatal(err)
				}
				f.failClose, f.failComment = c.failClose, c.failComment
				for range 5 {
					_, _ = y.Pass(t.Context(), "")
				}
				if f.closed != 1 || len(f.comments) != c.comments {
					t.Errorf("closes %d comments %q, want 1 and %d", f.closed, f.comments, c.comments)
				}
				if got := get(t, st, k.GetId()).GetState(); got != state {
					t.Errorf("state = %v, want %v", got, state)
				}
			})
		}
	}
	for name, c := range map[string]struct {
		pr       string
		open     bool // the issue has an open pull request
		fail     int
		comments int
	}{
		"7b done with evidence alone is noted, the issue stays open": {comments: 1},
		"7b a pull request of another repository is noted, unnamed":  {pr: "https://github.com/acme/other/pull/12", comments: 1},
		"7b an open pull request on the issue: nothing is said":      {open: true},
		"7b a note that fails is sent once by a later pass":          {fail: 1, comments: 1},
	} {
		t.Run(name, func(t *testing.T) {
			st := openStore(t)
			k := linked(t, st, taskv1.State_STATE_BACKLOG)
			f := &fakeForge{issue: forge.Issue{State: "open"}, failComment: c.fail}
			y := syncer(st, f)
			pass(t, y, "")
			done := func(evidence string) {
				if _, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_DONE, func(r *taskv1.SetStateRequest) {
					r.Evidence, r.Pr = []string{evidence}, c.pr
				}); err != nil {
					t.Fatal(err)
				}
			}
			done("planted-evidence")
			if c.open { // it came after the person set the state
				f.issue.Pulls = []forge.Pull{{Number: 13, URL: "https://github.com/acme/app/pull/13", State: "open"}}
			}
			for range 3 {
				_, _ = y.Pass(t.Context(), "")
			}
			done("planted-more") // done said again
			for range 2 {
				_, _ = y.Pass(t.Context(), "")
			}
			if f.closed != 0 || f.issue.State != "open" || len(f.comments) != c.comments {
				t.Fatalf("closes %d, issue %s, comments %q, want an open issue and %d", f.closed, f.issue.State, f.comments, c.comments)
			}
			if c.comments == 1 && !strings.HasPrefix(f.comments[0], "The work on this is finished.\n\n<!-- ahto-task:"+k.GetId()+" op:") {
				t.Errorf("comment %q", f.comments[0])
			}
		})
	}
	const openURL = "https://github.com/acme/app/pull/14" // the forge knows it as open, the issue does not list it
	end := func(t *testing.T, st *Store, id string, to taskv1.State, pr string) {
		t.Helper()
		if _, err := setState(st, t.Context(), id, to, func(r *taskv1.SetStateRequest) { r.Reason, r.Evidence, r.Pr = "r", []string{"e"}, pr }); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		first, second     taskv1.State
		firstPR, secondPR string
		issue             string
		comments          []string // how each begins
	}{
		"both dropped":                    {first: taskv1.State_STATE_DROPPED, second: taskv1.State_STATE_DROPPED, issue: "closed_not_planned", comments: []string{"Dropped"}},
		"both done, one note":             {first: taskv1.State_STATE_DONE, second: taskv1.State_STATE_DONE, issue: "open", comments: []string{noteFinished}},
		"dropped, then done":              {first: taskv1.State_STATE_DROPPED, second: taskv1.State_STATE_DONE, issue: "open", comments: []string{noteFinished}},
		"done, then dropped":              {first: taskv1.State_STATE_DONE, second: taskv1.State_STATE_DROPPED, issue: "open", comments: []string{noteFinished}},
		"dropped, then merged":            {first: taskv1.State_STATE_DROPPED, second: taskv1.State_STATE_DONE, secondPR: pull, issue: "closed_completed", comments: []string{"Done with #12."}},
		"plain done, then merged":         {first: taskv1.State_STATE_DONE, second: taskv1.State_STATE_DONE, secondPR: pull, issue: "closed_completed", comments: []string{"Done with #12."}},
		"merged, then plain done":         {first: taskv1.State_STATE_DONE, firstPR: pull, second: taskv1.State_STATE_DONE, issue: "closed_completed", comments: []string{"Done with #12."}},
		"plain done, then an open pull":   {first: taskv1.State_STATE_DONE, second: taskv1.State_STATE_DONE, secondPR: openURL, issue: "open"},
		"an open pull, then plain done":   {first: taskv1.State_STATE_DONE, firstPR: openURL, second: taskv1.State_STATE_DONE, issue: "open"},
		"an open pull, then dropped":      {first: taskv1.State_STATE_DONE, firstPR: openURL, second: taskv1.State_STATE_DROPPED, issue: "open"},
		"merged, then dropped: the merge": {first: taskv1.State_STATE_DONE, firstPR: pull, second: taskv1.State_STATE_DROPPED, issue: "closed_completed", comments: []string{"Done with #12."}},
	} {
		t.Run("two tasks on one issue, "+name, func(t *testing.T) {
			st := openStore(t)
			a, b := linked(t, st, taskv1.State_STATE_BACKLOG), linked(t, st, taskv1.State_STATE_DOING)
			f := &fakeForge{issue: forge.Issue{State: "open"}, pulls: map[int]string{12: "merged", 14: "open"}}
			y := syncer(st, f)
			pass(t, y, "")
			end(t, st, a.GetId(), c.first, c.firstPR)
			pass(t, y, "")
			pass(t, y, "")
			if got := get(t, st, b.GetId()).GetState(); got != taskv1.State_STATE_DOING || f.issue.State != "open" || len(f.comments) != 0 {
				t.Fatalf("the other task is %v, the issue %s, comments %q: want doing, open and none", got, f.issue.State, f.comments)
			}
			end(t, st, b.GetId(), c.second, c.secondPR)
			pass(t, y, "")
			pass(t, y, "")
			if f.issue.State != c.issue || !slices.EqualFunc(f.comments, c.comments, strings.HasPrefix) {
				t.Errorf("issue %s, comments %q, want %s and %q", f.issue.State, f.comments, c.issue, c.comments)
			}
			if x, z := get(t, st, a.GetId()).GetState(), get(t, st, b.GetId()).GetState(); x != c.first || z != c.second {
				t.Errorf("states %v and %v, want %v and %v", x, z, c.first, c.second)
			}
		})
	}
	t.Run("a stop while the note is sent, and a second gateway: one note", func(t *testing.T) {
		st, other := openStore(t), openStore(t)
		k := linked(t, st, taskv1.State_STATE_BACKLOG)
		carry := func() {
			out, err := st.Export(t.Context(), &taskv1.ExportRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := other.Import(t.Context(), &taskv1.ImportRequest{Export: out.GetExport()}); err != nil {
				t.Fatal(err)
			}
		}
		carry()
		f := &fakeForge{issue: forge.Issue{State: "open"}}
		pass(t, syncer(st, f), "")
		pass(t, syncer(other, f), "")
		end(t, st, k.GetId(), taskv1.State_STATE_DONE, "")
		carry()
		ctx, stop := context.WithCancel(t.Context())
		_, _ = syncer(st, &stoppedForge{f, stop}).Pass(ctx, "")
		pass(t, syncer(st, f), "")
		pass(t, syncer(other, f), "")
		if len(f.comments) != 1 {
			t.Errorf("%d comments, want 1: %q", len(f.comments), f.comments)
		}
	})
	t.Run("no word of the task goes out", func(t *testing.T) {
		for _, state := range []taskv1.State{taskv1.State_STATE_DONE, taskv1.State_STATE_DROPPED} {
			st := openStore(t)
			k := add(t, st, "", "planted-title", func(r *taskv1.AddTaskRequest) {
				r.Body, r.Labels, r.Acceptance = "planted-body", []string{"planted-label"}, []string{"planted-acceptance"}
				r.Issue = &taskv1.IssueRef{Kind: "github_issue", Repo: testRepo, Number: 7}
			})
			f := &fakeForge{issue: forge.Issue{State: "open"}, pulls: map[int]string{12: "merged"}}
			y := syncer(st, f)
			pass(t, y, "")
			if _, err := setState(st, t.Context(), k.GetId(), state, func(r *taskv1.SetStateRequest) {
				r.Evidence, r.Reason, r.Pr = []string{"planted-evidence"}, "planted-reason", pull
			}); err != nil {
				t.Fatal(err)
			}
			pass(t, y, "")
			if len(f.comments) != 1 || strings.Contains(strings.Join(f.comments, " "), "planted") {
				t.Errorf("%v: comments %q", state, f.comments)
			}
		}
	})
	t.Run("8 other changes are not mirrored", func(t *testing.T) {
		st := openStore(t)
		k := linked(t, st, taskv1.State_STATE_BACKLOG)
		f := &fakeForge{issue: forge.Issue{State: "open"}}
		y := syncer(st, f)
		pass(t, y, "")
		if _, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_DOING); err != nil {
			t.Fatal(err)
		}
		pass(t, y, "")
		if f.closed+len(f.comments) != 0 {
			t.Errorf("wrote to the issue: %d %v", f.closed, f.comments)
		}
	})
	t.Run("a task dropped before the link is a baseline", func(t *testing.T) {
		st := openStore(t)
		k := linked(t, st, taskv1.State_STATE_BACKLOG)
		if _, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_DROPPED, func(r *taskv1.SetStateRequest) { r.Reason = "old" }); err != nil {
			t.Fatal(err)
		}
		f := &fakeForge{issue: forge.Issue{State: "open"}}
		pass(t, syncer(st, f), "")
		if f.closed != 0 {
			t.Error("the first read mirrored an old state")
		}
	})
}

// TestSyncOffMakesNoRequest: with no repos nothing runs, and a repository outside the
// globs is refused before any request is built.
func TestSyncOffMakesNoRequest(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	linked(t, st, taskv1.State_STATE_BACKLOG)
	f := &fakeForge{issue: forge.Issue{State: "open"}}
	if _, err := NewIssueSync(st, f, IssueSettings{}).Pass(t.Context(), ""); err == nil {
		t.Error("a pass ran with no repos")
	}
	res, err := NewIssueSync(st, f, IssueSettings{Repos: []string{"github.com/other/*"}}).Pass(t.Context(), "")
	if err != nil || res.GetSkipped() != 1 || f.requests != 0 {
		t.Errorf("res %v err %v requests %d: want one skipped and zero requests", res, err, f.requests)
	}
}

func TestSyncErrorIsRecordedAndRateLimitStopsThePass(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	a := linked(t, st, taskv1.State_STATE_BACKLOG)
	linked(t, st, taskv1.State_STATE_BACKLOG)
	f := &fakeForge{err: forge.ErrRateLimited}
	res, err := syncer(st, f).Pass(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if f.requests != 1 || len(res.GetErrors()) != 1 {
		t.Errorf("requests %d errors %v: a rate limit should end the pass", f.requests, res.GetErrors())
	}
	if e := get(t, st, a.GetId()).GetIssue().GetObserved().GetLastError(); !strings.Contains(e, "rate limited") {
		t.Errorf("last_error = %q", e)
	}
}

func repoTask(t testing.TB, st *Store, repo string) *taskv1.Task {
	return add(t, st, "", "write the docs", func(r *taskv1.AddTaskRequest) {
		r.RepositoryId, r.Body = repo, "Explain the setting."
		r.Acceptance, r.Labels = []string{"the page exists", "it is linked"}, []string{"docs"}
	})
}

// TestCreateOnRequest: create files one issue with the marker and a checklist, links it,
// and a retry, a restart (a new sync over the same store) and a second ask file nothing
// more.
func TestCreateOnRequest(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	k := repoTask(t, st, testRepo)
	f := &fakeForge{}
	y := syncer(st, f)
	r, created, err := y.Create(t.Context(), k.GetId())
	if err != nil || !created {
		t.Fatalf("create: %v created=%v", err, created)
	}
	if r.Issue != testRepo+"#101" {
		t.Errorf("link = %q", r.Issue)
	}
	in := f.filed[0]
	for _, want := range []string{"Explain the setting.", "- [ ] the page exists", "- [ ] it is linked", "<!-- ahto-task:" + k.GetId() + " -->"} {
		if !strings.Contains(in.Body, want) {
			t.Errorf("issue body lacks %q:\n%s", want, in.Body)
		}
	}
	if in.Title != "write the docs" || len(in.Labels) != 1 || in.Labels[0] != "docs" {
		t.Errorf("issue = %+v", in)
	}
	// The link is lost (a crash after the create call): the retry finds the issue by its
	// marker and links it.
	if _, err := st.UpdateTask(t.Context(), &taskv1.UpdateTaskRequest{Id: k.GetId(), Task: &taskv1.Task{},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"issue"}}}); err != nil {
		t.Fatal(err)
	}
	r, created, err = syncer(st, f).Create(t.Context(), k.GetId())
	if err != nil || created || r.Issue != testRepo+"#101" || len(f.filed) != 1 {
		t.Fatalf("retry: %v created=%v link=%q filed=%d, want the found issue and one filed", err, created, r.Issue, len(f.filed))
	}
	if _, _, err := y.Create(t.Context(), k.GetId()); err == nil {
		t.Error("a linked task was filed again")
	}
}

// TestCreateIsRefusedBeforeAnyRequest: off, no repository, not GitHub, not allowed.
func TestCreateIsRefusedBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	f := &fakeForge{}
	k := repoTask(t, st, testRepo)
	bare := add(t, st, "", "no repo")
	other := repoTask(t, st, "github.com/other/app")
	gitlab := repoTask(t, st, "gitlab.com/acme/app")
	for name, c := range map[string]struct {
		y    *IssueSync
		id   string
		want string
	}{
		"off":         {NewIssueSync(st, f, IssueSettings{}), k.GetId(), "tasks.issues.repos"},
		"no repo":     {syncer(st, f), bare.GetId(), "repository_id"},
		"not allowed": {syncer(st, f), other.GetId(), "not allowed"},
		"not GitHub":  {syncer(st, f), gitlab.GetId(), "not a GitHub"},
	} {
		if _, _, err := c.y.Create(t.Context(), c.id); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if f.requests != 0 {
		t.Errorf("%d requests for refused creates, want 0", f.requests)
	}
}

// TestCreateWaitsForAnEarlierTry: a note written a moment ago and no issue found yet means
// the earlier try may still be filing; nothing is filed.
func TestCreateWaitsForAnEarlierTry(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	k := repoTask(t, st, testRepo)
	if _, err := st.db.ExecContext(t.Context(), `INSERT INTO task_issue_intent VALUES (?, ?, ?)`, k.GetId(), testRepo, time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &fakeForge{}
	if _, _, err := syncer(st, f).Create(t.Context(), k.GetId()); err == nil || len(f.filed) != 0 {
		t.Errorf("err %v filed %d: want a refusal and no issue", err, len(f.filed))
	}
}

// TestAddTaskFilesOnlyWhenAsked: the server files an issue for issue_create and for nothing
// else; a refusal still makes the task and says why in issue_error.
func TestAddTaskFilesOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	f := &fakeForge{}
	srv := NewServer(st, nil).WithIssues(syncer(st, f))
	req := func(create bool, repo string) *taskv1.AddTaskRequest {
		return &taskv1.AddTaskRequest{Title: "t", RepositoryId: repo, IssueCreate: create}
	}
	// Not asked: a repository, a label, an allowed glob: no issue, no request.
	if _, err := srv.AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "t", RepositoryId: testRepo, Labels: []string{"issue"}}); err != nil || f.requests != 0 {
		t.Fatalf("err %v, %d requests without being asked", err, f.requests)
	}
	out, err := srv.AddTask(t.Context(), req(true, testRepo))
	if err != nil || out.GetIssueError() != "" || out.GetTask().GetIssue().GetNumber() != 101 {
		t.Fatalf("asked: err %v issue_error %q task %v", err, out.GetIssueError(), out.GetTask().GetIssue())
	}
	out, err = srv.AddTask(t.Context(), req(true, "github.com/other/app"))
	if err != nil || out.GetTask().GetId() == "" || !strings.Contains(out.GetIssueError(), "not allowed") {
		t.Fatalf("refused: err %v issue_error %q", err, out.GetIssueError())
	}
	if _, err := srv.AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "t", IssueCreate: true, Issue: &taskv1.IssueRef{Repo: testRepo, Number: 1}}); err == nil {
		t.Error("issue and issue_create together were accepted")
	}
	if _, err := NewServer(st, nil).CreateTaskIssue(t.Context(), &taskv1.CreateTaskIssueRequest{Id: out.GetTask().GetId()}); err == nil {
		t.Error("a server with no sync filed an issue")
	}
}

// TestSyncNeverTouchesAnIssueOfAnotherRepository: a task of one repository linked to an issue
// of another is skipped before any request, so the node's credentials never read, comment on
// or close that issue; the same task linked inside its repository syncs.
func TestSyncNeverTouchesAnIssueOfAnotherRepository(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	k := add(t, st, "", "ship it", func(r *taskv1.AddTaskRequest) {
		r.RepositoryId = "github.com/acme/api" // the issue is in github.com/acme/app
		r.Issue = &taskv1.IssueRef{Kind: "github_issue", Repo: testRepo, Number: 7}
	})
	if _, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_DONE, func(r *taskv1.SetStateRequest) { r.Pr = "https://github.com/acme/api/pull/1" }); err != nil {
		t.Fatal(err)
	}
	f := &fakeForge{issue: forge.Issue{State: "open"}}
	res, err := syncer(st, f).Pass(t.Context(), "")
	if err != nil || res.GetSkipped() != 1 || f.requests != 0 || f.closed != 0 || len(f.comments) != 0 {
		t.Fatalf("res %v err %v requests %d closed %d comments %v: want skipped, no request", res, err, f.requests, f.closed, f.comments)
	}
	ok := add(t, st, "", "same repo", func(r *taskv1.AddTaskRequest) {
		r.RepositoryId = testRepo
		r.Issue = &taskv1.IssueRef{Kind: "github_issue", Repo: testRepo, Number: 8}
	})
	if res, err := syncer(st, f).Pass(t.Context(), ok.GetId()); err != nil || res.GetSkipped() != 0 || f.requests == 0 {
		t.Errorf("an issue in the task's own repository: res %v err %v requests %d", res, err, f.requests)
	}
}
