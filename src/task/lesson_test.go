package task

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testmcp"
)

// The words of the test lesson: none of them may be in an answer that withholds it.
const (
	lessonDo   = "round half up in the report"
	lessonSaid = "always round half up, never to even"
	lessonGlob = "src/rounding/**"
)

func lessonNote(t testing.TB, session string) *taskv1.NoteRoleRequest {
	n := note(t, session, "lesson", lessonDo)
	n.When = &taskv1.RoleWhen{Files: []string{lessonGlob}}
	n.Said = lessonSaid
	n.Refs = []*taskv1.RoleRef{{Kind: "history", Ref: "row-17"}}
	return n
}

// lessonStore is a store whose role term/lead is held by a session of its own, with one
// decision, one lesson and one more decision in the log.
func lessonStore(t testing.TB, session string) *Store {
	t.Helper()
	st := roleStore(t, "", newClock())
	if _, err := claimT(t, st, t.Context(), claim(t, session)); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*taskv1.NoteRoleRequest{note(t, session, "decision", "keep it small"), lessonNote(t, session), note(t, session, "decision", "and simple")} {
		if _, err := st.NoteRole(t.Context(), n); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// hasWords fails when the answer holds the lesson's words (want false) or lacks them.
func hasWords(t *testing.T, what string, m proto.Message, want bool) {
	t.Helper()
	text := protojson.Format(m)
	for _, w := range []string{lessonDo, lessonSaid, lessonGlob} {
		if strings.Contains(text, w) != want {
			t.Errorf("%s: holds %q = %v, want %v", what, w, !want, want)
		}
	}
}

func TestLessonIsKeptWithItsFields(t *testing.T) {
	t.Parallel()
	st := roleStore(t, "", newClock())
	ctx := t.Context()
	if _, err := claimT(t, st, ctx, claim(t, "l-keep")); err != nil {
		t.Fatal(err)
	}
	end := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	n := lessonNote(t, "l-keep")
	n.When = &taskv1.RoleWhen{Start: true, Files: []string{lessonGlob}, Commands: []string{"git push"}, Tools: []string{"Edit"}, RepeatError: true}
	n.ExpiresAt, n.Check = timestamppb.New(end), "rounding-check"
	out, err := st.NoteRole(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead", Token: tokenOfSession(t, "l-keep")})
	if err != nil || len(got.GetRole().GetEntries()) != 1 || !proto.Equal(got.GetRole().GetEntries()[0], out.GetEntry()) {
		t.Fatalf("read back = %v, %v; written %v", got, err, out)
	}
	e := out.GetEntry()
	if e.GetStanding() != "active" || e.GetScope() != "role" || e.GetSaid() != lessonSaid || !proto.Equal(e.GetWhen(), n.GetWhen()) ||
		!e.GetExpiresAt().AsTime().Equal(end) || e.GetCheck() != "rounding-check" || !strings.HasPrefix(e.GetKey(), "lesson-") {
		t.Fatalf("entry = %v", e)
	}
	// Without the owner's sentence it is a proposal, and its proof is what passed.
	n = lessonNote(t, "l-keep")
	n.Said, n.Refs = "", []*taskv1.RoleRef{{Kind: "test", Ref: "TestRound"}}
	if out, err = st.NoteRole(ctx, n); err != nil || out.GetEntry().GetStanding() != "proposed" {
		t.Fatalf("without said = %v, %v", out, err)
	}
	// The same key replaces the older one, and drop takes it out.
	n.Key = out.GetEntry().GetKey()
	n.Text = "round as the report says"
	d := note(t, "l-keep", "drop", "")
	d.Key = n.Key
	for _, step := range []struct {
		req  *taskv1.NoteRoleRequest
		left int
	}{{n, 2}, {d, 1}} {
		if _, err := st.NoteRole(ctx, step.req); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead", IncludePrivate: true})
		if err != nil || len(got.GetRole().GetEntries()) != step.left {
			t.Fatalf("after %s: %v, %v", step.req.GetKind(), got, err)
		}
	}
}

func TestLessonRefusals(t *testing.T) {
	t.Parallel()
	st := roleStore(t, "", newClock())
	ctx := t.Context()
	if _, err := claimT(t, st, ctx, claim(t, "l-refuse")); err != nil {
		t.Fatal(err)
	}
	long := func(n int) string { return strings.Repeat("ä", n) }
	many := strings.Split(strings.Repeat("a ", 9), " ")[:9]
	for name, c := range map[string]struct {
		mod  func(*taskv1.NoteRoleRequest)
		want string // in the refusal; "" is taken
	}{
		"160 characters":         {func(n *taskv1.NoteRoleRequest) { n.Text = long(160) }, ""},
		"161 characters":         {func(n *taskv1.NoteRoleRequest) { n.Text = long(161) }, "at most 160"},
		"no text":                {func(n *taskv1.NoteRoleRequest) { n.Text = "" }, "needs text"},
		"no when":                {func(n *taskv1.NoteRoleRequest) { n.When = nil }, "needs when"},
		"an empty when":          {func(n *taskv1.NoteRoleRequest) { n.When = &taskv1.RoleWhen{} }, "needs when"},
		"eight values":           {func(n *taskv1.NoteRoleRequest) { n.When.Files = many[:8] }, ""},
		"nine values":            {func(n *taskv1.NoteRoleRequest) { n.When.Files = many }, "at most 8"},
		"an empty value":         {func(n *taskv1.NoteRoleRequest) { n.When.Tools = []string{" "} }, "empty value"},
		"a long value":           {func(n *taskv1.NoteRoleRequest) { n.When.Commands = []string{long(201)} }, "longer than 200"},
		"a newline in a value":   {func(n *taskv1.NoteRoleRequest) { n.When.Commands = []string{"a\nb"} }, "control character"},
		"a newline in said":      {func(n *taskv1.NoteRoleRequest) { n.Said = "a\nb" }, "control character"},
		"said too long":          {func(n *taskv1.NoteRoleRequest) { n.Said = long(401) }, "at most 400"},
		"no proof":               {func(n *taskv1.NoteRoleRequest) { n.Refs = nil }, "proof"},
		"said, no message":       {func(n *taskv1.NoteRoleRequest) { n.Refs = []*taskv1.RoleRef{{Kind: "test", Ref: "T"}} }, "history or ask"},
		"said, an empty message": {func(n *taskv1.NoteRoleRequest) { n.Refs = []*taskv1.RoleRef{{Kind: "ask"}} }, "history or ask"},
		"not said, a message":    {func(n *taskv1.NoteRoleRequest) { n.Said = "" }, "failed and then passed"},
		"active, not said": {func(n *taskv1.NoteRoleRequest) {
			n.Said, n.Standing, n.Refs = "", "active", []*taskv1.RoleRef{{Kind: "test", Ref: "T"}}
		}, "active only with"},
		"said, still proposed": {func(n *taskv1.NoteRoleRequest) { n.Standing = "proposed" }, ""},
		"another standing":     {func(n *taskv1.NoteRoleRequest) { n.Standing = "maybe" }, "standing"},
		"scope project":        {func(n *taskv1.NoteRoleRequest) { n.Scope = "project" }, "cannot be shared"},
		"a time that is none":  {func(n *taskv1.NoteRoleRequest) { n.ExpiresAt = &timestamppb.Timestamp{Nanos: -1} }, "expires_at"},
	} {
		n := lessonNote(t, "l-refuse")
		c.mod(n)
		_, err := st.NoteRole(ctx, n)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	// Its fields are refused on every other kind.
	for name, mod := range map[string]func(*taskv1.NoteRoleRequest){
		"standing": func(n *taskv1.NoteRoleRequest) { n.Standing = "active" },
		"when":     func(n *taskv1.NoteRoleRequest) { n.When = &taskv1.RoleWhen{} },
		"said":     func(n *taskv1.NoteRoleRequest) { n.Said = "x" },
		"scope":    func(n *taskv1.NoteRoleRequest) { n.Scope = "role" },
		"expires":  func(n *taskv1.NoteRoleRequest) { n.ExpiresAt = timestamppb.Now() },
		"check":    func(n *taskv1.NoteRoleRequest) { n.Check = "x" },
	} {
		n := note(t, "l-refuse", "decision", "x")
		mod(n)
		if _, err := st.NoteRole(ctx, n); err == nil || !strings.Contains(err.Error(), "for the kind lesson only") {
			t.Errorf("%s on a decision: %v", name, err)
		}
	}
	// A secret in any of the words is masked, and the answer says so.
	secret := "ghp_" + "R4tY8uI2oP6a" + "S9dF3gH7jK1l" + "Z5xC0vB8nM2q"
	for name, mod := range map[string]func(*taskv1.NoteRoleRequest){
		"said": func(n *taskv1.NoteRoleRequest) { n.Said = "use " + secret },
		"when": func(n *taskv1.NoteRoleRequest) { n.When.Commands = []string{"push " + secret} },
	} {
		n := lessonNote(t, "l-refuse")
		mod(n)
		if out, err := st.NoteRole(ctx, n); err != nil || !out.GetMasked() || strings.Contains(protojson.Format(out), secret) {
			t.Errorf("a secret in %s: %v, %v", name, out, err)
		}
	}
}

// One test for each way out: without the holder's token the words are in no answer, and the
// answer says how many it left out. That holds for the admin grant too, which has the full view.
func TestLessonWaysOut(t *testing.T) {
	t.Parallel()
	st := lessonStore(t, "l-out")
	full := true
	srv := NewServer(st, nil).WithRoleView(func(context.Context) bool { return full })
	ctx := t.Context()
	tok := tokenOfSession(t, "l-out")
	get := func(mod func(*taskv1.GetRoleRequest)) *taskv1.Role {
		t.Helper()
		req := &taskv1.GetRoleRequest{Project: "term", Name: "lead"}
		mod(req)
		out, err := srv.GetRole(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return out.GetRole()
	}

	t.Run("GetRole", func(t *testing.T) {
		for name, c := range map[string]struct {
			mod   func(*taskv1.GetRoleRequest)
			words bool
		}{
			"no token":      {func(*taskv1.GetRoleRequest) {}, false},
			"a wrong token": {func(r *taskv1.GetRoleRequest) { r.Token = strings.Repeat("0", 64) }, false},
			"the token":     {func(r *taskv1.GetRoleRequest) { r.Token = tok }, true},
			"asked for":     {func(r *taskv1.GetRoleRequest) { r.IncludePrivate = true }, true},
		} {
			r := get(c.mod)
			hasWords(t, name, r, c.words)
			if entries, left := len(r.GetEntries()), r.GetLessonsWithheld(); c.words && (entries != 3 || left != 0) || !c.words && (entries != 2 || left != 1) {
				t.Errorf("%s: %d entries, %d withheld", name, entries, left)
			}
		}
		// The read grant alone gets no lesson, even with the token.
		full = false
		defer func() { full = true }()
		if r := get(func(r *taskv1.GetRoleRequest) { r.Token = tok }); len(r.GetEntries()) != 0 || r.GetLessonsWithheld() != 1 {
			t.Errorf("the restricted view = %v", r)
		}
	})
	t.Run("ListHistory", func(t *testing.T) {
		for _, id := range []string{"", "term/lead"} {
			h, err := srv.ListHistory(ctx, &taskv1.ListHistoryRequest{TaskId: id})
			if err != nil || len(h.GetOps()) != 3 || h.GetLessonsWithheld() != 1 {
				t.Fatalf("history of %q = %v, %v", id, h, err)
			}
			hasWords(t, "history", h, false)
		}
		h, _ := srv.ListHistory(ctx, &taskv1.ListHistoryRequest{IncludePrivate: true})
		hasWords(t, "history, asked for", h, true)
		if h.GetLessonsWithheld() != 0 {
			t.Errorf("asked for, and %d withheld", h.GetLessonsWithheld())
		}
	})
	t.Run("Export", func(t *testing.T) {
		ex, err := srv.Export(ctx, &taskv1.ExportRequest{})
		if err != nil || len(ex.GetExport().GetOps()) != 3 || ex.GetLessonsWithheld() != 1 {
			t.Fatalf("export = %v, %v", ex, err)
		}
		hasWords(t, "export", ex, false)
	})
	t.Run("WatchTasks, resumed after a lesson arrived late", func(t *testing.T) {
		here := openStore(t)
		add(t, here, "", "seen")
		log, err := here.Export(ctx, &taskv1.ExportRequest{})
		if err != nil {
			t.Fatal(err)
		}
		seen := log.GetExport().GetOps()
		all, err := srv.Export(ctx, &taskv1.ExportRequest{IncludePrivate: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := here.Import(ctx, &taskv1.ImportRequest{Export: all.GetExport()}); err != nil {
			t.Fatal(err)
		}
		var sent, withheld int32
		wctx, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		err = here.Watch(wctx, &taskv1.WatchTasksRequest{AfterHlc: seen[len(seen)-1].GetHlc()}, func(m *taskv1.WatchTasksResponse) error {
			hasWords(t, "a late op", m, false)
			sent, withheld = sent+1, withheld+m.GetLessonsWithheld()
			if strings.Contains(m.GetOp().GetBody(), "and simple") {
				stop()
			}
			return nil
		})
		if err != nil || sent != 3 || withheld != 1 {
			t.Errorf("%d late ops sent, %d withheld: %v", sent, withheld, err)
		}
	})
	t.Run("WatchTasks", func(t *testing.T) {
		for _, private := range []bool{false, true} {
			var got []*taskv1.WatchTasksResponse
			wctx, stop := context.WithTimeout(ctx, 10*time.Second)
			err := st.Watch(wctx, &taskv1.WatchTasksRequest{AfterHlc: "0", IncludePrivate: private}, func(m *taskv1.WatchTasksResponse) error {
				if got = append(got, m); strings.Contains(m.GetOp().GetBody(), "and simple") {
					stop()
				}
				return nil
			})
			stop()
			want, left := 3, int32(1)
			if private {
				want, left = 4, 0
			}
			if err != nil || len(got) != want || got[want-1].GetLessonsWithheld() != left {
				t.Fatalf("private %v: %d messages, %v", private, len(got), err)
			}
			words := false
			for _, m := range got {
				words = words || strings.Contains(protojson.Format(m), lessonDo)
			}
			if words != private {
				t.Errorf("private %v: the words are sent: %v", private, words)
			}
		}
	})
	t.Run("ReleaseRole and the next claim", func(t *testing.T) {
		req := &taskv1.ReleaseRoleRequest{Project: "term", Name: "lead", Session: "l-out", Token: tok, Epoch: epochOfSession(t, "l-out")}
		for range 2 { // the second finds the role free, and asks for no token
			out, err := srv.ReleaseRole(ctx, req)
			if err != nil || out.GetRole().GetLessonsWithheld() != 1 {
				t.Fatalf("release = %v, %v", out, err)
			}
			hasWords(t, "release", out, false)
		}
		// Whoever held the role before is not its holder now.
		hasWords(t, "the old token", get(func(r *taskv1.GetRoleRequest) { r.Token = tok }), false)
		next, err := claimT(t, st, ctx, claim(t, "l-next"))
		if err != nil || !strings.Contains(strings.Join(next.GetEntryKinds(), " "), "lesson") {
			t.Fatalf("next claim = %v, %v", next, err)
		}
		hasWords(t, "the next holder's claim", next, true)
		again, err := st.ClaimRole(ctx, claim(t, "l-next"))
		if err != nil || !again.GetRenewed() || len(again.GetEntryKinds()) == 0 {
			t.Fatalf("a renewal = %v, %v", again, err)
		}
		hasWords(t, "a renewal", again, false)
	})
}

// Only a comment carries a role event (roleOpsQuery, op.lesson). An imported op of another kind whose
// body looks like one is no entry of the role: no answer counts it, and the holder does not get it.
func TestLessonIsACommentOnly(t *testing.T) {
	t.Parallel()
	st := lessonStore(t, "l-kind")
	ctx := t.Context()
	o := roleOp(t, "far", 1, st.wall(), &roleEvent{Event: "note", By: "l-kind", Epoch: epochOfSession(t, "l-kind"), Kind: entryLesson, Key: "l-1", Text: "not an entry"})
	o.Kind = "move"
	o.ID = o.hash()
	if _, err := st.Import(ctx, &taskv1.ImportRequest{Export: &taskv1.TaskExport{Format: Format, Ops: []*taskv1.Op{o.proto()}}}); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]*taskv1.GetRoleRequest{
		"no token":  {Project: "term", Name: "lead"},
		"the token": {Project: "term", Name: "lead", Token: tokenOfSession(t, "l-kind")},
	} {
		out, err := st.GetRole(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		r := out.GetRole()
		if n := len(r.GetEntries()) + int(r.GetLessonsWithheld()); n != 3 || strings.Contains(protojson.Format(r), "not an entry") {
			t.Errorf("%s: %d entries, want the 3 the holder wrote: %v", name, n, r)
		}
	}
	ex, err := st.Export(ctx, &taskv1.ExportRequest{})
	if err != nil || ex.GetLessonsWithheld() != 1 || len(ex.GetExport().GetOps()) != 4 {
		t.Errorf("export: %d ops, %d withheld, %v", len(ex.GetExport().GetOps()), ex.GetLessonsWithheld(), err)
	}
}

// A backup: the default export says what it left out, one with include_private brings every
// lesson into an empty store.
func TestLessonBackupAndRestore(t *testing.T) {
	t.Parallel()
	src := lessonStore(t, "l-backup")
	ctx := t.Context()
	read := &taskv1.GetRoleRequest{Project: "term", Name: "lead", IncludePrivate: true}
	want, err := src.GetRole(ctx, read)
	if err != nil {
		t.Fatal(err)
	}
	ex, err := src.Export(ctx, &taskv1.ExportRequest{IncludePrivate: true})
	if err != nil || ex.GetLessonsWithheld() != 0 {
		t.Fatalf("export = %v, %v", ex, err)
	}
	dst := roleStore(t, "", newClock())
	if _, err := dst.Import(ctx, &taskv1.ImportRequest{Export: ex.GetExport()}); err != nil {
		t.Fatal(err)
	}
	got, err := dst.GetRole(ctx, read)
	if err != nil || len(got.GetRole().GetEntries()) != 3 {
		t.Fatalf("restored = %v, %v", got, err)
	}
	for i, e := range got.GetRole().GetEntries() {
		if !proto.Equal(e, want.GetRole().GetEntries()[i]) {
			t.Errorf("entry %d = %v, want %v", i, e, want.GetRole().GetEntries()[i])
		}
	}
	// A log that came back without them still gives a new note a key of its own.
	ex, _ = src.Export(ctx, &taskv1.ExportRequest{})
	part := roleStore(t, "", newClock())
	if _, err := part.Import(ctx, &taskv1.ImportRequest{Export: ex.GetExport()}); err != nil {
		t.Fatal(err)
	}
	if _, err := part.TakeOverRole(ctx, &taskv1.TakeOverRoleRequest{Claim: claim(t, "l-backup-2"), Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	fold := func(st *Store) *roleState {
		ops, err := st.ops(ctx, roleOpsQuery, "term/lead")
		if err != nil {
			t.Fatal(err)
		}
		return foldRole(ops, st.wall()).state
	}
	if a, b := fold(src).Notes, fold(part).Notes; a != 2 || b != 2 {
		t.Errorf("the log counts %d notes, without its lessons %d", a, b)
	}
}

// Two lessons with the same words have different bodies, so the id of one whose words are
// gone proves no guess; and an import takes no lesson without its random bytes, nor a shape a
// note could not have.
func TestLessonRandomBytesAndImport(t *testing.T) {
	t.Parallel()
	st := lessonStore(t, "l-salt")
	ctx := t.Context()
	n := lessonNote(t, "l-salt")
	n.Key = "same"
	salts := map[string]bool{}
	for range 2 {
		if _, err := st.NoteRole(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	ops, err := st.ops(ctx, roleOpsQuery, "term/lead")
	if err != nil {
		t.Fatal(err)
	}
	var last *op
	for _, o := range ops {
		if o.lesson() {
			var b body
			if err := json.Unmarshal([]byte(o.Body), &b); err != nil || len(b.Role.Salt) != 32 || strings.Contains(b.Text, lessonDo) {
				t.Fatalf("body = %s, %v", o.Body, err)
			}
			salts[b.Role.Salt], last = true, o
		}
	}
	if len(salts) != 3 {
		t.Fatalf("%d different random bytes in 3 lessons", len(salts))
	}
	for name, mod := range map[string]func(*roleEvent){
		"as it was":        func(*roleEvent) {},
		"no random bytes":  func(ev *roleEvent) { ev.Salt = "" },
		"no when":          func(ev *roleEvent) { ev.When = nil },
		"no proof":         func(ev *roleEvent) { ev.Refs = nil },
		"too long":         func(ev *roleEvent) { ev.Text = strings.Repeat("a", 161) },
		"active, not said": func(ev *roleEvent) { ev.Said = "" },
		"another kind":     func(ev *roleEvent) { ev.Kind = "note" },
	} {
		var b body
		if err := json.Unmarshal([]byte(last.Body), &b); err != nil {
			t.Fatal(err)
		}
		mod(b.Role)
		raw, _ := json.Marshal(&b)
		o := *last
		o.Body = string(raw)
		o.ID = o.hash()
		if err := checkOp(&o); (err == nil) != (name == "as it was") {
			t.Errorf("import of a lesson, %s: %v", name, err)
		}
	}
	// The same JSON spelled in another way is still a lesson.
	odd := *last
	odd.Body = strings.Replace(odd.Body, `"kind":"lesson"`, `"kind":"\u006cesson"`, 1)
	if odd.Body == last.Body || !odd.lesson() {
		t.Error("an escaped kind is not seen as a lesson")
	}
}

// An event from before lessons has the bytes, and so the id, it always had.
func TestLessonLeavesOlderEventsAsTheyWere(t *testing.T) {
	raw, err := json.Marshal(&body{Text: "decision d-1: x", Role: &roleEvent{Event: "note", By: "s", Epoch: 1, Kind: "decision", Key: "d-1", Text: "x"}})
	const want = `{"text":"decision d-1: x","role":{"event":"note","by":"s","epoch":1,"kind":"decision","key":"d-1","text":"x"}}`
	if err != nil || string(raw) != want {
		t.Fatalf("body = %s, %v", raw, err)
	}
}

// The words are in no table the tasks are read from: a role is no task.
func TestLessonIsInNoTaskRead(t *testing.T) {
	t.Parallel()
	st := lessonStore(t, "l-task")
	ctx := t.Context()
	p := add(t, st, "", "project")
	l, err := st.ListTasks(ctx, &taskv1.ListTasksRequest{PageSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	hasWords(t, "ListTasks", l, false)
	g, err := st.GetTask(ctx, &taskv1.GetTaskRequest{Id: p.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	hasWords(t, "GetTask", g, false)
	c, err := st.GetChain(ctx, &taskv1.GetChainRequest{RootId: p.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	hasWords(t, "GetChain", c, false)
	if _, err := st.GetTask(ctx, &taskv1.GetTaskRequest{Id: "term/lead"}); err == nil {
		t.Error("GetTask answers a role")
	}
}

// Over the gateway: REST takes the token in a body, no tool names include_private, and the log
// of MCP calls keeps no lesson.
func TestLessonOverTheGateway(t *testing.T) {
	t.Parallel()
	st := lessonStore(t, "l-gate")
	local, err := NewServer(st, nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	calls := protocol.NewCallLog()
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}, Calls: calls})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	hs := httptest.NewServer(g.Router())
	t.Cleanup(hs.Close)
	raw, _ := json.Marshal(map[string]string{"project": "term", "name": "lead", "token": tokenOfSession(t, "l-gate")})
	post, err := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+"/v1/roles/read", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	post.Header.Set("Content-Type", "application/json")
	res, err := hs.Client().Do(post)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		Role struct{ Entries []struct{ Text string } }
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != http.StatusOK || len(out.Role.Entries) != 3 {
		t.Fatalf("POST /v1/roles/read = %d %+v, %v", res.StatusCode, out, err)
	}
	for _, tool := range g.Tools() {
		in, _ := json.Marshal(tool.InputSchema)
		if strings.Contains(string(in), "include_private") {
			t.Errorf("%s names include_private", tool.Name)
		}
	}
	session := testmcp.Session(t, hs.URL+"/mcp", nil)
	for tool, args := range map[string]any{
		"task_get_role":     map[string]any{"project": "term", "name": "lead", "token": tokenOfSession(t, "l-gate")},
		"task_list_history": map[string]any{"include_private": true},
		"task_export":       json.RawMessage(`{"include\u005fprivate": true}`), // the same name to a JSON reader
		"task_note_role":    map[string]any{"project": "term", "name": "lead", "session": "l-gate", "epoch": 1, "token": tokenOfSession(t, "l-gate"), "kind": "lesson", "text": "x", "when": lessonDo},
		"task_claim_role":   map[string]any{"project": "term", "name": "lead", "session": "l-gate", "epoch": lessonDo},
	} {
		if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args}); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for _, s := range calls.Sessions() {
		_, cs, _ := calls.Session(s.ID)
		for _, c := range cs {
			n++
			if strings.Contains(c.Arguments+c.Result+c.Error, lessonDo) || c.Arguments+c.Result != "" {
				t.Errorf("the call log keeps words of %s: %q %q %q", c.Tool, c.Arguments, c.Result, c.Error)
			}
			if bad := c.Tool == "task_note_role" || c.Tool == "task_claim_role"; bad != (c.Error == "invalid_argument") {
				t.Errorf("%s: error %q", c.Tool, c.Error)
			}
		}
	}
	if n != 5 {
		t.Fatalf("the call log has %d calls", n)
	}
	// A refusal lists the fields a call takes, and not the owner's.
	for _, tool := range []string{"task_get_role", "task_forget_role_notes"} {
		r, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"nope": 1}})
		if err != nil {
			t.Fatal(err)
		}
		if said, _ := json.Marshal(r.Content); !r.IsError || !strings.Contains(string(said), "the fields are project, name") || strings.Contains(string(said), "include_private") {
			t.Errorf("%s with an unknown field: %s", tool, said)
		}
	}
}

// With sign-in off, a gateway open to other machines answers no lesson to a caller without the
// write token, wherever the caller sits: a loopback socket proves nothing behind a proxy (ADR
// 0071). A read that does not ask for them is served as before.
func TestLessonOnAGatewayOpenToTheNetwork(t *testing.T) {
	t.Parallel()
	const writeToken = "test-write-token"
	for _, remote := range []bool{true, false} {
		st := lessonStore(t, "l-open")
		local, err := NewServer(st, nil).Local()
		if err != nil {
			t.Fatal(err)
		}
		set := protocol.Settings{WriteToken: writeToken}
		if remote {
			set.AllowRemote, set.Listen = true, "0.0.0.0:8080"
		}
		g, err := protocol.New(t.Context(), set, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		from := []string{"127.0.0.1:4000"}
		if remote {
			from = append(from, "203.0.113.9:4000")
		}
		for _, addr := range from {
			for _, c := range []struct{ method, path, body, private string }{
				{"GET", "/v1/roles?project=term&name=lead", "", "&include_private=true"},
				{"POST", "/v1/roles/read", `{"project":"term","name":"lead"}`, `{"project":"term","name":"lead","include_private":true}`},
				{"GET", "/v1/tasks/history?page_size=10", "", "&include_private=true"},
				{"GET", "/v1/tasks/export?", "", "include_private=true"},
				{"GET", "/v1/tasks/watch?after_hlc=0", "", "&include_private=true"},
			} {
				call := func(private bool, token string) (int, string) {
					path, body := c.path, c.body
					if private && c.method == "GET" {
						path += c.private
					} else if private {
						body = c.private
					}
					ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond) // ends the watch
					defer stop()
					r := httptest.NewRequestWithContext(ctx, c.method, "http://localhost:8080"+path, strings.NewReader(body))
					r.RemoteAddr = addr
					r.Header.Set("Content-Type", "application/json")
					if token != "" {
						r.Header.Set(protocol.WriteHeader, token)
					}
					w := httptest.NewRecorder()
					g.Router().ServeHTTP(w, r)
					return w.Code, w.Body.String()
				}
				if code, body := call(false, ""); code != http.StatusOK || strings.Contains(body, lessonDo) {
					t.Errorf("remote %v, %s %s %s: %d %s", remote, addr, c.method, c.path, code, body)
				}
				code, body := call(true, "")
				if served := code == http.StatusOK && strings.Contains(body, lessonDo); served == remote || remote && (code != http.StatusForbidden || !strings.Contains(body, protocol.ReasonRemoteWrite)) {
					t.Errorf("remote %v, %s %s %s, private without the token: %d %s", remote, addr, c.method, c.path, code, body)
				}
				if code, body := call(true, writeToken); code != http.StatusOK || !strings.Contains(body, lessonDo) {
					t.Errorf("remote %v, %s %s %s, private with the token: %d %s", remote, addr, c.method, c.path, code, body)
				}
			}
		}
	}
}

func BenchmarkRoleNoteLesson(b *testing.B) {
	st := roleStore(b, "", newClock())
	if _, err := claimT(b, st, b.Context(), claim(b, "l-bench")); err != nil {
		b.Fatal(err)
	}
	req := lessonNote(b, "l-bench")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.NoteRole(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRoleGet500Lessons reads a role with 500 lessons.
func BenchmarkRoleGet500Lessons(b *testing.B) {
	st := roleStore(b, filepath.Join(b.TempDir(), "tasks.duckdb"), newClock())
	if _, err := claimT(b, st, b.Context(), claim(b, "l-500")); err != nil {
		b.Fatal(err)
	}
	for range 500 {
		if _, err := st.NoteRole(b.Context(), lessonNote(b, "l-500")); err != nil {
			b.Fatal(err)
		}
	}
	req := &taskv1.GetRoleRequest{Project: "term", Name: "lead", Token: tokenOfSession(b, "l-500")}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.GetRole(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}
