package p2p

import (
	"errors"
	"os"
	"strings"
	"testing"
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
