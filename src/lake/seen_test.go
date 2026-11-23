package lake

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // test ids only
	"encoding/binary"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
)

func ids(seed uint64, n, hashLen int) [][]byte {
	r := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // test data
	out := make([][]byte, 0, n)
	for range n {
		id := make([]byte, hashLen)
		for i := range id {
			id[i] = byte(r.Uint32()) //nolint:gosec // truncation is the point: a random byte
		}
		out = append(out, id)
	}
	slices.SortFunc(out, bytes.Compare)
	return slices.CompactFunc(out, bytes.Equal)
}

func seenRoot(t testing.TB) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func TestSeenRoundTrip(t *testing.T) {
	root := seenRoot(t)
	for seed, hl := range map[uint64]int{20: 20, 32: 32} {
		in := ids(seed, 5000, hl)
		if err := MergeSeen(root, nil, SeenCommit, hl, in, "a.seen"); err != nil {
			t.Fatal(err)
		}
		s, err := OpenSeen(root, "a.seen")
		if err != nil {
			t.Fatal(err)
		}
		if s.Count() != len(in) || s.HashLen() != hl || s.Kind() != SeenCommit {
			t.Errorf("hash %d: count %d, hash %d, kind %d", hl, s.Count(), s.HashLen(), s.Kind())
		}
		for _, id := range in {
			if !s.Has(id) {
				t.Fatalf("hash %d: %x missing", hl, id)
			}
		}
		for _, id := range ids(99, 500, hl) {
			if _, ok := slices.BinarySearchFunc(in, id, bytes.Compare); s.Has(id) != ok {
				t.Fatalf("hash %d: Has(%x) = %v", hl, id, !ok)
			}
		}
		if s.Has(make([]byte, hl+1)) {
			t.Error("Has accepted an id of the wrong length")
		}
		_ = s.Close()
	}

	// Empty, unsorted and corrupt inputs.
	if err := MergeSeen(root, nil, SeenTree, 20, nil, "empty.seen"); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenSeen(root, "empty.seen"); err != nil || s.Count() != 0 || s.Has(make([]byte, 20)) {
		t.Errorf("empty index: %v", err)
	}
	in := ids(1, 10, 20)
	slices.Reverse(in)
	if err := MergeSeen(root, nil, SeenBlob, 20, in, "bad.seen"); err == nil {
		t.Error("unsorted ids were accepted")
	}
	b, _ := root.ReadFile("a.seen")
	binary.LittleEndian.PutUint64(b[12:], 7)
	if err := root.WriteFile("corrupt.seen", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSeen(root, "corrupt.seen"); err == nil {
		t.Error("a corrupt count was accepted")
	}
}

// Property: merging gives the sorted union, whatever the overlap.
func TestSeenMerge(t *testing.T) {
	root := seenRoot(t)
	for seed := range uint64(20) {
		a := ids(seed, int(seed*37%400), 20)
		b := ids(seed+100, int(seed*53%300), 20)
		b = append(b, a[:len(a)/3]...)
		slices.SortFunc(b, bytes.Compare)
		b = slices.CompactFunc(b, bytes.Equal)
		if err := MergeSeen(root, nil, SeenCommit, 20, a, "old.seen"); err != nil {
			t.Fatal(err)
		}
		old, err := OpenSeen(root, "old.seen")
		if err != nil {
			t.Fatal(err)
		}
		if err := MergeSeen(root, old, SeenCommit, 20, b, "new.seen"); err != nil {
			t.Fatal(err)
		}
		_ = old.Close()
		got, err := root.ReadFile("new.seen")
		if err != nil {
			t.Fatal(err)
		}
		want := slices.Concat(a, b)
		slices.SortFunc(want, bytes.Compare)
		want = slices.CompactFunc(want, bytes.Equal)
		if !bytes.Equal(got[seenHeader:], bytes.Join(want, nil)) {
			t.Fatalf("seed %d: merge is not the sorted union", seed)
		}
		if err := MergeSeen(root, old, SeenTree, 20, nil, "x.seen"); err == nil {
			t.Fatal("merging another kind was accepted")
		}
	}
}

func BenchmarkSeenHas(b *testing.B) {
	root := seenRoot(b)
	in := ids(7, 1_000_000, 20)
	if err := MergeSeen(root, nil, SeenBlob, 20, in, "b.seen"); err != nil {
		b.Fatal(err)
	}
	s, err := OpenSeen(root, "b.seen")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	probe := sha1.Sum([]byte("probe")) //nolint:gosec // test ids only
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			s.Has(in[i%len(in)])
		} else {
			s.Has(probe[:])
		}
	}
}
