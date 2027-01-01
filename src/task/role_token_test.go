package task

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// The lease token, not the session label, makes a session the holder.
func TestRoleTokenDecidesWhoHolds(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	first, err := st.ClaimRole(ctx, &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "s-one"})
	if err != nil || len(first.GetToken()) != 64 {
		t.Fatalf("claim = %v, %v", first, err)
	}
	good := first.GetToken()
	wrong := strings.Repeat("0", 64)

	// The holder's session label and epoch, with no token or a wrong one: refused.
	for _, tok := range []string{"", wrong} {
		n := &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "s-one", Epoch: 1, Kind: "note", Text: "x", Token: tok}
		if _, err := st.NoteRole(ctx, n); guardOf(err) != ruleRoleNotHolder {
			t.Errorf("note with token %q = %v", tok, err)
		}
		r := &taskv1.ReleaseRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tok}
		if _, err := st.ReleaseRole(ctx, r); guardOf(err) != ruleRoleNotHolder {
			t.Errorf("release with token %q = %v", tok, err)
		}
		// A renewal without the token is refused while the lease is live.
		c := &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tok}
		if _, err := st.ClaimRole(ctx, c); guardOf(err) != ruleRoleNotHolder {
			t.Errorf("renew with token %q = %v", tok, err)
		}
	}
	// Another label with the right token is the holder: the label is only for people.
	if out, err := st.ClaimRole(ctx, &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "renamed", Token: good, Epoch: 1}); err != nil || !out.GetRenewed() || out.GetToken() != "" {
		t.Fatalf("renew with the token = %v, %v", out, err)
	}
	if _, err := st.NoteRole(ctx, &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "renamed", Epoch: 1, Kind: "note", Text: "ok", Token: good}); err != nil {
		t.Fatal(err)
	}
	// The log names the holder as the role has it.
	got, _ := st.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead"})
	if e := got.GetRole().GetEntries(); len(e) != 1 || e[0].GetBy() != "s-one" {
		t.Fatalf("entries = %v", e)
	}
	if _, err := st.ReleaseRole(ctx, &taskv1.ReleaseRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: good, Epoch: 1}); err != nil {
		t.Fatal(err)
	}
}

// The token is in the response of the claim and the takeover and nowhere else.
func TestRoleTokenIsShownOnceAndNeverKept(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	first, err := st.ClaimRole(ctx, claim(t, "s-one"))
	if err != nil {
		t.Fatal(err)
	}
	tok1 := first.GetToken()
	renew, _ := st.ClaimRole(ctx, &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tok1, Epoch: 1})
	if _, err := st.NoteRole(ctx, &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "s-one", Kind: "note", Epoch: 1, Text: "a line", Token: tok1}); err != nil {
		t.Fatal(err)
	}
	_, refused := st.NoteRole(ctx, &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "s-one", Kind: "note", Epoch: 1, Text: "a line", Token: tok1 + "x"})
	tk, err := st.TakeOverRole(ctx, &taskv1.TakeOverRoleRequest{Claim: claim(t, "s-two"), Reason: "test"})
	if err != nil {
		t.Fatal(err)
	}
	tok2 := tk.GetToken()
	if len(tok2) != 64 || tok2 == tok1 {
		t.Fatalf("takeover token %q", tok2)
	}

	var seen []string
	add := func(what string, v any) {
		switch x := v.(type) {
		case string:
			seen = append(seen, what+": "+x)
		case interface{ String() string }:
			seen = append(seen, what+": "+x.String())
		}
	}
	add("renew", protojson.Format(renew))
	add("refusal", refused.Error())
	got, err := st.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead"})
	if err != nil {
		t.Fatal(err)
	}
	add("get", protojson.Format(got))
	ex, _ := st.Export(ctx, &taskv1.ExportRequest{})
	add("export", protojson.Format(ex))
	h, _ := st.ListHistory(ctx, &taskv1.ListHistoryRequest{PageSize: 100})
	add("history", protojson.Format(h))
	h2, _ := st.ListHistory(ctx, &taskv1.ListHistoryRequest{TaskId: "term/lead", PageSize: 100})
	add("role history", protojson.Format(h2))
	var row string
	if err := st.db.QueryRowContext(ctx, `SELECT value FROM schema_info WHERE key = 'role:term/lead'`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	add("lease row", row)
	for _, s := range seen {
		for _, tok := range []string{tok1, tok2} {
			if strings.Contains(s, tok) {
				t.Errorf("the token is in %s", strings.SplitN(s, ":", 2)[0])
			}
		}
	}
	if !strings.Contains(row, hashToken(tok2)) {
		t.Errorf("the lease row holds no hash of the token: %s", row)
	}
	if len(ex.GetExport().GetOps()) == 0 || len(seen) != 7 {
		t.Fatal("the test looked at nothing")
	}
}

func roleOp(t *testing.T, peer string, seq int64, at time.Time, ev *roleEvent) *op {
	t.Helper()
	raw, err := json.Marshal(&body{Text: ev.Event, Role: ev})
	if err != nil {
		t.Fatal(err)
	}
	o := &op{Peer: peer, Seq: seq, HLC: fmt.Sprintf(hlcFormat, at.UnixMilli(), 0), Task: "term/lead", Kind: "comment", Body: string(raw)}
	o.ID = o.hash()
	return o
}

// Ops that arrive by import follow the rules a call does: a claim of a live role, and a time
// in the future, change nothing.
func TestRoleFoldKeepsTheLiveRulesOnImport(t *testing.T) {
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	far := now.AddDate(50, 0, 0)
	base := []*op{roleOp(t, "a", 1, now.Add(-30*time.Second), &roleEvent{Event: "claim", By: "s-one", Epoch: 1})}

	// A claim at epoch 2, dated far ahead, does not take a live role.
	f := foldRole(append(base, roleOp(t, "b", 1, far, &roleEvent{Event: "claim", By: "evil", Epoch: 2})), now)
	if f.state.Holder.Session != "s-one" || f.state.Epoch != 1 || f.conflict != nil {
		t.Fatalf("a far claim took a live role: %+v", f.state)
	}
	// Nor does one with a gap in the epochs, or at an old epoch.
	f = foldRole(append(base, roleOp(t, "b", 1, now, &roleEvent{Event: "takeover", By: "evil", Epoch: 7})), now)
	if f.state.Holder.Session != "s-one" {
		t.Fatalf("an epoch gap was taken: %+v", f.state)
	}
	// A note from the holder dated in the future counts no later than now.
	f = foldRole(append(base, roleOp(t, "a", 2, far, &roleEvent{Event: "note", By: "s-one", Epoch: 1, Kind: "note", Key: "n-1", Text: "x"})), now)
	if f.state.Seen.After(now) || len(f.entries) != 1 {
		t.Fatalf("seen = %v, entries %d", f.state.Seen, len(f.entries))
	}
	// A note from anyone else, or at another epoch, is ignored.
	f = foldRole(append(base, roleOp(t, "b", 1, now, &roleEvent{Event: "note", By: "evil", Epoch: 1, Kind: "note", Key: "n-1", Text: "x"}),
		roleOp(t, "a", 2, now, &roleEvent{Event: "note", By: "s-one", Epoch: 5, Kind: "note", Key: "n-2", Text: "x"})), now)
	if len(f.entries) != 0 {
		t.Fatalf("entries = %v", f.entries)
	}
	// After the lease ran out a claim at epoch + 1 counts, and a future date cannot make it older
	// or newer than now.
	f = foldRole(append(base, roleOp(t, "b", 1, far, &roleEvent{Event: "claim", By: "s-two", Epoch: 2})), now.Add(3*time.Minute))
	if f.state.Holder.Session != "s-two" || f.state.Seen.After(now.Add(3*time.Minute)) {
		t.Fatalf("a claim after the lease: %+v", f.state)
	}
}

// Two nodes claim one free role while apart: after the sync both holders are shown as a
// conflict, and the first in log order holds it.
func TestRoleSameEpochIsAConflict(t *testing.T) {
	t.Parallel()
	clk := newClock()
	a, b := roleStore(t, "", clk), roleStore(t, "", clk)
	ctx := t.Context()
	if _, err := claimT(t, a, ctx, claim(t, "s-a")); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Second)
	if _, err := b.ClaimRole(ctx, claim(t, "s-b")); err != nil {
		t.Fatal(err)
	}
	ex, _ := b.Export(ctx, &taskv1.ExportRequest{})
	if _, err := a.Import(ctx, &taskv1.ImportRequest{Export: ex.GetExport()}); err != nil {
		t.Fatal(err)
	}
	got, err := a.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead"})
	c := got.GetRole().GetConflict()
	if err != nil || c.GetEpoch() != 1 || len(c.GetSessions()) != 2 || !strings.Contains(got.GetSummary(), "CONFLICT") {
		t.Fatalf("role = %v, %v", got, err)
	}
	// This node keeps its own lease row, and with it the token hash: its holder renews.
	if out, err := claimT(t, a, ctx, claim(t, "s-a")); err != nil || !out.GetRenewed() {
		t.Fatalf("renew after the import = %v, %v", out, err)
	}
}

func TestRoleRefusesControlCharacters(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	bad := []string{"a\nb", "x\x1b[2J", "tab\there", "nul\x00"}
	for _, v := range bad {
		for field, req := range map[string]*taskv1.ClaimRoleRequest{
			"session": {Project: "term", Name: "lead", Session: v},
			"name":    {Project: "term", Name: "lead", Session: "s", HolderName: v},
			"node":    {Project: "term", Name: "lead", Session: "s", Node: v},
			"pane":    {Project: "term", Name: "lead", Session: "s", Pane: v},
		} {
			if _, err := st.ClaimRole(ctx, req); err == nil {
				t.Errorf("a claim with %q in %s was taken", v, field)
			}
		}
	}
	if _, err := st.TakeOverRole(ctx, &taskv1.TakeOverRoleRequest{Claim: claim(t, "s"), Reason: "a\nb"}); err == nil {
		t.Error("a takeover with a control character in its reason was taken")
	}
	out, err := st.ClaimRole(ctx, claim(t, "s-one"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range bad {
		for field, n := range map[string]*taskv1.NoteRoleRequest{
			"text":       {Kind: "note", Text: v},
			"why":        {Kind: "decision", Text: "x", Why: v},
			"key":        {Kind: "note", Text: "x", Key: v},
			"blocked_on": {Kind: "pending", Text: "x", BlockedOn: v},
			"ref":        {Kind: "note", Text: "x", Refs: []*taskv1.RoleRef{{Kind: "pr", Ref: "1", Title: v}}},
		} {
			n.Project, n.Name, n.Session, n.Token, n.Epoch = "term", "lead", "s-one", out.GetToken(), 1
			if _, err := st.NoteRole(ctx, n); err == nil {
				t.Errorf("a note with %q in %s was taken", v, field)
			}
		}
	}
	// An imported role event with one is refused too.
	if checkRoleEvent(&roleEvent{Event: "note", By: "s", Kind: "note", Text: "x\x1b[2J"}) == nil {
		t.Error("an imported role event with a control character was taken")
	}
}

// A caller with the read grant only sees the holder's name, the epoch and the lease times.
func TestRoleReadOnlyView(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	out, err := st.ClaimRole(ctx, &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "sess-secret-label", HolderName: "Lead", Node: "node-7", Pane: "pane-3"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.NoteRole(ctx, &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "x", Kind: "decision", Epoch: 1, Text: "log line", Token: out.GetToken()}); err != nil {
		t.Fatal(err)
	}
	var full bool
	srv := NewServer(st, nil).WithRoleView(func(context.Context) bool { return full })
	req := &taskv1.GetRoleRequest{Project: "term", Name: "lead"}

	got, err := srv.GetRole(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	r := got.GetRole()
	text := protojson.Format(got)
	for _, hidden := range []string{"sess-secret-label", "node-7", "pane-3", "log line"} {
		if strings.Contains(text, hidden) {
			t.Errorf("the read-only view shows %q:\n%s", hidden, text)
		}
	}
	if !r.GetRestricted() || r.GetHolder().GetName() != "Lead" || r.GetLease().GetEpoch() != 1 || r.GetLease().GetUntil() == nil || len(r.GetEntries()) != 0 || !r.GetLive() {
		t.Fatalf("read-only view = %v", r)
	}
	// The ops of a role are no more shown by ListHistory, Export or WatchTasks.
	h, _ := srv.ListHistory(ctx, &taskv1.ListHistoryRequest{PageSize: 100})
	ex, _ := srv.Export(ctx, &taskv1.ExportRequest{})
	if len(h.GetOps()) != 0 || len(ex.GetExport().GetOps()) != 0 {
		t.Fatalf("role ops shown: history %d, export %d", len(h.GetOps()), len(ex.GetExport().GetOps()))
	}

	full = true
	got, _ = srv.GetRole(ctx, req)
	text = protojson.Format(got)
	for _, shown := range []string{"sess-secret-label", "node-7", "pane-3", "log line"} {
		if !strings.Contains(text, shown) {
			t.Errorf("the full view lacks %q", shown)
		}
	}
	h, _ = srv.ListHistory(ctx, &taskv1.ListHistoryRequest{PageSize: 100})
	if len(h.GetOps()) != 2 {
		t.Fatalf("full history = %d ops", len(h.GetOps()))
	}
}

// The epoch is required with the token on a note, a release and a renewal: 0, or a wrong one,
// is stale.
func TestRoleEpochIsRequired(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	first, err := st.ClaimRole(ctx, &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "s-one"})
	if err != nil {
		t.Fatal(err)
	}
	tok := first.GetToken()
	for _, e := range []int64{0, 2, -1} {
		n := &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "s-one", Kind: "note", Text: "x", Token: tok, Epoch: e}
		if _, err := st.NoteRole(ctx, n); guardOf(err) != ruleRoleStale {
			t.Errorf("note at epoch %d = %v", e, err)
		}
		r := &taskv1.ReleaseRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tok, Epoch: e}
		if _, err := st.ReleaseRole(ctx, r); guardOf(err) != ruleRoleStale {
			t.Errorf("release at epoch %d = %v", e, err)
		}
		c := &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tok, Epoch: e}
		if _, err := st.ClaimRole(ctx, c); guardOf(err) != ruleRoleStale {
			t.Errorf("renew at epoch %d = %v", e, err)
		}
	}
	// A wrong token is still not the holder, whatever the epoch.
	n := &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "s-one", Kind: "note", Text: "x", Token: "no", Epoch: 1}
	if _, err := st.NoteRole(ctx, n); guardOf(err) != ruleRoleNotHolder {
		t.Errorf("wrong token = %v", err)
	}
	n.Token = tok
	if _, err := st.NoteRole(ctx, n); err != nil {
		t.Fatal(err)
	}
}

// An import with an op dated ahead of the wall clock is refused whole, for any op kind, before
// the node's clock sees it; the local holder goes on renewing with its token.
func TestImportRefusesFutureOps(t *testing.T) {
	t.Parallel()
	clk := newClock()
	a := roleStore(t, "", clk)
	ctx := t.Context()
	first, err := a.ClaimRole(ctx, claim(t, "s-one"))
	if err != nil {
		t.Fatal(err)
	}
	renew := &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: first.GetToken(), Epoch: 1}

	// A node whose clock is in 2100 writes a role takeover and a plain task.
	far := &fakeNow{t: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)}
	b := roleStore(t, "", far)
	if _, err := b.ClaimRole(ctx, claim(t, "s-x")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.TakeOverRole(ctx, &taskv1.TakeOverRoleRequest{Claim: claim(t, "s-evil"), Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	add(t, b, "", "a task from the future")
	ex, _ := b.Export(ctx, &taskv1.ExportRequest{})

	// The first op is a good one; the refusal is of the whole import and names the op.
	good, _ := a.Export(ctx, &taskv1.ExportRequest{})
	mixed := &taskv1.TaskExport{Format: Format, Ops: append(append([]*taskv1.Op{}, good.GetExport().GetOps()...), ex.GetExport().GetOps()...)}
	before := len(good.GetExport().GetOps())
	for name, e := range map[string]*taskv1.TaskExport{"future only": ex.GetExport(), "mixed": mixed} {
		_, err := a.Import(ctx, &taskv1.ImportRequest{Export: e})
		if err == nil || !strings.Contains(err.Error(), "is dated 2100-") || !strings.Contains(err.Error(), "nothing was imported") || !strings.Contains(err.Error(), "op ") {
			t.Fatalf("%s: import = %v", name, err)
		}
	}
	after, _ := a.Export(ctx, &taskv1.ExportRequest{})
	if len(after.GetExport().GetOps()) != before {
		t.Fatalf("a refused import stored ops: %d, then %d", before, len(after.GetExport().GetOps()))
	}
	// The node's clock did not move: its next op is dated now.
	clk.add(10 * time.Second)
	if out, err := a.ClaimRole(ctx, renew); err != nil || !out.GetRenewed() {
		t.Fatalf("renew after the refused import = %v, %v", out, err)
	}
	n, err := a.NoteRole(ctx, &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "s-one", Kind: "note", Text: "still mine", Token: first.GetToken(), Epoch: 1})
	if err != nil || n.GetEntry().GetAt().AsTime().Year() != 2026 {
		t.Fatalf("note after the refused import = %v, %v", n, err)
	}
	got, _ := a.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead"})
	if got.GetRole().GetHolder().GetSession() != "s-one" {
		t.Fatalf("holder = %v", got.GetRole().GetHolder())
	}
	// Four minutes ahead is inside the margin.
	near := &fakeNow{t: clk.now().Add(4 * time.Minute)}
	c := roleStore(t, "", near)
	add(t, c, "", "a task a little ahead")
	exc, _ := c.Export(ctx, &taskv1.ExportRequest{})
	if _, err := a.Import(ctx, &taskv1.ImportRequest{Export: exc.GetExport()}); err != nil {
		t.Fatalf("an op 4 minutes ahead: %v", err)
	}
}

// A repository-scoped tasks.write caller is refused for roles.
func TestRoleWritesNeedUnscopedGrant(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	tok := ""
	var ok bool
	srv := NewServer(st, nil).WithRoleView(func(context.Context) bool { return ok })
	ok = true
	out, err := srv.ClaimRole(ctx, claim(t, "s-one"))
	if err != nil {
		t.Fatal(err)
	}
	tok = out.GetToken()
	ok = false
	calls := map[string]func() error{
		"claim": func() error { _, err := srv.ClaimRole(ctx, claim(t, "s-two")); return err },
		"note": func() error {
			_, err := srv.NoteRole(ctx, &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "s-one", Kind: "note", Text: "x", Token: tok, Epoch: 1})
			return err
		},
		"release": func() error {
			_, err := srv.ReleaseRole(ctx, &taskv1.ReleaseRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tok, Epoch: 1})
			return err
		},
		"takeover": func() error {
			_, err := srv.TakeOverRole(ctx, &taskv1.TakeOverRoleRequest{Claim: claim(t, "s-two"), Reason: "x"})
			return err
		},
	}
	for name, call := range calls {
		if err := call(); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s by a scoped caller = %v", name, err)
		}
	}
	// Nothing changed: the holder still renews.
	ok = true
	if out, err := srv.ClaimRole(ctx, &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tok, Epoch: 1}); err != nil || !out.GetRenewed() {
		t.Fatalf("renew = %v, %v", out, err)
	}
}
