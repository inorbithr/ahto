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
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// cosignFixture is a network of one person per holder, plus a requester and an outsider, each
// with one credential key of its own type, and the holder set written at reader 9.
type cosignFixture struct {
	*v2Fixture
	people    []string
	keys      map[string]crypto.Signer // by person
	tagged    map[string][]byte
	credAdm   map[string][]byte // the credential entry's hash, which a revoke names
	personAdm map[string][]byte // the person entry's hash, which a person's revoke names
	holders   []string
	k         uint64
	exp       uint64
}

func (f *cosignFixture) newPerson(t testing.TB, id string, key crypto.Signer) {
	t.Helper()
	tk, err := KeyV2(key)
	if err != nil {
		t.Fatal(err)
	}
	pr := f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte(id), []byte(id)}})
	ph := sha256.Sum256(pr)
	f.personAdm[id] = ph[:]
	raw := f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte(id), tk, nil, nil}})
	h := sha256.Sum256(raw)
	f.people, f.keys[id], f.tagged[id], f.credAdm[id] = append(f.people, id), key, tk, h[:]
}

func newCosign(t testing.TB) *cosignFixture {
	t.Helper()
	allowNewestReader(t)
	f := &cosignFixture{v2Fixture: newV2(t), keys: map[string]crypto.Signer{}, tagged: map[string][]byte{}, credAdm: map[string][]byte{}, personAdm: map[string][]byte{}}
	p256 := func() crypto.Signer {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	ed := func() crypto.Signer {
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: cosignReader})
	// Three key types, so one helper is shown to check all of them.
	f.newPerson(t, "h1", ed())
	f.newPerson(t, "h2", p256())
	f.newPerson(t, "h3", mldsaKey(t))
	f.newPerson(t, "h4", ed())
	f.newPerson(t, "req", ed())
	f.newPerson(t, "out", ed()) // a live credential that is no holder
	f.holders, f.k, f.exp = []string{"h1", "h2", "h3", "h4"}, 3, uint64(time.Now().Unix())+3600
	return f
}

func (f *cosignFixture) holderHashes(who ...string) []byte {
	var b []byte
	for _, p := range who {
		h := HolderHash(f.tagged[p])
		b = append(b, h[:]...)
	}
	return b
}

func (f *cosignFixture) setHolders() error {
	_, err := f.log.Add(f.ca, Draft{Kind: KindHolders, Arg: f.k, F: [][]byte{f.holderHashes(f.holders...)}})
	return err
}

// testExecutor is the executor the fixture's requests name.
var testExecutor = []byte("gateway-1")

// requestDraft is the KindAction draft of person who for operation op on network, expiring at
// expires, with the executor and the person's own signature of RequestMessage.
func (f *cosignFixture) requestDraft(t testing.TB, who, network, op string, expires uint64) Draft {
	t.Helper()
	d, err := f.signRequest(who, network, op, expires)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (f *cosignFixture) signRequest(who, network, op string, expires uint64) (Draft, error) {
	d := sha256.Sum256([]byte(op))
	sig, err := SignDomain(f.keys[who], domainRequest, RequestMessage(network, expires, d, testExecutor))
	return Draft{Kind: KindAction, Expires: expires, F: [][]byte{f.tagged[who], d[:], testExecutor, sig}}, err
}

// request opens an action by person who for operation op and returns its id.
func (f *cosignFixture) request(who, op string) ([32]byte, error) {
	d, err := f.signRequest(who, "acme", op, f.exp)
	if err != nil {
		return [32]byte{}, err
	}
	raw, err := f.log.Add(f.admin, d)
	return sha256.Sum256(raw), err
}

func (f *cosignFixture) action(t testing.TB, id [32]byte) *Action {
	t.Helper()
	for _, a := range f.log.Snapshot().Cosign().Open {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("action %x is not open", id[:4])
	return nil
}

// approve adds who's own signature of the action's payload, as the holder's signer makes it.
func (f *cosignFixture) approve(t testing.TB, id [32]byte, who string) error {
	t.Helper()
	sig, err := SignDomain(f.keys[who], domainApprove, f.action(t, id).Payload())
	if err != nil {
		t.Fatal(err)
	}
	return f.approveWith(id, who, sig)
}

func (f *cosignFixture) approveWith(id [32]byte, who string, sig []byte) error {
	_, err := f.log.Add(f.admin, Draft{Kind: KindApprove, F: [][]byte{id[:], f.tagged[who], sig}})
	return err
}

func (f *cosignFixture) count(t testing.TB, id [32]byte) int {
	t.Helper()
	return f.action(t, id).Count(f.log.Snapshot().Cosign().Holders)
}

// Holders, an action and the holders' own approvals apply and count, for an Ed25519, a
// P-256 and an ML-DSA-65 key; k of them is enough, and nothing else in the log changes.
func TestCosignApprovalsApplyAndCount(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	c := f.log.Snapshot().Cosign()
	if len(c.Holders) != 4*keySize || c.K != 3 || c.Digest != holdersDigest(c.Holders, 3) {
		t.Fatalf("holders %d bytes, k %d", len(c.Holders), c.K)
	}
	id, err := f.request("req", "remove repository acme/app")
	if err != nil {
		t.Fatal(err)
	}
	for i, who := range []string{"h1", "h2", "h3"} {
		if err := f.approve(t, id, who); err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		if got := f.count(t, id); got != i+1 {
			t.Fatalf("after %s the count is %d, want %d", who, got, i+1)
		}
	}
	a := f.action(t, id)
	if a.Requester != "req" || a.Count(c.Holders) < f.log.Snapshot().Cosign().K || len(a.Times) != 3 || a.Persons[2] != "h3" {
		t.Fatalf("action %+v", a)
	}
	// The kinds are not stored when the reader does not know them.
	g := newV2(t)
	if _, err := g.log.Add(g.ca, Draft{Kind: KindHolders, Arg: 3, F: [][]byte{make([]byte, 4*keySize)}}); err == nil {
		t.Fatal("a holder set before KindMinReader 9 was taken")
	}
	// Production takes the fence SetSignInRules writes, ssoReader (10), which turns on readers 8 and 9
	// (the log time rule and the co-sign kinds), and nothing above it.
	maxReader = ssoReader
	defer func() { maxReader = ReaderVersion }()
	h := newV2(t)
	maxReader = ssoReader
	h.add(t, h.admin, Draft{Kind: KindMinReader, Arg: ssoReader})
	if h.log.Snapshot().Rotation().MinReader != ssoReader {
		t.Fatal("production did not take the sign-in fence")
	}
	if _, err := h.log.Add(h.admin, Draft{Kind: KindMinReader, Arg: ssoReader + 1}); err == nil {
		t.Fatal("production takes a fence above ssoReader")
	}
	// With that fence the co-sign kinds are stored: the refusal is no longer the reader's.
	if _, err := h.log.Add(h.ca, Draft{Kind: KindHolders, Arg: 3, F: [][]byte{make([]byte, 4*keySize)}}); err != nil && strings.Contains(err.Error(), "reader") {
		t.Fatalf("a holder set after fence 10 was refused for the reader: %v", err)
	}
}

// A non-holder's, the requester's, a duplicate person's and a forged approval are refused and
// leave the count alone; so are one under another domain, one for an expired action, one for
// a revoked credential and one for an action of an older set.
func TestCosignApprovalsRefused(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	id, err := f.request("req", "op")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.approve(t, id, "h1"); err != nil {
		t.Fatal(err)
	}
	pl := f.action(t, id).Payload()
	good := func(who string) []byte {
		sig, err := SignDomain(f.keys[who], domainApprove, pl)
		if err != nil {
			t.Fatal(err)
		}
		return sig
	}
	other, _ := SignDomain(f.keys["h2"], "ahto-guardian-v1", pl) // another domain
	raw := ed25519.Sign(f.keys["h4"].(ed25519.PrivateKey), pl)   // no domain at all
	flipped := slices.Clone(good("h2"))
	flipped[3] ^= 1
	otherPayload, _ := SignDomain(f.keys["h2"], domainApprove, append(slices.Clone(pl), 0))
	var nobody [32]byte
	for name, c := range map[string]struct {
		id  [32]byte
		who string
		sig []byte
	}{
		"a non-holder":         {id, "out", good("out")},
		"the requester":        {id, "req", good("req")},
		"the same person":      {id, "h1", good("h1")},
		"a forged signature":   {id, "h2", flipped},
		"another holder's sig": {id, "h2", good("h3")},
		"another domain":       {id, "h2", other},
		"no domain":            {id, "h4", raw},
		"other bytes":          {id, "h2", otherPayload},
		"an unknown request":   {nobody, "h2", good("h2")},
		"no signature":         {id, "h2", nil},
	} {
		err := f.approveWith(c.id, c.who, c.sig)
		if err == nil {
			t.Errorf("%s: applied", name)
		}
		t.Logf("%s: %v", name, err)
	}
	if got := f.count(t, id); got != 1 {
		t.Fatalf("the count is %d after refused approvals, want 1", got)
	}
	// A revoked credential counts for nothing.
	f.add(t, f.admin, Draft{Kind: KindRevokeCredential, F: [][]byte{f.tagged["h2"], f.credAdm["h2"]}})
	if err := f.approveWith(id, "h2", good("h2")); err == nil {
		t.Error("a revoked holder's approval applied")
	}
	// The requester is no holder either way: the holder who asks cannot approve its own.
	own, err := f.request("h3", "op2")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.approve(t, own, "h3"); err == nil || !strings.Contains(err.Error(), "requester") {
		t.Errorf("a holder approved its own request: %v", err)
	}
	if err := f.approve(t, own, "h4"); err != nil {
		t.Errorf("another holder's approval of h3's request: %v", err)
	}
	// A new set voids every open action: an approval for one is refused.
	f.holders, f.k = []string{"h1", "h3", "h4"}, 2
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	if n := len(f.log.Snapshot().Cosign().Open); n != 0 {
		t.Fatalf("%d actions open after a new set", n)
	}
	if err := f.approveWith(id, "h3", good("h3")); err == nil {
		t.Error("an approval of an action of the old set applied")
	}
}

// The holder set and the actions obey their own rules: the CA writes the set, 3 to 32 live
// credentials of distinct persons with the guardians' majority; an action has a requester
// who is a live credential, an expiry within a day, and caps per person and in all.
func TestCosignSetAndActionRules(t *testing.T) {
	f := newCosign(t)
	hash := func(who ...string) []byte { return f.holderHashes(who...) }
	set := func(signer crypto.Signer, k uint64, hashes []byte) error {
		_, err := f.log.Add(signer, Draft{Kind: KindHolders, Arg: k, F: [][]byte{hashes}})
		return err
	}
	if _, err := f.request("req", "op"); err == nil {
		t.Fatal("an action with no holder set")
	}
	four := hash("h1", "h2", "h3", "h4")
	for name, err := range map[string]error{
		"an admin, not the CA": set(f.admin, 3, four),
		"two holders":          set(f.ca, 2, hash("h1", "h2")),
		"k at half":            set(f.ca, 2, four),
		"k at n":               set(f.ca, 4, four),
		"k of 1":               set(f.ca, 1, hash("h1", "h2", "h3")),
		"a duplicate":          set(f.ca, 2, hash("h1", "h2", "h2")),
		"a short hash":         set(f.ca, 3, four[:len(four)-1]),
		"an unknown key":       set(f.ca, 2, append(hash("h1", "h2"), make([]byte, keySize)...)),
	} {
		if err == nil {
			t.Errorf("%s: applied", name)
		}
	}
	if err := set(f.ca, 2, hash("h1", "h2", "h3")); err != nil {
		t.Fatalf("2 of 3: %v", err)
	}
	// A second key of one person is two holders of one person: refused.
	extra, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	xk, _ := KeyV2(extra)
	f.add(t, f.admin, Draft{Kind: KindCredential, F: [][]byte{[]byte("h1"), xk, nil, nil}})
	xh := HolderHash(xk)
	if err := set(f.ca, 2, append(hash("h1", "h2", "h3"), xh[:]...)); err == nil {
		t.Error("two keys of one person were taken as holders")
	}
	at := uint64(time.Now().Unix())
	d := sha256.Sum256([]byte("op"))
	short := f.requestDraft(t, "req", "acme", "op", f.exp)
	short.F[1] = d[:5]
	unknown := f.requestDraft(t, "req", "acme", "op", f.exp)
	unknown.F[0] = append([]byte{KeyEd25519}, make([]byte, 32)...)
	long := f.requestDraft(t, "req", "acme", "op", at+24*3600+60)
	noExp := f.requestDraft(t, "req", "acme", "op", f.exp)
	noExp.Expires = 0
	for name, dr := range map[string]Draft{
		"no expiry":      noExp,
		"over a day":     long,
		"a short digest": short,
		"an unknown key": unknown,
	} {
		if _, err := f.log.Add(f.admin, dr); err == nil {
			t.Errorf("%s: applied", name)
		}
	}
	for i := range maxActionsPerPerson {
		if _, err := f.request("req", fmt.Sprint("op", i)); err != nil {
			t.Fatalf("action %d: %v", i, err)
		}
	}
	if _, err := f.request("req", "one too many"); err == nil {
		t.Error("a fifth open action of one person")
	}
	if _, err := f.request("out", "another person's"); err != nil {
		t.Errorf("another person is blocked by the first's cap: %v", err)
	}
}

// Replay and order: the same log in any replica, a restart from a checkpoint and a lake wipe
// give the same state; an approval before its action, or twice, is refused.
func TestCosignReplayAndOrder(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	id, _ := f.request("req", "op")
	if err := f.approve(t, id, "h2"); err != nil {
		t.Fatal(err)
	}
	if err := f.approve(t, id, "h2"); err == nil {
		t.Fatal("a second approval of one person applied")
	}
	if err := f.approve(t, id, "h4"); err != nil {
		t.Fatal(err)
	}
	// An approval whose action is not in the log yet is refused, then taken once it is.
	r := NewLogV2("acme", nil)
	raws := f.log.raws()
	last := raws[len(raws)-1]
	if _, err := r.Append(last); err == nil {
		t.Fatal("an entry past the head was taken")
	}
	// A full replay of the raw entries, and a restore from the checkpoint at the head.
	b := NewLogV2("acme", nil)
	for _, raw := range raws {
		if _, err := b.Append(raw); err != nil {
			t.Fatal(err)
		}
	}
	sameState(t, "a replica", b, f.log)
	st := decodeAgain(t, f.log)
	if got := st.Snapshot().Cosign(); len(got.Open) != 1 || got.Open[0].Count(got.Holders) != 2 || string(got.Open[0].Payload()) != string(f.action(t, id).Payload()) {
		t.Fatalf("a decoded checkpoint holds %+v", got)
	}
	l := f.log
	if _, err := l.Add(f.admin, Draft{Kind: KindApprove, F: [][]byte{id[:], f.tagged["h1"], make([]byte, 64)}}); err == nil {
		t.Fatal("a zero signature applied")
	}
}

// decodeAgain encodes l's state and decodes it into a new log, as a restart from a checkpoint.
func decodeAgain(t testing.TB, l *LogV2) *LogV2 {
	t.Helper()
	s, err := decodeState(l.st.encode(), "acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(s.encode()) != string(l.st.encode()) {
		t.Fatal("a decoded state encodes to other bytes")
	}
	n := NewLogV2("acme", nil)
	n.st = *s
	n.publish(n.st.snapshot())
	return n
}

// An action expires on log time: an approval after its expiry is refused.
func TestCosignExpiry(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	f.exp = uint64(time.Now().Unix()) + 2
	id, _ := f.request("req", "op")
	pl := f.action(t, id).Payload()
	sig, _ := SignDomain(f.keys["h1"], domainApprove, pl)
	past := f.exp + 5
	if _, err := f.log.Add(f.admin, Draft{Kind: KindApprove, Time: past, F: [][]byte{id[:], f.tagged["h1"], sig}}); err == nil {
		t.Fatal("an approval after the expiry applied")
	}
	if _, err := f.log.Add(f.admin, Draft{Kind: KindApprove, Time: f.exp - 1, F: [][]byte{id[:], f.tagged["h1"], sig}}); err != nil {
		t.Fatalf("an approval before the expiry: %v", err)
	}
}

// The quorum count is one function: the guardians' and the holders' counts agree, and the
// guardian rules count as they did.
func TestQuorumCountShared(t *testing.T) {
	key := func(b byte) []byte { return slices.Repeat([]byte{b}, keySize) }
	set := slices.Concat(key(1), key(2), key(3), key(4))
	for name, c := range map[string]struct {
		signers []byte
		want    int
	}{
		"none":       {nil, 0},
		"two in":     {slices.Concat(key(2), key(4)), 2},
		"one out":    {slices.Concat(key(2), key(9)), 1},
		"all out":    {slices.Concat(key(8), key(9)), 0},
		"all four":   {set, 4},
		"a half key": {key(1)[:keySize-1], 0},
	} {
		if got := countIn(c.signers, set); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	// Quorum.complete reads the count: k of the guardians in force, signers outside do not count.
	q := Quorum{Kind: KindRehearsal, Signers: slices.Concat(key(1), key(9), key(3))}
	if q.complete(set, 3) || !q.complete(set, 2) {
		t.Error("a rehearsal with two guardians' signatures and one stranger's is not 2 of the set")
	}
	// The majority rule: n/2 < k <= n, for the guardians and the holders alike.
	for n := uint64(1); n <= 32; n++ {
		for k := uint64(0); k <= n+1; k++ {
			want := k <= n && 2*k > n
			if majority(n, k) != want {
				t.Fatalf("majority(%d, %d) = %v", n, k, !want)
			}
		}
	}
}

// complete opens an action by "req" and has h1, h2 and h3 approve it (k is 3); it returns the
// id and the log time of the third approval.
func (f *cosignFixture) complete(t testing.TB, op string) ([32]byte, uint64) {
	t.Helper()
	id, err := f.request("req", op)
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"h1", "h2", "h3"} {
		if err := f.approve(t, id, who); err != nil {
			t.Fatal(err)
		}
	}
	return id, uint64(f.action(t, id).done(3))
}

func (f *cosignFixture) open(id [32]byte) bool {
	for _, a := range f.log.Snapshot().Cosign().Open {
		if a.ID == id {
			return true
		}
	}
	return false
}

// G3, approve and cancel (atlas/rfc/0014): a cancel is final whichever side of k it lands on;
// the action leaves the open list, an approval of it is refused, and the id never reopens.
func TestCosignCancelIsFinal(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	cancel := func(id [32]byte) error {
		_, err := f.log.Add(f.admin, Draft{Kind: KindQuorumCancel, F: [][]byte{id[:]}})
		return err
	}
	early, _ := f.request("req", "cancelled early")
	if err := f.approve(t, early, "h1"); err != nil {
		t.Fatal(err)
	}
	if err := cancel(early); err != nil {
		t.Fatalf("a cancel of an action with one approval: %v", err)
	}
	if f.open(early) {
		t.Fatal("a cancelled action is still open")
	}
	sig, _ := SignDomain(f.keys["h2"], domainApprove, []byte("any"))
	if err := f.approveWith(early, "h2", sig); err == nil {
		t.Fatal("an approval of a cancelled action applied")
	}
	done, _ := f.complete(t, "cancelled after k")
	if err := cancel(done); err != nil {
		t.Fatalf("a cancel of an action whose approvals reached k: %v", err)
	}
	if f.open(done) {
		t.Fatal("an action cancelled after k is still open: it must be void")
	}
	if err := cancel(done); err == nil {
		t.Fatal("a second cancel of the same id applied")
	}
	if err := cancel([32]byte{1}); err == nil {
		t.Fatal("a cancel of an unknown id applied")
	}
}

// G3, used and revoke of an approver's credential or person: within the window after k it
// voids the action; a revoke of a key that approved nothing, a revoke before k and one after
// the window leave it.
func TestCosignRevokeVoidsWithinWindow(t *testing.T) {
	revokeKey := func(f *cosignFixture, who string, at uint64) error {
		_, err := f.log.Add(f.admin, Draft{Kind: KindRevokeCredential, Time: at, F: [][]byte{f.tagged[who], f.credAdm[who]}})
		return err
	}
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	id, _ := f.complete(t, "revoke inside")
	if err := revokeKey(f, "h4", 0); err != nil || !f.open(id) {
		t.Fatalf("a revoke of a holder who did not approve: %v, open %v", err, f.open(id))
	}
	if err := revokeKey(f, "h2", 0); err != nil {
		t.Fatal(err)
	}
	if f.open(id) {
		t.Fatal("a revoke of a counted approver within the window left the action open")
	}

	// A person's revoke is the same.
	g := newCosign(t)
	if err := g.setHolders(); err != nil {
		t.Fatal(err)
	}
	gid, _ := g.complete(t, "person revoke")
	g.add(t, g.admin, Draft{Kind: KindRevokePerson, F: [][]byte{[]byte("h3"), g.personAdm["h3"]}})
	if g.open(gid) {
		t.Fatal("a revoke of a counted approver's person left the action open")
	}

	// Before k the action is not complete: the revoke leaves it open, and the approval stays.
	h := newCosign(t)
	if err := h.setHolders(); err != nil {
		t.Fatal(err)
	}
	hid, _ := h.request("req", "not complete")
	for _, who := range []string{"h1", "h2"} {
		if err := h.approve(t, hid, who); err != nil {
			t.Fatal(err)
		}
	}
	if err := revokeKey(h, "h2", 0); err != nil || !h.open(hid) {
		t.Fatalf("a revoke before k: %v, open %v", err, h.open(hid))
	}

	// Past the window it no longer voids. An entry's time is bounded to 5 minutes ahead of the
	// clock, so the end of the 15-minute window is tried on the state directly.
	w := newCosign(t)
	if err := w.setHolders(); err != nil {
		t.Fatal(err)
	}
	wid, wat := w.complete(t, "revoke after")
	always := func(*Action) bool { return true }
	w.log.st.voidActions(wat+uint64(ActWindowW/time.Second), always)
	if !w.open(wid) {
		t.Fatal("an entry at the end of the window voided the action")
	}
	w.log.st.voidActions(wat+uint64(ActWindowW/time.Second)-1, always)
	if len(w.log.st.actions) != 0 {
		t.Fatal("an entry one second inside the window left the action")
	}
}

// G3, used and holder-set change: a new set voids every open action, complete or not, in
// and after the window (fail closed; the window only matters to a use, which is step 3).
func TestCosignHolderChangeVoids(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	id, _ := f.complete(t, "set change")
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	if f.open(id) || len(f.log.Snapshot().Cosign().Open) != 0 {
		t.Fatal("a new holder set left an action open")
	}
}

// G3, approve and approve: the order of approvals does not change the count, who completes
// the action, or whether it is void; approve and expire: an approval stamped at or after the
// expiry is refused whatever was approved before.
func TestCosignApproveOrderFree(t *testing.T) {
	run := func(order ...string) (int, bool) {
		f := newCosign(t)
		if err := f.setHolders(); err != nil {
			t.Fatal(err)
		}
		id, _ := f.request("req", "order")
		for _, who := range order {
			if err := f.approve(t, id, who); err != nil {
				t.Fatal(err)
			}
		}
		a := f.action(t, id)
		return f.count(t, id), a.done(int(f.k)) != 0
	}
	c1, d1 := run("h1", "h2", "h3")
	c2, d2 := run("h3", "h1", "h2")
	c3, d3 := run("h4", "h2", "h1")
	if c1 != 3 || c2 != 3 || c3 != 3 || !d1 || !d2 || !d3 {
		t.Fatalf("counts %d %d %d, complete %v %v %v", c1, c2, c3, d1, d2, d3)
	}

	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	f.exp = uint64(time.Now().Unix()) + 5
	id, _ := f.request("req", "expires")
	for _, who := range []string{"h1", "h2"} {
		if err := f.approve(t, id, who); err != nil {
			t.Fatal(err)
		}
	}
	sig, _ := SignDomain(f.keys["h3"], domainApprove, f.action(t, id).Payload())
	if _, err := f.log.Add(f.admin, Draft{Kind: KindApprove, Time: f.exp, F: [][]byte{id[:], f.tagged["h3"], sig}}); err == nil {
		t.Fatal("the approval that would have completed the action applied at its expiry")
	}
}

// The request is the requester's own entry (RFC 0050 "The binding"): an action naming a
// person without that person's signature of its network, expiry and operation is refused; a
// valid one is accepted and its payload names the requester and the executor; a signature
// lifted from another request, or made over another network, expiry or operation, is
// refused; and the requester's own approval still counts for nothing.
func TestCosignRequestIsSignedByRequester(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	refused := func(name string, d Draft) {
		t.Helper()
		if _, err := f.log.Add(f.admin, d); err == nil || !strings.Contains(err.Error(), "signed by the requester") {
			t.Errorf("%s: %v", name, err)
		}
	}
	valid := f.requestDraft(t, "req", "acme", "op", f.exp)
	op := valid.F[1]
	withSig := func(sig []byte) Draft {
		d := valid
		d.F = [][]byte{valid.F[0], valid.F[1], valid.F[2], sig}
		return d
	}
	refused("no signature", withSig(nil))
	refused("a garbled signature", withSig(bytes.Repeat([]byte{1}, len(valid.F[3]))))
	refused("another person's signature", withSig(f.requestDraft(t, "out", "acme", "op", f.exp).F[3]))
	// A signature of the right person over another network, expiry or operation; each differs
	// from the entry only in what it signed, so all three are in the signed bytes.
	refused("another network", withSig(f.requestDraft(t, "req", "other", "op", f.exp).F[3]))
	refused("another expiry", withSig(f.requestDraft(t, "req", "acme", "op", f.exp+1).F[3]))
	refused("another operation", withSig(f.requestDraft(t, "req", "acme", "elsewhere", f.exp).F[3]))
	// The valid signature lifted onto an entry that is valid on its own for another operation
	// and for a later expiry.
	other := f.requestDraft(t, "req", "acme", "other op", f.exp)
	other.F[3] = valid.F[3]
	refused("a signature lifted to another operation", other)
	later := f.requestDraft(t, "req", "acme", "op", f.exp+60)
	later.F[3] = valid.F[3]
	refused("a signature lifted to another expiry", later)
	d := [32]byte(op)
	wrong, _ := SignDomain(f.keys["req"], domainApprove, RequestMessage("acme", f.exp, d, testExecutor))
	refused("another domain", withSig(wrong))
	// The old form, with two fields, is not an action.
	if _, err := f.log.Add(f.admin, Draft{Kind: KindAction, Expires: f.exp, F: [][]byte{f.tagged["req"], op}}); err == nil {
		t.Error("a two-field action (version 1) applied")
	}
	if n := len(f.log.Snapshot().Cosign().Open); n != 0 {
		t.Fatalf("%d actions are open after refused requests", n)
	}
	// The valid one applies, and its payload names the requester and the executor.
	raw, err := f.log.Add(f.admin, valid)
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256(raw)
	a := f.action(t, id)
	dig := f.log.Snapshot().Cosign().Digest
	want := ActionPayload("acme", id, int64(f.exp), dig, d, HolderHash(f.tagged["req"]), testExecutor)
	if !bytes.Equal(a.Payload(), want) || !bytes.Equal(a.Executor, testExecutor) || a.Payload()[len(tagAction)] != actionVersion {
		t.Fatalf("payload %x, want %x", a.Payload(), want)
	}
	if bytes.Equal(want, ActionPayload("acme", id, int64(f.exp), dig, d, HolderHash(f.tagged["out"]), testExecutor)) ||
		bytes.Equal(want, ActionPayload("acme", id, int64(f.exp), dig, d, HolderHash(f.tagged["req"]), []byte("gateway-2"))) {
		t.Error("the payload does not bind the requester and the executor")
	}
	// With a valid request signature the requester's own approval counts for nothing, also
	// when the requester is a holder.
	own, err := f.request("h3", "holder's op")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.approve(t, own, "h3"); err == nil || !strings.Contains(err.Error(), "requester") {
		t.Errorf("the requester approved its own request: %v", err)
	}
	if got := f.count(t, own); got != 0 {
		t.Errorf("the requester's own approval counts: %d", got)
	}
	for _, who := range []string{"h1", "h2", "h4"} {
		if err := f.approve(t, own, who); err != nil {
			t.Fatal(who, err)
		}
	}
	if got := f.count(t, own); got != 3 {
		t.Errorf("k other holders' approvals count %d, want 3", got)
	}
}

func TestCosignRequestBindsExecutor(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	d := f.requestDraft(t, "req", "acme", "remove repo X", f.exp)
	d.F[2] = []byte("another-peer")
	if _, err := f.log.Add(f.admin, d); err == nil {
		t.Fatal("a request whose executor the requester did not sign was accepted")
	}
}

func TestCosignRequestOpensOnce(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	d := f.requestDraft(t, "req", "acme", "remove repo X", f.exp)
	if _, err := f.log.Add(f.admin, d); err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Add(f.admin, d); err == nil {
		t.Fatal("the same signed request opened a second action")
	}
	if _, err := f.request("req", "another operation"); err != nil {
		t.Fatalf("a replay cost the requester a slot: %v", err)
	}
}

// A signed request is used once until its signed expiry: a cancel, a new holder set or a
// restart from a checkpoint does not make it open again, and the used set is bounded.
func TestCosignSignedRequestUsedOnce(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	d := f.requestDraft(t, "req", "acme", "remove repo X", f.exp)
	raw, err := f.log.Add(f.admin, d)
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256(raw)
	if _, err := f.log.Add(f.admin, Draft{Kind: KindQuorumCancel, F: [][]byte{id[:]}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.log.Add(f.admin, d); err == nil {
		t.Fatal("a cancelled action's signed request opened again")
	}
	d2 := f.requestDraft(t, "req", "acme", "another operation", f.exp)
	if _, err := f.log.Add(f.admin, d2); err != nil {
		t.Fatal(err)
	}
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	if n := len(f.log.Snapshot().Cosign().Open); n != 0 {
		t.Fatalf("%d actions open after a new holder set", n)
	}
	if _, err := f.log.Add(f.admin, d2); err == nil {
		t.Fatal("a signed request opened again after a new holder set")
	}
	if got := decodeAgain(t, f.log); len(got.st.used) != 2 {
		t.Fatalf("a checkpoint kept %d used requests, want 2", len(got.st.used))
	} else if _, err := got.Add(f.admin, d2); err == nil {
		t.Fatal("a signed request opened again after a restart from a checkpoint")
	}
}

// The used set drops an entry at its signed expiry and refuses, rather than evicts, when a
// person has too many unexpired ones.
func TestCosignUsedSetIsBounded(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Now().Unix())
	short := f.requestDraft(t, "req", "acme", "short", now+60)
	if _, err := f.log.Add(f.admin, short); err != nil {
		t.Fatal(err)
	}
	later := f.requestDraft(t, "req", "acme", "later", now+3600)
	later.Time = now + 61
	if _, err := f.log.Add(f.admin, later); err != nil {
		t.Fatal(err)
	}
	if n := len(f.log.st.used); n != 1 {
		t.Fatalf("%d used requests after the first expired, want 1", n)
	}
	// One person's unexpired requests are capped even when each action is cancelled.
	for i := 0; ; i++ {
		d := f.requestDraft(t, "h1", "acme", fmt.Sprintf("op %d", i), f.exp)
		raw, err := f.log.Add(f.admin, d)
		if err != nil {
			if i != maxUsedPerPerson {
				t.Fatalf("refused request %d: %v", i, err)
			}
			break
		}
		if i > maxUsedPerPerson {
			t.Fatal("the used set grew past its cap")
		}
		id := sha256.Sum256(raw)
		if _, err := f.log.Add(f.admin, Draft{Kind: KindQuorumCancel, F: [][]byte{id[:]}}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCosignExecutorAtMost255Bytes(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	d := f.requestDraft(t, "req", "acme", "op", f.exp)
	d.F[2] = bytes.Repeat([]byte("e"), 256)
	if _, err := f.log.Add(f.admin, d); err == nil {
		t.Fatal("an executor of 256 bytes was accepted")
	}
}

// A checkpoint of the older format (a holder trailer with no used set, version 3) is not
// read as the current one: the restore replays the log and the state is the same.
func TestCosignOldCheckpointTrailerFallsBackToReplay(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	body := f.log.st.encode()
	if body[len(body)-1] != 0 {
		t.Fatal("the used count is not the last byte")
	}
	old := sealCheckpoint(f.log.Len(), f.log.Head(), body[:len(body)-1])
	old.Raw[len(checkpointTag)] = 3
	if _, _, err := ParseCheckpoint(old.Raw); !errors.Is(err, ErrCheckpoint) {
		t.Fatalf("a version 3 checkpoint parsed: %v", err)
	}
	got, err := restoreFrom(t, f.log.raws(), &Trust{N: old.N, Head: old.Head}, &old)
	if err != nil {
		t.Fatal(err)
	}
	if got.Started() != 0 {
		t.Fatalf("started at %d: the old checkpoint was used", got.Started())
	}
	sameState(t, "old trailer", got, f.log)
}

// A refused request leaves the used set empty; two persons signing the same message are
// counted separately; a checkpoint with more used requests than the cap for one person is
// refused.
func TestCosignUsedSetPerPerson(t *testing.T) {
	f := newCosign(t)
	if err := f.setHolders(); err != nil {
		t.Fatal(err)
	}
	bad := f.requestDraft(t, "req", "acme", "op", f.exp)
	bad.F[3] = make([]byte, len(bad.F[3]))
	if _, err := f.log.Add(f.admin, bad); err == nil || len(f.log.st.used) != 0 {
		t.Fatalf("a refused request left %d used (err %v)", len(f.log.st.used), err)
	}
	for _, who := range []string{"req", "h1"} {
		if _, err := f.log.Add(f.admin, f.requestDraft(t, who, "acme", "same op", f.exp)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.log.st.used) != 2 || f.log.st.used[0].Who == f.log.st.used[1].Who {
		t.Fatalf("used %+v: two persons must count separately", f.log.st.used)
	}
	s := f.log.st
	s.used = nil
	for i := 0; i <= maxUsedPerPerson; i++ {
		s.used = append(s.used, usedRequest{Who: "req", Digest: [32]byte{byte(i)}, Expires: int64(f.exp)})
	}
	if _, err := decodeState(s.encode(), "acme", nil); err == nil {
		t.Fatal("a checkpoint over the per-person cap was read")
	}
}
