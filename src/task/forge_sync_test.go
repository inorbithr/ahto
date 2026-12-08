package task

import (
	"context"
	"strings"
	"testing"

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
	f.comments = append(f.comments, text)
	return nil
}

func (f *fakeForge) CloseIssueNotPlanned(context.Context, string, int64) error {
	f.requests++
	f.closed++
	f.issue.State = "closed_not_planned"
	return nil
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
		if f.closed != 1 || len(f.comments) != 1 || !strings.Contains(f.comments[0], "no longer needed") {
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
	t.Run("7 done comments and does not close", func(t *testing.T) {
		st := openStore(t)
		k := linked(t, st, taskv1.State_STATE_BACKLOG)
		f := &fakeForge{issue: forge.Issue{State: "open"}}
		y := syncer(st, f)
		pass(t, y, "")
		if _, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_DONE, func(r *taskv1.SetStateRequest) { r.Evidence = []string{"ran the tests"} }); err != nil {
			t.Fatal(err)
		}
		pass(t, y, "")
		pass(t, y, "")
		if f.closed != 0 || len(f.comments) != 1 || !strings.Contains(f.comments[0], "ran the tests") || !strings.Contains(f.comments[0], "ahto-task:"+k.GetId()) {
			t.Fatalf("closes %d comments %v", f.closed, f.comments)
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
