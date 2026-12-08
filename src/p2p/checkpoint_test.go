package p2p

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// restoreFrom restores raws into a new log with the given trust and checkpoint.
func restoreFrom(t testing.TB, raws [][]byte, tr *Trust, cp *Checkpoint) (*LogV2, error) {
	t.Helper()
	l := NewLogV2("acme", nil)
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
	xv, yv := snapView(x), snapView(y)
	for name, eq := range map[string]bool{
		"peers":   xv["peers"] == yv["peers"],
		"creds":   xv["creds"] == yv["creds"],
		"pass":    xv["pass"] == yv["pass"],
		"inv":     xv["inv"] == yv["inv"],
		"invites": xv["invites"] == yv["invites"],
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
		l := NewLogV2("acme", nil)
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

// signedLog is a log with a CA-signed checkpoint entry in the middle of random entries,
// and the checkpoint its F0 commits to.
func signedLog(t *testing.T, seed uint64) (f *v2Fixture, cp Checkpoint, ca []byte) {
	t.Helper()
	f = newV2(t)
	ca, _ = KeyV2(f.ca)
	randomRun(t, f, seed, 600, func(int) {})
	var d Draft
	d, cp = f.log.CheckpointDraft()
	if raw := f.add(t, f.ca, d); len(raw) == 0 {
		t.Fatal("no entry")
	}
	randomRun(t, f, seed+1, 300, func(int) {})
	return f, cp, ca
}

func signedRestore(t *testing.T, raws [][]byte, ca []byte, cp *Checkpoint) (*LogV2, error) {
	t.Helper()
	l := NewLogV2("acme", ca)
	l.SignedNext(cp)
	return l, l.Restore(frames(raws))
}

// A node with no marker starts from the state a CA-signed checkpoint entry commits to, and
// ends in the state of a full replay.
func TestSignedCheckpointStarts(t *testing.T) {
	f, cp, ca := signedLog(t, 11)
	raws := f.log.raws()
	full, err := restoreFrom(t, raws, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := signedRestore(t, raws, ca, &cp)
	if err != nil {
		t.Fatal(err)
	}
	if got.Started() != int(cp.N) || got.Trusted() != 0 {
		t.Fatalf("started at %d, trusted %d, want %d and 0", got.Started(), got.Trusted(), cp.N)
	}
	sameState(t, "signed checkpoint", got, full)
	if !bytes.Equal(got.Encode(), full.Encode()) {
		t.Fatal("the entries differ")
	}
}

// Anything that does not bind the state to the log is ignored, and the answer is a full
// replay's.
func TestSignedCheckpointFallsBack(t *testing.T) {
	f, cp, ca := signedLog(t, 12)
	raws := f.log.raws()
	full, _ := restoreFrom(t, raws, nil, nil)
	_, body, _ := ParseCheckpoint(cp.Raw)
	other := bytes.Clone(body)
	other[len(other)-1] ^= 1
	forged := sealCheckpoint(cp.N, cp.Head, other)
	moved := sealCheckpoint(cp.N-1, cp.Head, body)
	wrongHead := sealCheckpoint(cp.N, [32]byte{9}, body)
	// The next entry after the checkpoint entry is not a checkpoint.
	late := sealCheckpoint(cp.N+1, cp.Head, body)
	for name, c := range map[string]*Checkpoint{
		"a body the entry does not commit to": &forged,
		"a number that is not the entry's":    &moved,
		"a head that is not the entry's prev": &wrongHead,
		"a number that is another entry":      &late,
	} {
		got, err := signedRestore(t, raws, ca, c)
		if err != nil || got.Started() != 0 {
			t.Fatalf("%s: started %d, %v", name, got.Started(), err)
		}
		sameState(t, name, got, full)
	}
	// No CA key to check the signer against.
	if got, err := signedRestore(t, raws, nil, &cp); err != nil || got.Started() != 0 {
		t.Fatalf("no CA: started %d, %v", got.Started(), err)
	}
	// Another CA key: the genesis itself names a different CA, so the log is refused in full.
	_, otherCA, _ := ed25519.GenerateKey(rand.Reader)
	otherKey, _ := KeyV2(otherCA)
	if got, err := signedRestore(t, raws, otherKey, &cp); err == nil || got.Started() != 0 {
		t.Fatalf("other CA: started %d, %v", got.Started(), err)
	}
}

// A checkpoint entry signed by a delegated admin, not the CA, is ignored: the node cannot
// tell without the state that the key is delegated.
func TestSignedCheckpointNeedsTheCA(t *testing.T) {
	f := newV2(t)
	ca, _ := KeyV2(f.ca)
	randomRun(t, f, 13, 300, func(int) {})
	d, cp := f.log.CheckpointDraft()
	f.add(t, f.admin, d)
	raws := f.log.raws()
	got, err := signedRestore(t, raws, ca, &cp)
	if err != nil || got.Started() != 0 || got.Len() != uint64(len(raws)) {
		t.Fatalf("started %d, len %d, %v", got.Started(), got.Len(), err)
	}
}

// A broken chain before the checkpoint is not hidden by the signature after it.
func TestSignedCheckpointChain(t *testing.T) {
	f, cp, ca := signedLog(t, 14)
	raws := f.log.raws()
	swapped := append([][]byte(nil), raws...)
	swapped[5], swapped[6] = swapped[6], swapped[5]
	if _, err := signedRestore(t, swapped, ca, &cp); err == nil {
		t.Fatal("a log with entries out of order was restored")
	}
	forked := append([][]byte(nil), raws...)
	forked[3] = f.log.raws()[4]
	if _, err := signedRestore(t, forked, ca, &cp); err == nil {
		t.Fatal("a log with a replaced entry was restored")
	}
}

// The log tells its owner of each CA-signed checkpoint it appends, once, with the state the
// entry committed to, and of no other.
func TestOnSigned(t *testing.T) {
	f := newV2(t)
	ca, _ := KeyV2(f.ca)
	randomRun(t, f, 16, 200, func(int) {})
	l := NewLogV2("acme", ca)
	var got []Checkpoint
	l.OnSigned(func(c Checkpoint) { got = append(got, c) })
	for _, raw := range f.log.raws() {
		if ok, err := l.Append(raw); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	if len(got) != 0 {
		t.Fatalf("%d calls with no checkpoint entry", len(got))
	}
	d, want := l.CheckpointDraft()
	raw, err := l.Seal(f.ca, d)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := l.Append(raw); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if len(got) != 1 || got[0].N != want.N || !bytes.Equal(got[0].Raw, want.Raw) {
		t.Fatalf("got %d calls, want one with the state of entry %d", len(got), want.N)
	}
	// An entry that commits to another state is taken, and does not call.
	raw, err = l.Seal(f.ca, Draft{Kind: KindCheckpoint, F: [][]byte{make([]byte, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := l.Append(raw); !ok || err != nil || len(got) != 1 {
		t.Fatalf("%v, %v, %d calls", ok, err, len(got))
	}
}

// A checkpoint draft is signed on another machine from its bytes and the network id alone, and
// the log takes the result like one it signed itself. It signs nothing else, and a draft that
// another entry overtook is a fork.
func TestOfflineCheckpoint(t *testing.T) {
	f := newV2(t)
	randomRun(t, f, 17, 40, func(int) {})
	body, err := f.log.Unsigned(nil, Draft{Kind: KindCheckpoint})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := SignOffline(f.log.Network(), f.ca, body)
	if err != nil {
		t.Fatal(err)
	}
	n := f.log.Len()
	if added, err := f.log.Append(raw); err != nil || !added || f.log.Len() != n+1 {
		t.Fatalf("added %v, len %d, %v", added, f.log.Len(), err)
	}
	e, err := ParseV2(raw)
	if err != nil || e.Kind != KindCheckpoint {
		t.Fatalf("kind %d, %v", e.Kind, err)
	}

	stale, err := f.log.Unsigned(nil, Draft{Kind: KindCheckpoint})
	if err != nil {
		t.Fatal(err)
	}
	f.add(t, f.ca, Draft{Kind: KindCheckpoint, F: [][]byte{make([]byte, 32)}})
	raw, err = SignOffline(f.log.Network(), f.ca, stale)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Append(raw); !errors.Is(err, ErrFork) {
		t.Fatalf("stale draft: %v", err)
	}

	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := SignOffline(f.log.Network(), other, body); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("another key: %v", err)
	}
	body[1] = KindPolicy
	if _, err := SignOffline(f.log.Network(), f.ca, body); !errors.Is(err, ErrBadEntry) {
		t.Fatalf("another kind: %v", err)
	}
}

// FuzzDecodeState: whatever a state checkpoint holds, decoding it never panics, and a state
// it decodes to answers its readers and encodes to a canonical form that decodes back to
// itself (#488).
func FuzzDecodeState(f *testing.F) {
	fx := newV2(f)
	randomRun(f, fx, 11, 60, func(int) {})
	f.Add(fx.log.st.encode())
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := decodeState(b, "acme", nil)
		if err != nil {
			return
		}
		snapView(s.snapshot())
		c := s.encode()
		s2, err := decodeState(c, "acme", nil)
		if err != nil {
			t.Fatalf("the canonical form does not decode: %v", err)
		}
		if !bytes.Equal(s2.encode(), c) {
			t.Fatal("the canonical form changes on a second round")
		}
	})
}

// pinnedState is the SHA-256 of the state checkpoint of testdata/checkpoint-pinned.v2, a
// fixed log of every entry kind that changes the state, refused ones and re-admitted
// workloads included. A change that moves it changes the checkpoint bytes, which the disk
// format allows only with a new checkpointVersion. It was taken before #488 changed how the
// state is held, and again on 2026-12-03 when the CA rekey added its fields and moved
// checkpointVersion to 2 (the bytes held across #488, which is what the pin proved). On
// 2026-12-08 a grant gained its expiry (atlas/rfc/0047, D9), one number per grant, and
// checkpointVersion became 3; the log has no expiring grant, so that number is 0 throughout.
const pinnedState = "d411be217346ef784113f88ce7e20ea089edd9f61b805c5e2d972ad648abe7b3"

// TestCheckpointBytesPinned: the checkpoint bytes of a fixed log do not move, both from a
// full apply and from a decode of those bytes (#488).
func TestCheckpointBytesPinned(t *testing.T) {
	l, err := LoadLogV2(filepath.Join("testdata", "checkpoint-pinned.v2"), "acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	b := l.st.encode()
	if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != pinnedState {
		t.Fatalf("the checkpoint bytes moved: sha256 %s, pinned %s", got, pinnedState)
	}
	s, err := decodeState(b, "acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.encode(), b) {
		t.Fatal("a decoded checkpoint encodes to other bytes")
	}
}

// pinnedStateV1 is the SHA-256 of the state body of testdata/checkpoint-pinned.v1, the
// checkpoint format 1 bytes of the same fixed log, taken before the CA rekey added its fields.
const pinnedStateV1 = "8d0a93da2f794317c1d8128008a85a3ff3ccf0c7590a51557eb7f1dce5f9b55f"

// A node whose stored checkpoint is of format 1, written before the CA rekey, does not read
// it as a version 2 one: the checkpoint is ignored and the restore applies every entry, with
// no entry lost and the state a full apply gives.
func TestCheckpointV1FallsBackToReplay(t *testing.T) {
	old, err := os.ReadFile(filepath.Join("testdata", "checkpoint-pinned.v1"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(old[checkpointHdr:])); got != pinnedStateV1 || old[len(checkpointTag)] != 1 {
		t.Fatalf("the v1 fixture changed: body sha256 %s, version %d", got, old[len(checkpointTag)])
	}
	if _, _, err := ParseCheckpoint(old); !errors.Is(err, ErrCheckpoint) {
		t.Fatalf("a format 1 checkpoint parsed as format %d: %v", checkpointVersion, err)
	}
	l, err := LoadLogV2(filepath.Join("testdata", "checkpoint-pinned.v2"), "acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	raws := l.raws()
	cp := Checkpoint{N: binary.BigEndian.Uint64(old[len(checkpointTag)+1:]), Raw: old}
	copy(cp.Head[:], old[len(checkpointTag)+9:])
	if cp.N != uint64(len(raws)) || cp.Head != l.Head() {
		t.Fatalf("the fixture is for %d entries, the log has %d", cp.N, len(raws))
	}
	got, err := restoreFrom(t, raws, &Trust{N: cp.N, Head: cp.Head}, &cp)
	if err != nil {
		t.Fatalf("a format 1 checkpoint failed the restore: %v", err)
	}
	if got.Started() != 0 || got.Len() != uint64(len(raws)) {
		t.Fatalf("started at %d with %d entries of %d: the old checkpoint was used or entries were lost", got.Started(), got.Len(), len(raws))
	}
	sameState(t, "format 1", got, l)
}
