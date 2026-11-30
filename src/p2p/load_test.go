package p2p

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// loadFrames reads a fixture's file as raw entries.
func loadFrames(t *testing.T, f *fixtureV2) [][]byte {
	t.Helper()
	b, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	var raws [][]byte
	for len(b) > 0 {
		raw, rest, err := NextFrame(b, maxEntry)
		if err != nil {
			t.Fatal(err)
		}
		raws, b = append(raws, raw), rest
	}
	return raws
}

func frames(raws [][]byte) []byte {
	var b []byte
	for _, r := range raws {
		b = AppendFrame(b, r)
	}
	return b
}

// A log of several blocks loads to the same head as it was saved with, and a bad entry in
// a later block fails the load with that entry's index. When two entries are bad, the one
// first in log order is the error, whatever its kind: a gap wins over a forged signature
// after it in the same block. A failed Restore leaves the log as it was.
func TestLoadBlocks(t *testing.T) {
	f := v2File(t, 4*loadBlock+40)
	raws := loadFrames(t, f)
	good, err := LoadLogV2(f.path, "acme", nil, testMethods)
	if err != nil {
		t.Fatal(err)
	}
	if good.Len() != uint64(len(raws)) || good.Head() != hash256(raws[len(raws)-1]) {
		t.Fatalf("loaded %d entries, want %d with the last entry's hash as head", good.Len(), len(raws))
	}

	forged := 3*loadBlock + 7
	bad := make([][]byte, len(raws))
	copy(bad, raws)
	sig := append([]byte(nil), raws[forged]...)
	sig[len(sig)-1] ^= 1
	bad[forged] = sig
	l := NewLogV2("acme", nil, testMethods)
	if err := l.Restore(frames(raws[:5])); err != nil {
		t.Fatal(err)
	}
	head := l.Head()
	err = l.Restore(frames(bad))
	if !errors.Is(err, ErrBadEntry) || !strings.Contains(err.Error(), " 775:") {
		t.Fatalf("forged signature at %d: got %v, want %v at that index", forged, err, ErrBadEntry)
	}
	if l.Len() != 5 || l.Head() != head {
		t.Fatalf("a failed Restore changed the log: %d entries", l.Len())
	}

	swapped := forged - 4 // the same block: its entries before the forged one still apply first
	bad[swapped], bad[swapped+1] = bad[swapped+1], bad[swapped]
	if err := l.Restore(frames(bad)); !errors.Is(err, ErrGap) {
		t.Fatalf("swapped entries at %d before a forged one at %d: got %v, want %v", swapped, forged, err, ErrGap)
	}
	if l.Len() != 5 || l.Head() != head {
		t.Fatalf("a failed Restore changed the log: %d entries", l.Len())
	}
}

// Load's workers check a credential's key in parallel, and apply trusts only their yes: a
// log whose last entry binds a small-order key fails to load, while the same entry with a
// real key loads.
func TestLoadKeyChecked(t *testing.T) {
	f := v2File(t, loadBlock+3)
	good, err := LoadLogV2(f.path, "acme", nil, testMethods)
	if err != nil {
		t.Fatal(err)
	}
	raws := loadFrames(t, f)
	who := []byte{0, 0, 0, 'p'}
	for name, key := range map[string][]byte{"small order": weakKeys(t)["identity"], "real": ed25519.NewKeyFromSeed(hashOf([]byte("x"))).Public().(ed25519.PublicKey)} {
		d := Draft{Kind: KindCredential, Time: uint64(time.Now().Unix()), F: [][]byte{who, append([]byte{KeyEd25519}, key...), nil, nil}}
		raw, err := newDomainV2("acme").seal(f.ca, good.Len(), good.Head(), d)
		if err != nil {
			t.Fatal(err)
		}
		err = NewLogV2("acme", nil, testMethods).Restore(frames(append(raws[:len(raws):len(raws)], raw)))
		if name == "real" && err != nil {
			t.Fatalf("a real key: %v", err)
		}
		if name != "real" && (!errors.Is(err, ErrBadEntry) || !strings.Contains(err.Error(), "not a key")) {
			t.Fatalf("a %s key: got %v, want %v: the credential is not a key", name, err, ErrBadEntry)
		}
	}
}

// A Restore trusts what this node verified only where the log is byte for byte that: a
// trusted prefix skips its signature checks, and a flipped byte in it, a trust for another
// log, a reordered or truncated prefix, a trust past the end of the log, a log shorter than
// the trust, or a bad entry after it gets the answer a full check gives. Trust is used once.
func TestRestoreTrust(t *testing.T) {
	f := v2File(t, 2*loadBlock+20)
	raws := loadFrames(t, f)
	full, err := LoadLogV2(f.path, "acme", nil, testMethods)
	if err != nil {
		t.Fatal(err)
	}
	n := len(raws) - 5
	trust := &Trust{N: uint64(n), Head: hash256(raws[n-1])}
	restore := func(t *testing.T, tr *Trust, raws [][]byte) (*LogV2, error) {
		t.Helper()
		l := NewLogV2("acme", nil, testMethods)
		l.TrustNext(tr)
		return l, l.Restore(frames(raws))
	}
	flip := func(i int) [][]byte {
		bad := slices.Clone(raws)
		bad[i] = append([]byte(nil), raws[i]...)
		bad[i][len(bad[i])-1] ^= 1
		return bad
	}
	swap := func(i, j int) [][]byte {
		bad := slices.Clone(raws)
		bad[i], bad[j] = bad[j], bad[i]
		return bad
	}

	l, err := restore(t, trust, raws)
	if err != nil || l.skipped != n || l.Len() != full.Len() || l.Head() != full.Head() {
		t.Fatalf("a trusted prefix: err %v, skipped %d of %d", err, l.skipped, n)
	}
	if err := l.Restore(frames(raws)); err != nil || l.skipped != 0 {
		t.Fatalf("a second Restore: err %v, skipped %d, want a full check", err, l.skipped)
	}

	for name, c := range map[string]struct {
		tr   *Trust
		raws [][]byte
		err  string // "" for a log that loads
	}{
		"a flipped byte in the prefix": {trust, flip(loadBlock + 9), " 265: p2p: the signature"},
		"a trust for another log":      {&Trust{N: uint64(n), Head: hash256(raws[0])}, raws, ""},
		"a log shorter than the trust": {trust, raws[:n-1], ""},
		"a forged entry after it":      {trust, flip(n + 2), fmt.Sprintf(" %d: p2p: the signature", n+2)},
		"a reordered prefix":           {trust, swap(loadBlock+3, loadBlock+4), "full"},
		"a truncated prefix":           {trust, slices.Delete(slices.Clone(raws), 7, 8), "full"},
		"a marker index past the end":  {&Trust{N: 1 << 40, Head: trust.Head}, raws, ""},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := restore(t, c.tr, c.raws)
			if c.err == "full" { // the error a full check gives
				_, want := restore(t, nil, c.raws)
				if want == nil || err == nil || err.Error() != want.Error() {
					t.Fatalf("got %v, want the full check's %v", err, want)
				}
				return
			}
			if c.err != "" {
				if !errors.Is(err, ErrBadEntry) || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("got %v, want %v with %q", err, ErrBadEntry, c.err)
				}
				return
			}
			want, _ := restore(t, nil, c.raws)
			if err != nil || l.skipped != 0 || l.Head() != want.Head() || l.Len() != uint64(len(c.raws)) {
				t.Fatalf("err %v, skipped %d, want a full check and the same log", err, l.skipped)
			}
		})
	}
}
