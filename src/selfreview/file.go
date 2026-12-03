package selfreview

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// Labels the engine puts on what it files. Task is on every filed task; Epic is on the one
// parent they hang from. A task's Key is also one of its labels, so a re-run finds the task
// of a finding with the existing ListTasks label filter: no parallel store (PRD 0010).
const (
	LabelTask = "selfreview"
	LabelEpic = "selfreview-epic"
	epicTitle = "self-review"
	maxPage   = 1000
	maxEvid   = 6   // evidence rows kept on a task
	maxCell   = 400 // longest evidence line kept
)

// Tasks is the task service the filer calls (a gateway client or an in-process one).
type Tasks = taskv1.TaskServiceClient

// Filed is what one filing run did.
type Filed struct {
	Epic    string   // id of the self-review parent task
	Created []string // task ids added
	Updated []string // task ids whose title, body or evidence changed
	Closed  []string // task ids retired because their signal cleared
	Kept    int      // open tasks already current
	Held    int      // open tasks not in the run whose signal was incomplete, so left open
}

// open states a self-review task can be in before it is closed.
var openStates = []taskv1.State{
	taskv1.State_STATE_BACKLOG, taskv1.State_STATE_READY, taskv1.State_STATE_DOING, taskv1.State_STATE_REVIEW,
}

// File files the top N of ranked into the task tree (PRD 0004), then reconciles. ranked is
// the whole ranked list (Sense with Top 0): the first top items are upserted by their Key,
// and every open self-review task whose key is not anywhere in ranked has had its signal
// clear, so it is marked done with that as its evidence. Items below the top N stay as they
// are: a task is retired only when the signal is gone, not when it merely ranks lower.
// A task is closed only when its signal's pass is in complete (Result.Complete): a pass that
// failed or hit a cap cannot prove a finding gone, so those tasks stay open and are counted
// as Held. Two findings with one key are a bug in the caller and fail loudly before anything
// is written. repo is the repository id the tasks are about; now dates the close evidence.
func File(ctx context.Context, tc Tasks, repo string, ranked []Ranked, complete map[Signal]bool, top int, now time.Time) (Filed, error) {
	var out Filed
	seen := map[string]bool{}
	for _, r := range ranked {
		if seen[r.Key()] {
			return out, fmt.Errorf("selfreview: duplicate key %s: two findings would share one task", r.Key())
		}
		seen[r.Key()] = true
	}
	epic, err := ensureEpic(ctx, tc)
	if err != nil {
		return out, err
	}
	out.Epic = epic
	existing, err := openTasks(ctx, tc, epic, repo)
	if err != nil {
		return out, err
	}
	byKey := map[string]*taskv1.Task{}
	for _, t := range existing {
		if k := keyOf(t); k != "" {
			byKey[k] = t
		}
	}
	n := len(ranked)
	if top > 0 && top < n {
		n = top
	}
	for _, r := range ranked[:n] {
		want := taskOf(r, repo)
		cur := byKey[r.Key()]
		if cur == nil {
			resp, err := tc.AddTask(ctx, &taskv1.AddTaskRequest{
				ParentId: epic, Title: want.Title, Body: want.Body, State: taskv1.State_STATE_READY,
				Labels: want.Labels, RepositoryId: repo, Acceptance: want.Acceptance,
			})
			if err != nil {
				return out, fmt.Errorf("file %s: %w", r.Key(), err)
			}
			// Evidence is not an add field; it attaches with the first update.
			if _, err := tc.UpdateTask(ctx, &taskv1.UpdateTaskRequest{
				Id: resp.GetTask().GetId(), ExpectedVersion: resp.GetTask().GetVersion(),
				Task:       &taskv1.Task{Evidence: want.Evidence},
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"evidence"}},
			}); err != nil {
				return out, fmt.Errorf("evidence %s: %w", r.Key(), err)
			}
			out.Created = append(out.Created, resp.GetTask().GetId())
			continue
		}
		if cur.GetTitle() == want.Title && cur.GetBody() == want.Body && slices.Equal(cur.GetEvidence(), want.Evidence) {
			out.Kept++
			continue
		}
		if _, err := tc.UpdateTask(ctx, &taskv1.UpdateTaskRequest{
			Id: cur.GetId(), ExpectedVersion: cur.GetVersion(), Task: want,
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"title", "body", "evidence"}},
		}); err != nil {
			return out, fmt.Errorf("update %s: %w", r.Key(), err)
		}
		out.Updated = append(out.Updated, cur.GetId())
	}
	for key, t := range byKey {
		if seen[key] {
			continue
		}
		if !complete[signalOf(t)] {
			out.Held++
			continue
		}
		_, err := tc.SetState(ctx, &taskv1.SetStateRequest{
			Id: t.GetId(), ExpectedVersion: t.GetVersion(), State: taskv1.State_STATE_DONE,
			Reason:   "signal cleared",
			Evidence: []string{fmt.Sprintf("signal cleared on %s: %s no longer appears in the self-review run", now.UTC().Format(time.DateOnly), key)},
		})
		if err != nil {
			return out, fmt.Errorf("close %s: %w", key, err)
		}
		out.Closed = append(out.Closed, t.GetId())
	}
	slices.Sort(out.Closed)
	return out, nil
}

// signalOf is the signal a task carries as its "signal:<name>" label ("" when it has none).
func signalOf(t *taskv1.Task) Signal {
	for _, l := range t.GetLabels() {
		if s, ok := strings.CutPrefix(l, "signal:"); ok {
			return Signal(s)
		}
	}
	return ""
}

// keyOf is the finding key a task carries as a label ("" when it has none).
func keyOf(t *taskv1.Task) string {
	for _, l := range t.GetLabels() {
		if strings.HasPrefix(l, "selfreview:") {
			return l
		}
	}
	return ""
}

// taskOf is the task a ranked finding becomes: the same finding always yields the same
// title and body, so an unchanged problem is left alone.
func taskOf(r Ranked, repo string) *taskv1.Task {
	where := r.File
	if r.Line > 0 {
		where = fmt.Sprintf("%s:%d", r.File, r.Line)
	}
	title := fmt.Sprintf("%s: %s", r.Signal, where)
	if r.Symbol != "" {
		title = fmt.Sprintf("%s: %s (%s)", r.Signal, r.Symbol, where)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", r.Detail)
	// The score is left out on purpose: it moves with every other finding (min-max
	// normalization), so putting it here would update a stable finding on every run.
	fmt.Fprintf(&b, "- signal: %s\n- where: %s\n", r.Signal, where)
	if len(r.Related) > 0 {
		names := make([]string, len(r.Related))
		for i, s := range r.Related {
			names[i] = string(s)
		}
		fmt.Fprintf(&b, "- also flagged by: %s\n", strings.Join(names, ", "))
	}
	fmt.Fprintf(&b, "- call: `%s`\n- key: `%s`\n", r.Call, r.Key())
	ev := []string{"call: " + r.Call}
	for i, row := range r.Evidence {
		if i >= maxEvid {
			break
		}
		js, _ := json.Marshal(row)
		ev = append(ev, clip(string(js), maxCell))
	}
	return &taskv1.Task{
		Title: title, Body: b.String(), Evidence: ev, RepositoryId: repo,
		Labels:     []string{LabelTask, r.Key(), "signal:" + string(r.Signal)},
		Acceptance: []string{"a self-review re-run no longer reports " + r.Key()},
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}

// ensureEpic returns the id of the self-review project, adding it once.
func ensureEpic(ctx context.Context, tc Tasks) (string, error) {
	got, err := tc.ListTasks(ctx, &taskv1.ListTasksRequest{Roots: true, Label: LabelEpic, PageSize: 10})
	if err != nil {
		return "", fmt.Errorf("find the self-review project: %w", err)
	}
	if ts := got.GetTasks(); len(ts) > 0 {
		return ts[0].GetId(), nil
	}
	resp, err := tc.AddTask(ctx, &taskv1.AddTaskRequest{
		Title:  epicTitle,
		Body:   "Ranked, evidenced backlog of where ahto should improve next, filed by `ahto self-review` (PRD 0010). Tasks under it are updated in place on every run and closed when their signal clears.",
		Labels: []string{LabelEpic},
	})
	if err != nil {
		return "", fmt.Errorf("add the self-review project: %w", err)
	}
	return resp.GetTask().GetId(), nil
}

// openTasks is every open self-review task of repo under the epic, all pages. The epic is
// shared by every repository, so the list is scoped to repo and a task of another repo is
// skipped even if the service returned it: one repo's run never closes or updates another's.
func openTasks(ctx context.Context, tc Tasks, epic, repo string) ([]*taskv1.Task, error) {
	var all []*taskv1.Task
	tok := ""
	for {
		got, err := tc.ListTasks(ctx, &taskv1.ListTasksRequest{
			ParentId: epic, Label: LabelTask, States: openStates, RepositoryId: repo, PageSize: maxPage, PageToken: tok,
		})
		if err != nil {
			return nil, fmt.Errorf("list the open self-review tasks: %w", err)
		}
		for _, t := range got.GetTasks() {
			if t.GetRepositoryId() == repo {
				all = append(all, t)
			}
		}
		if tok = got.GetNextPageToken(); tok == "" {
			return all, nil
		}
	}
}
