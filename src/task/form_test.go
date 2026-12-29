package task

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/internal/ulid"
)

// formFile is one task of the test data: testdata/form holds the tasks the rules were
// tried on, with the rules each of them breaks. Some of those rules need a folder or
// proof and are not rules of the text.
type formFile struct {
	Name  string   `json:"name"`
	Want  []string `json:"want"`
	Input struct {
		Title      string   `json:"title"`
		Body       string   `json:"body"`
		Acceptance []string `json:"acceptance"`
	} `json:"input"`
}

var textRules = []string{"title", "must", "must_empty", "acceptance", "must_unproven", "acceptance_copies", "acceptance_vague", "points_outside"}

func formFiles(t testing.TB, prefix string) []formFile {
	t.Helper()
	names, err := filepath.Glob(filepath.Join("testdata", "form", prefix+"*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no %s files: %v", prefix, err)
	}
	out := make([]formFile, len(names))
	for i, n := range names {
		raw, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &out[i]); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
	}
	return out
}

func text(title, body string, acceptance []string) func(*taskv1.AddTaskRequest) {
	return func(r *taskv1.AddTaskRequest) { r.Title, r.Body, r.Acceptance = title, body, acceptance }
}

var (
	completeBody = "**Must**\nM1 No row of a file is lost.\n**Today** `docs/import.md:3` promises it."
	completeAcc  = []string{"M1: a file with 3 rows and 2 empty lines gives 3 rows"}
)

func complete(r *taskv1.AddTaskRequest) { r.Body, r.Acceptance = completeBody, completeAcc }

func edit(st *Store, id string, k *taskv1.Task, paths ...string) (*taskv1.UpdateTaskResponse, error) {
	return st.UpdateTask(context.Background(), &taskv1.UpdateTaskRequest{Id: id, Task: k, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}})
}

// formProject is a root with the setting on mode, holding one child so that it is a group.
func formProject(t testing.TB, st *Store, mode string) *taskv1.Task {
	t.Helper()
	p := add(t, st, "", "project")
	setForm(t, st, p.GetId(), mode)
	return p
}

func setForm(t testing.TB, st *Store, id, mode string) {
	t.Helper()
	if _, err := edit(st, id, &taskv1.Task{Form: mode}, "form"); err != nil {
		t.Fatal(err)
	}
}

// pointsOf are the points of a task_is_complete refusal.
func pointsOf(t testing.TB, err error) []*taskv1.FormPoint {
	t.Helper()
	if g := guardOf(err); g != ruleTaskComplete {
		t.Fatalf("guard = %q, err = %v; want %s", g, err, ruleTaskComplete)
	}
	for _, d := range status.Convert(err).Details() {
		if r, ok := d.(*taskv1.Refusal); ok {
			if r.GetForceable() {
				t.Error("task_is_complete must not be forceable")
			}
			return r.GetPoints()
		}
	}
	return nil
}

func TestFormRulesOfTheTestData(t *testing.T) {
	files := formFiles(t, "")
	if len(files) != 29 {
		t.Fatalf("%d files, want 29", len(files))
	}
	for _, f := range files {
		var want, got []string
		for _, r := range f.Want {
			if slices.Contains(textRules, r) {
				want = append(want, r)
			}
		}
		for _, p := range refusing(checkForm(f.Input.Title, f.Input.Body, f.Input.Acceptance)) {
			got = append(got, p.GetRule())
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: refused by %v, want %v", f.Name, got, want)
		}
	}
}

// M1: one refusal names every gap, each with its rule, field and line.
func TestFormRefusalNamesEveryGap(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	p := formProject(t, st, formRefuse)
	k := add(t, st, p.GetId(), "thin", text("thin", "**Must**\nM1 TBD\nM2 The total is right.\n**Do** Keep the columns as discussed.", []string{"M1: it works"}))
	_, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_READY, func(r *taskv1.SetStateRequest) { r.ForceReason = "now" })
	got := map[string]bool{}
	for _, pt := range pointsOf(t, err) {
		got[pt.GetRule()] = true
		if pt.GetField() == "" || pt.GetLine() == 0 || !strings.Contains(err.Error(), pt.GetMessage()) {
			t.Errorf("point %v lacks a place or is not in the message", pt)
		}
	}
	for _, rule := range []string{"must_empty", "must_unproven", "acceptance_vague", "points_outside"} {
		if !got[rule] {
			t.Errorf("no point of %s in %v", rule, err)
		}
	}
	if n := len(pointsOf(t, err)); n != 4 {
		t.Errorf("%d points, want 4: %v", n, err)
	}
	if get(t, st, k.GetId()).GetState() != taskv1.State_STATE_BACKLOG {
		t.Error("the refused write moved the task")
	}
}

// M2 and M5: every bad task is saved as backlog; no good one is refused; each refused one
// passes after an edit of its text alone.
func TestFormBacklogIsSavedAndAnEditMeetsTheRule(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	p := formProject(t, st, formRefuse)
	fixes := map[string]func(*taskv1.Task) []string{
		"bad-01-idea-only": func(k *taskv1.Task) []string {
			k.Body = "**Must**\nM1 The checkout page answers within 1 second.\n" + k.Body
			k.Acceptance = []string{"M1: 100 loads of `/checkout` all answer within 1 second"}
			return []string{"body", "acceptance"}
		},
		"bad-02-must-without-proof": func(k *taskv1.Task) []string {
			k.Acceptance = append(k.Acceptance, "M2: a price changed between 2 tries charges 12.00")
			return []string{"acceptance"}
		},
		"bad-03-points-at-the-chat": func(k *taskv1.Task) []string {
			k.Body = strings.ReplaceAll(k.Body, "as discussed", "of `docs/import.md`")
			k.Acceptance = []string{"M1: the file has 7 columns"}
			return []string{"body", "acceptance"}
		},
		"bad-05-rule-said-twice": func(k *taskv1.Task) []string {
			k.Acceptance = []string{"M1: a run over 3 orders with an open invoice removes 0 of them"}
			return []string{"acceptance"}
		},
		"bad-06-no-acceptance": func(k *taskv1.Task) []string {
			k.Acceptance = []string{"M1: a search for `resume` finds `résumé`"}
			return []string{"acceptance"}
		},
		"bad-07-form-not-filled": func(k *taskv1.Task) []string {
			k.Body = "**Must**\nM1 No refund is paid twice.\n**Today** `src/refund.go:1` pays on each try."
			k.Acceptance = []string{"M1: 2 tries of one refund pay it 1 time"}
			return []string{"body", "acceptance"}
		},
		"bad-08-empty-words": func(k *taskv1.Task) []string {
			k.Acceptance = []string{"M1: a cart of 3 items at 4.00 shows 12.00", "M2: at 360 px no line scrolls sideways"}
			return []string{"acceptance"}
		},
		"bad-11-no-must-heading": func(k *taskv1.Task) []string {
			k.Body = strings.Replace(k.Body, "\nM1 ", "\n**Must**\nM1 ", 1)
			return []string{"body"}
		},
	}
	refused := 0
	for _, f := range formFiles(t, "") {
		k := add(t, st, p.GetId(), f.Name, text(f.Input.Title, f.Input.Body, f.Input.Acceptance))
		_, err := setState(st, ctx, k.GetId(), taskv1.State_STATE_READY)
		if strings.HasPrefix(f.Name, "good-") && err != nil {
			t.Errorf("%s is refused: %v", f.Name, err)
		}
		if err == nil {
			continue
		}
		pointsOf(t, err)
		refused++
		fix := fixes[f.Name]
		if fix == nil {
			t.Errorf("%s is refused and has no fix here: %v", f.Name, err)
			continue
		}
		now := get(t, st, k.GetId())
		paths := fix(now)
		if _, err := edit(st, k.GetId(), now, paths...); err != nil {
			t.Fatalf("%s: edit: %v", f.Name, err)
		}
		if _, err := setState(st, ctx, k.GetId(), taskv1.State_STATE_READY); err != nil {
			t.Errorf("%s is still refused after the edit: %v", f.Name, err)
		}
	}
	if refused != len(fixes) {
		t.Errorf("%d refused, want %d", refused, len(fixes))
	}
}

func TestFormIsCheckedBeforeWorkStarts(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	p := formProject(t, st, formRefuse)
	for _, s := range []taskv1.State{taskv1.State_STATE_READY, taskv1.State_STATE_DOING, taskv1.State_STATE_REVIEW} {
		_, err := st.AddTask(ctx, &taskv1.AddTaskRequest{ParentId: p.GetId(), Title: "thin", State: s})
		pointsOf(t, err)
		add(t, st, p.GetId(), "full", complete, func(r *taskv1.AddTaskRequest) { r.State = s })
	}
	thin := add(t, st, p.GetId(), "thin")
	_, err := setState(st, ctx, thin.GetId(), taskv1.State_STATE_DOING)
	pointsOf(t, err)
}

// M3: work already under way is never stopped.
func TestFormNeverStopsWorkUnderWay(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	p := formProject(t, st, "off")
	k := add(t, st, p.GetId(), "thin", func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_DOING })
	setForm(t, st, p.GetId(), formRefuse)
	if _, err := edit(st, k.GetId(), &taskv1.Task{Body: "a note"}, "body"); err != nil {
		t.Errorf("edit in doing: %v", err)
	}
	if _, err := setState(st, ctx, k.GetId(), taskv1.State_STATE_BACKLOG); err != nil {
		t.Errorf("to backlog: %v", err)
	}
}

// M3 at the end of the work: a thin task under way goes to review and done under every setting,
// and the same call may bring the missing text with its proofs.
func TestFormFinishesAThinTask(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"off", formTell, formRefuse} {
		for _, next := range []taskv1.State{taskv1.State_STATE_REVIEW, taskv1.State_STATE_DONE} {
			st := openStore(t)
			ctx := t.Context()
			p := formProject(t, st, "off")
			thin := func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_DOING }
			k, old := add(t, st, p.GetId(), "thin", thin), add(t, st, p.GetId(), "old", thin)
			setForm(t, st, p.GetId(), mode)
			proof := func(r *taskv1.SetStateRequest) { r.Evidence = []string{"A1: go test, exit 0"} }
			if got, err := setState(st, ctx, k.GetId(), next, proof); err != nil || got.GetState() != next {
				t.Errorf("%s, %v: %v %v", mode, next, got.GetState(), err)
			}
			got, err := setState(st, ctx, old.GetId(), next, proof, func(r *taskv1.SetStateRequest) { r.Body, r.Acceptance = completeBody, completeAcc })
			if err != nil || got.GetState() != next || got.GetBody() != completeBody || !slices.Equal(got.GetAcceptance(), completeAcc) || len(got.GetEvidence()) != 1 {
				t.Errorf("%s, %v in one call: %v %v", mode, next, got, err)
			}
		}
	}
}

// A task that stays ready or doing does not lose its text through SetState either, and with
// the setting off the text of a call is written like any edit.
func TestFormGuardOnTheTextOfSetState(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	p := formProject(t, st, formRefuse)
	k := add(t, st, p.GetId(), "full", complete)
	if _, err := setState(st, ctx, k.GetId(), taskv1.State_STATE_READY); err != nil {
		t.Fatal(err)
	}
	thin := func(r *taskv1.SetStateRequest) { r.Body = "a note" }
	_, err := setState(st, ctx, k.GetId(), taskv1.State_STATE_READY, thin)
	pointsOf(t, err)
	_, err = setState(st, ctx, k.GetId(), taskv1.State_STATE_DOING, thin)
	pointsOf(t, err)
	setForm(t, st, p.GetId(), "off")
	got, err := setState(st, ctx, k.GetId(), taskv1.State_STATE_DOING, thin)
	if err != nil || got.GetBody() != "a note" || !slices.Equal(got.GetAcceptance(), completeAcc) {
		t.Errorf("off: %v %v", got, err)
	}
}

// M4: without the setting a thin task goes wherever it went before and no answer has points.
func TestFormOffChangesNothing(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	p := add(t, st, "", "project")
	for _, mode := range []string{"", "off"} {
		if mode != "" {
			setForm(t, st, p.GetId(), mode)
		}
		a, err := st.AddTask(ctx, &taskv1.AddTaskRequest{ParentId: p.GetId(), Title: "thin", State: taskv1.State_STATE_READY})
		if err != nil || len(a.GetPoints()) != 0 {
			t.Fatalf("add with %q: %v %v", mode, a.GetPoints(), err)
		}
		s, err := st.SetState(ctx, &taskv1.SetStateRequest{Id: a.GetTask().GetId(), State: taskv1.State_STATE_DOING})
		if err != nil || len(s.GetPoints()) != 0 {
			t.Fatalf("state with %q: %v %v", mode, s.GetPoints(), err)
		}
		u, err := edit(st, a.GetTask().GetId(), &taskv1.Task{}, "body")
		if err != nil || len(u.GetPoints()) != 0 {
			t.Fatalf("edit with %q: %v %v", mode, u.GetPoints(), err)
		}
	}
}

func TestFormGuardOnEdits(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	p := formProject(t, st, "off")
	old := add(t, st, p.GetId(), "thin", func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_READY })
	setForm(t, st, p.GetId(), formRefuse)
	if _, err := edit(st, old.GetId(), &taskv1.Task{Body: "still thin"}, "body"); err != nil {
		t.Errorf("a task that was thin before: %v", err)
	}
	full := add(t, st, p.GetId(), "full", complete, func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_READY })
	_, err := edit(st, full.GetId(), &taskv1.Task{Body: "**Today** `a.go:1`"}, "body")
	pointsOf(t, err)
	_, err = edit(st, full.GetId(), &taskv1.Task{}, "acceptance")
	pointsOf(t, err)
	if got := get(t, st, full.GetId()); got.GetBody() != completeBody || len(got.GetAcceptance()) != 1 {
		t.Errorf("the refused edit was written: %v", got)
	}
	// Fields that are not text, and a task back in backlog, are free.
	if _, err := edit(st, full.GetId(), &taskv1.Task{Assignee: "ann"}, "assignee"); err != nil {
		t.Error(err)
	}
	if _, err := setState(st, t.Context(), full.GetId(), taskv1.State_STATE_BACKLOG); err != nil {
		t.Fatal(err)
	}
	if _, err := edit(st, full.GetId(), &taskv1.Task{}, "body"); err != nil {
		t.Errorf("emptying a backlog task: %v", err)
	}
}

func TestFormTellWritesAndCarriesThePoints(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	p := formProject(t, st, formTell)
	a, err := st.AddTask(ctx, &taskv1.AddTaskRequest{ParentId: p.GetId(), Title: "thin", State: taskv1.State_STATE_READY})
	if err != nil || len(a.GetPoints()) == 0 {
		t.Fatalf("add: %v %v", a.GetPoints(), err)
	}
	s, err := st.SetState(ctx, &taskv1.SetStateRequest{Id: a.GetTask().GetId(), State: taskv1.State_STATE_DOING})
	if err != nil || s.GetTask().GetState() != taskv1.State_STATE_DOING {
		t.Fatalf("state: %v %v", s, err)
	}
	u, err := edit(st, a.GetTask().GetId(), &taskv1.Task{Body: "more"}, "body")
	if err != nil || len(u.GetPoints()) == 0 {
		t.Fatalf("edit: %v %v", u.GetPoints(), err)
	}
}

func TestFormGroupIsNotHeld(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	p := formProject(t, st, formRefuse)
	_, err := st.AddTask(ctx, &taskv1.AddTaskRequest{ParentId: p.GetId(), Title: "group", State: taskv1.State_STATE_READY})
	if pointsOf(t, err); !strings.Contains(err.Error(), "backlog first") {
		t.Errorf("the refusal does not say how to add a group: %v", err)
	}
	group := add(t, st, p.GetId(), "group")
	add(t, st, group.GetId(), "child")
	if _, err := setState(st, ctx, group.GetId(), taskv1.State_STATE_READY); err != nil {
		t.Errorf("a group is held: %v", err)
	}
}

func TestFormOfTheProjectTheTaskIsIn(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	free, strict := add(t, st, "", "free"), formProject(t, st, formRefuse)
	mid := add(t, st, free.GetId(), "mid")
	k := add(t, st, mid.GetId(), "thin", func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_READY })
	if _, err := st.MoveTask(ctx, &taskv1.MoveTaskRequest{Id: mid.GetId(), ParentId: strict.GetId()}); err != nil {
		t.Fatalf("a move is never refused: %v", err)
	}
	if _, err := setState(st, ctx, k.GetId(), taskv1.State_STATE_BACKLOG); err != nil {
		t.Fatal(err)
	}
	_, err := setState(st, ctx, k.GetId(), taskv1.State_STATE_READY)
	pointsOf(t, err)

	if _, err := edit(st, mid.GetId(), &taskv1.Task{Form: formRefuse}, "form"); err == nil {
		t.Error("the setting was taken by a task that is not a root")
	}
	if _, err := edit(st, strict.GetId(), &taskv1.Task{Form: "sometimes"}, "form"); err == nil {
		t.Error("an unknown value was taken")
	}
	if got := get(t, st, strict.GetId()).GetForm(); got != formRefuse {
		t.Errorf("form = %q", got)
	}
}

// Writes of another node are kept whatever they say, and a write that does not name form
// (every write of a node that does not know the field) leaves the setting.
func TestFormGuardNeverRefusesAMerge(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	p := formProject(t, st, formRefuse)
	full := add(t, st, p.GetId(), "full", complete, func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_READY })
	l := &fakeLog{peer: "older-peer", ms: time.Now().Add(time.Minute).UnixMilli()}
	empty, root, title := "", "renamed by an older node", "thin from a peer"
	l.op(t, p.GetId(), "set", &body{Title: &root})
	l.op(t, full.GetId(), "set", &body{Body: &empty})
	parent, id := p.GetId(), ulid.New(time.Now())
	l.op(t, id, "create", &body{ParentID: &parent, Rank: "zz", State: "ready", Title: &title})
	res, err := st.Import(t.Context(), &taskv1.ImportRequest{Export: &taskv1.TaskExport{Format: Format, PeerId: l.peer, Ops: l.ops}})
	if err != nil || res.GetAdded() != 3 {
		t.Fatalf("import: %v %v", res, err)
	}
	if got := get(t, st, id); got.GetState() != taskv1.State_STATE_READY {
		t.Errorf("state = %v", got.GetState())
	}
	if got := get(t, st, full.GetId()); got.GetBody() != "" {
		t.Errorf("body = %q", got.GetBody())
	}
	if got := get(t, st, p.GetId()); got.GetTitle() != root || got.GetForm() != formRefuse {
		t.Errorf("root = %q form %q", got.GetTitle(), got.GetForm())
	}

	// The setting arrives by sync too, on a node that had none.
	dst := openStore(t)
	ex, err := st.Export(t.Context(), &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Import(t.Context(), &taskv1.ImportRequest{Export: ex.GetExport()}); err != nil {
		t.Fatal(err)
	}
	if got := get(t, dst, p.GetId()).GetForm(); got != formRefuse {
		t.Fatalf("form on the other node = %q", got)
	}
	k := add(t, dst, p.GetId(), "thin")
	_, err = setState(dst, t.Context(), k.GetId(), taskv1.State_STATE_READY)
	pointsOf(t, err)
}

// The setting is kept over a reopen: the store knows from the file that a project has one.
func TestFormGuardAfterReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.duckdb")
	open := func() *Store {
		st, err := Open(t.Context(), Settings{Path: path}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := open()
	p := formProject(t, st, formRefuse)
	k := add(t, st, p.GetId(), "thin")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	defer func() { _ = st.Close() }()
	_, err := setState(st, t.Context(), k.GetId(), taskv1.State_STATE_READY)
	pointsOf(t, err)
}

// Issue sync writes what it wrote before: a thin linked task follows its issue with the
// setting on, from every state.
func TestFormGuardLeavesIssueSyncAlone(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	states := []taskv1.State{taskv1.State_STATE_BACKLOG, taskv1.State_STATE_READY, taskv1.State_STATE_DOING}
	for _, s := range states {
		k := linked(t, st, s)
		setForm(t, st, k.GetId(), formRefuse)
		f := &fakeForge{issue: forge.Issue{State: "open"}}
		y := syncer(st, f)
		for _, is := range []forge.Issue{
			{State: "open"},
			{State: "open", Pulls: []forge.Pull{{Number: 8, URL: "https://github.com/acme/app/pull/8", State: "open"}}},
			{State: "closed_completed"},
			{State: "open"},
		} {
			f.issue = is
			pass(t, y, k.GetId())
		}
		if got := get(t, st, k.GetId()); got.GetState() != taskv1.State_STATE_DOING {
			t.Errorf("from %v: state = %v, want doing after the reopen; %q", s, got.GetState(), got.GetIssue().GetObserved().GetLastError())
		}
	}
}

// A body may open with plain paragraphs for a reader, then a divider and the worker's part.
// The Must lines are found there as anywhere else, and Must is first when it opens the worker's part.
func TestFormLayoutForReaders(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, body string
		first      bool
	}{
		{"Must opens the body", completeBody, true},
		{"Must opens the part below the line", "For people.\n\n---\n\n" + completeBody, true},
		{"a heading for the worker stands between", "For people.\n\n-----\n\n**For the worker**\n\n" + completeBody, true},
		{"text above and no line", "For people.\n\n" + completeBody, false},
		{"text between the line and Must", "For people.\n\n---\n\nMore text.\n\n" + completeBody, false},
		{"a second line does not move the start", "For people.\n\n---\n\nMore text.\n\n---\n\n" + completeBody, false},
		{"a line after Must divides nothing", "For people.\n\n" + completeBody + "\n\n---\n\nMore.", false},
		{"a line after a first Must changes nothing", completeBody + "\n\n---\n\nMore.", true},
	} {
		told := slices.ContainsFunc(checkForm("An import keeps every row", c.body, completeAcc), func(p *taskv1.FormPoint) bool { return p.GetRule() == "must_first" })
		if told == c.first {
			t.Errorf("%s: must_first told = %v", c.name, told)
		}
	}

	const top = "An import can lose rows today, and nobody is told.\n\nThis makes it keep every one.\n\n---\n\n**For the worker**\n\n"
	st := openStore(t)
	p := formProject(t, st, formRefuse)

	whole := add(t, st, p.GetId(), "whole", text("An import keeps every row", top+completeBody, completeAcc))
	if _, err := setState(st, t.Context(), whole.GetId(), taskv1.State_STATE_READY); err != nil {
		t.Errorf("a complete task in the layout: %v", err)
	}

	without := add(t, st, p.GetId(), "without", text("An import keeps every row", top+"**Today** `docs/import.md:3` promises it.", completeAcc))
	_, err := setState(st, t.Context(), without.GetId(), taskv1.State_STATE_READY)
	if !slices.ContainsFunc(pointsOf(t, err), func(p *taskv1.FormPoint) bool { return p.GetRule() == "must" }) {
		t.Errorf("no must point: %v", err)
	}
}

// What the test data cannot show: which lines are still refused, and what a point says.
func TestFormReadsWhatTheLineSays(t *testing.T) {
	const three = "**Must**\nM1 a\nM2 b\nM3 c\n"
	for name, c := range map[string]struct {
		body string
		acc  []string
		want string // the refusing points as "rule line"
	}{
		"praise after a range":     {three, []string{"M1-M3: works"}, "acceptance_vague 1"},
		"praise ends a clause":     {"**Must**\nM1 a\n", []string{"M1: it works, and quickly"}, "acceptance_vague 1"},
		"works inside a line":      {"**Must**\nM1 a\n", []string{"M1: still works with the network off"}, ""},
		"a range that stops early": {three, []string{"M1–M2: `x` passes"}, "must_unproven 4"},
		"a range backwards":        {three, []string{"M3-1: `x` passes"}, ""},
		"a huge range":             {three, []string{"M1-M999999999: `x` passes"}, ""},
		"a copy behind a checkbox": {"**Must**\nM1 the total is right\n", []string{"- [ ] M1 the total is right"}, "acceptance_copies 1"},
		"a block never closed":     {"text\n```\n**Must**\nM1 a\n", []string{"M1: `x` passes"}, "must 2"},
		"a closer with words":      {"```\n``` go\n**Must**\nM1 no\n```\n**Must**\nM2 a\n", []string{"M2: `x` passes"}, ""},
		"a shorter closer":         {"~~~~\n~~~\n**Must**\nM1 no\n~~~~\n", []string{"M1: `x` passes"}, "must 1"},
		"another heading":          {"## Must have\nM1 a\n", []string{"M1: `x` passes"}, "must 1"},
	} {
		var got []string
		for _, p := range refusing(checkForm("t", c.body, c.acc)) {
			got = append(got, p.GetRule()+" "+strconv.Itoa(int(p.GetLine())))
		}
		if s := strings.Join(got, ","); s != c.want {
			t.Errorf("%s: refused by %q, want %q", name, s, c.want)
		}
	}
}

// A refusal travels in the trailers. A client that reads at most 16 kB there, as hyper does by
// default, still gets the refusal of the longest task and not a protocol error.
func TestFormRefusalFitsTheTrailers(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	p := formProject(t, st, formRefuse)
	lis := bufconn.Listen(1 << 16)
	srv := grpc.NewServer()
	taskv1.RegisterTaskServiceServer(srv, NewServer(st, nil))
	go srv.Serve(lis) //nolint:errcheck // ends with Stop
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///form", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithMaxHeaderListSize(16<<10),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	for _, n := range []int{3, 60, 400} {
		var b strings.Builder
		b.WriteString("**Must**\n")
		for i := range n {
			fmt.Fprintf(&b, "M%d rule number that matters\n", i+1)
		}
		_, err := taskv1.NewTaskServiceClient(conn).AddTask(t.Context(), &taskv1.AddTaskRequest{ParentId: p.GetId(), Title: "long", State: taskv1.State_STATE_READY, Body: b.String(), Acceptance: []string{"ready"}})
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("%d Musts: %v", n, err)
		}
		pts := pointsOf(t, err)
		if want := min(n, pointsNamed); len(pts) != want {
			t.Errorf("%d Musts: %d points, want %d", n, len(pts), want)
		}
		for i, pt := range pts {
			if pt.GetRule() == "" || pt.GetLine() == 0 || (pt.GetMessage() != "") != (i < pointsInFull) {
				t.Errorf("%d Musts: point %d is %v", n, i, pt)
			}
		}
		if more := strconv.Itoa(n-pointsNamed) + " more"; n > pointsNamed && !strings.Contains(err.Error(), more) {
			t.Errorf("%d Musts: the message does not say %q", n, more)
		}
	}
}
