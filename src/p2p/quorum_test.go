package p2p

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"filippo.io/edwards25519"
	"fmt"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const day = uint64(24 * time.Hour / time.Second)

// quorumFixture is newV2's network, 3 of 4 guardians, with requests opened and signed at
// entry times the test picks.
type quorumFixture struct {
	*v2Fixture
	t0 uint64
}

func newQuorum(t *testing.T) *quorumFixture {
	t.Helper()
	return &quorumFixture{newV2(t), uint64(time.Now().Unix()) + 10}
}

// open adds a request of kind for keys and k at entry time at, expiring exp after it, and
// returns its id.
func (f *quorumFixture) open(kind byte, keys []byte, labels string, k, at, exp uint64) ([32]byte, error) {
	raw, err := f.log.Add(f.admin, Draft{Kind: kind, Time: at, Expires: at + exp, Arg: k, F: [][]byte{keys, []byte(labels)}})
	return sha256.Sum256(raw), err
}

func (f *quorumFixture) request(t *testing.T, id [32]byte) Quorum {
	t.Helper()
	for _, q := range f.log.Snapshot().Recovery().Open {
		if q.ID == id {
			return q
		}
	}
	t.Fatalf("request %x is not open", id[:4])
	return Quorum{}
}

// sign adds guardian key's signature of payload to request id at entry time at.
func (f *quorumFixture) sign(id [32]byte, key ed25519.PrivateKey, payload []byte, at uint64) error {
	pub := key.Public().(ed25519.PublicKey)
	_, err := f.log.Add(f.admin, Draft{Kind: KindQuorumSign, Time: at, F: [][]byte{id[:], pub, ed25519.Sign(key, payload)}})
	return err
}

func refused(t *testing.T, name string, err error) {
	t.Helper()
	var q QuorumError
	if !errors.Is(err, ErrBadEntry) || !errors.As(err, &q) {
		t.Errorf("%s: %v, want a refused quorum entry", name, err)
	}
}

// A request's set is 1 to 32 distinct Ed25519 keys with n/2 < k <= n, its labels are text,
// and it expires after its time and within 7 days of it; the log refuses anything else.
func TestQuorumRequestRules(t *testing.T) {
	f := newQuorum(t)
	_, next := p2ptest.Guardians(40)
	three := next[4*keySize : 8*keySize] // four keys: with k 3 the smallest set that recovers
	at := f.t0
	for name, c := range map[string]struct {
		kind   byte
		keys   []byte
		labels string
		k, exp uint64
	}{
		"k of 0":           {KindGuardians, three, "", 0, day},
		"k at half":        {KindGuardians, next[:4*keySize], "", 2, day},
		"k past n":         {KindGuardians, three, "", 5, day},
		"no keys":          {KindGuardians, nil, "", 1, day},
		"a short key":      {KindGuardians, three[:4*keySize-1], "", 3, day},
		"a duplicate key":  {KindGuardians, append(slices.Clone(three[:3*keySize]), three[:keySize]...), "", 3, day},
		"too few labels":   {KindGuardians, three, "a\nb", 3, day},
		"a long label":     {KindGuardians, three, "a\nb\nc\n" + strings.Repeat("x", MaxLabel+1), 3, day},
		"a control char":   {KindGuardians, three, "a\nb\nc\nd\x01", 3, day},
		"no expiry":        {KindGuardians, three, "", 3, 0},
		"past 7 days":      {KindGuardians, three, "", 3, 7*day + 1},
		"labelled rehears": {KindRehearsal, three[:keySize], "x", 1, day},
	} {
		_, err := f.open(c.kind, c.keys, c.labels, c.k, at, c.exp)
		refused(t, name, err)
	}
	// 33 keys do not fit a log field; the rule holds on its own as well.
	var q QuorumError
	if _, err := f.open(KindGuardians, next[:33*keySize], "", 17, at, day); err == nil {
		t.Error("33 keys: added")
	}
	if err := CheckGuardians(next[:33*keySize], 17); !errors.As(err, &q) {
		t.Errorf("33 keys: %v", err)
	}
	if _, err := f.open(KindGuardians, next[:32*keySize], "", 17, at, 7*day); err != nil {
		t.Errorf("32 keys, k 17, 7 days: %v", err)
	}
	if _, err := f.open(KindGuardians, three, "Ada\nZoë Ünal\n\n", 3, at, day); err != nil {
		t.Errorf("labels, one empty: %v", err)
	}
	if got := len(f.log.Snapshot().Recovery().Open); got != 2 {
		t.Errorf("%d requests open, want 2", got)
	}
}

// A signature counts once, from a guardian of the set in force or a key the change adds,
// over the request's own payload in this network; the k-th of the set in force and every
// new key's applies the change, which voids every other request.
func TestQuorumChange(t *testing.T) {
	f := newQuorum(t)
	_, next := p2ptest.Guardians(6)
	// The new set keeps guardians 0 and 1, drops 2 and 3 and adds two new keys: 3 of 4.
	set := append(slices.Clone(f.gpub[:2*keySize]), next[4*keySize:]...)
	id, err := f.open(KindGuardians, set, "kept\nkept too\nnew one\nnew two", 3, f.t0, day)
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.open(KindRehearsal, next[5*keySize:], "", 1, f.t0, day)
	if err != nil {
		t.Fatal(err)
	}
	q, o := f.request(t, id), f.request(t, other)
	payload := q.Payload("acme")
	stranger := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32))
	newKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{5}, 32)) // in the proposed set, not in force
	newKey2 := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{6}, 32))
	at := f.t0 + 1
	refused(t, "a key outside the set", f.sign(id, stranger, payload, at))
	refused(t, "a proposed key's signature of another payload", f.sign(id, newKey, o.Payload("acme"), at))
	refused(t, "another request's payload", f.sign(id, f.guardians[0], o.Payload("acme"), at))
	refused(t, "another network", f.sign(id, f.guardians[0], q.Payload("other"), at))
	wrongKind := q
	wrongKind.Kind = KindRehearsal
	refused(t, "another kind", f.sign(id, f.guardians[0], wrongKind.Payload("acme"), at))
	refused(t, "an unknown request", f.sign([32]byte{1}, f.guardians[0], payload, at))
	_, err = f.log.Add(f.admin, Draft{Kind: KindQuorumSign, Time: at, F: [][]byte{id[:], f.gpub[:keySize], make([]byte, 63)}})
	refused(t, "a 63-byte signature", err)
	if err := f.sign(id, f.guardians[0], payload, at); err != nil {
		t.Fatal(err)
	}
	refused(t, "a second signature", f.sign(id, f.guardians[0], payload, at+1))
	if err := f.sign(id, f.guardians[1], payload, at+2); err != nil {
		t.Fatal(err)
	}
	s := f.log.Snapshot()
	if keys, k := s.Guardians(); !bytes.Equal(keys, f.gpub) || k != 3 {
		t.Fatalf("two of three signatures changed the set: k %d", k)
	}
	if r := s.Recovery(); r.SignedAt[0] != int64(at) || r.SignedAt[1] != int64(at+2) || r.SignedAt[2] != 0 {
		t.Errorf("signed at %v", r.SignedAt)
	}
	if err := f.sign(id, f.guardians[3], payload, at+3); err != nil {
		t.Fatal(err)
	}
	if keys, _ := f.log.Snapshot().Guardians(); !bytes.Equal(keys, f.gpub) {
		t.Fatal("k guardians in force applied a change whose new keys had not signed")
	}
	if err := f.sign(id, newKey, payload, at+4); err != nil {
		t.Fatal(err)
	}
	if keys, _ := f.log.Snapshot().Guardians(); !bytes.Equal(keys, f.gpub) {
		t.Fatal("one of two new keys applied the change")
	}
	if err := f.sign(id, newKey2, payload, at+5); err != nil {
		t.Fatal(err)
	}
	s = f.log.Snapshot()
	keys, k := s.Guardians()
	if !bytes.Equal(keys, set) || k != 3 {
		t.Fatalf("the last new key's signature did not apply: k %d", k)
	}
	r := s.Recovery()
	if !slices.Equal(r.Labels, []string{"kept", "kept too", "new one", "new two"}) || !slices.Equal(r.SignedAt, []int64{int64(at), int64(at + 2), int64(at + 4), int64(at + 5)}) || len(r.Open) != 0 {
		t.Errorf("after the change: %+v", r)
	}
	refused(t, "a voided request", f.sign(other, f.guardians[0], o.Payload("acme"), at+6))
	// Guardians 2 and 3 are out: a new request needs the new set.
	id2, err := f.open(KindRehearsal, next[5*keySize:], "", 1, at+7, day)
	if err != nil {
		t.Fatal(err)
	}
	p2 := f.request(t, id2).Payload("acme")
	refused(t, "an old guardian", f.sign(id2, f.guardians[2], p2, at+8))
	if err := f.sign(id2, newKey, p2, at+8); err != nil {
		t.Fatal(err)
	}
	// The set in force signs the next certificate: the old guardians cannot, the new can.
	member := groupKey(1)
	body := testBody(t, "acme", 1, int64(at)+3600, member)
	newSet := []ed25519.PrivateKey{f.guardians[0], f.guardians[1], newKey, newKey2}
	if _, err := f.log.Add(member, Draft{Kind: KindEpoch, Time: at + 9, F: [][]byte{cosign(body, f.guardians, 1, 2, 3)}}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("the old guardians signed a certificate: %v", err)
	}
	f.add(t, member, Draft{Kind: KindEpoch, Time: at + 9, F: [][]byte{cosign(body, newSet, 1, 2, 3)}})
	if f.log.Snapshot().Cert().Epoch != 1 {
		t.Error("the new guardians' certificate was not installed")
	}
}

// A rehearsal at k records its entry time and changes nothing else: the set, k, the
// certificate and the other open requests stay. A change of the set then clears it, since
// it proved the old set.
func TestQuorumRehearsal(t *testing.T) {
	f := newQuorum(t)
	privs, next := p2ptest.Guardians(6)
	now := time.Now().Unix()
	f.add(t, groupKey(1), Draft{Kind: KindEpoch, F: [][]byte{cosign(testBody(t, "acme", 1, now+3600, groupKey(1)), f.guardians, 0, 1, 2)}})
	change, err := f.open(KindGuardians, next[2*keySize:], "", 3, f.t0, day)
	if err != nil {
		t.Fatal(err)
	}
	id, err := f.open(KindRehearsal, next[5*keySize:], "", 1, f.t0, day)
	if err != nil {
		t.Fatal(err)
	}
	payload := f.request(t, id).Payload("acme")
	before := f.log.Snapshot()
	for i, g := range f.guardians[:3] {
		if err := f.sign(id, g, payload, f.t0+uint64(i)+1); err != nil {
			t.Fatal(err)
		}
	}
	s := f.log.Snapshot()
	keys, k := s.Guardians()
	if r := s.Recovery(); r.Rehearsed != int64(f.t0+3) || len(r.Open) != 1 || r.Open[0].ID != change {
		t.Errorf("after the rehearsal: %+v", r)
	}
	if c := s.Cert(); !bytes.Equal(keys, f.gpub) || k != 3 || c.Epoch != 1 || !bytes.Equal(c.Body, before.Cert().Body) {
		t.Error("a rehearsal changed the set, k or the certificate")
	}
	if before.Recovery().Rehearsed != 0 || len(before.Recovery().Open) != 2 {
		t.Error("an earlier snapshot changed")
	}

	cp := f.request(t, change).Payload("acme")
	for i, g := range append(slices.Clone(privs[2:]), f.guardians[:3]...) {
		if keys, _ := f.log.Snapshot().Guardians(); bytes.Equal(keys, next[2*keySize:]) {
			break // applied
		}
		if err := f.sign(change, g, cp, f.t0+uint64(i)+10); err != nil {
			t.Fatal(err)
		}
	}
	after := f.log.Snapshot()
	if keys, _ := after.Guardians(); !bytes.Equal(keys, next[2*keySize:]) || after.Recovery().Rehearsed != 0 {
		t.Errorf("after the change: %x rehearsed %d, want the new set and no rehearsal", keys, after.Recovery().Rehearsed)
	}
	if s.Recovery().Rehearsed != int64(f.t0+3) {
		t.Error("the change altered an earlier snapshot's rehearsal")
	}
}

// The recovery rule on k and n (k < n and 2k - n > 1, the rule RecoveryReady holds, #442) is
// not a rule of the log: apply and replay take every set CheckGuardians takes, on every
// version, so an old log with a weaker set still loads and Raft cannot fork over it. The rule
// is asked where one node chooses: Signable (a guardian signing) and CheckNewGuardians
// (proposing). A rehearsal's one key is always signable.
func TestGuardianChangeMustRecover(t *testing.T) {
	_, next := p2ptest.Guardians(40)
	for _, c := range []struct{ n, k int }{{1, 1}, {2, 2}, {3, 2}, {3, 3}, {4, 4}, {5, 3}} {
		f := newQuorum(t)
		keys := next[:c.n*keySize]
		id, err := f.open(KindGuardians, keys, "", uint64(c.k), f.t0, day)
		if err != nil {
			t.Fatalf("%d of %d: the log refused what CheckGuardians takes: %v", c.k, c.n, err)
		}
		if f.request(t, id).Signable() == nil || CheckNewGuardians(keys, uint64(c.k)) == nil {
			t.Errorf("%d of %d: a guardian would sign it or it could be proposed", c.k, c.n)
		}
	}
	for _, c := range []struct{ n, k int }{{4, 3}, {5, 4}, {6, 4}, {7, 5}, {32, 17}} {
		f := newQuorum(t)
		keys := next[:c.n*keySize]
		id, err := f.open(KindGuardians, keys, "", uint64(c.k), f.t0, day)
		if err != nil {
			t.Fatalf("%d of %d: %v", c.k, c.n, err)
		}
		if err := f.request(t, id).Signable(); err != nil {
			t.Errorf("%d of %d: a guardian would refuse a set that recovers: %v", c.k, c.n, err)
		}
		if err := RecoveryReady(c.n, c.k, true); err != nil {
			t.Errorf("%d of %d: signable but RecoveryReady refuses: %v", c.k, c.n, err)
		}
	}
	f := newQuorum(t)
	id, err := f.open(KindRehearsal, next[:keySize], "", 1, f.t0, day)
	if err != nil {
		t.Fatalf("a rehearsal's one key: %v", err)
	}
	if err := f.request(t, id).Signable(); err != nil {
		t.Errorf("a guardian refused a rehearsal: %v", err)
	}
}

// A log whose guardian set cannot recover (written before the rule, here by its genesis)
// loads and applies as ever, and says so in the log once: k of n, cannot recover, rotate.
func TestWeakGuardianSetWarns(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	weak := func(n, k int) string {
		_, ca, _ := ed25519.GenerateKey(rand.Reader)
		_, keys := p2ptest.Guardians(n)
		l := NewLogV2("acme", nil, testMethods)
		caKey, _ := KeyV2(ca)
		if _, err := l.Add(ca, Draft{Kind: KindGenesis, Arg: uint64(k), F: [][]byte{caKey, keys}}); err != nil {
			t.Fatalf("%d of %d: the log refused a set CheckGuardians takes: %v", k, n, err)
		}
		path := filepath.Join(t.TempDir(), "log")
		if err := l.Save(path); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if _, err := LoadLogV2(path, "acme", nil, testMethods); err != nil {
			t.Fatalf("%d of %d: a weak set stopped the log loading: %v", k, n, err)
		}
		return out.String()
	}
	for _, c := range []struct{ n, k int }{{3, 2}, {3, 3}} {
		got := weak(c.n, c.k)
		if !strings.Contains(got, "cannot recover") || !strings.Contains(got, "rotate") || !strings.Contains(got, fmt.Sprintf("k=%d", c.k)) {
			t.Errorf("%d of %d: no warning on load:\n%s", c.k, c.n, got)
		}
	}
	if got := weak(4, 3); strings.Contains(got, "cannot recover") {
		t.Errorf("3 of 4 warned:\n%s", got)
	}
}

// RecoveryReady wants a set that survives one lost and one compromised guardian, rehearsed.
func TestRecoveryReady(t *testing.T) {
	for _, c := range []struct {
		n, k      int
		rehearsed bool
		ok        bool
	}{
		{1, 1, true, false}, {2, 2, true, false}, {3, 2, true, false}, {5, 3, true, false},
		{4, 3, false, false}, {4, 3, true, true}, {5, 4, true, true}, {7, 5, true, true},
	} {
		if err := RecoveryReady(c.n, c.k, c.rehearsed); (err == nil) != c.ok {
			t.Errorf("%d of %d rehearsed %v: %v", c.k, c.n, c.rehearsed, err)
		}
	}
}

// A request expires by its entries' times, never the wall clock: a signature at or after
// its expiry is refused. At most maxOpen unexpired requests are open; an expired one makes
// room.
func TestQuorumExpiry(t *testing.T) {
	f := newQuorum(t)
	_, next := p2ptest.Guardians(6)
	late := f.t0 + 30*day // far past any wall clock check
	id, err := f.open(KindRehearsal, next[5*keySize:], "", 1, late, 60)
	if err != nil {
		t.Fatal(err)
	}
	payload := f.request(t, id).Payload("acme")
	if err := f.sign(id, f.guardians[0], payload, late+59); err != nil {
		t.Errorf("a signature before the expiry: %v", err)
	}
	for i := range maxOpen - 1 {
		if _, err := f.open(KindRehearsal, next[5*keySize:], "", 1, late+59, uint64(i)+100); err != nil {
			t.Fatal(err)
		}
	}
	_, err = f.open(KindRehearsal, next[5*keySize:], "", 1, late+59, 100)
	refused(t, "a ninth open request", err)
	refused(t, "at the expiry", f.sign(id, f.guardians[1], payload, late+60))
	if err := f.sign(id, f.guardians[1], payload, 1<<63); err == nil {
		t.Error("a signature past 2^63, which wraps negative as an int64, was accepted") // the log refuses its time
	}
	if _, err := f.open(KindRehearsal, next[5*keySize:], "", 1, late+60, 100); err != nil {
		t.Errorf("the expired request makes room: %v", err)
	}
	if got := len(f.log.Snapshot().Recovery().Open); got != maxOpen {
		t.Errorf("%d open, want %d with the expired one pruned", got, maxOpen)
	}
}

// A payload reads back as written; anything else, trailing bytes included, is refused.
func TestQuorumPayload(t *testing.T) {
	_, keys := p2ptest.Guardians(3)
	q := Quorum{Kind: KindGuardians, ID: [32]byte{7}, Keys: keys, K: 2, Labels: []string{"a", "", "Zoë"}, Expires: 1_800_000_000}
	b := q.Payload("acme")
	got, network, err := ParseQuorum(b)
	if err != nil || network != "acme" || got.Kind != q.Kind || got.ID != q.ID || !bytes.Equal(got.Keys, keys) || got.K != 2 || !slices.Equal(got.Labels, q.Labels) || got.Expires != q.Expires {
		t.Fatalf("%+v %q %v", got, network, err)
	}
	if !bytes.Equal(got.Payload(network), b) {
		t.Error("the payload does not encode back to itself")
	}
	r := Quorum{Kind: KindRehearsal, ID: [32]byte{7}, Keys: keys[:keySize], K: 1, Expires: 1}
	if got, _, err := ParseQuorum(r.Payload("acme")); err != nil || got.Kind != KindRehearsal || got.Labels != nil {
		t.Errorf("a rehearsal: %+v %v", got, err)
	}
	for name, bad := range map[string][]byte{
		"trailing": append(slices.Clone(b), 0), "short": b[:len(b)-1], "empty": nil,
		"a cert":  append([]byte(certTag), b[len(certTag):]...),
		"version": append(append([]byte(tagGuardians), 2), b[len(tagGuardians)+1:]...),
	} {
		if _, _, err := ParseQuorum(bad); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

// weakKeys are keys Go's ed25519.Verify accepts but that bind no one, and a real key.
func weakKeys(t *testing.T) map[string][]byte {
	t.Helper()
	small := make([]byte, keySize)
	small[0] = 1
	twin := bytes.Repeat([]byte{0xff}, keySize)
	twin[0], twin[31] = 0xee, 0x7f
	// y = 2 is not the y of any point on the curve.
	off := make([]byte, keySize)
	off[0] = 2
	_, real := p2ptest.Guardians(1)
	return map[string][]byte{"identity": small, "identity, non-canonical": twin, "off the curve": off, "real": real}
}

// A strong key is a curve point in its canonical encoding of order above 8.
func TestStrongKey(t *testing.T) {
	w := weakKeys(t)
	for _, name := range []string{"identity", "identity, non-canonical", "off the curve"} {
		if strongKey(w[name]) {
			t.Errorf("%s: strong", name)
		}
	}
	if !strongKey(w["real"]) {
		t.Error("a real key is not strong")
	}
	// The order-2 point (0, -1) and the y = 0 order-4 points are small order as well.
	order2 := bytes.Repeat([]byte{0xff}, keySize)
	order2[0], order2[31] = 0xec, 0x7f
	if strongKey(order2) || strongKey(make([]byte, keySize)) {
		t.Error("a small-order point is strong")
	}
	// A strong point written with y + p instead of y: it decodes, so only the canonical
	// check refuses it. Of y = 2..18 some are on the curve; take the first.
	for y := byte(2); y < 19; y++ {
		k := make([]byte, keySize)
		k[0] = y
		if !strongKey(k) {
			continue
		}
		nc := bytes.Repeat([]byte{0xff}, keySize) // p = 2^255 - 19 is ed ff .. ff 7f
		nc[0], nc[31] = 0xed+y, 0x7f
		if _, err := new(edwards25519.Point).SetBytes(nc); err != nil || strongKey(nc) {
			t.Errorf("y = %d: the non-canonical twin decodes %v, strong %v", y, err == nil, strongKey(nc))
		}
		return
	}
	t.Error("no y below 19 is a strong point")
}

// The forgeable keys never enter the log: not in a request, not in the genesis, and not as
// a delegated admin or a credential.
func TestWeakKeysRefused(t *testing.T) {
	f := newQuorum(t)
	for name, k := range weakKeys(t) {
		if name == "real" {
			continue
		}
		_, err := f.open(KindGuardians, append(slices.Clone(f.gpub[:2*keySize]), k...), "", 2, f.t0, day)
		refused(t, name+" in a request", err)
		if err := CheckGuardians(k, 1); err == nil {
			t.Errorf("%s: a set of it checks out", name)
		}
		tagged := append([]byte{KeyEd25519}, k...)
		if _, err := f.log.Add(f.ca, Draft{Kind: KindDelegate, F: [][]byte{tagged}}); err == nil {
			t.Errorf("%s: delegated", name)
		}
		// Taking a weak key away needs only a well-formed one, so an older log's can go.
		if _, err := f.log.Add(f.ca, Draft{Kind: KindUndelegate, F: [][]byte{tagged}}); err != nil {
			t.Errorf("%s: undelegate refused: %v", name, err)
		}
		if _, err := f.log.Add(f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("nobody"), tagged}}); err == nil {
			t.Errorf("%s: a credential", name)
		}
	}
	// Two forgeable keys that differ in bytes: the set the reviewer reproduced.
	w := weakKeys(t)
	two := append(slices.Clone(w["identity"]), w["identity, non-canonical"]...)
	_, err := f.open(KindGuardians, two, "", 2, f.t0, day)
	refused(t, "both encodings of the identity", err)
	g := NewLogV2("acme", nil, testMethods)
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	caKey, _ := KeyV2(ca)
	if _, err := g.Add(ca, Draft{Kind: KindGenesis, Arg: 2, F: [][]byte{caKey, two}}); err == nil {
		t.Error("a genesis naming the forgeable keys")
	}
}

// A new guardian proves its key by signing the change; the order of signatures is free, the
// newcomer's time is its own signing entry's, and a rehearsal takes current guardians only.
func TestQuorumProofOfPossession(t *testing.T) {
	f := newQuorum(t)
	newKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{5}, 32))
	pub := newKey.Public().(ed25519.PublicKey)
	set := append(slices.Clone(f.gpub[:3*keySize]), pub...)
	id, err := f.open(KindGuardians, set, "", 3, f.t0, day)
	if err != nil {
		t.Fatal(err)
	}
	payload := f.request(t, id).Payload("acme")
	if err := f.sign(id, newKey, payload, f.t0+1); err != nil {
		t.Fatal(err)
	}
	refused(t, "the newcomer twice", f.sign(id, newKey, payload, f.t0+2))
	for i := range 3 {
		if keys, _ := f.log.Snapshot().Guardians(); !bytes.Equal(keys, f.gpub) {
			t.Fatalf("applied after %d of 3 guardians in force", i)
		}
		if err := f.sign(id, f.guardians[i], payload, f.t0+10+uint64(i)); err != nil {
			t.Fatal(err)
		}
	}
	s := f.log.Snapshot()
	if keys, _ := s.Guardians(); !bytes.Equal(keys, set) {
		t.Fatal("the guardians' signatures after the newcomer's did not apply")
	}
	want := []int64{int64(f.t0 + 10), int64(f.t0 + 11), int64(f.t0 + 12), int64(f.t0 + 1)}
	if got := s.Recovery().SignedAt; !slices.Equal(got, want) {
		t.Errorf("signed at %v, want %v", got, want)
	}

	// A rehearsal's throwaway key is no guardian: its signature is refused, the guardians' count.
	g := newQuorum(t)
	rid, err := g.open(KindRehearsal, pub, "", 1, g.t0, day)
	if err != nil {
		t.Fatal(err)
	}
	refused(t, "a rehearsal's own key", g.sign(rid, newKey, g.request(t, rid).Payload("acme"), g.t0+1))
}

// An admin's cancel drops an open request and frees its slot; a request that is not open,
// one cancelled already, or a cancel from a key that is no admin changes nothing.
func TestQuorumCancel(t *testing.T) {
	f := newQuorum(t)
	_, next := p2ptest.Guardians(6)
	var ids [][32]byte
	for i := range maxOpen {
		id, err := f.open(KindRehearsal, next[i%5*keySize:i%5*keySize+keySize], "", 1, f.t0+uint64(i), day)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, err := f.open(KindRehearsal, next[:keySize], "", 1, f.t0+9, day); err == nil {
		t.Fatal("a ninth request opened")
	}
	cancel := func(by *ecdsa.PrivateKey, id [32]byte, at uint64) error {
		_, err := f.log.Add(by, Draft{Kind: KindQuorumCancel, Time: at, F: [][]byte{id[:]}})
		return err
	}
	before := f.log.Snapshot()
	if err := cancel(newV2(t).admin, ids[3], f.t0+10); err == nil {
		t.Fatal("a stranger cancelled a request")
	}
	if err := cancel(f.admin, ids[3], f.t0+10); err != nil {
		t.Fatal(err)
	}
	if got := len(f.log.Snapshot().Recovery().Open); got != maxOpen-1 || len(before.Recovery().Open) != maxOpen {
		t.Fatalf("%d open after a cancel, %d before: a snapshot must not change", got, len(before.Recovery().Open))
	}
	for _, q := range f.log.Snapshot().Recovery().Open {
		if q.ID == ids[3] {
			t.Fatal("the cancelled request is still open")
		}
	}
	refused(t, "cancelling twice", cancel(f.admin, ids[3], f.t0+11))
	refused(t, "an unknown id", cancel(f.admin, [32]byte{1}, f.t0+11))
	if err := f.sign(ids[3], f.guardians[0], nil, f.t0+12); err == nil {
		t.Fatal("a cancelled request took a signature")
	}
	if _, err := f.open(KindRehearsal, next[:keySize], "", 1, f.t0+13, day); err != nil {
		t.Fatalf("the freed slot: %v", err)
	}
}

// Every quorum entry first drops the requests whose time has passed, so a full table of
// expired requests never blocks the next one, a sign or a cancel; and a refused entry
// changes nothing, the expired ones included.
func TestQuorumSweep(t *testing.T) {
	fill := func() (*quorumFixture, [][32]byte, []byte) {
		f := newQuorum(t)
		_, next := p2ptest.Guardians(6)
		var ids [][32]byte
		for i := range maxOpen {
			id, err := f.open(KindRehearsal, next[i%5*keySize:i%5*keySize+keySize], "", 1, f.t0+uint64(i), 100)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return f, ids, next
	}
	late := uint64(1000)

	f, _, next := fill()
	if _, err := f.open(KindRehearsal, next[:keySize], "", 1, f.t0+late, day); err != nil {
		t.Fatalf("open after all 8 expired: %v", err)
	}
	if got := len(f.log.Snapshot().Recovery().Open); got != 1 {
		t.Fatalf("%d open after the sweep, want 1", got)
	}

	f, ids, _ := fill()
	refused(t, "a sign on an expired request", f.sign(ids[0], f.guardians[0], nil, f.t0+late))
	if got := len(f.log.Snapshot().Recovery().Open); got != maxOpen {
		t.Fatalf("a refused sign swept: %d open, want %d", got, maxOpen)
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindQuorumCancel, Time: f.t0 + late, F: [][]byte{ids[1][:]}}); err == nil {
		t.Fatal("cancelled an expired request")
	}
	if got := len(f.log.Snapshot().Recovery().Open); got != maxOpen {
		t.Fatalf("a refused cancel swept: %d open, want %d", got, maxOpen)
	}

	// A cancel of a live request sweeps the expired ones alongside.
	f, _, next = fill()
	idLive, err := f.open(KindRehearsal, next[5*keySize:6*keySize], "", 1, f.t0+late, day)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindQuorumCancel, Time: f.t0 + late + 1, F: [][]byte{idLive[:]}}); err != nil {
		t.Fatal(err)
	}
	if got := len(f.log.Snapshot().Recovery().Open); got != 0 {
		t.Fatalf("%d open after a cancel, want 0", got)
	}
}

// A guardian change after a certificate marks it superseded, so the new set re-certifies at
// once; the next epoch, signed by the new set, clears the mark. With no certificate yet
// there is nothing to supersede.
func TestCertStale(t *testing.T) {
	f := newQuorum(t)
	now := time.Now().Unix()
	if f.log.Snapshot().CertStale() {
		t.Fatal("stale before any certificate")
	}
	f.add(t, groupKey(1), Draft{Kind: KindEpoch, F: [][]byte{cosign(testBody(t, "acme", 1, now+3600, groupKey(1)), f.guardians, 0, 1, 2)}})
	if f.log.Snapshot().CertStale() {
		t.Fatal("stale right after a certificate")
	}
	set := f.gpub // the same four keys: no new key, so no proof of possession needed
	id, err := f.open(KindGuardians, set, "", 3, f.t0, day)
	if err != nil {
		t.Fatal(err)
	}
	payload := f.request(t, id).Payload("acme")
	before := f.log.Snapshot()
	for i, g := range f.guardians[:3] {
		if err := f.sign(id, g, payload, f.t0+uint64(i)+1); err != nil {
			t.Fatal(err)
		}
	}
	s := f.log.Snapshot()
	if !s.CertStale() || before.CertStale() {
		t.Fatalf("stale %v after the change, %v in the snapshot before it", s.CertStale(), before.CertStale())
	}
	f.add(t, groupKey(2), Draft{Kind: KindEpoch, F: [][]byte{cosign(testBody(t, "acme", 2, now+7200, groupKey(2)), f.guardians, 0, 1, 2)}})
	if f.log.Snapshot().CertStale() || f.log.Snapshot().Cert().Epoch != 2 {
		t.Fatal("the new set's certificate did not clear the mark")
	}
}
