package p2p

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func TestIsqrt(t *testing.T) {
	for n := range 100_000 {
		r := isqrt(n)
		if r*r > n || (r+1)*(r+1) <= n {
			t.Fatalf("isqrt(%d) = %d", n, r)
		}
	}
}

// TestLayeredFolds: a run of changes keeps every value, never writes a map an earlier
// value still reads, and keeps top within the fold bound.
func TestLayeredFolds(t *testing.T) {
	want := map[int]int{}
	var m layered[int, int]
	var history []layered[int, int]
	var seen []map[int]int
	r := rand.New(rand.NewPCG(1, 2))
	for range 5000 {
		ch := map[int]struct{}{}
		for range 1 + r.IntN(3) {
			k := r.IntN(2000)
			want[k]++
			ch[k] = struct{}{}
		}
		m = m.next(ch, func(k int) int { return want[k] })
		if len(m.top) > max(64, isqrt(m.baseLen())) {
			t.Fatalf("top = %d over base %d", len(m.top), m.baseLen())
		}
		history, seen = append(history, m), append(seen, maps.Clone(want))
	}
	for i, h := range history {
		if got := maps.Collect(h.all()); !maps.Equal(got, seen[i]) || h.len() != len(seen[i]) {
			t.Fatalf("value %d changed after later ones were made", i)
		}
	}
}

// TestSnapshotIncremental: over a random run of every entry kind that changes a snapshot
// map, refused ones included, the snapshot built on the last one equals a full rebuild
// after every entry.
func TestSnapshotIncremental(t *testing.T) {
	f := newV2(t)
	taken := randomRun(t, f, 7, 3000, func(i int) { sameSnapshot(t, i, f.log) })
	if taken < 1000 {
		t.Fatalf("only %d of the entries were taken; the run does not reach the fold", taken)
	}
}

// randomRun adds steps random entries of every kind that changes the state to f's log,
// refused ones included, and calls each after every entry taken. It returns how many were.
func randomRun(t testing.TB, f *v2Fixture, seed uint64, steps int, each func(i int)) (taken int) {
	r := rand.New(rand.NewPCG(seed, 11))
	now := uint64(time.Now().Unix())
	who := func() []byte { return fmt.Appendf(nil, "p%d", r.IntN(12)) }
	key := func(i int) []byte {
		return append([]byte{KeyEd25519}, ed25519.NewKeyFromSeed(hashOf(fmt.Appendf(nil, "k%d", i))).Public().(ed25519.PublicKey)...)
	}
	var nodes []peer.ID
	for range 40 {
		nodes = append(nodes, randomID(t))
	}
	var people, admits, creds, grants [][2][]byte // subject, the entry that made it
	pick := func(s [][2][]byte) ([2][]byte, bool) {
		if len(s) == 0 {
			return [2][]byte{}, false
		}
		return s[r.IntN(len(s))], true
	}
	token := func() []byte { h := sha256.Sum256(fmt.Appendf(nil, "t%d", r.IntN(60))); return h[:] }
	globs := [][]byte{nil, []byte("acme/*"), []byte("acme/a*")}
	for i := range steps {
		var d Draft
		switch op := r.IntN(11); op {
		case 0:
			d = Draft{Kind: KindPerson, Expires: now + uint64(r.IntN(3))*3600, F: [][]byte{who(), []byte("Ada")}} // re-adding a live person moves its expiry
		case 1:
			d = Draft{Kind: KindAdmit, F: [][]byte{[]byte(nodes[r.IntN(len(nodes))]), []byte("laptop"), who()}}
		case 2:
			var id, aaguid []byte
			if r.IntN(2) == 0 {
				id, aaguid = fmt.Appendf(nil, "raw-%d", r.IntN(80)), make([]byte, 16)
			}
			d = Draft{Kind: KindCredential, F: [][]byte{who(), key(r.IntN(80)), id, aaguid}}
		case 3:
			d = Draft{Kind: KindGrant, Arg: uint64(roleRead << r.IntN(2)), F: [][]byte{who(), globs[r.IntN(len(globs))]}}
		case 4:
			if g, ok := pick(grants); ok {
				d = Draft{Kind: KindUngrant, F: [][]byte{g[0], hashOf(g[1])}}
			}
		case 5:
			if p, ok := pick(people); ok {
				d = Draft{Kind: KindRevokePerson, F: [][]byte{p[0], hashOf(p[1])}}
			}
		case 6:
			if c, ok := pick(creds); ok {
				d = Draft{Kind: KindRevokeCredential, F: [][]byte{c[0], hashOf(c[1])}}
			}
		case 7:
			if a, ok := pick(admits); ok {
				d = Draft{Kind: KindRevokeNode, F: [][]byte{a[0], hashOf(a[1])}}
			}
		case 8:
			d = Draft{Kind: KindInvite, Arg: uint64(roleRead), Expires: now + 3600, F: [][]byte{token(), who()}}
		case 9:
			d = Draft{Kind: KindJoin, F: [][]byte{token(), fmt.Appendf(nil, "j%d", r.IntN(200)), key(r.IntN(80)), nil, nil}}
		case 10:
			d = Draft{Kind: KindRevokeInvite, F: [][]byte{token()}}
		}
		if d.Kind == 0 {
			continue
		}
		raw, err := f.log.Add(f.admin, d)
		if err != nil {
			continue
		}
		taken++
		switch d.Kind {
		case KindPerson:
			people = append(people, [2][]byte{d.F[0], raw})
		case KindAdmit:
			admits = append(admits, [2][]byte{d.F[0], raw})
		case KindCredential:
			creds = append(creds, [2][]byte{d.F[1], raw})
		case KindGrant:
			grants = append(grants, [2][]byte{d.F[0], raw})
		}
		each(i)
	}
	return taken
}

// sameSnapshot fails unless the log's snapshot equals one built from nothing.
func sameSnapshot(t *testing.T, i int, l *LogV2) {
	t.Helper()
	got := l.Snapshot()
	last := l.st.last
	l.st.last = nil
	want := l.st.snapshot(l.methods)
	l.st.last = last
	for name, eq := range map[string]bool{
		"peers":   maps.EqualFunc(maps.Collect(got.peers.all()), maps.Collect(want.peers.all()), equalGrant),
		"creds":   maps.EqualFunc(maps.Collect(got.creds.all()), maps.Collect(want.creds.all()), equalGrant),
		"pass":    maps.Equal(maps.Collect(got.pass.all()), maps.Collect(want.pass.all())),
		"inv":     maps.Equal(maps.Collect(got.inv.all()), maps.Collect(want.inv.all())),
		"invites": reflect.DeepEqual(got.Invites(), want.Invites()),
	} {
		if !eq {
			t.Fatalf("entry %d: the incremental %s differ from a full rebuild", i, name)
		}
	}
}

func equalGrant(a, b held) bool { return reflect.DeepEqual(a.grant(), b.grant()) }

// TestLayeredSorted: a layered map with a sorted base keeps every value across folds, as the
// hash base does, reads by []byte without a copy, and never changes an earlier value.
func TestLayeredSorted(t *testing.T) {
	want := map[string]int{}
	src := map[string]struct{}{}
	for i := range 300 {
		k := fmt.Sprintf("k%03d", (i*7)%300)
		want[k], src[k] = i, struct{}{}
	}
	m := layerSorted(src, func(k string) int { return want[k] })
	var history []layered[string, int]
	var seen []map[string]int
	r := rand.New(rand.NewPCG(3, 4))
	for range 2000 {
		ch := map[string]struct{}{}
		for range 1 + r.IntN(3) {
			k := fmt.Sprintf("k%03d", r.IntN(600))
			want[k]++
			ch[k] = struct{}{}
		}
		m = m.next(ch, func(k string) int { return want[k] })
		history, seen = append(history, m), append(seen, maps.Clone(want))
	}
	for i, h := range history {
		if got := maps.Collect(h.all()); !maps.Equal(got, seen[i]) || h.len() != len(seen[i]) {
			t.Fatalf("value %d changed after later ones were made", i)
		}
	}
	for k, v := range want {
		if got, ok := getString(m, []byte(k)); !ok || got != v {
			t.Fatalf("getString(%q) = %d, %v; want %d", k, got, ok, v)
		}
	}
	if _, ok := getString(m, []byte("none")); ok {
		t.Fatal("a missing key was found")
	}
	if _, ok := getString(m, nil); ok {
		t.Fatal("the empty key was found")
	}
}
