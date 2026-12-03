package p2p

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// raws is every entry, for tests; a log in memory returns its own slice.
func (l *LogV2) raws() [][]byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ents.f == nil {
		return l.ents.mem
	}
	r, _ := l.ents.from(0)
	return r
}

// A log that spills answers every question as one in memory does: the same entries, heads,
// state, snapshots and file form, through appends, a refused entry, a restore from a state
// checkpoint and a close.
func TestSpillMatchesMemory(t *testing.T) {
	f := newV2(t)
	var cp Checkpoint
	var tr Trust
	randomRun(t, f, 5, 900, func(i int) {
		if i == 600 {
			_, tr, cp, _ = f.log.EncodeAll()
		}
	})
	raws := f.log.raws()
	mem, err := restoreFrom(t, raws, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "entries")
	sp := NewLogV2("acme", nil, testMethods)
	// Spilling a log that already holds entries moves them.
	for _, r := range raws[:100] {
		if _, err := sp.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := sp.Spill(path); err != nil {
		t.Fatal(err)
	}
	if sp.Spill(path) == nil {
		t.Fatal("a second spill was taken")
	}
	same := func(what string) {
		t.Helper()
		sameState(t, what, sp, mem)
		if !bytes.Equal(sp.Encode(), mem.Encode()) {
			t.Fatalf("%s: the file form differs", what)
		}
		if got, want := sp.Since(0), mem.Since(0); !equalRaws(got, want) {
			t.Fatalf("%s: Since(0) differs", what)
		}
		for _, n := range []uint64{0, 1, 2, 77, sp.Len() - 1, sp.Len(), sp.Len() + 1} {
			a, aok := sp.HeadAt(n)
			b, bok := mem.HeadAt(n)
			if a != b || aok != bok {
				t.Fatalf("%s: HeadAt(%d) differs", what, n)
			}
		}
		if sp.Fingerprint() != mem.Fingerprint() {
			t.Fatalf("%s: the fingerprint differs", what)
		}
	}
	for _, r := range raws[100:] {
		if ok, err := sp.Append(r); !ok || err != nil {
			t.Fatalf("append: %v, %v", ok, err)
		}
	}
	same("appended")
	if ok, err := sp.Append(raws[3]); ok || err != nil {
		t.Fatalf("a held entry: %v, %v", ok, err)
	}
	if _, err := sp.Append(raws[3][:10]); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("a cut entry: %v", err)
	}
	// An entry that is signed and parses but does not chain is refused after it was kept,
	// and leaves the file and the index as they were.
	n := sp.Len()
	bad, err := sp.dom.seal(f.admin, n, [32]byte{1}, Draft{Kind: KindPerson, Time: 9, F: [][]byte{[]byte("z"), []byte("z")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Append(bad); !errors.Is(err, ErrBadEntry) || sp.Len() != n {
		t.Fatalf("a bad chain: %v, len %d", err, sp.Len())
	}
	same("after a refusal")
	next, err := f.log.Seal(f.admin, Draft{Kind: KindPerson, Time: f.log.st.time, F: [][]byte{[]byte("after"), []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []*LogV2{sp, mem} {
		if ok, err := l.Append(next); !ok || err != nil {
			t.Fatalf("append after a refusal: %v, %v", ok, err)
		}
	}
	same("appended after a refusal")
	if got, want := sp.SnapshotAt(timeOf(raws[len(raws)/2])), mem.SnapshotAt(timeOf(raws[len(raws)/2])); got == nil || want == nil || got.peers.len() != want.peers.len() {
		t.Fatal("SnapshotAt differs")
	}

	// A restore from a state checkpoint rewrites the file.
	b, tr2, cp2, err := mem.EncodeAll()
	if err != nil {
		t.Fatal(err)
	}
	sp.TrustNext(&tr2)
	sp.CheckpointNext(&cp2)
	if err := sp.Restore(b); err != nil || sp.Started() == 0 {
		t.Fatalf("restore: started %d, %v", sp.Started(), err)
	}
	same("restored")
	// A restore that fails leaves the log and its file alone.
	if err := sp.Restore(append(bytes.Clone(b[:len(b)-5]), 0, 0)); err == nil {
		t.Fatal("a cut log was restored")
	}
	same("after a failed restore")
	_, _ = tr, cp

	// Close brings the entries back and the log goes on in memory.
	if err := sp.Close(); err != nil {
		t.Fatal(err)
	}
	same("closed")
	if err := sp.Close(); err != nil {
		t.Fatal(err)
	}
}

// A file that cannot be read is an error to the caller of a snapshot and an empty answer
// to a reader, never a log with entries missing.
func TestSpillUnreadable(t *testing.T) {
	f := newV2(t)
	randomRun(t, f, 6, 50, func(int) {})
	path := filepath.Join(t.TempDir(), "entries")
	if err := f.log.Spill(path); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.log.EncodeAll(); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 20); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.log.EncodeAll(); !errors.Is(err, errSpillRead) {
		t.Fatalf("a cut file: %v", err)
	}
	if f.log.Since(0) != nil || f.log.Encode() != nil {
		t.Fatal("a cut file gave entries")
	}
	if err := f.log.Close(); err == nil {
		t.Fatal("closing a cut file lost its entries without a word")
	}
}

func equalRaws(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func timeOf(raw []byte) time.Time {
	e, _ := ParseV2(raw)
	return time.Unix(int64(e.Time), 0)
}

// TestOffsets keeps every start across block edges, a pop on one and a push after it.
func TestOffsets(t *testing.T) {
	var o offsets
	var want []int64
	var at int64
	for i := 0; i < 3*offsetBlock+5; i++ {
		o.push(at)
		want = append(want, at)
		at += int64(4 + i%7*1000)
	}
	check := func() {
		t.Helper()
		if o.len() != len(want) {
			t.Fatalf("len %d, want %d", o.len(), len(want))
		}
		for i, w := range want {
			if g := o.at(i); g != w {
				t.Fatalf("at %d is %d, want %d", i, g, w)
			}
		}
	}
	check()
	for o.len() > 2*offsetBlock-1 { // down across the block edge, then up again
		o.pop()
		want = want[:len(want)-1]
	}
	check()
	for i := 0; i < offsetBlock+3; i++ {
		o.push(at)
		want = append(want, at)
		at += 9
	}
	check()
}
