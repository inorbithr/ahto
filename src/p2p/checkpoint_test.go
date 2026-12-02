package p2p

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"maps"
	"reflect"
	"testing"
)

// restoreFrom restores raws into a new log with the given trust and checkpoint.
func restoreFrom(t testing.TB, raws [][]byte, tr *Trust, cp *Checkpoint) (*LogV2, error) {
	t.Helper()
	l := NewLogV2("acme", nil, testMethods)
	l.TrustNext(tr)
	l.CheckpointNext(cp)
	return l, l.Restore(frames(raws))
}

// sameState fails unless a and b hold the same state, byte for byte in its canonical form.
func sameState(t testing.TB, what string, a, b *LogV2) {
	t.Helper()
	if !bytes.Equal(a.st.encode(), b.st.encode()) {
		t.Fatalf("%s: the state differs from a full apply", what)
	}
	// The encoding is one function's view of the state; the snapshots are what a caller sees.
	x, y := a.Snapshot(), b.Snapshot()
	for name, eq := range map[string]bool{
		"peers":   maps.EqualFunc(maps.Collect(x.peers.all()), maps.Collect(y.peers.all()), equalGrant),
		"creds":   maps.EqualFunc(maps.Collect(x.creds.all()), maps.Collect(y.creds.all()), equalGrant),
		"pass":    maps.Equal(maps.Collect(x.pass.all()), maps.Collect(y.pass.all())),
		"inv":     maps.Equal(maps.Collect(x.inv.all()), maps.Collect(y.inv.all())),
		"invites": reflect.DeepEqual(x.Invites(), y.Invites()),
		"idle":    maps.Equal(x.idle, y.idle),
		"guards":  bytes.Equal(x.guards, y.guards) && x.k == y.k && reflect.DeepEqual(x.rec, y.rec) && reflect.DeepEqual(x.cert, y.cert),
	} {
		if !eq {
			t.Fatalf("%s: the snapshot's %s differ from a full apply", what, name)
		}
	}
	if a.Head() != b.Head() || a.Len() != b.Len() {
		t.Fatalf("%s: head or length differ", what)
	}
}

// A restart from a state checkpoint applies only the entries after it and ends in the state
// a full apply gives, over a random run of every kind that changes the state; entries
// appended afterwards behave the same on both.
func TestCheckpointSkipsApplying(t *testing.T) {
	f := newV2(t)
	var cp Checkpoint
	var tr Trust
	randomRun(t, f, 3, 1500, func(i int) {
		if i >= 1000 && cp.N == 0 {
			_, tr, cp, _ = f.log.EncodeAll()
		}
	})
	if cp.N == 0 {
		t.Fatal("no checkpoint was taken")
	}
	raws := f.log.raws()
	full, err := restoreFrom(t, raws, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if full.Started() != 0 {
		t.Fatalf("a full restore started at %d", full.Started())
	}
	got, err := restoreFrom(t, raws, &tr, &cp)
	if err != nil {
		t.Fatal(err)
	}
	if want := int(cp.N); got.Started() != want || got.Trusted() < want {
		t.Fatalf("started at %d, trusted %d, want %d", got.Started(), got.Trusted(), want)
	}
	applied := int(got.Len()) - got.Started()
	if applied != len(raws)-int(cp.N) || applied >= len(raws)/2 {
		t.Fatalf("applied %d entries of %d, the checkpoint covers %d", applied, len(raws), cp.N)
	}
	sameState(t, "checkpoint", got, full)
	if !bytes.Equal(got.Encode(), full.Encode()) {
		t.Fatal("the entries differ")
	}
	// The same entry appended to both is taken by both, or refused by both.
	for _, d := range []Draft{
		{Kind: KindPerson, F: [][]byte{[]byte("late"), []byte("Ada")}},
		{Kind: KindGrant, Arg: uint64(roleRead), F: [][]byte{[]byte("late"), nil}},
	} {
		raw, err := f.log.Add(f.admin, d)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range []*LogV2{got, full} {
			if _, err := l.Append(raw); err != nil {
				t.Fatal(err)
			}
		}
	}
	sameState(t, "after appends", got, full)
	if !bytes.Equal(got.st.encode(), f.log.st.encode()) {
		t.Fatal("the restored log and the one that made the entries differ")
	}
}

// A checkpoint that does not fit gets the answer a full apply gives: a flipped byte in the
// body or the header, a head that entry N-1 does not hash to, a count past the trust, no
// trust at all, another network, a cut-short body, and a body whose sum was fixed up over
// a changed field are each ignored, and the restore applies every entry.
func TestCheckpointFallsBack(t *testing.T) {
	f := newV2(t)
	var cp Checkpoint
	var tr Trust
	randomRun(t, f, 5, 800, func(i int) {
		if i >= 600 && cp.N == 0 {
			_, tr, cp, _ = f.log.EncodeAll()
		}
	})
	raws := f.log.raws()
	full, err := restoreFrom(t, raws, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := restoreFrom(t, raws, &tr, &cp); err != nil || got.Started() == 0 {
		t.Fatalf("the good checkpoint was not used: %v", err)
	}
	mutate := func(f func(b []byte) []byte) *Checkpoint {
		c := cp
		c.Raw = f(bytes.Clone(cp.Raw))
		return &c
	}
	resum := func(b []byte) []byte { // a changed body with its sum made to match
		o := checkpointHdr - sha256.Size
		sum := sha256.Sum256(b[checkpointHdr:])
		copy(b[o:], sum[:])
		return b
	}
	badHead := cp
	badHead.Head[0] ^= 1
	badN := cp
	badN.N = tr.N + 1
	for name, c := range map[string]*Checkpoint{
		"flipped body byte":     mutate(func(b []byte) []byte { b[len(b)-7] ^= 1; return b }),
		"flipped header byte":   mutate(func(b []byte) []byte { b[len(checkpointTag)+3] ^= 1; return b }),
		"truncated":             mutate(func(b []byte) []byte { return b[:len(b)-9] }),
		"empty":                 mutate(func(b []byte) []byte { return nil }),
		"wrong version":         mutate(func(b []byte) []byte { b[len(checkpointTag)] = 9; return b }),
		"extra bytes":           mutate(func(b []byte) []byte { return resum(append(b, 7)) }),
		"cut body, sum fixed":   mutate(func(b []byte) []byte { return resum(b[:len(b)-30]) }),
		"changed field, sum ok": mutate(func(b []byte) []byte { b[checkpointHdr+2] ^= 0x7f; return resum(b) }),
		"head not the log's":    &badHead,
		"count past the trust":  &badN,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := restoreFrom(t, raws, &tr, c)
			if err != nil {
				t.Fatalf("a bad checkpoint failed the restore: %v", err)
			}
			if got.Started() != 0 || int(got.Len())-got.Started() != len(raws) {
				t.Fatalf("started at %d: a bad checkpoint was used", got.Started())
			}
			sameState(t, name, got, full)
		})
	}
	t.Run("no trust", func(t *testing.T) {
		got, err := restoreFrom(t, raws, nil, &cp)
		if err != nil || got.Started() != 0 {
			t.Fatalf("a checkpoint without trust: started %d, %v", got.Started(), err)
		}
		sameState(t, "no trust", got, full)
	})
	t.Run("another log", func(t *testing.T) { // entries that differ before N: the head does not match
		other := newV2(t)
		randomRun(t, other, 6, 800, func(int) {})
		got, err := restoreFrom(t, other.log.raws(), &tr, &cp)
		if err != nil || got.Started() != 0 {
			t.Fatalf("another log's: started %d, %v", got.Started(), err)
		}
	})
	t.Run("another network", func(t *testing.T) {
		_, body, err := ParseCheckpoint(cp.Raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeState(body, "other", nil); !errors.Is(err, ErrCheckpoint) {
			t.Fatalf("got %v, want ErrCheckpoint", err)
		}
	})
	t.Run("used once", func(t *testing.T) {
		l := NewLogV2("acme", nil, testMethods)
		l.TrustNext(&tr)
		l.CheckpointNext(&cp)
		if err := l.Restore(frames(raws)); err != nil || l.Started() == 0 {
			t.Fatal(err)
		}
		if err := l.Restore(frames(raws)); err != nil || l.Started() != 0 {
			t.Fatalf("a second restore used the checkpoint: %d, %v", l.Started(), err)
		}
	})
}
