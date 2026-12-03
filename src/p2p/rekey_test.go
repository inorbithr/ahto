package p2p

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"
)

// rekeyFixture is newV2's network with the log fenced to reader 4, the first that knows a
// rekey, and a new CA key to move to.
type rekeyFixture struct {
	*quorumFixture
	next ed25519.PrivateKey
	key  []byte
	at   uint64
}

func newRekey(t *testing.T) *rekeyFixture {
	t.Helper()
	f := &rekeyFixture{quorumFixture: newQuorum(t), at: 0}
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: rekeyReader})
	f.at = f.t0
	_, f.next, _ = ed25519.GenerateKey(rand.Reader)
	f.key, _ = KeyV2(f.next)
	return f
}

func (f *rekeyFixture) tick() uint64 { f.at++; return f.at }

// open has signer open a rekey to key, expiring a day on.
func (f *rekeyFixture) open(signer crypto.Signer, key []byte) ([32]byte, error) {
	at := f.tick()
	raw, err := f.log.Add(signer, Draft{Kind: KindRekey, Time: at, Expires: at + day, F: [][]byte{key}})
	return sha256.Sum256(raw), err
}

func (f *rekeyFixture) current(t *testing.T) Quorum {
	t.Helper()
	q, ok := f.log.Snapshot().Rekey(int64(f.at))
	if !ok {
		t.Fatal("no rekey is open")
	}
	return q
}

// guardianSign has guardian i sign the open rekey with its own key.
func (f *rekeyFixture) guardianSign(t *testing.T, i int) error {
	t.Helper()
	q := f.current(t)
	g := f.guardians[i]
	_, err := f.log.Add(g, Draft{Kind: KindQuorumSign, Time: f.tick(), F: [][]byte{q.ID[:], g.Public().(ed25519.PublicKey), ed25519.Sign(g, q.Payload("acme"))}})
	return err
}

// prove has the new key sign the open rekey's payload; by is who submits it.
func (f *rekeyFixture) prove(t *testing.T, by crypto.Signer, newKey crypto.Signer) error {
	t.Helper()
	q := f.current(t)
	kt, _ := KeyV2(newKey)
	sum := sha256.Sum256(q.Payload("acme"))
	sig, err := sign(newKey, kt[0], sum[:])
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.log.Add(by, Draft{Kind: KindRekeyProof, Time: f.tick(), F: [][]byte{q.ID[:], sig}})
	return err
}

func (f *rekeyFixture) done(t *testing.T) {
	t.Helper()
	if _, err := f.open(f.guardians[0], f.key); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := f.guardianSign(t, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.prove(t, f.next, f.next); err != nil {
		t.Fatal(err)
	}
}

// k guardians and the new key's proof replace the CA; from that entry the old CA and every
// key it delegated are refused, the new CA is the one admin, and the log replays alike.
func TestRekeyQuorum(t *testing.T) {
	f := newRekey(t)
	f.done(t)
	if _, ok := f.log.Snapshot().Rekey(int64(f.at)); ok {
		t.Fatal("the rekey is still open after it completed")
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindPolicy, Time: f.tick(), F: [][]byte{[]byte("enterprise"), {0}}}); err == nil {
		t.Fatal("a key the old CA delegated still writes")
	}
	if _, err := f.log.Add(f.ca, Draft{Kind: KindDelegate, Time: f.tick(), F: [][]byte{f.key}}); err == nil {
		t.Fatal("the old CA still writes")
	}
	adminKey, _ := KeyV2(f.admin)
	if _, err := f.log.Add(f.next, Draft{Kind: KindDelegate, Time: f.tick(), F: [][]byte{adminKey}}); err != nil {
		t.Fatalf("the new CA cannot delegate: %v", err)
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindPolicy, Time: f.tick(), F: [][]byte{[]byte("enterprise"), {0}}}); err != nil {
		t.Fatalf("a key the new CA delegated: %v", err)
	}
	re := NewLogV2("acme", nil, testMethods)
	if err := re.Restore(f.log.Encode()); err != nil || string(re.st.ca) != string(f.key) || len(re.st.cas) != 2 {
		t.Fatalf("replay: %v", err)
	}
}

// One short of k, or k without the new key's proof, or the proof without k, changes nothing.
func TestRekeyNeedsAll(t *testing.T) {
	f := newRekey(t)
	if _, err := f.open(f.guardians[0], f.key); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := f.guardianSign(t, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.prove(t, f.next, f.next); err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Add(f.ca, Draft{Kind: KindDelegate, Time: f.tick(), F: [][]byte{f.key}}); err != nil {
		t.Fatalf("k-1 guardians and a proof replaced the CA: %v", err)
	}
	g := newRekey(t)
	if _, err := g.open(g.guardians[0], g.key); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := g.guardianSign(t, i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.log.Add(g.ca, Draft{Kind: KindDelegate, Time: g.tick(), F: [][]byte{g.key}}); err != nil {
		t.Fatalf("k guardians without the proof replaced the CA: %v", err)
	}
	if err := g.prove(t, g.guardians[3], g.ca); err == nil {
		t.Fatal("a proof by the wrong key was taken")
	}
	if err := g.guardianSign(t, 0); err == nil {
		t.Fatal("a guardian signed twice")
	}
}

// The admin who opens a rekey can cancel it; no admin can cancel a guardian's.
func TestRekeyGuardianAuthored(t *testing.T) {
	f := newRekey(t)
	id, err := f.open(f.guardians[0], f.key)
	if err != nil {
		t.Fatal(err)
	}
	cancel := func(id [32]byte) error {
		_, err := f.log.Add(f.admin, Draft{Kind: KindQuorumCancel, Time: f.tick(), F: [][]byte{id[:]}})
		return err
	}
	if err := cancel(id); err == nil {
		t.Fatal("an admin cancelled a rekey a guardian opened")
	}
	if _, err := f.open(f.admin, f.key); err == nil {
		t.Fatal("an admin replaced a guardian's rekey")
	}
	if _, ok := f.log.Snapshot().Rekey(int64(f.at)); !ok {
		t.Fatal("the guardian's rekey is gone")
	}
	h := newRekey(t)
	aid, err := h.open(h.admin, h.key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.log.Add(h.admin, Draft{Kind: KindQuorumCancel, Time: h.tick(), F: [][]byte{aid[:]}}); err != nil {
		t.Fatalf("an admin cannot cancel its own rekey: %v", err)
	}
}

// A guardian key opens one rekey between completed rotations, and a key that was CA is never
// CA again.
func TestRekeyOneOpen(t *testing.T) {
	f := newRekey(t)
	if _, err := f.open(f.guardians[0], f.key); err != nil {
		t.Fatal(err)
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	ok, _ := KeyV2(other)
	if _, err := f.open(f.guardians[0], ok); err == nil {
		t.Fatal("a guardian opened a second rekey")
	}
	if _, err := f.open(f.guardians[1], ok); err != nil {
		t.Fatalf("another guardian replaces the open rekey: %v", err)
	}
	caKey, _ := KeyV2(f.ca)
	if _, err := f.open(f.guardians[2], caKey); err == nil {
		t.Fatal("a rekey to the CA in force opened")
	}
	if _, err := f.open(f.guardians[2], []byte{9, 9}); err == nil {
		t.Fatal("a rekey to a bad key opened")
	}
}

// The kinds are never non-critical, a node below reader 4 is refused them, and a reader
// above the newest there is cannot be asked for.
func TestRekeyNonCritical(t *testing.T) {
	f := newRekey(t)
	at := f.tick()
	if _, err := f.log.Add(f.guardians[0], Draft{Kind: KindRekey, Flags: FlagNonCritical, Time: at, Expires: at + day, F: [][]byte{f.key}}); err == nil {
		t.Fatal("a non-critical rekey was taken")
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindMinReader, Time: f.tick(), Arg: maxReader + 1}); err == nil {
		t.Fatal("a reader above the newest was taken")
	}
	g := newQuorum(t)
	at = g.t0
	if _, err := g.log.Add(g.guardians[0], Draft{Kind: KindRekey, Time: at, Expires: at + day, F: [][]byte{f.key}}); err == nil {
		t.Fatal("a rekey before KindMinReader 4 was taken")
	}
}

// A node that does not know the rekey kinds stops at the first, and halts on a later entry
// of a kind it knows rather than judging it by the old CA.
func TestRekeyReaderGate(t *testing.T) {
	f := newRekey(t)
	f.done(t)
	adminKey, _ := KeyV2(f.admin)
	f.add(t, f.next, Draft{Kind: KindDelegate, Time: f.tick(), F: [][]byte{adminKey}})
	f.add(t, f.admin, Draft{Kind: KindPolicy, Time: f.tick(), F: [][]byte{[]byte("enterprise"), {0}}})
	old := NewLogV2("acme", nil, testMethods)
	old.pretend(3, KindAttestation)
	err := old.load(f.log.Encode(), nil, nil)
	if err == nil || !errors.Is(err, errCritical) {
		t.Fatalf("an old reader loaded a log with a rekey: %v", err)
	}
}

// The state checkpoint carries the CA in force, the earlier ones, the open rekey and the
// guardians that opened one; a restore from it and a replay agree, and a pinned log still
// takes the checkpoint after the CA changed.
func TestRekeyCheckpointAndPin(t *testing.T) {
	f := newRekey(t)
	if _, err := f.open(f.guardians[0], f.key); err != nil {
		t.Fatal(err)
	}
	if err := f.guardianSign(t, 1); err != nil {
		t.Fatal(err)
	}
	body := f.log.st.encode()
	caKey, _ := KeyV2(f.ca)
	st, err := decodeState(body, "acme", caKey)
	if err != nil || st.rekey == nil || len(st.opened) != keySize || len(st.rekey.Signers) != keySize {
		t.Fatalf("an open rekey did not round trip: %v", err)
	}
	if _, err := decodeState(body, "acme", f.key); err == nil {
		t.Fatal("a state for another genesis CA was taken")
	}
	for _, i := range []int{0, 2} {
		if err := f.guardianSign(t, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.prove(t, f.next, f.next); err != nil {
		t.Fatal(err)
	}
	body = f.log.st.encode()
	st, err = decodeState(body, "acme", caKey)
	if err != nil || string(st.ca) != string(f.key) || len(st.cas) != 2 || st.rekeyAt == 0 || st.rekey != nil {
		t.Fatalf("a completed rekey did not round trip: %v ca %v cas %d at %d open %v", err, string(st.ca) == string(f.key), len(st.cas), st.rekeyAt, st.rekey)
	}
	pinned := NewLogV2("acme", caKey, testMethods)
	if err := pinned.Restore(f.log.Encode()); err != nil || string(pinned.st.ca) != string(f.key) {
		t.Fatalf("a pinned log did not follow the rekey: %v", err)
	}
}

// A completed rekey tells the snapshot the new CA, its entry's index and time, and the admin
// keys it fenced; the new CA delegates one again through an unsigned draft it signs offline,
// and a node started from the state checkpoint knows all of it.
func TestRekeyRotation(t *testing.T) {
	f := newRekey(t)
	if r := f.log.Snapshot().Rotation(); r.At != 0 || r.Time != 0 || len(r.Fenced) != 0 || r.MinReader != rekeyReader {
		t.Fatalf("before a rekey: %+v", r)
	}
	f.done(t)
	adminKey, _ := KeyV2(f.admin)
	r := f.log.Snapshot().Rotation()
	if string(r.CA) != string(f.key) || r.At == 0 || r.Time != f.at || len(r.Fenced) == 0 || !slices.ContainsFunc(r.Fenced, func(k []byte) bool { return bytes.Equal(k, adminKey) }) {
		t.Fatalf("after a rekey: %+v at %d", r, f.at)
	}
	draft, err := f.log.Unsigned(r.CA, Draft{Kind: KindDelegate, Time: f.tick(), F: [][]byte{adminKey}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SignOffline("acme", f.ca, draft); err == nil {
		t.Fatal("the old CA signed a draft made for the new one")
	}
	if _, err := SignOffline("acme", f.next, append(bytes.Clone(draft), 0)); err == nil {
		t.Fatal("a draft with trailing bytes was signed")
	}
	raw, err := SignOffline("acme", f.next, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Append(raw); err != nil {
		t.Fatalf("the signed delegation: %v", err)
	}
	if _, err := SignOffline("acme", f.next, mustUnsigned(t, f.log, r.CA, Draft{Kind: KindPolicy, Time: f.tick(), F: [][]byte{[]byte("enterprise"), {0}}})); err == nil {
		t.Fatal("a policy draft was signed offline")
	}
	caKey, _ := KeyV2(f.ca)
	st, err := decodeState(f.log.st.encode(), "acme", caKey)
	if err != nil || st.rekeyTime != r.Time || len(st.fenced) != len(r.Fenced) {
		t.Fatalf("the rekey time and fenced keys did not round trip: %v time %d fenced %d", err, st.rekeyTime, len(st.fenced))
	}
}

func mustUnsigned(t *testing.T, l *LogV2, signer []byte, d Draft) []byte {
	t.Helper()
	b, err := l.Unsigned(signer, d)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The proof field of any key type fits: P-256 and ML-DSA-65 new keys complete a rekey.
func TestRekeyProof(t *testing.T) {
	p256, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for name, nk := range map[string]crypto.Signer{"p256": p256, "mldsa": mldsaKey(t)} {
		f := newRekey(t)
		f.key, _ = KeyV2(nk)
		if _, err := f.open(f.guardians[0], f.key); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for i := range 3 {
			if err := f.guardianSign(t, i); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if err := f.prove(t, f.guardians[3], nk); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(f.log.st.ca) != string(f.key) {
			t.Fatalf("%s: the CA did not change", name)
		}
	}
}

// An old-CA entry competing for an index the rekey already passed is a fork; one for an
// index after the rekey is a bad entry, because its signer was not an admin there.
func TestRekeyForkClass(t *testing.T) {
	f := newRekey(t)
	before, err := f.log.Seal(f.ca, Draft{Kind: KindDelegate, Time: f.tick(), F: [][]byte{f.key}})
	if err != nil {
		t.Fatal(err)
	}
	f.done(t)
	if _, err := f.log.Append(before); !errors.Is(err, ErrFork) {
		t.Fatalf("an old-CA entry for an index before the rekey: %v, want %v", err, ErrFork)
	}
	after, err := f.log.Seal(f.ca, Draft{Kind: KindDelegate, Time: f.tick(), F: [][]byte{f.key}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Append(after); !errors.Is(err, ErrBadEntry) || errors.Is(err, ErrFork) {
		t.Fatalf("an old-CA entry for an index after the rekey: %v, want %v", err, ErrBadEntry)
	}
}

// A leaked CA cannot stop the guardians: an unknown critical kind and a reader above the
// newest are refused, the node keeps appending, and a rekey still completes, also on replay.
func TestRekeyUnknownCriticalNoHalt(t *testing.T) {
	f := newRekey(t)
	if _, err := f.log.Add(f.ca, Draft{Kind: 99, Time: f.tick()}); !errors.Is(err, errCritical) {
		t.Fatalf("unknown critical kind 99: %v, want %v", err, errCritical)
	}
	if _, err := f.log.Add(f.ca, Draft{Kind: KindMinReader, Time: f.tick(), Arg: 99}); err == nil {
		t.Fatal("KindMinReader 99 was taken")
	}
	f.done(t)
	re := NewLogV2("acme", nil, testMethods)
	if err := re.Restore(f.log.Encode()); err != nil || string(re.st.ca) != string(f.key) {
		t.Fatalf("replay after the refused entries: %v", err)
	}
}

// A rekey's payload reads back as it was written, with the rekey's own tag, so a guardian who
// signs a payload is signing the kind it shows, and the guardian-set tag is no rekey.
func TestRekeyPayloadRoundTrip(t *testing.T) {
	_, next, _ := ed25519.GenerateKey(rand.Reader)
	key, _ := KeyV2(next)
	q := Quorum{Kind: KindRekey, ID: sha256.Sum256([]byte("id")), Expires: 1_800_000_000, Keys: key}
	b := q.Payload("acme")
	got, network, err := ParseQuorum(b)
	if err != nil || network != "acme" || got.Kind != KindRekey || got.ID != q.ID || got.Expires != q.Expires || !bytes.Equal(got.Keys, key) {
		t.Fatalf("round trip: %+v %q %v", got, network, err)
	}
	if !bytes.HasPrefix(b, []byte(tagRekey)) || bytes.HasPrefix(b, []byte(tagGuardians)) {
		t.Fatalf("a rekey payload starts %q", b[:len(tagRekey)])
	}
	// The same bytes under the guardian-set tag are not a rekey: a guardian signature for
	// one kind cannot stand for the other.
	forged := append([]byte(tagGuardians), b[len(tagRekey):]...)
	if g, _, err := ParseQuorum(forged); err == nil && g.Kind == KindRekey {
		t.Fatalf("a guardian-set tag parsed as a rekey: %+v", g)
	}
	if _, _, err := ParseQuorum(append(b, 0)); err == nil {
		t.Fatal("trailing bytes parsed")
	}
}

// A guardian's signature is for one request on one network and one new key, for as long as
// the request is open: the same signature replayed against another key, network, request id
// or after the expiry is refused, and the right one is taken.
func TestRekeyPayloadReplay(t *testing.T) {
	f := newRekey(t)
	if _, err := f.open(f.guardians[0], f.key); err != nil {
		t.Fatal(err)
	}
	q := f.current(t)
	g := f.guardians[1]
	pub := g.Public().(ed25519.PublicKey)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	otherKey, _ := KeyV2(other)
	otherID := q
	otherID.ID = sha256.Sum256([]byte("another request"))
	otherNew := q
	otherNew.Keys = otherKey
	for name, c := range map[string]struct {
		id   []byte
		body []byte
		late bool
	}{
		"a different new key":   {q.ID[:], otherNew.Payload("acme"), false},
		"a different network":   {q.ID[:], q.Payload("other"), false},
		"a different request":   {q.ID[:], otherID.Payload("acme"), false},
		"another id, same body": {otherID.ID[:], q.Payload("acme"), false},
		"after the expiry":      {q.ID[:], q.Payload("acme"), true},
	} {
		at := f.tick()
		if c.late {
			at = uint64(q.Expires) + 1
		}
		if _, err := f.log.Add(g, Draft{Kind: KindQuorumSign, Time: at, F: [][]byte{c.id, pub, ed25519.Sign(g, c.body)}}); err == nil {
			t.Fatalf("%s: the signature was taken", name)
		}
	}
	if err := f.guardianSign(t, 1); err != nil {
		t.Fatalf("the right signature: %v", err)
	}
}
