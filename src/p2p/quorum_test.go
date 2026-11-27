package p2p

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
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
	_, next := testGuardians(40)
	three := next[4*keySize : 7*keySize]
	at := f.t0
	for name, c := range map[string]struct {
		kind   byte
		keys   []byte
		labels string
		k, exp uint64
	}{
		"k of 0":           {KindGuardians, three, "", 0, day},
		"k at half":        {KindGuardians, next[:4*keySize], "", 2, day},
		"k past n":         {KindGuardians, three, "", 4, day},
		"no keys":          {KindGuardians, nil, "", 1, day},
		"a short key":      {KindGuardians, three[:3*keySize-1], "", 2, day},
		"a duplicate key":  {KindGuardians, append(slices.Clone(three[:2*keySize]), three[:keySize]...), "", 2, day},
		"too few labels":   {KindGuardians, three, "a\nb", 2, day},
		"a long label":     {KindGuardians, three, "a\nb\n" + strings.Repeat("x", MaxLabel+1), 2, day},
		"a control char":   {KindGuardians, three, "a\nb\nc\x01", 2, day},
		"no expiry":        {KindGuardians, three, "", 2, 0},
		"past 7 days":      {KindGuardians, three, "", 2, 7*day + 1},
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
	if _, err := f.open(KindGuardians, three, "Ada\nZoë Ünal\n", 2, at, day); err != nil {
		t.Errorf("labels, one empty: %v", err)
	}
	if got := len(f.log.Snapshot().Recovery().Open); got != 2 {
		t.Errorf("%d requests open, want 2", got)
	}
}

// A signature counts once, from a guardian of the set in force, over the request's own
// payload in this network; the k-th applies the change, which voids every other request.
func TestQuorumChange(t *testing.T) {
	f := newQuorum(t)
	_, next := testGuardians(6)
	// The new set keeps guardian 0, drops 1 to 3 and adds two new keys: 2 of 3.
	set := append(slices.Clone(f.gpub[:keySize]), next[4*keySize:]...)
	id, err := f.open(KindGuardians, set, "kept\nnew one\nnew two", 2, f.t0, day)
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
	at := f.t0 + 1
	refused(t, "a key outside the set", f.sign(id, stranger, payload, at))
	refused(t, "a proposed key not in force", f.sign(id, newKey, payload, at))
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
	s = f.log.Snapshot()
	keys, k := s.Guardians()
	if !bytes.Equal(keys, set) || k != 2 {
		t.Fatalf("the third signature did not apply: k %d", k)
	}
	r := s.Recovery()
	if !slices.Equal(r.Labels, []string{"kept", "new one", "new two"}) || !slices.Equal(r.SignedAt, []int64{int64(at), 0, 0}) || len(r.Open) != 0 {
		t.Errorf("after the change: %+v", r)
	}
	refused(t, "a voided request", f.sign(other, f.guardians[0], o.Payload("acme"), at+4))
	// The old guardians are out: a new request needs the new set.
	id2, err := f.open(KindRehearsal, next[5*keySize:], "", 1, at+5, day)
	if err != nil {
		t.Fatal(err)
	}
	p2 := f.request(t, id2).Payload("acme")
	refused(t, "an old guardian", f.sign(id2, f.guardians[1], p2, at+6))
	if err := f.sign(id2, newKey, p2, at+6); err != nil {
		t.Fatal(err)
	}
	// The set in force signs the next certificate: the old guardians cannot, the new can.
	member := groupKey(1)
	body := testBody(t, "acme", 1, int64(at)+3600, member)
	newSet := []ed25519.PrivateKey{f.guardians[0], newKey, ed25519.NewKeyFromSeed(bytes.Repeat([]byte{6}, 32))}
	if _, err := f.log.Add(member, Draft{Kind: KindEpoch, Time: at + 7, F: [][]byte{cosign(body, f.guardians, 1, 2, 3)}}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("the old guardians signed a certificate: %v", err)
	}
	f.add(t, member, Draft{Kind: KindEpoch, Time: at + 7, F: [][]byte{cosign(body, newSet, 1, 2)}})
	if f.log.Snapshot().Cert().Epoch != 1 {
		t.Error("the new guardians' certificate was not installed")
	}
}

// A rehearsal at k records its entry time and changes nothing else: the set, k, the
// certificate and the other open requests stay.
func TestQuorumRehearsal(t *testing.T) {
	f := newQuorum(t)
	_, next := testGuardians(6)
	now := time.Now().Unix()
	f.add(t, groupKey(1), Draft{Kind: KindEpoch, F: [][]byte{cosign(testBody(t, "acme", 1, now+3600, groupKey(1)), f.guardians, 0, 1, 2)}})
	change, err := f.open(KindGuardians, next[3*keySize:], "", 2, f.t0, day)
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
}

// A request expires by its entries' times, never the wall clock: a signature at or after
// its expiry is refused. At most maxOpen unexpired requests are open; an expired one makes
// room.
func TestQuorumExpiry(t *testing.T) {
	f := newQuorum(t)
	_, next := testGuardians(6)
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
	if _, err := f.open(KindRehearsal, next[5*keySize:], "", 1, late+60, 100); err != nil {
		t.Errorf("the expired request makes room: %v", err)
	}
	if got := len(f.log.Snapshot().Recovery().Open); got != maxOpen {
		t.Errorf("%d open, want %d with the expired one pruned", got, maxOpen)
	}
}

// A payload reads back as written; anything else, trailing bytes included, is refused.
func TestQuorumPayload(t *testing.T) {
	_, keys := testGuardians(3)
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
