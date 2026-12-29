package task

import (
	"math"
	"testing"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// named is a sound op that only names peer as its author, with the number seq.
func named(t *testing.T, clk *fakeNow, peer string, seq int64) *op {
	t.Helper()
	other := nodeWith(t, clk, "other")
	add(t, other.Store, "", "names another node")
	ex, err := other.Export(t.Context(), &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	o := opFrom(ex.GetExport().GetOps()[0])
	o.Peer, o.Seq = peer, seq
	o.ID = o.hash()
	return o
}

// numbersOnce fails when a number of this node's ops is no number or is there twice.
func (n *peerNode) numbersOnce(t *testing.T) {
	t.Helper()
	ops, err := n.ops(t.Context(), `SELECT `+opColumns+` FROM task_ops WHERE peer_id = ?`, n.peer)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, o := range ops {
		if o.Seq < 1 || seen[o.Seq] {
			t.Errorf("the number %d is no number or was given twice", o.Seq)
		}
		seen[o.Seq] = true
	}
}

// writeAll writes a task, two artifacts (their ops share the numbers) and a task, and
// restarts the node: the heads of its scoped chains are the same after it.
func (n *peerNode) writeAll(t *testing.T) {
	t.Helper()
	f := &artFix{t: t, st: n.Store, project: add(t, n.Store, "", "project").GetId(), path: n.path}
	f.create("picture", false)
	f.create("picture", true)
	add(t, n.Store, "", "last")
	heads := n.heads
	n.restart(t)
	if n.heads != heads {
		t.Errorf("heads after a restart = %v, want %v", n.heads, heads)
	}
}

// An op that an import brings in this node's name moves the node's own numbers nowhere: each
// is given once, over restarts, and the node's export still imports. With a key and without.
func TestOwnNumbersAreGivenOnce(t *testing.T) {
	t.Parallel()
	for name, seed := range map[string]string{"with a key": "h", "without a key": ""} {
		t.Run(name, func(t *testing.T) {
			clk := newClock()
			for _, at := range []func(int64) int64{
				func(top int64) int64 { return top + 1 },
				func(top int64) int64 { return top + 6 },
				func(int64) int64 { return 1 << 53 },
				func(int64) int64 { return math.MaxInt64 - 2 },
				func(int64) int64 { return math.MaxInt64 },
			} {
				n := nodeWith(t, clk, seed)
				n.writeAll(t)
				n.take(t, exportOf(named(t, clk, n.peer, at(n.seq))))
				for range 3 {
					n.writeAll(t)
				}
				n.numbersOnce(t)
				if n.seq > 100 {
					t.Errorf("the node counts on from %d", n.seq)
				}
				nodeWith(t, clk, "z").take(t, n.all(t))
			}
		})
	}
}

// The same while the node's id changes under a running store: neither id's numbers move, and
// each goes on from its own when it comes back.
func TestOwnNumbersWhenTheIdentityChanges(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "h")
	key, sign := n.peer, n.sign
	plant := int64(1 << 53)
	for range 3 {
		for _, id := range []string{"", key} {
			by := sign
			if id == "" {
				by = nil
			}
			if err := n.SetIdentity(t.Context(), id, by); err != nil {
				t.Fatal(err)
			}
			plant++
			n.take(t, exportOf(named(t, clk, n.peer, plant)))
			add(t, n.Store, "", "a task")
			n.numbersOnce(t)
			if n.seq > 100 {
				t.Fatalf("%s counts on from %d", n.peer, n.seq)
			}
		}
	}
	live := n.seq
	if n.restart(t); n.peer != key || n.seq != live {
		t.Errorf("after a restart %s is at %d, want %s at %d", n.peer, n.seq, key, live)
	}
}

// More planted ops than numbers looks at, above the node's own.
func TestOwnNumbersUnderManyPlantedOps(t *testing.T) {
	t.Parallel()
	clk := newClock()
	n := nodeWith(t, clk, "h")
	n.writeAll(t)
	o := named(t, clk, n.peer, 0)
	var ops []*op
	for i := range int64(100) {
		c := *o
		c.Seq = 1<<53 + i
		c.ID = c.hash()
		ops = append(ops, &c)
	}
	n.take(t, exportOf(ops...))
	n.writeAll(t)
	n.writeAll(t)
	n.numbersOnce(t)
	if n.seq > 100 {
		t.Errorf("the node counts on from %d", n.seq)
	}
}

// A node's own backup in an empty store: it goes on above it, also where artifact ops, which
// an export leaves out, have left holes.
func TestOwnNumbersGoOnAfterABackup(t *testing.T) {
	t.Parallel()
	for name, seed := range map[string]string{"signed": "h", "unsigned": ""} {
		t.Run(name, func(t *testing.T) {
			clk := newClock()
			a := nodeWith(t, clk, seed)
			a.writeAll(t)
			b := nodeWith(t, clk, seed)
			if seed == "" {
				if err := b.setInfo(t.Context(), b.db.DB, keyPeer, a.peer); err != nil {
					t.Fatal(err)
				}
				b.restart(t)
			}
			b.take(t, a.all(t))
			if seed != "" && b.seq != a.seq {
				t.Errorf("the signed backup goes on from %d, want %d", b.seq, a.seq)
			}
			for range 2 {
				b.writeAll(t)
			}
			b.numbersOnce(t)
		})
	}
}

// The signature of a marker is over its id only, so its number proves nothing. An import leaves
// a marker with a changed number out already; this one is written into the file.
func TestOwnNumbersDoNotTrustAMarker(t *testing.T) {
	t.Parallel()
	n := nodeWith(t, newClock(), "h")
	n.noteAndForget(t)
	res, err := n.db.ExecContext(t.Context(), `UPDATE task_ops SET seq = ? WHERE peer_id = ? AND starts_with(CAST(body AS VARCHAR), ?)`, int64(math.MaxInt64-1), n.peer, markerStart)
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := res.RowsAffected(); k != 1 {
		t.Fatalf("%d markers changed, want 1", k)
	}
	if !n.restartHeld(t, forgottenWords) {
		t.Fatal("the words are not on the disk: this test shows nothing")
	}
	n.writeAll(t)
	n.writeAll(t)
	n.numbersOnce(t)
	if n.seq > 100 {
		t.Errorf("the node counts on from %d", n.seq)
	}
}
