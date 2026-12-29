package task

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// peerNode is a store whose peer id is its public key, as a libp2p id holds one.
type peerNode struct {
	*Store
	key  ed25519.PrivateKey
	path string
	clk  *fakeNow
}

func verifyTest(id string, msg, sig []byte) error {
	pub, err := hex.DecodeString(strings.TrimPrefix(id, "key-"))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return ErrNoKey
	}
	if !ed25519.Verify(pub, msg, sig) {
		return errors.New("the signature is missing or wrong")
	}
	return nil
}

func (n *peerNode) open(t *testing.T) {
	t.Helper()
	o := Options{Now: n.clk.now, Verify: verifyTest}
	if n.key != nil {
		o.PeerID = "key-" + hex.EncodeToString(n.key.Public().(ed25519.PublicKey))
		o.Sign = func(msg []byte) ([]byte, error) { return ed25519.Sign(n.key, msg), nil }
	}
	st, err := Open(t.Context(), Settings{Path: n.path, Limits: duckdb.StoreLimits{Threads: 2}}, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// Many stores are open at once, and DuckDB starts four of these threads for each core.
	if _, err := st.db.ExecContext(t.Context(), `SET GLOBAL async_threads = 2`); err != nil {
		t.Fatal(err)
	}
	n.Store = st
}

// nodeWith is a new node with this seed's key, or without a key for "".
func nodeWith(t *testing.T, clk *fakeNow, seed string) *peerNode {
	t.Helper()
	n := &peerNode{path: filepath.Join(t.TempDir(), "tasks.duckdb"), clk: clk}
	if seed != "" {
		n.key = ed25519.NewKeyFromSeed([]byte(fmt.Sprintf("%-32s", seed)))
	}
	n.open(t)
	return n
}

func (n *peerNode) all(t *testing.T) *taskv1.TaskExport {
	t.Helper()
	ex, err := n.Export(t.Context(), &taskv1.ExportRequest{IncludePrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	return ex.GetExport()
}

func (n *peerNode) take(t *testing.T, ex *taskv1.TaskExport) *taskv1.ImportResponse {
	t.Helper()
	r, err := n.Import(t.Context(), &taskv1.ImportRequest{Export: ex})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (n *peerNode) fold(t *testing.T) *roleFold {
	t.Helper()
	ops, err := n.ops(t.Context(), roleOpsQuery, "term/lead")
	if err != nil {
		t.Fatal(err)
	}
	return foldRole(ops, n.wall())
}

func (n *peerNode) keyed(t *testing.T, session, kind, key, text string) *taskv1.RoleEntry {
	t.Helper()
	req := note(t, session, kind, text)
	req.Key = key
	r, err := n.NoteRole(t.Context(), req)
	if err != nil {
		t.Fatalf("%s %s: %v", kind, key, err)
	}
	return r.GetEntry()
}

func (n *peerNode) seat(t *testing.T, session string) {
	t.Helper()
	if _, err := claimT(t, n.Store, t.Context(), claim(t, session)); err != nil {
		t.Fatal(err)
	}
}

func (n *peerNode) forget(t *testing.T, session, key string) map[string]int32 {
	t.Helper()
	gone, err := n.forgetKey(t.Context(), "term", "lead", key, tokenOfSession(t, session), epochOfSession(t, session), false)
	if err != nil {
		t.Fatal(err)
	}
	return gone
}

// holds says whether any row of the log has the words.
func (n *peerNode) holds(t *testing.T, words string) bool {
	t.Helper()
	var c int
	if err := n.db.QueryRowContext(t.Context(), `SELECT count(*) FROM task_ops WHERE contains(CAST(body AS VARCHAR), ?)`, words).Scan(&c); err != nil {
		t.Fatal(err)
	}
	return c > 0
}

func clone(ex *taskv1.TaskExport) *taskv1.TaskExport { return proto.Clone(ex).(*taskv1.TaskExport) }

// The record adds up to the same after a forget, here and in an empty store that reads the
// backup, with no entry of the key: also where the key was changed, dropped or done.
func TestForgetKeepsTheFold(t *testing.T) {
	t.Parallel()
	for name, write := range map[string]func(n *peerNode){
		"changed": func(n *peerNode) {
			n.keyed(t, "s1", "decision", "k", "secret one")
			n.keyed(t, "s1", "decision", "k", "secret two")
		},
		"dropped": func(n *peerNode) {
			n.keyed(t, "s1", "decision", "k", "secret one")
			n.keyed(t, "s1", "drop", "k", "")
		},
		"done": func(n *peerNode) {
			n.keyed(t, "s1", "pending", "k", "secret one")
			n.keyed(t, "s1", "done", "k", "secret two")
		},
	} {
		t.Run(name, func(t *testing.T) {
			clk := newClock()
			n := nodeWith(t, clk, "a")
			n.seat(t, "s1")
			n.keyed(t, "s1", "note", "stays", "kept words")
			clk.add(100 * time.Second)
			write(n)
			// A claim of another node inside the lease that those notes renewed: it lost.
			clk.add(50 * time.Second)
			other := nodeWith(t, clk, "b")
			lost, err := other.newOp("term/lead", "comment", &body{Text: "claimed by s2", Role: &roleEvent{Event: "claim", By: "s2", Epoch: 2}})
			if err != nil {
				t.Fatal(err)
			}
			n.take(t, &taskv1.TaskExport{Format: Format, Ops: []*taskv1.Op{lost.proto()}})
			clk.add(time.Second)

			before := n.fold(t)
			if before.state.Holder.Session != "s1" {
				t.Fatalf("the late claim took the role: %+v", before.state)
			}
			n.forget(t, "s1", "k")
			if n.holds(t, "secret") {
				t.Error("the log has the words")
			}
			back := nodeWith(t, clk, "a") // the same key, an empty store: only the fold decides
			if r := back.take(t, n.all(t)); r.GetLeftOut() != 0 {
				t.Errorf("%d ops left out of the own backup", r.GetLeftOut())
			}
			for where, f := range map[string]*roleFold{"here": n.fold(t), "read back": back.fold(t)} {
				if fmt.Sprint(*f.state.Holder) != fmt.Sprint(*before.state.Holder) || f.state.Epoch != before.state.Epoch || f.state.Notes != before.state.Notes ||
					f.state.Lessons != before.state.Lessons || !f.state.Seen.Equal(before.state.Seen) || !f.state.NoteAt.Equal(before.state.NoteAt) || f.ops != before.ops {
					t.Errorf("%s: %+v (%d ops), before %+v (%d ops)", where, f.state, f.ops, before.state, before.ops)
				}
				if got := slices.Sorted(maps.Keys(f.entries)); !slices.Equal(got, []string{"note/stays"}) {
					t.Errorf("%s: entries %q", where, got)
				}
			}
			if e := n.keyed(t, "s1", "note", "", "after"); e.GetKey() != fmt.Sprintf("note-%d", before.state.Notes+1) {
				t.Errorf("the next key is %s after %d notes", e.GetKey(), before.state.Notes)
			}
			if e := n.keyed(t, "s1", "decision", "k", "a new one"); e.GetKey() != "k" || n.fold(t).entries["decision/k"] == nil {
				t.Error("the key cannot be used again")
			}
		})
	}
}

func TestForgetWhoAndWhat(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "a")
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "k", "secret")
	n.keyed(t, "s1", "note", "k", "secret too")
	tok, ep := tokenOfSession(t, "s1"), epochOfSession(t, "s1")
	for name, c := range map[string]struct {
		key, token string
		epoch      int64
		admin      bool
		want       codes.Code
	}{
		"nobody":                  {"k", "", ep, false, codes.FailedPrecondition},
		"a wrong token":           {"k", "x", ep, false, codes.FailedPrecondition},
		"a wrong token and admin": {"k", "x", ep, true, codes.FailedPrecondition},
		"an old epoch":            {"k", tok, ep - 1, false, codes.FailedPrecondition},
		"no key":                  {"", tok, ep, false, codes.InvalidArgument},
		"a key nobody used":       {"other", tok, ep, false, codes.NotFound},
	} {
		if _, err := n.forgetKey(t.Context(), "term", "lead", c.key, c.token, c.epoch, c.admin); status.Code(err) != c.want {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if !n.holds(t, "secret") {
		t.Fatal("a refused forget took the words")
	}
	seen := n.fold(t).state.Seen
	row, _ := n.info(t.Context(), keyRolePrefix+"term/lead")
	clk.add(60 * time.Second)
	gone, err := n.forgetKey(t.Context(), "term", "lead", "k", "", 0, true)
	if err != nil || len(gone) != 2 || gone["decision"] != 1 || gone["note"] != 1 {
		t.Fatalf("the admin's forget: %v, %v", gone, err)
	}
	if now, _ := n.info(t.Context(), keyRolePrefix+"term/lead"); now != row || !n.fold(t).state.Seen.Equal(seen) {
		t.Error("a forget changed the lease")
	}
	if n.holds(t, "secret") {
		t.Error("the log has the words")
	}
	if at, _ := n.info(t.Context(), keyRewrite); at == "" {
		t.Error("no mark that the file has to be written anew")
	}
}

// One event has a bound; a key with more notes gets more events.
func TestForgetManyNotes(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "a")
	n.seat(t, "s1")
	for range forgetMax + 1 {
		n.keyed(t, "s1", "note", "k", "secret")
	}
	notes := n.fold(t).state.Notes
	if gone := n.forget(t, "s1", "k"); gone["note"] != forgetMax+1 {
		t.Errorf("forgot %v", gone)
	}
	events, err := n.ops(t.Context(), forgetOpsQuery)
	if err != nil || len(events) != 2 || n.holds(t, "secret") || n.fold(t).state.Notes != notes {
		t.Errorf("%d events, %d notes of %d, %v", len(events), n.fold(t).state.Notes, notes, err)
	}
	back := nodeWith(t, clk, "a")
	back.take(t, n.all(t))
	if got := back.fold(t).state.Notes; got != notes {
		t.Errorf("read back %d notes of %d", got, notes)
	}
}

// Whichever comes first, the forget or an older export with the words, the words go.
func TestForgetImportBothOrders(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "a")
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "k", "secret")
	old := n.all(t)
	n.forget(t, "s1", "k")
	now := n.all(t)
	for name, order := range map[string][]*taskv1.TaskExport{"words first": {old, now}, "forget first": {now, old}, "again": {now, now}} {
		c := nodeWith(t, clk, "c")
		for _, ex := range order {
			c.take(t, clone(ex))
		}
		if at, _ := c.info(t.Context(), keyRewrite); c.holds(t, "secret") || at == "" || c.fold(t).state.Notes != 1 || len(c.fold(t).entries) != 0 {
			t.Errorf("%s: words %v, mark %q, %+v", name, c.holds(t, "secret"), at, c.fold(t).state)
		}
	}
	// The event alone, then the note: what an export without the marker would bring.
	c := nodeWith(t, clk, "c")
	only, words := clone(now), clone(old)
	only.Ops = slices.DeleteFunc(only.Ops, func(o *taskv1.Op) bool { return strings.HasPrefix(o.GetBody(), markerStart) })
	c.take(t, only)
	c.take(t, words)
	if c.holds(t, "secret") {
		t.Error("an older export brought the words back")
	}
}

func TestForgetImportRefusals(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "a")
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "k", "secret")
	old := n.all(t)
	n.forget(t, "s1", "k")
	good := n.all(t)
	mark := slices.IndexFunc(good.Ops, func(o *taskv1.Op) bool { return strings.HasPrefix(o.GetBody(), markerStart) })
	event := slices.IndexFunc(good.Ops, func(o *taskv1.Op) bool { return strings.Contains(o.GetBody(), `"event":"forget"`) })
	bad := nodeWith(t, clk, "bad")
	// forged is a forget event in the name of node a, made by somebody else.
	forge := func(o *taskv1.Op, change func(ev *roleEvent), sig func(id string) []byte) {
		f := opFrom(o)
		ev := f.roleEvent()
		if change != nil {
			change(ev)
		}
		b, err := bad.newOp(f.Task, f.Kind, &body{Text: "x", Role: ev})
		if err != nil {
			t.Fatal(err)
		}
		f.Body = b.Body
		f.ID = f.hash()
		f.Sig = sig(f.ID)
		proto.Reset(o)
		proto.Merge(o, f.proto())
	}
	byBad := func(id string) []byte { return ed25519.Sign(bad.key, []byte(id)) }
	byA := func(id string) []byte { return ed25519.Sign(n.key, []byte(id)) }
	refused := []string{"a marker for a task", "no notes named", "one named twice"}
	for name, change := range map[string]func(ex *taskv1.TaskExport){
		"an unsigned forget":      func(ex *taskv1.TaskExport) { ex.Ops[event].Sig = nil },
		"a forged forget":         func(ex *taskv1.TaskExport) { forge(ex.Ops[event], nil, byBad) },
		"an unsigned marker":      func(ex *taskv1.TaskExport) { ex.Ops[mark].Sig = nil },
		"a marker signed by b":    func(ex *taskv1.TaskExport) { ex.Ops[mark].Sig = byBad(ex.Ops[mark].GetOpId()) },
		"a marker's other number": func(ex *taskv1.TaskExport) { ex.Ops[mark].Seq += 100 },
		"a marker's other time":   func(ex *taskv1.TaskExport) { ex.Ops[mark].Hlc = ex.Ops[event].GetHlc() },
		"a marker's other author": func(ex *taskv1.TaskExport) { ex.Ops[mark].PeerId = bad.PeerID() },
		"a marker's other role":   func(ex *taskv1.TaskExport) { ex.Ops[mark].TaskId = "term/other" },
		"a marker for a task":     func(ex *taskv1.TaskExport) { ex.Ops[mark].TaskId = "01MACEFJP8H3ZC382HK6SAGCFJ" },
		"a marker with no forget": func(ex *taskv1.TaskExport) { ex.Ops = slices.Delete(ex.Ops, event, event+1) },
		"another epoch, words new": func(ex *taskv1.TaskExport) {
			ex.Ops[mark] = noteOp(old)
			forge(ex.Ops[event], func(ev *roleEvent) { ev.Forgets[0].Epoch++ }, byA)
		},
		"another kind, words new": func(ex *taskv1.TaskExport) {
			ex.Ops[mark] = noteOp(old)
			forge(ex.Ops[event], func(ev *roleEvent) { ev.Forgets[0].Entry = "note" }, byA)
		},
		"a claim forgotten": func(ex *taskv1.TaskExport) {
			c := opFrom(ex.Ops[0])
			forge(ex.Ops[event], func(ev *roleEvent) {
				ev.Forgets = []forgotten{{ID: c.ID, Peer: c.Peer, Seq: c.Seq, HLC: c.HLC, Entry: "note", By: "s1", Epoch: 1}}
			}, byA)
			ex.Ops[mark] = noteOp(old)
		},
		"no notes named": func(ex *taskv1.TaskExport) { forge(ex.Ops[event], func(ev *roleEvent) { ev.Forgets = nil }, byA) },
		"one named twice": func(ex *taskv1.TaskExport) {
			forge(ex.Ops[event], func(ev *roleEvent) { ev.Forgets = append(ev.Forgets, ev.Forgets[0]) }, byA)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := nodeWith(t, clk, "c")
			ex := clone(good)
			change(ex)
			words := noteOp(ex) != nil
			if slices.Contains(refused, name) {
				if r, err := c.Import(t.Context(), &taskv1.ImportRequest{Export: ex}); status.Code(err) != codes.InvalidArgument || len(c.all(t).GetOps()) != 0 {
					t.Fatalf("taken: %v, %v", r, err)
				}
				return
			}
			r := c.take(t, ex)
			if left := len(ex.GetOps()) - len(c.all(t).GetOps()); int(r.GetLeftOut()) != left || words != (left == 0) {
				t.Errorf("%d ops are not here, the answer says %d", left, r.GetLeftOut())
			}
			if marks := c.markers(t); marks != 0 || c.holds(t, "secret") != words {
				t.Errorf("%d markers taken, words here: %v, in the file: %v", marks, c.holds(t, "secret"), words)
			}
			// The true files still do their work, and in every order.
			if c.take(t, clone(good)); c.holds(t, "secret") {
				t.Error("the true forget does nothing any more")
			}
			if c.take(t, clone(old)); c.holds(t, "secret") || c.markers(t) != 1 {
				t.Errorf("the words came back, %d markers", c.markers(t))
			}
		})
	}
	// The event twice, first with a wrong signature: the right one is stored with its marker.
	d := nodeWith(t, clk, "d")
	twice := clone(good)
	twice.Ops = slices.Insert(twice.Ops, event, proto.Clone(twice.Ops[event]).(*taskv1.Op))
	twice.Ops[event].Sig = nil
	if r := d.take(t, twice); r.GetLeftOut() != 1 || d.markers(t) != 1 || len(d.all(t).GetOps()) != len(good.GetOps()) {
		t.Errorf("an event twice: %v, %d ops of %d", r, len(d.all(t).GetOps()), len(good.GetOps()))
	}
	// The words are stored already, and the event says something else about them.
	c := nodeWith(t, clk, "c")
	c.take(t, clone(old))
	ex := clone(good)
	forge(ex.Ops[event], func(ev *roleEvent) { ev.Forgets[0].Epoch++ }, byA)
	ex.Ops = slices.Delete(ex.Ops, mark, mark+1)
	if c.take(t, ex); !c.holds(t, "secret") {
		t.Error("a forget that says something false took the stored words")
	}
}

// markers is how many notes stand in the log without their words.
func (n *peerNode) markers(t *testing.T) int {
	t.Helper()
	ops, err := n.ops(t.Context(), `SELECT `+opColumns+` FROM task_ops WHERE CAST(body AS VARCHAR) LIKE '{"forgotten":"%'`)
	if err != nil {
		t.Fatal(err)
	}
	return len(ops)
}

// noteOp is the export's note with words.
func noteOp(ex *taskv1.TaskExport) *taskv1.Op {
	for _, o := range ex.GetOps() {
		if strings.Contains(o.GetBody(), "secret") {
			return proto.Clone(o).(*taskv1.Op)
		}
	}
	return nil
}

// A key can have notes of two nodes. The forget takes both here; another node takes it only for
// the notes of its signer, says so, and reads the rest.
func TestForgetNotesOfTwoNodes(t *testing.T) {
	t.Parallel()
	clk := newClock()
	b := nodeWith(t, clk, "b")
	b.seat(t, "s1")
	b.keyed(t, "s1", "decision", "k", "secret of b")
	fromB := b.all(t)
	clk.add(RoleLease + time.Second)
	a := nodeWith(t, clk, "a")
	a.take(t, clone(fromB))
	a.seat(t, "s2")
	a.keyed(t, "s2", "decision", "k", "secret of a")
	if gone := a.forget(t, "s2", "k"); gone["decision"] != 2 || a.holds(t, "secret") {
		t.Fatalf("forgot %v", gone)
	}
	ex := a.all(t)
	back := nodeWith(t, clk, "a")
	if r := back.take(t, clone(ex)); r.GetLeftOut() != 0 || back.fold(t).state.Notes != 2 {
		t.Errorf("own backup: %v, %+v", r, back.fold(t).state)
	}
	c := nodeWith(t, clk, "c")
	if r := c.take(t, clone(ex)); r.GetLeftOut() != 1 || int(r.GetAdded()) != len(ex.GetOps())-1 {
		t.Errorf("a third node: %v of %d ops", r, len(ex.GetOps()))
	}
	for name, order := range map[string][]*taskv1.TaskExport{"b first": {fromB, ex}, "b last": {ex, fromB}} {
		c := nodeWith(t, clk, "c")
		for _, e := range order {
			c.take(t, clone(e))
		}
		if !c.holds(t, "secret of b") || c.holds(t, "secret of a") {
			t.Errorf("%s: b's words %v, a's %v; a may forget only its own", name, c.holds(t, "secret of b"), c.holds(t, "secret of a"))
		}
	}
	if b.take(t, clone(ex)); !b.holds(t, "secret of b") {
		t.Error("a blanked b's note in b's own store")
	}
}

// A node without a key can forget; nobody can check that, so its event blanks nothing elsewhere,
// and its backup is still read.
func TestForgetWithoutAKey(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "")
	n.seat(t, "s1")
	n.keyed(t, "s1", "note", "stays", "kept words")
	n.keyed(t, "s1", "decision", "k", "secret")
	old := n.all(t)
	n.forget(t, "s1", "k")
	now := n.all(t)
	if r := n.take(t, clone(now)); n.holds(t, "secret") || r.GetAdded() != 0 || r.GetLeftOut() != 0 {
		t.Errorf("read back into the same store: %v", r)
	}
	if n.take(t, clone(old)); n.holds(t, "secret") {
		t.Error("the older export brought the words back into the same store")
	}
	c := nodeWith(t, clk, "c")
	if r := c.take(t, clone(now)); r.GetLeftOut() != 2 || !c.holds(t, "kept words") {
		t.Errorf("an empty store: %v", r)
	}
	c = nodeWith(t, clk, "c")
	c.take(t, clone(old))
	if c.take(t, clone(now)); !c.holds(t, "secret") {
		t.Error("a forget nobody can check took the words")
	}
}

// An import stopped between its rows and the blanking is finished when the store opens.
func TestForgetAfterAStoppedImport(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "a")
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "k", "secret")
	old := n.all(t)
	n.forget(t, "s1", "k")
	c := nodeWith(t, clk, "c")
	c.take(t, old)
	for _, p := range n.all(t).GetOps() {
		if o := opFrom(p); o.roleEvent() != nil && o.roleEvent().Event == eventForget {
			if err := insertOp(t.Context(), c.db, o); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(c.setInfo(t.Context(), c.db.DB, keyRebuild, "1"), c.Close()); err != nil {
		t.Fatal(err)
	}
	c.open(t)
	if at, _ := c.info(t.Context(), keyRewrite); c.holds(t, "secret") || at != "" || c.restartHeld(t, "secret") {
		t.Errorf("words %v, mark %q", c.holds(t, "secret"), at)
	}
}

// taskOp is an op of n about a task, and evil what node m can sign about its id: a forget event
// and a marker that both name m as the author.
func taskOp(t *testing.T, n *peerNode, title string) *op {
	t.Helper()
	o, err := n.newOp("01MACEFJP8H3ZC382HK6SAGCFJ", "create", &body{State: "ready", Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func evil(t *testing.T, m *peerNode, victim *op, claimed string) (event, mark *op) {
	t.Helper()
	n := forgotten{ID: victim.ID, Peer: claimed, Seq: 7, HLC: victim.HLC, Entry: "note", By: "m", Epoch: 1}
	event, err := m.newOp("term/evil", "comment", &body{Text: "forgot 1", Role: &roleEvent{Event: eventForget, By: "m", Epoch: 1, Forgets: []forgotten{n}}})
	if err != nil {
		t.Fatal(err)
	}
	return event, &op{ID: victim.ID, Peer: claimed, Seq: 7, HLC: victim.HLC, Task: "term/evil", Kind: "comment", Body: marker(event.ID), Sig: ed25519.Sign(m.key, []byte(victim.ID))}
}

func exportOf(ops ...*op) *taskv1.TaskExport {
	ex := &taskv1.TaskExport{Format: Format}
	for _, o := range ops {
		ex.Ops = append(ex.Ops, o.proto())
	}
	return ex
}

// An op proves its id, a marker does not: another node can keep nobody's op out of a store,
// neither with a marker that takes its id nor with an event that says something else about it.
func TestForgetKeepsNobodyElsesOpOut(t *testing.T) {
	t.Parallel()
	clk := newClock()
	v, m := nodeWith(t, clk, "v"), nodeWith(t, clk, "m")
	v.seat(t, "s1")
	v.keyed(t, "s1", "note", "k", "words of v")
	all := v.all(t).GetOps()
	for what, o := range map[string]*op{"a task": taskOp(t, v, "victim"), "a note": opFrom(all[len(all)-1])} {
		event, mark := evil(t, m, o, m.PeerID())
		asV, _ := evil(t, m, o, v.PeerID())
		for name, files := range map[string][]*taskv1.TaskExport{
			"marker first":         {exportOf(event, mark), exportOf(o)},
			"one file":             {exportOf(event, mark, o)},
			"one file, op first":   {exportOf(o, event, mark)},
			"op first":             {exportOf(o), exportOf(event, mark)},
			"event first":          {exportOf(event), exportOf(o)},
			"event in v's name":    {exportOf(asV), exportOf(o)},
			"event for what is in": {exportOf(o), exportOf(asV)},
		} {
			c := nodeWith(t, clk, "c")
			for _, ex := range files {
				c.take(t, ex)
			}
			got, err := c.ops(t.Context(), `SELECT `+opColumns+` FROM task_ops WHERE op_id = ?`, o.ID)
			if err != nil || len(got) != 1 || !proto.Equal(got[0].proto(), o.proto()) {
				t.Errorf("%s, %s: %+v, %v", what, name, got, err)
			}
			// A stop in the middle finishes with the same test.
			if err := c.applyForgets(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got, err = c.ops(t.Context(), `SELECT `+opColumns+` FROM task_ops WHERE op_id = ?`, o.ID); err != nil || got[0].Body != o.Body {
				t.Errorf("%s, %s: applyForgets took it: %+v, %v", what, name, got, err)
			}
		}
	}
}

// planted is a whole note as any program can write one: the author is only claimed, and the
// signature is m's.
func planted(t *testing.T, m *peerNode, author, key string, seq int64) *op {
	t.Helper()
	o, err := m.newOp("term/lead", "comment", &body{Text: "note " + key, Role: &roleEvent{Event: "note", By: "s1", Epoch: 1, Kind: "note", Key: key, Text: "planted " + key}})
	if err != nil {
		t.Fatal(err)
	}
	o.Peer, o.Seq = author, seq
	o.ID = o.hash()
	o.Sig = ed25519.Sign(m.key, []byte(o.ID))
	return o
}

// about is an event of m about the op o, true but for the change, and the marker that fits it.
func about(t *testing.T, m *peerNode, o *op, change func(n *forgotten)) (event, mark *op) {
	t.Helper()
	n := forgotten{ID: o.ID, Peer: o.Peer, Seq: o.Seq, HLC: o.HLC, Entry: "note", By: "s1", Epoch: 1}
	if change != nil {
		change(&n)
	}
	event, err := m.newOp(o.Task, "comment", &body{Text: "forgot 1", Role: &roleEvent{Event: eventForget, By: "m", Epoch: 1, Forgets: []forgotten{n}}})
	if err != nil {
		t.Fatal(err)
	}
	return event, &op{ID: o.ID, Peer: n.Peer, Seq: n.Seq, HLC: n.HLC, Task: o.Task, Kind: "comment", Body: marker(event.ID), Sig: ed25519.Sign(m.key, []byte(o.ID))}
}

// Whatever an import took, and whatever the owner then forgets: the export of every store reads
// into an empty store, into an empty one of the same node and into every other store, and the
// honest notes arrive. The files are of a node m that lies as well as it can.
func TestForgetKeepsEveryExportReadable(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h, v, m := nodeWith(t, clk, "h"), nodeWith(t, clk, "v"), nodeWith(t, clk, "m")
	h.seat(t, "s1")
	h.keyed(t, "s1", "decision", "mine", "honest words")
	h.keyed(t, "s1", "decision", "gone", "secret")
	before := h.all(t)

	files := map[string][]*taskv1.TaskExport{}
	var keys []string
	for name, author := range map[string]string{"own": h.PeerID(), "known": v.PeerID(), "unknown": "local-0123456789abcdef0123", "liar": m.PeerID()} {
		signed, unsigned := planted(t, m, author, name+"-1", 5000), planted(t, m, author, name+"-2", 5001)
		unsigned.Sig = nil
		files["a note in the name of "+name] = []*taskv1.TaskExport{exportOf(signed, unsigned)}
		keys = append(keys, name+"-1", name+"-2")
	}
	mine := planted(t, m, m.PeerID(), "lied-about", 9)
	inner, innerMark := about(t, m, planted(t, m, m.PeerID(), "twice", 10), nil)
	for name, c := range map[string]struct {
		o      *op
		change func(n *forgotten)
	}{
		"a true event":             {planted(t, m, m.PeerID(), "true", 11), nil},
		"another number":           {mine, func(n *forgotten) { n.Seq++ }},
		"another epoch":            {mine, func(n *forgotten) { n.Epoch++ }},
		"another kind":             {mine, func(n *forgotten) { n.Entry = "decision" }},
		"another author":           {mine, func(n *forgotten) { n.Peer = h.PeerID() }},
		"a forget event as a note": {inner, nil},
	} {
		event, mark := about(t, m, c.o, c.change)
		files[name] = []*taskv1.TaskExport{exportOf(event), exportOf(c.o), exportOf(event, mark)}
	}
	files["a forget event as a note"] = append(files["a forget event as a note"], exportOf(inner, innerMark))
	event, mark := evil(t, m, mine, m.PeerID())
	files["another role"] = []*taskv1.TaskExport{exportOf(event), exportOf(mine), exportOf(event, mark)}

	check := func(t *testing.T, clk *fakeNow, stores map[string]*peerNode) {
		t.Helper()
		// The second round reads what the stores of the first one now hold.
		for range 2 {
			for _, from := range slices.Sorted(maps.Keys(stores)) {
				ex := stores[from].all(t)
				seed := strings.TrimRight(from, "12")
				for to, n := range map[string]*peerNode{"an empty store": nodeWith(t, clk, "z"), "an empty store of its node": nodeWith(t, clk, seed)} {
					if _, err := n.Import(t.Context(), &taskv1.ImportRequest{Export: clone(ex)}); err != nil {
						t.Errorf("%s into %s: %v", from, to, err)
					} else if n.holds(t, "honest words") != stores[from].holds(t, "honest words") {
						t.Errorf("%s into %s: the honest note did not arrive", from, to)
					}
					_ = n.Close()
				}
				for to, n := range stores {
					if _, err := n.Import(t.Context(), &taskv1.ImportRequest{Export: clone(ex)}); err != nil {
						t.Errorf("%s into %s: %v", from, to, err)
					}
				}
			}
		}
		for name, n := range stores {
			if !n.holds(t, "honest words") {
				t.Errorf("%s has no honest note", name)
			}
			if n.take(t, clone(before)); n.holds(t, "secret") {
				t.Errorf("%s: the forgotten words are back", name)
			}
		}
	}
	for name, parts := range files {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clk := newClock() // its own: the subtests run side by side
			stores := map[string]*peerNode{}
			for _, s := range []string{"h", "v1", "v2"} {
				stores[s] = nodeWith(t, clk, strings.TrimRight(s, "12"))
			}
			// h and v1 read the files in one order, v2 in the other; h has its own work too.
			own := stores["h"]
			own.take(t, clone(before))
			for i := range parts {
				own.take(t, clone(parts[i]))
				stores["v1"].take(t, clone(parts[i]))
				stores["v2"].take(t, clone(parts[len(parts)-1-i]))
			}
			clk.add(RoleLease + time.Second)
			me := "s of " + name // the tests keep one lease for a session's name
			own.seat(t, me)
			own.forget(t, me, "gone")
			for _, key := range append(slices.Clone(keys), "lied-about", "true") {
				if _, err := own.forgetKey(t.Context(), "term", "lead", key, tokenOfSession(t, me), epochOfSession(t, me), false); err != nil && status.Code(err) != codes.NotFound {
					t.Fatal(err)
				}
			}
			if own.holds(t, "planted") {
				t.Error("the owner forgot them, and words are still here")
			}
			check(t, clk, stores)
			if own.holds(t, "planted") {
				t.Error("words came back to the store that forgot them")
			}
		})
	}
}

// Three honest stores and a liar trade files at random. Always: no import of an honest export
// fails. At the end: a word its store forgot is not there, a word its author forgot is nowhere,
// and every other honest word is in each store that did not forget it.
func TestForgetRandomFiles(t *testing.T) {
	for seed := range 24 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(uint64(seed), 7))
			clk := newClock()
			names := []string{"h", "v", "w"}
			st := map[string]*peerNode{}
			for _, n := range names {
				st[n] = nodeWith(t, clk, n)
			}
			m := nodeWith(t, clk, "m")
			any1 := func() string { return names[r.IntN(len(names))] }
			type word struct{ author, key string }
			var words []word
			gone := map[string]map[string]bool{} // key -> stores that forgot it
			var pool []*op                       // every whole op that was seen
			var old []*taskv1.TaskExport
			seq := int64(100)
			move := func(from, to string) {
				ex := st[from].all(t)
				old = append(old, clone(ex))
				if _, err := st[to].Import(t.Context(), &taskv1.ImportRequest{Export: ex}); err != nil {
					t.Fatalf("%s reads the export of %s: %v", to, from, err)
				}
			}
			for step := range 40 {
				switch seq++; r.IntN(7) {
				case 0, 1: // an honest note
					a := any1()
					w := word{a, fmt.Sprintf("honest-%d-", step)}
					o := planted(t, st[a], st[a].PeerID(), w.key, seq)
					st[a].take(t, exportOf(o))
					words, pool = append(words, w), append(pool, o)
					gone[w.key] = map[string]bool{}
				case 2: // the liar plants a note in somebody's name
					author := []string{st[any1()].PeerID(), m.PeerID(), "local-0123456789abcdef0123"}[r.IntN(3)]
					o := planted(t, m, author, fmt.Sprintf("liar-%d-", step), seq)
					if r.IntN(2) == 0 {
						o.Sig = nil
					}
					pool = append(pool, o)
					st[any1()].take(t, exportOf(o))
				case 3, 4: // the liar's event about any op, true or false, with and without its marker
					if len(pool) == 0 {
						continue
					}
					o := pool[r.IntN(len(pool))]
					event, mark := about(t, m, o, []func(n *forgotten){nil,
						func(n *forgotten) { n.Seq++ }, func(n *forgotten) { n.Epoch++ }, func(n *forgotten) { n.Entry = "decision" },
						func(n *forgotten) { n.Peer = m.PeerID() }, func(n *forgotten) { n.By = "x" }}[r.IntN(6)])
					if r.IntN(3) == 0 {
						pool = append(pool, event)
					}
					if r.IntN(5) == 0 {
						event.Sig = nil
					}
					parts := []*op{event, mark, o, event}
					r.Shuffle(len(parts), func(i, j int) { parts[i], parts[j] = parts[j], parts[i] })
					st[any1()].take(t, exportOf(parts[:1+r.IntN(4)]...))
				case 5: // a store forgets a key, of its own or of another
					n := any1()
					keys := []string{fmt.Sprintf("liar-%d-", r.IntN(step+1))}
					if len(words) > 0 {
						keys = append(keys, words[r.IntN(len(words))].key)
					}
					for _, k := range keys {
						if _, err := st[n].forgetKey(t.Context(), "term", "lead", k, "", 0, true); err == nil && gone[k] != nil {
							gone[k][n] = true
						}
					}
				case 6:
					move(any1(), any1())
				}
				if len(old) > 0 && r.IntN(6) == 0 {
					st[any1()].take(t, clone(old[r.IntN(len(old))]))
				}
			}
			for range 2 {
				for _, a := range names {
					for _, b := range names {
						move(a, b)
					}
				}
			}
			for _, ex := range old {
				for _, n := range names {
					st[n].take(t, clone(ex))
				}
			}
			for _, a := range names {
				for _, s := range []string{"z", a} {
					n := nodeWith(t, clk, s)
					if _, err := n.Import(t.Context(), &taskv1.ImportRequest{Export: st[a].all(t)}); err != nil {
						t.Errorf("the export of %s into an empty store: %v", a, err)
					}
					_ = n.Close()
				}
			}
			for _, w := range words {
				for _, n := range names {
					want := !gone[w.key][w.author] && !gone[w.key][n]
					if got := st[n].holds(t, "planted "+w.key) || st[n].holds(t, `"key":"`+w.key+`"`); got != want {
						t.Errorf("%s of %s in %s: there %v, want %v, forgotten by %v", w.key, w.author, n, got, want, gone[w.key])
					}
				}
			}
		})
	}
}

// A false event does the same in every order: nothing. Its marker goes as soon as the whole op
// is there, also when only the kind, the session or the epoch is false, or the op is no note.
func TestForgetFalseEventInEveryOrder(t *testing.T) {
	t.Parallel()
	clk := newClock()
	m := nodeWith(t, clk, "m")
	x := planted(t, m, m.PeerID(), "x", 9)
	inner, _ := about(t, m, x, nil)
	for name, c := range map[string]struct {
		o      *op
		change func(n *forgotten)
	}{
		"number":  {x, func(n *forgotten) { n.Seq++ }},
		"epoch":   {x, func(n *forgotten) { n.Epoch++ }},
		"session": {x, func(n *forgotten) { n.By = "s9" }},
		"kind":    {x, func(n *forgotten) { n.Entry = "decision" }},
		"no note": {inner, nil},
	} {
		event, mark := about(t, m, c.o, c.change)
		for order, files := range map[string][]*taskv1.TaskExport{
			"marker first": {exportOf(event, mark), exportOf(c.o)},
			"op first":     {exportOf(c.o), exportOf(event, mark)},
			"one file":     {exportOf(mark, event, c.o)},
			"event first":  {exportOf(event), exportOf(c.o)},
		} {
			z := nodeWith(t, clk, "z")
			for _, ex := range files {
				z.take(t, ex)
			}
			got, err := z.ops(t.Context(), `SELECT `+opColumns+` FROM task_ops WHERE op_id = ?`, c.o.ID)
			if err != nil || len(got) != 1 || !proto.Equal(got[0].proto(), c.o.proto()) {
				t.Errorf("%s, %s: %+v, %v", name, order, got, err)
			}
			_ = z.Close()
		}
	}
}

func TestForgetWithNobodyInTheSeat(t *testing.T) {
	t.Parallel()
	n := nodeWith(t, newClock(), "a")
	if _, err := n.forgetKey(t.Context(), "term", "nobody", "k", "x", 1, false); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("a free role: %v", err)
	}
}

// Notes that an import left out are not counted, and still no new key meets one that is there.
func TestForgetLeftOutAndNewKeys(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "")
	n.seat(t, "s1")
	first, second := n.keyed(t, "s1", "note", "", "secret"), n.keyed(t, "s1", "note", "", "must stay")
	n.forget(t, "s1", first.GetKey())
	c := nodeWith(t, clk, "c")
	c.take(t, n.all(t))
	clk.add(RoleLease + time.Second)
	c.seat(t, "s2")
	third := c.keyed(t, "s2", "note", "", "a new line")
	if e := c.fold(t).entries["note/"+second.GetKey()]; e.GetText() != "must stay" || third.GetKey() != "note-3" {
		t.Errorf("%s has %q, the new key is %s", second.GetKey(), e.GetText(), third.GetKey())
	}
	// A key somebody chose moves the next number and fills no line.
	c.keyed(t, "s2", "note", "note-99999", "chosen")
	if e, f := c.keyed(t, "s2", "note", "", "after"), c.fold(t); e.GetKey() != "note-100000" || f.state.Notes != 4 {
		t.Errorf("after a chosen number: %s, %d notes", e.GetKey(), f.state.Notes)
	}
	for key, want := range map[string]int{"note-7": 7, "note-": 0, "note--7": 0, "note-x": 0, "d-7": 0, "note-9999999999": 9999999999, "note-9999999999999999999": 0} {
		if got := autoNumber(&roleEvent{Kind: "note", Key: key}); got != want {
			t.Errorf("%s: %d, want %d", key, got, want)
		}
	}
}

// A key somebody chose at the end of what is counted stops no number, and none comes twice.
func TestForgetKeysAtTheirEnd(t *testing.T) {
	t.Parallel()
	for _, chosen := range []string{"note-999999998", "note-999999999", "note-1000000000", "note-999999999999999999"} {
		n := nodeWith(t, newClock(), "a")
		n.seat(t, "s1")
		n.keyed(t, "s1", "note", chosen, "chosen")
		seen := map[string]bool{chosen: true}
		for range 4 {
			k := n.keyed(t, "s1", "note", "", "made").GetKey()
			if seen[k] {
				t.Errorf("after %s: %s came twice", chosen, k)
			}
			seen[k] = true
		}
	}
}

// The call: who may, what it answers, and since when words wait in the file until the start
// that takes them out.
func TestForgetRoleNotes(t *testing.T) {
	t.Parallel()
	n := nodeWith(t, newClock(), "a")
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "gone", forgottenWords)
	n.keyed(t, "s1", "decision", "gone", forgottenWords+" again")
	n.keyed(t, "s1", "note", "gone", forgottenWords)
	n.keyed(t, "s1", "decision", "kept", keptWords)
	n.keyed(t, "s1", "decision", "owner", "for the owner")
	read := func(full bool) *taskv1.Role {
		t.Helper()
		r, err := n.getRole(t.Context(), &taskv1.GetRoleRequest{Project: "term", Name: "lead"}, full)
		if err != nil {
			t.Fatal(err)
		}
		return r.GetRole()
	}
	token, epoch := tokenOfSession(t, "s1"), epochOfSession(t, "s1")
	req := func(key string) *taskv1.ForgetRoleNotesRequest {
		return &taskv1.ForgetRoleNotesRequest{Project: "term", Name: "lead", Key: key, Token: token, Epoch: epoch}
	}
	for what, c := range map[string]struct {
		change func(*taskv1.ForgetRoleNotesRequest)
		code   codes.Code
	}{
		"no token":                   {func(r *taskv1.ForgetRoleNotesRequest) { r.Token = "" }, codes.FailedPrecondition},
		"a wrong token":              {func(r *taskv1.ForgetRoleNotesRequest) { r.Token = "x" }, codes.FailedPrecondition},
		"a wrong token of the owner": {func(r *taskv1.ForgetRoleNotesRequest) { r.Token, r.IncludePrivate = "x", true }, codes.FailedPrecondition},
		"a wrong epoch":              {func(r *taskv1.ForgetRoleNotesRequest) { r.Epoch++ }, codes.FailedPrecondition},
		"no key":                     {func(r *taskv1.ForgetRoleNotesRequest) { r.Key = " " }, codes.InvalidArgument},
		"an unknown key":             {func(r *taskv1.ForgetRoleNotesRequest) { r.Key = "zebra-none" }, codes.NotFound},
		"an unknown role":            {func(r *taskv1.ForgetRoleNotesRequest) { r.Name = "nobody" }, codes.FailedPrecondition},
	} {
		r := req("gone")
		c.change(r)
		if _, err := n.ForgetRoleNotes(t.Context(), r); status.Code(err) != c.code || strings.Contains(fmt.Sprint(err), "zebra") {
			t.Errorf("%s: %v, want %v without the key", what, err, c.code)
		}
	}
	if since := read(true).GetForgottenInFileSince(); since != nil {
		t.Errorf("words wait since %v before any was forgotten", since.AsTime())
	}
	at := n.clk.now().Truncate(time.Second)
	out, err := n.ForgetRoleNotes(t.Context(), req(" gone "))
	if err != nil || out.GetForgotten() != 3 || len(out.GetKinds()) != 2 || out.GetKinds()[0].GetKind() != "decision" || out.GetKinds()[0].GetCount() != 2 || out.GetKinds()[1].GetCount() != 1 || !out.GetInFileSince().AsTime().Equal(at) {
		t.Errorf("answered %v, %v, want 2 decisions and a note since %v", out, err, at)
	}
	if full, seen := read(true), read(false); !full.GetForgottenInFileSince().AsTime().Equal(at) || seen.GetForgottenInFileSince() != nil || len(full.GetEntries()) != 2 {
		t.Errorf("read in full %v, restricted %v", full, seen)
	}
	n.clk.add(time.Minute)
	if out, err := n.ForgetRoleNotes(t.Context(), &taskv1.ForgetRoleNotesRequest{Project: "term", Name: "lead", Key: "owner", IncludePrivate: true}); err != nil || out.GetForgotten() != 1 || !out.GetInFileSince().AsTime().Equal(at) {
		t.Errorf("the owner: %v, %v", out, err)
	}
	n.restart(t)
	if r := read(true); r.GetForgottenInFileSince() != nil || len(r.GetEntries()) != 1 || n.restartHeld(t, forgottenWords) {
		t.Errorf("after the start: %v, or the words are still on the disk", r)
	}
}

// The notes are gone once the forget is written. That the time of the mark cannot be read is no
// error then: a caller would try again and be told that there is no such note.
func TestForgetWithoutTheTime(t *testing.T) {
	t.Parallel()
	n := nodeWith(t, newClock(), "a")
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "k", "secret")
	if err := n.setInfo(t.Context(), n.db.DB, keyRewrite, "no time"); err != nil {
		t.Fatal(err)
	}
	out, err := n.ForgetRoleNotes(t.Context(), &taskv1.ForgetRoleNotesRequest{Project: "term", Name: "lead", Key: "k", Token: tokenOfSession(t, "s1"), Epoch: epochOfSession(t, "s1")})
	if err != nil || out.GetForgotten() != 1 || out.GetInFileSince() != nil || n.holds(t, "secret") {
		t.Errorf("answered %v, %v", out, err)
	}
}

// JSON reads names in any case. An event in another spelling would be taken and not be found.
func TestForgetEventSpelling(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "a")
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "k", "secret")
	n.forget(t, "s1", "k")
	events, err := n.ops(t.Context(), forgetOpsQuery)
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	for _, c := range [][2]string{{`"event":"forget"`, `"Event":"forget"`}, {`"role":{`, `"Role":{`}, {`"forgets":[`, `"Forgets":[`}, {`"text":`, `"more":1,"text":`}} {
		e := *events[0]
		e.Body = strings.Replace(e.Body, c[0], c[1], 1)
		e.ID = e.hash()
		e.Sig = ed25519.Sign(n.key, []byte(e.ID))
		if _, err := nodeWith(t, clk, "c").Import(t.Context(), &taskv1.ImportRequest{Export: exportOf(&e)}); e.Body == events[0].Body || status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", c[1], err)
		}
	}
}

// onDisk is whether the store's file, or any file beside it, holds the words. The store must be
// closed: on Windows nobody else can read the file of an open one.
func (n *peerNode) onDisk(t *testing.T, words string) bool {
	t.Helper()
	files, err := filepath.Glob(n.path + "*")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.IsDir() {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(words)) {
			return true
		}
	}
	return false
}

func (n *peerNode) restart(t *testing.T) {
	t.Helper()
	n.restartHeld(t, "")
}

// restartHeld is restart, and whether the files held the words in between.
func (n *peerNode) restartHeld(t *testing.T, words string) bool {
	t.Helper()
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	held := words != "" && n.onDisk(t, words)
	n.open(t)
	return held
}

func (n *peerNode) owed(t *testing.T) string {
	t.Helper()
	since, err := n.info(t.Context(), keyRewrite)
	if err != nil {
		t.Fatal(err)
	}
	return since
}

const forgottenWords, keptWords = "zebra-forgotten-7261", "zebra-kept-5518"

// noteAndForget leaves one note on the disk and one forgotten, whose bytes are still there: the
// caller checks that with the store closed.
func (n *peerNode) noteAndForget(t *testing.T) {
	t.Helper()
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "gone", forgottenWords)
	n.keyed(t, "s1", "decision", "kept", keptWords)
	n.restart(t)
	n.forget(t, "s1", "gone")
	if n.owed(t) == "" {
		t.Fatal("no rewrite is owed: this test shows nothing")
	}
}

func (n *peerNode) checkGone(t *testing.T, holder string) {
	t.Helper()
	if since := n.owed(t); since != "" {
		t.Errorf("the mark is still there, since %s", since)
	}
	f := n.fold(t)
	if e := f.entries["decision/kept"]; e.GetText() != keptWords || f.entries["decision/gone"] != nil || f.state.Notes != 2 {
		t.Errorf("after the rewrite: kept %q, %d notes, %d entries", e.GetText(), f.state.Notes, len(f.entries))
	}
	n.keyed(t, holder, "note", "", "the store can be written")
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if n.onDisk(t, forgottenWords) || !n.onDisk(t, keptWords) {
		t.Errorf("on disk: forgotten %v, kept %v", n.onDisk(t, forgottenWords), n.onDisk(t, keptWords))
	}
	n.open(t)
}

// The next start takes the words out of the file, and out of all that lies beside it. The log
// keeps its order, by which a stream that was cut off goes on, and a start with nothing owed
// leaves the file alone.
func TestForgetLeavesNoByte(t *testing.T) {
	t.Parallel()
	n := nodeWith(t, newClock(), "a")
	n.noteAndForget(t)
	order := func() []string {
		ids, err := queryIDs(t.Context(), n.db.DB, `SELECT op_id FROM task_ops ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	before, all := order(), n.all(t)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if !n.onDisk(t, forgottenWords) {
		t.Fatal("the words are not on the disk: this test shows nothing")
	}
	// What a stop in the middle of a rewrite, and of a query that spilled, leaves.
	for _, left := range []string{".compact", ".compact.wal", ".tmp/spill"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(n.path+left), 0o700), os.WriteFile(n.path+left, []byte(forgottenWords), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	n.open(t)
	if after := order(); !slices.Equal(before, after) {
		t.Errorf("the log has another order:\n%v\n%v", before, after)
	}
	after := n.all(t)
	if len(all.GetOps()) == 0 || !slices.EqualFunc(all.GetOps(), after.GetOps(), func(a, b *taskv1.Op) bool { return proto.Equal(a, b) }) {
		t.Errorf("the ops changed:\n%v\n%v", all.GetOps(), after.GetOps())
	}
	if left, err := filepath.Glob(n.path + ".*"); err != nil || slices.ContainsFunc(left, func(f string) bool { return !strings.HasSuffix(f, ".wal") }) {
		t.Errorf("left beside the store: %q, %v", left, err)
	}
	n.checkGone(t, "s1")
	was, err := os.Stat(n.path)
	if err != nil {
		t.Fatal(err)
	}
	n.restart(t)
	if is, err := os.Stat(n.path); err != nil || !os.SameFile(was, is) {
		t.Errorf("a start with nothing owed wrote the file anew (%v)", err)
	}
}

// Forgotten words that came with an import, or that an import blanked, are owed a rewrite too.
func TestForgetByImportLeavesNoByte(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n, c := nodeWith(t, clk, "a"), nodeWith(t, clk, "c")
	n.seat(t, "s1")
	n.keyed(t, "s1", "decision", "gone", forgottenWords)
	n.keyed(t, "s1", "decision", "kept", keptWords)
	c.take(t, n.all(t))
	c.restart(t)
	n.forget(t, "s1", "gone")
	c.take(t, n.all(t))
	if c.owed(t) == "" || !c.restartHeld(t, forgottenWords) {
		t.Fatal("the import owes no rewrite, or left no byte")
	}
	clk.add(RoleLease + time.Second)
	c.seat(t, "s2")
	c.checkGone(t, "s2")
}

// A rewrite that fails stops no start, and keeps the time since when it is owed.
func TestForgetAfterAFailedRewrite(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("root, and anybody on Windows, removes the folder that stands in the way")
	}
	n := nodeWith(t, newClock(), "a")
	n.noteAndForget(t)
	since, block := n.owed(t), n.path+".compact"
	if err := errors.Join(os.MkdirAll(filepath.Join(block, "x"), 0o700), os.Chmod(block, 0o500)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(block, 0o700) })
	n.clk.add(time.Minute)
	if !n.restartHeld(t, forgottenWords) {
		t.Fatal("the words are not on the disk: this test shows nothing")
	}
	if got := n.owed(t); got != since {
		t.Errorf("owed since %q after the failed rewrite, want %q", got, since)
	}
	n.keyed(t, "s1", "note", "", "the store works")
	if err := os.Chmod(block, 0o700); err != nil {
		t.Fatal(err)
	}
	n.restart(t)
	if since := n.owed(t); since != "" || n.restartHeld(t, forgottenWords) {
		t.Errorf("after the next start: owed since %q, or the words are still on the disk", since)
	}
}

// The fold alone, over a role with 2,000 notes and nothing forgotten.
func BenchmarkRoleFold2000(b *testing.B) {
	st := &Store{peer: "p"}
	var ops []*op
	add := func(ev *roleEvent) {
		o, err := st.newOp("term/lead", "comment", &body{Text: ev.Kind + " " + ev.Key + ": " + ev.Text, Role: ev})
		if err != nil {
			b.Fatal(err)
		}
		ops = append(ops, o)
	}
	add(&roleEvent{Event: "claim", By: "s1", Epoch: 1})
	for i := range 2000 {
		add(&roleEvent{Event: "note", By: "s1", Epoch: 1, Kind: "decision", Key: fmt.Sprintf("d-%d", i%300), Text: "a line of ordinary length that says what was decided and where it stands", Why: "because the numbers said so, measured twice on the same machine"})
	}
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		foldRole(ops, now)
	}
}
