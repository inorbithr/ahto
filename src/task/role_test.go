package task

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testmcp"
)

// fakeNow is a wall clock the test moves.
type fakeNow struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeNow) now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.t }
func (f *fakeNow) add(d time.Duration) {
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.mu.Unlock()
}

func roleStore(t testing.TB, path string, clk *fakeNow) *Store {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "tasks.duckdb")
	}
	st, err := Open(t.Context(), Settings{Path: path}, Options{Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newClock() *fakeNow { return &fakeNow{t: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)} }

// tokens are the lease tokens the tests were given, by test and session label: claim and note send the
// session's latest, as a real client keeps its token.
var tokens sync.Map

type lease struct {
	token string
	epoch int64
}

// sessionOf names a session of one test: tests that run beside each other use the same labels.
func sessionOf(t testing.TB, session string) [2]string {
	name, _, _ := strings.Cut(t.Name(), "/")
	return [2]string{name, session}
}

func leaseOf(t testing.TB, session string) lease {
	v, _ := tokens.Load(sessionOf(t, session))
	l, _ := v.(lease)
	return l
}

func tokenOfSession(t testing.TB, session string) string { return leaseOf(t, session).token }

func epochOfSession(t testing.TB, session string) int64 { return leaseOf(t, session).epoch }

func claim(t testing.TB, session string) *taskv1.ClaimRoleRequest {
	return &taskv1.ClaimRoleRequest{Project: "term", Name: "lead", Session: session, HolderName: "agent " + session, Token: tokenOfSession(t, session), Epoch: epochOfSession(t, session)}
}

func note(t testing.TB, session, kind, text string) *taskv1.NoteRoleRequest {
	return &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: session, Kind: kind, Text: text, Token: tokenOfSession(t, session), Epoch: epochOfSession(t, session)}
}

// claimT is ClaimRole that keeps the token it is given.
func claimT(t testing.TB, st *Store, ctx context.Context, req *taskv1.ClaimRoleRequest) (*taskv1.ClaimRoleResponse, error) {
	out, err := st.ClaimRole(ctx, req)
	if out.GetToken() != "" {
		tokens.Store(sessionOf(t, req.GetSession()), lease{out.GetToken(), out.GetRole().GetLease().GetEpoch()})
	}
	return out, err
}

func takeT(t testing.TB, st *Store, ctx context.Context, req *taskv1.TakeOverRoleRequest) (*taskv1.TakeOverRoleResponse, error) {
	out, err := st.TakeOverRole(ctx, req)
	if out.GetToken() != "" {
		tokens.Store(sessionOf(t, req.GetClaim().GetSession()), lease{out.GetToken(), out.GetRole().GetLease().GetEpoch()})
	}
	return out, err
}

func TestRoleOneHolderThenExpiry(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()

	first, err := claimT(t, st, ctx, claim(t, "s-one"))
	if err != nil || first.GetRole().GetLease().GetEpoch() != 1 || first.GetRenewed() {
		t.Fatalf("first claim = %v, %v", first, err)
	}
	clk.add(40 * time.Second)
	_, err = claimT(t, st, ctx, claim(t, "s-two"))
	if guardOf(err) != ruleRoleHeld || !strings.Contains(err.Error(), "held by agent s-one (session s-one), alive 40s ago") {
		t.Fatalf("second claim while live = %v", err)
	}

	// A renewal pushes the end out and writes no op.
	clk.add(60 * time.Second)
	renewed, err := claimT(t, st, ctx, claim(t, "s-one"))
	if err != nil || !renewed.GetRenewed() || !renewed.GetRole().GetLive() {
		t.Fatalf("renewal = %v, %v", renewed, err)
	}
	if got, _ := st.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead"}); got.GetRole().GetOps() != first.GetRole().GetOps() {
		t.Fatalf("a renewal wrote an op: %d ops, then %d", first.GetRole().GetOps(), got.GetRole().GetOps())
	}
	clk.add(100 * time.Second) // 200 s after the claim, 100 after the renewal
	if _, err := claimT(t, st, ctx, claim(t, "s-two")); guardOf(err) != ruleRoleHeld {
		t.Fatalf("claim 100 s after a renewal = %v", err)
	}

	clk.add(21 * time.Second) // 121 s after the renewal
	took, err := claimT(t, st, ctx, claim(t, "s-two"))
	if err != nil || !took.GetTookOver() || took.GetRole().GetHolder().GetSession() != "s-two" ||
		took.GetRole().GetLease().GetEpoch() != 2 || took.GetRole().GetHop() != 1 {
		t.Fatalf("claim after expiry = %v, %v", took, err)
	}
	// The one that lost it is fenced.
	_, err = st.NoteRole(ctx, note(t, "s-one", "note", "still here"))
	if guardOf(err) != ruleRoleNotHolder {
		t.Fatalf("note by the old holder = %v", err)
	}
}

func TestRoleForcedTakeoverIsLogged(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	if _, err := claimT(t, st, t.Context(), claim(t, "s-one")); err != nil {
		t.Fatal(err)
	}
	owner := metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDPerson, "owner@example.org"))
	if _, err := takeT(t, st, owner, &taskv1.TakeOverRoleRequest{Claim: claim(t, "s-two")}); err == nil {
		t.Fatal("a takeover without a reason was taken")
	}
	out, err := takeT(t, st, owner, &taskv1.TakeOverRoleRequest{Claim: claim(t, "s-two"), Reason: "s-one is stuck"})
	if err != nil || out.GetFromSession() != "s-one" || out.GetRole().GetHolder().GetSession() != "s-two" || !out.GetRole().GetLive() {
		t.Fatalf("takeover = %v, %v", out, err)
	}
	h, err := st.ListHistory(t.Context(), &taskv1.ListHistoryRequest{TaskId: "term/lead", PageSize: 1})
	if err != nil || len(h.GetOps()) != 1 {
		t.Fatalf("history = %v, %v", h, err)
	}
	var b body
	if err := jsonUnmarshal(h.GetOps()[0].GetBody(), &b); err != nil {
		t.Fatal(err)
	}
	ev := b.Role
	if ev == nil || ev.Event != "takeover" || ev.Person != "owner@example.org" || ev.From != "s-one" || ev.By != "s-two" || ev.Reason != "s-one is stuck" || ev.Epoch != 2 {
		t.Fatalf("takeover event = %+v", ev)
	}
	// The loser's next write names who holds the role.
	if _, err := st.NoteRole(t.Context(), note(t, "s-one", "note", "x")); guardOf(err) != ruleRoleNotHolder || !strings.Contains(err.Error(), "agent s-two") {
		t.Fatalf("note by the loser = %v", err)
	}
}

func TestRoleLogSurvivesRestartAndReadsBack(t *testing.T) {
	t.Parallel()
	clk := newClock()
	path := filepath.Join(t.TempDir(), "tasks.duckdb")
	st, err := Open(t.Context(), Settings{Path: path}, Options{Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := claimT(t, st, ctx, claim(t, "s-one")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*taskv1.NoteRoleRequest{
		{Kind: "objective", Key: "o-1", Text: "ship the role record"},
		{Kind: "decision", Key: "d-1", Text: "lease is 120 s", Why: "three missed beats"},
		{Kind: "pending", Key: "p-1", Text: "ask the owner about the merge", State: "blocked", BlockedOn: "apr_123", Refs: []*taskv1.RoleRef{{Kind: "ask", Ref: "apr_123"}}},
		{Kind: "pending", Key: "p-2", Text: "write the docs", State: "ready"},
		{Kind: "done", Key: "p-2", Text: "docs written", Refs: []*taskv1.RoleRef{{Kind: "pr", Ref: "#1"}}},
		{Kind: "note", Key: "n-1", Text: "temporary"},
		{Kind: "drop", Key: "n-1"},
	} {
		n.Project, n.Name, n.Session, n.Token, n.Epoch = "term", "lead", "s-one", tokenOfSession(t, "s-one"), epochOfSession(t, "s-one")
		if _, err := st.NoteRole(ctx, n); err != nil {
			t.Fatalf("note %s: %v", n.Kind, err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// The next session starts after the lease ran out, on a node that restarted.
	clk.add(10 * time.Minute)
	st2 := roleStore(t, path, clk)
	got, err := st2.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead"})
	if err != nil {
		t.Fatal(err)
	}
	r := got.GetRole()
	if r.GetHolder().GetSession() != "s-one" || r.GetLive() || !strings.Contains(got.GetSummary(), "lapsed") {
		t.Fatalf("role after restart = %v / %q", r, got.GetSummary())
	}
	var keys []string
	for _, e := range r.GetEntries() {
		keys = append(keys, e.GetKind()+"/"+e.GetKey())
	}
	// done closed pending p-2; drop removed n-1.
	if want := "objective/o-1 decision/d-1 pending/p-1 done/p-2"; strings.Join(keys, " ") != want {
		t.Fatalf("entries = %q, want %q", strings.Join(keys, " "), want)
	}
	if e := r.GetEntries()[2]; e.GetBlockedOn() != "apr_123" || e.GetBy() != "s-one" || e.GetEpoch() != 1 {
		t.Fatalf("pending entry = %v", e)
	}
	next, err := claimT(t, st2, ctx, claim(t, "s-two"))
	if err != nil || !next.GetTookOver() || len(next.GetRole().GetEntries()) != 4 {
		t.Fatalf("next holder = %v, %v", next, err)
	}
}

func TestRoleRestartKeepsARenewedLease(t *testing.T) {
	t.Parallel()
	clk := newClock()
	path := filepath.Join(t.TempDir(), "tasks.duckdb")
	st, err := Open(t.Context(), Settings{Path: path}, Options{Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claimT(t, st, t.Context(), claim(t, "s-one")); err != nil {
		t.Fatal(err)
	}
	clk.add(100 * time.Second)
	if _, err := claimT(t, st, t.Context(), claim(t, "s-one")); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	clk.add(100 * time.Second)
	st2 := roleStore(t, path, clk)
	if _, err := claimT(t, st2, t.Context(), claim(t, "s-two")); guardOf(err) != ruleRoleHeld {
		t.Fatalf("claim 100 s after a renewal that a restart came between = %v", err)
	}
}

func TestRoleLogNeverKeepsASecret(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	if _, err := claimT(t, st, ctx, claim(t, "s-one")); err != nil {
		t.Fatal(err)
	}
	// Built at run time: the repository's own secret scan reads this file too.
	token := "ghp_" + "R4tY8uI2oP6a" + "S9dF3gH7jK1l" + "Z5xC0vB8nM2q"
	pw := "t7Kq9Zx" + "W2mRvB5n" + "Lc8Yd3Pf"
	lines := []string{
		"pushed with " + token + " and it worked",
		"AWS_SECRET_ACCESS_KEY=" + pw,
		"password: " + pw,
		"Authorization: Bearer " + token,
	}
	for _, l := range lines {
		out, err := st.NoteRole(ctx, note(t, "s-one", "note", l))
		if err != nil {
			t.Fatal(err)
		}
		if !out.GetMasked() {
			t.Errorf("%q was not masked: %q", l, out.GetEntry().GetText())
		}
	}
	out, err := st.NoteRole(ctx, &taskv1.NoteRoleRequest{Project: "term", Name: "lead", Session: "s-one", Kind: "decision", Token: tokenOfSession(t, "s-one"), Epoch: epochOfSession(t, "s-one"),
		Text: "use the vault", Why: "the token was " + token, Refs: []*taskv1.RoleRef{{Kind: "commit", Ref: "abc1234", Title: "uses " + token}}})
	if err != nil || !out.GetMasked() {
		t.Fatalf("why and a reference title: %v, %v", out, err)
	}
	ex, err := st.Export(ctx, &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range ex.GetExport().GetOps() {
		for _, s := range []string{token, pw} {
			if strings.Contains(o.GetBody(), s) {
				t.Fatalf("op %s keeps a secret: %s", o.GetOpId(), o.GetBody())
			}
		}
	}
	// What is not a secret stays as written, and a long text is cut.
	ok, _ := st.NoteRole(ctx, note(t, "s-one", "done", "merged abc1234567 as PR #12"))
	if ok.GetMasked() || ok.GetEntry().GetText() != "merged abc1234567 as PR #12" {
		t.Fatalf("plain text changed: %v", ok)
	}
	long, _ := st.NoteRole(ctx, note(t, "s-one", "note", strings.Repeat("word ", 200)))
	if n := len([]rune(long.GetEntry().GetText())); n != 400 {
		t.Fatalf("text is %d characters", n)
	}
}

func TestRoleRefusals(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	if _, err := st.NoteRole(ctx, note(t, "s-one", "note", "x")); guardOf(err) != ruleRoleNotHolder {
		t.Fatalf("note on a role nobody holds = %v", err)
	}
	if _, err := claimT(t, st, ctx, claim(t, "s-one")); err != nil {
		t.Fatal(err)
	}
	stale := note(t, "s-one", "note", "x")
	stale.Epoch = 9
	if _, err := st.NoteRole(ctx, stale); guardOf(err) != ruleRoleStale {
		t.Fatalf("a note at the wrong epoch = %v", err)
	}
	for _, bad := range []*taskv1.NoteRoleRequest{note(t, "s-one", "poem", "x"), note(t, "s-one", "note", ""), {Project: "term", Name: "lead", Session: "s-one", Kind: "drop"},
		{Project: "term", Name: "lead", Session: "s-one", Kind: "pending", Text: "x", State: "someday"}} {
		if _, err := st.NoteRole(ctx, bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	if _, err := claimT(t, st, ctx, &taskv1.ClaimRoleRequest{Project: "a/b", Name: "lead", Session: "s"}); err == nil {
		t.Error("a slash in the project was accepted")
	}
	if _, err := st.ReleaseRole(ctx, &taskv1.ReleaseRoleRequest{Project: "term", Name: "lead", Session: "s-two"}); guardOf(err) != ruleRoleNotHolder {
		t.Fatalf("release by a stranger = %v", err)
	}
	if _, err := st.ReleaseRole(ctx, &taskv1.ReleaseRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tokenOfSession(t, "s-one"), Epoch: epochOfSession(t, "s-one")}); err != nil {
		t.Fatal(err)
	}
	// Released: the next claim needs no expiry, and is not a takeover.
	out, err := claimT(t, st, ctx, claim(t, "s-two"))
	if err != nil || out.GetTookOver() || out.GetRole().GetLease().GetEpoch() != 2 {
		t.Fatalf("claim after release = %v, %v", out, err)
	}
}

func TestRoleOpsTravelAndRebuildTheLease(t *testing.T) {
	t.Parallel()
	clk := newClock()
	src := roleStore(t, "", clk)
	ctx := t.Context()
	if _, err := claimT(t, src, ctx, claim(t, "s-one")); err != nil {
		t.Fatal(err)
	}
	if _, err := src.NoteRole(ctx, note(t, "s-one", "decision", "keep it small")); err != nil {
		t.Fatal(err)
	}
	// A role is no task: no list of work holds it.
	if l, _ := src.ListTasks(ctx, &taskv1.ListTasksRequest{PageSize: 10}); len(l.GetTasks()) != 0 {
		t.Fatalf("a role shows as a task: %v", l.GetTasks())
	}
	ex, err := src.Export(ctx, &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	dst := roleStore(t, "", clk)
	if _, err := dst.Import(ctx, &taskv1.ImportRequest{Export: ex.GetExport()}); err != nil {
		t.Fatal(err)
	}
	got, err := dst.GetRole(ctx, &taskv1.GetRoleRequest{Project: "term", Name: "lead"})
	if err != nil || got.GetRole().GetHolder().GetSession() != "s-one" || len(got.GetRole().GetEntries()) != 1 || !got.GetRole().GetLive() {
		t.Fatalf("imported role = %v, %v", got, err)
	}
	// The ops are as checked on import: a changed role event is refused.
	bad := ex.GetExport()
	bad.Ops[1].Body = strings.Replace(bad.Ops[1].GetBody(), `"event":"note"`, `"event":"crown"`, 1)
	if _, err := roleStore(t, "", clk).Import(ctx, &taskv1.ImportRequest{Export: bad}); err == nil {
		t.Fatal("a changed role op was imported")
	}
}

// Many sessions claim at once: exactly one holds.
func TestRoleOneWinnerUnderRace(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := claimT(t, st, t.Context(), claim(t, string(rune('a'+i)))); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d sessions won the role", won)
	}
}

// The hot path is the holder's heartbeat (a claim by the session that holds the role,
// every RoleRenew) and its notes; AddComment is the nearest write that exists without a
// role, so the notes are read against it.
func BenchmarkRoleRenew(b *testing.B) {
	clk := newClock()
	st := roleStore(b, "", clk)
	if _, err := claimT(b, st, b.Context(), claim(b, "s-one")); err != nil {
		b.Fatal(err)
	}
	req := claim(b, "s-one") // with the token the claim gave
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.ClaimRole(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRoleNote(b *testing.B) {
	clk := newClock()
	st := roleStore(b, "", clk)
	if _, err := claimT(b, st, b.Context(), claim(b, "s-one")); err != nil {
		b.Fatal(err)
	}
	req := note(b, "s-one", "note", "short state line with a pull request #12")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.NoteRole(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAddCommentBaseline(b *testing.B) {
	st := openStore(b)
	t := add(b, st, "", "project")
	req := &taskv1.AddCommentRequest{TaskId: t.GetId(), Text: "short state line with a pull request #12"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.AddComment(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRoleGet100(b *testing.B) { benchRoleGet(b, 0) }

// BenchmarkRoleGet100Children20 is the same read of a role with 20 child roles.
func BenchmarkRoleGet100Children20(b *testing.B) { benchRoleGet(b, 20) }

func benchRoleGet(b *testing.B, children int) {
	clk := newClock()
	st := roleStore(b, "", clk)
	if _, err := claimT(b, st, b.Context(), claim(b, "s-one")); err != nil {
		b.Fatal(err)
	}
	for i := range children {
		c := &taskv1.ClaimRoleRequest{Project: "term", Name: fmt.Sprintf("w%d", i), Session: fmt.Sprintf("c%d", i), Parent: "term/lead"}
		if _, err := st.ClaimRole(b.Context(), c); err != nil {
			b.Fatal(err)
		}
	}
	for i := range 100 {
		n := note(b, "s-one", "note", "line")
		n.Key = "n-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		if _, err := st.NoteRole(b.Context(), n); err != nil {
			b.Fatal(err)
		}
	}
	req := &taskv1.GetRoleRequest{Project: "term", Name: "lead"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.GetRole(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}

// Over MCP: two sessions claim a role, the second is refused with who holds it, the holder
// writes the log, and the next reader gets it back.
func TestRoleOverMCP(t *testing.T) {
	t.Parallel()
	local, err := NewServer(openStore(t), nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	hs := httptest.NewServer(g.Router())
	t.Cleanup(hs.Close)
	session := testmcp.Session(t, hs.URL+"/mcp", nil)
	call := func(tool string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || len(res.Content) == 0 {
			t.Fatalf("%s %v: %v", tool, args, err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	out, bad := call("task_claim_role", map[string]any{"project": "term", "name": "lead", "session": "s-one", "holder_name": "Lead"})
	var claimed struct{ Token string }
	if bad || json.Unmarshal([]byte(out), &claimed) != nil || len(claimed.Token) != 64 {
		t.Fatalf("claim: %v %s", bad, out)
	}
	if out, bad := call("task_claim_role", map[string]any{"project": "term", "name": "lead", "session": "s-two"}); !bad || !strings.Contains(out, "held by Lead (session s-one), alive") {
		t.Fatalf("second claim: %v %s", bad, out)
	}
	if out, bad := call("task_note_role", map[string]any{"project": "term", "name": "lead", "session": "s-one", "kind": "pending", "key": "p-1",
		"text": "wait for apr_123", "state": "blocked", "blocked_on": "apr_123", "token": claimed.Token, "epoch": 1}); bad {
		t.Fatalf("note: %s", out)
	}
	if out, bad := call("task_get_role", map[string]any{"project": "term", "name": "lead"}); bad || !strings.Contains(out, "apr_123") || !strings.Contains(out, "held by Lead") || strings.Contains(out, claimed.Token) {
		t.Fatalf("get: %v %s", bad, out)
	}
}

func claimUnder(t testing.TB, st *Store, name, session, parent string) (*taskv1.ClaimRoleResponse, error) {
	return claimT(t, st, context.Background(), &taskv1.ClaimRoleRequest{Project: "term", Name: name, Session: session, HolderName: "agent " + session, Parent: parent,
		Token: tokenOfSession(t, session), Epoch: epochOfSession(t, session)})
}

func childrenOf(t *testing.T, st *Store, name string, subtree bool) *taskv1.GetRoleResponse {
	t.Helper()
	out, err := st.GetRole(t.Context(), &taskv1.GetRoleRequest{Project: "term", Name: name, Subtree: subtree})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRoleParentAndChildren(t *testing.T) {
	t.Parallel()
	clk := newClock()
	path := filepath.Join(t.TempDir(), "tasks.duckdb")
	st := roleStore(t, path, clk)
	ctx := t.Context()
	if _, err := claimT(t, st, ctx, claim(t, "lead-1")); err != nil {
		t.Fatal(err)
	}
	// Two workers under the lead, one grandchild under the first.
	if out, err := claimUnder(t, st, "w1", "p-w1", "term/lead"); err != nil || out.GetRole().GetParent() != "term/lead" {
		t.Fatalf("claim with parent = %v, %v", out, err)
	}
	clk.add(10 * time.Second)
	if _, err := claimUnder(t, st, "w2", "p-w2", "term/lead"); err != nil {
		t.Fatal(err)
	}
	if _, err := claimUnder(t, st, "sub1", "p-sub1", "term/w1"); err != nil {
		t.Fatal(err)
	}
	clk.add(5 * time.Second)
	n := &taskv1.NoteRoleRequest{Project: "term", Name: "w1", Session: "p-w1", Kind: "note", Text: "going", Token: tokenOfSession(t, "p-w1"), Epoch: epochOfSession(t, "p-w1")}
	if _, err := st.NoteRole(ctx, n); err != nil {
		t.Fatal(err)
	}

	got := childrenOf(t, st, "lead", false).GetRole().GetChildren()
	if len(got) != 2 || got[0].GetRole() != "term/w1" || got[1].GetRole() != "term/w2" || got[0].GetHolderName() != "agent p-w1" || !got[0].GetLive() || got[0].GetDepth() != 1 {
		t.Fatalf("direct children = %v", got)
	}
	if !got[0].GetLastNoteAt().AsTime().Equal(clk.now()) || got[1].GetLastNoteAt() != nil {
		t.Fatalf("last note times = %v, %v", got[0].GetLastNoteAt(), got[1].GetLastNoteAt())
	}
	if all := childrenOf(t, st, "lead", true).GetRole().GetChildren(); len(all) != 3 || all[1].GetRole() != "term/sub1" || all[1].GetDepth() != 2 || all[1].GetParent() != "term/w1" {
		t.Fatalf("subtree = %v", all)
	}
	if kids := childrenOf(t, st, "w2", false).GetRole().GetChildren(); len(kids) != 0 {
		t.Fatalf("a leaf has children %v", kids)
	}

	// Lease expiry shows on the children: w1 renewed nothing since its claim.
	clk.add(2 * time.Minute)
	if _, err := claimUnder(t, st, "w2", "p-w2", ""); err != nil { // renews w2
		t.Fatal(err)
	}
	got = childrenOf(t, st, "lead", false).GetRole().GetChildren()
	if got[0].GetLive() || !got[1].GetLive() || got[0].GetHolderName() == "" {
		t.Fatalf("lease state of children after 2 min = %v", got)
	}

	// The parent survives a restart (the rows are rebuilt from the ops when absent).
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = roleStore(t, path, clk)
	if r := childrenOf(t, st, "w1", false).GetRole(); r.GetParent() != "term/lead" || len(r.GetChildren()) != 1 {
		t.Fatalf("after restart: parent %q, children %v", r.GetParent(), r.GetChildren())
	}
}

func TestRoleParentRefusals(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	ctx := t.Context()
	if _, err := claimUnder(t, st, "w1", "p-w1", "term/ghost"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("unknown parent = %v", err)
	}
	if got := childrenOf(t, st, "w1", false).GetRole(); got.GetLease().GetEpoch() != 0 {
		t.Fatalf("a refused claim took the role: %v", got)
	}
	for _, bad := range []string{"lead", "term/", "/lead", "a/b/c"} {
		if _, err := claimUnder(t, st, "w1", "p-w1", bad); err == nil {
			t.Errorf("parent %q accepted", bad)
		}
	}
	if _, err := claimT(t, st, ctx, claim(t, "lead-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := claimUnder(t, st, "self", "p-self", "term/self"); err == nil {
		t.Fatal("a role under itself was accepted")
	}
	// lead -> w1 -> w2, then lead names w2 as its parent: a cycle.
	if _, err := claimUnder(t, st, "w1", "p-w1", "term/lead"); err != nil {
		t.Fatal(err)
	}
	if _, err := claimUnder(t, st, "w2", "p-w2", "term/w1"); err != nil {
		t.Fatal(err)
	}
	clk.add(3 * time.Minute) // lead's lease lapses, its next claim is a new one
	cyc := claim(t, "lead-2")
	cyc.Parent = "term/w2"
	if _, err := st.ClaimRole(ctx, cyc); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle = %v", err)
	}
	if r := childrenOf(t, st, "lead", false).GetRole(); r.GetParent() != "" || r.GetHolder().GetSession() != "lead-1" {
		t.Fatalf("a refused cycle changed the role: %v", r)
	}
}

func TestRoleParentIsKeptNotMoved(t *testing.T) {
	t.Parallel()
	clk := newClock()
	st := roleStore(t, "", clk)
	for _, n := range []string{"a", "b"} {
		if _, err := st.ClaimRole(t.Context(), &taskv1.ClaimRoleRequest{Project: "term", Name: n, Session: "s-" + n}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := claimUnder(t, st, "w", "p-w", "term/a"); err != nil {
		t.Fatal(err)
	}
	// A renewal with another parent is refused; the same one, or none, is fine.
	if _, err := claimUnder(t, st, "w", "p-w", "term/b"); err == nil || !strings.Contains(err.Error(), "not moved") {
		t.Fatalf("renewal with another parent = %v", err)
	}
	if _, err := claimUnder(t, st, "w", "p-w", "term/a"); err != nil {
		t.Fatal(err)
	}
	// A later holder, after expiry: another parent is refused, none keeps the first.
	clk.add(3 * time.Minute)
	if _, err := claimUnder(t, st, "w", "p-w2", "term/b"); err == nil || !strings.Contains(err.Error(), "not moved") {
		t.Fatalf("new holder with another parent = %v", err)
	}
	if out, err := claimUnder(t, st, "w", "p-w2", ""); err != nil || out.GetRole().GetParent() != "term/a" {
		t.Fatalf("new holder with no parent = %v, %v", out, err)
	}
}

func TestRoleRenewalGivesAParentToAParentlessRole(t *testing.T) {
	t.Parallel()
	clk := newClock()
	path := filepath.Join(t.TempDir(), "tasks.duckdb")
	st := roleStore(t, path, clk)
	for _, n := range []string{"a", "b"} {
		if _, err := st.ClaimRole(t.Context(), &taskv1.ClaimRoleRequest{Project: "term", Name: n, Session: "s-" + n}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := claimUnder(t, st, "w", "p-w", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := claimUnder(t, st, "w", "p-w", "term/ghost"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("renewal naming an unknown parent = %v", err)
	}
	out, err := claimUnder(t, st, "w", "p-w", "term/a")
	if err != nil || !out.GetRenewed() || out.GetRole().GetParent() != "term/a" {
		t.Fatalf("renewal with a parent = %v, %v", out, err)
	}
	if _, err := claimUnder(t, st, "w", "p-w", "term/b"); err == nil || !strings.Contains(err.Error(), "not moved") {
		t.Fatalf("renewal naming another parent = %v", err)
	}
	if kids := childrenOf(t, st, "a", false).GetRole().GetChildren(); len(kids) != 1 || kids[0].GetRole() != "term/w" {
		t.Fatalf("children of a = %v", kids)
	}
	// The ops alone give the same parent.
	ops, err := st.ops(t.Context(), roleOpsQuery, "term/w")
	if err != nil {
		t.Fatal(err)
	}
	if got := foldRole(ops, clk.now()).state.Parent; got != "term/a" {
		t.Fatalf("parent folded from the ops = %q", got)
	}
}

// A log at its limit refuses the next line as role_full, whoever holds the role: the
// counts only go up. The lease row is set just short of the limit, not written up to it.
func TestRoleFull(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := roleStore(t, "", newClock())
	first, err := claimT(t, st, ctx, claim(t, "s-one"))
	if err != nil {
		t.Fatal(err)
	}
	const key = keyRolePrefix + "term/lead"
	raw, err := st.info(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	var rs roleState
	if err := json.Unmarshal([]byte(raw), &rs); err != nil {
		t.Fatal(err)
	}
	rs.Notes, rs.Lessons = roleEntriesMax-2, 1
	full, err := json.Marshal(rs)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.setInfo(ctx, st.db.DB, key, string(full)); err != nil {
		t.Fatal(err)
	}
	add := func(session string, epoch int64) error {
		req := note(t, session, "note", "a line")
		req.Epoch, req.Token = epoch, tokenOfSession(t, session)
		_, err := st.NoteRole(ctx, req)
		return err
	}
	refused := func(err error) {
		t.Helper()
		if status.Code(err) != codes.InvalidArgument || guardOf(err) != ruleRoleFull || !strings.Contains(err.Error(), "holds 20000 lines") {
			t.Fatalf("a note on a full log: %v", err)
		}
	}
	epoch := first.GetRole().GetLease().GetEpoch()
	if err := add("s-one", epoch); err != nil {
		t.Fatalf("the last line: %v", err)
	}
	refused(add("s-one", epoch))

	if _, err := st.ReleaseRole(ctx, &taskv1.ReleaseRoleRequest{Project: "term", Name: "lead", Session: "s-one", Token: tokenOfSession(t, "s-one"), Epoch: epoch}); err != nil {
		t.Fatal(err)
	}
	next, err := claimT(t, st, ctx, claim(t, "s-two"))
	if err != nil {
		t.Fatal(err)
	}
	refused(add("s-two", next.GetRole().GetLease().GetEpoch()))
}
