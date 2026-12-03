package identity

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"slices"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
)

// logCommitter hands a signed entry to the log, as the authority group does after its
// leader checks the kind.
type logCommitter struct{ l *p2p.LogV2 }

func (c logCommitter) Checkpoint(crypto.Signer, time.Duration) error { return nil }

func (c logCommitter) CommitSigned(raw []byte, _ time.Duration, kinds ...byte) error {
	if len(raw) < 2 || !slices.Contains(kinds, raw[1]) {
		return p2p.ErrBadEntry
	}
	_, err := c.l.Append(raw)
	return err
}

// rekeyOver is a fixture mid-rekey: an admin with a session from before, the new CA key, and
// the request open with the k guardians' signatures in.
type rekeyOver struct {
	*fixture
	admin context.Context
	next  ed25519.PrivateKey
	key   []byte
}

func newRekeyOver(t *testing.T) *rekeyOver {
	t.Helper()
	f := newFixture(t)
	f.writes()
	f.svc.Checkpoints = logCommitter{f.log}
	r := &rekeyOver{fixture: f}
	r.admin = ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	_, r.next, _ = ed25519.GenerateKey(rand.Reader)
	r.key = append([]byte{p2p.KeyEd25519}, r.next.Public().(ed25519.PublicKey)...)
	return r
}

// open asks for the rekey to r.key and answers the open request.
func (r *rekeyOver) open(t *testing.T) *identityv1.QuorumRequest {
	t.Helper()
	res, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{NewCa: r.key})
	if err != nil {
		t.Fatal(err)
	}
	return res.GetRequest()
}

// signOffline has the new key sign what the gateway drafts for req.
func (r *rekeyOver) signOffline(t *testing.T, c context.Context, req *identityv1.RekeyCARequest) *identityv1.RekeyCAResponse {
	t.Helper()
	req.Draft = true
	d, err := r.client.RekeyCA(c, req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := p2p.SignOffline("acme", r.next, d.GetDraft())
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.client.RekeyCA(c, &identityv1.RekeyCARequest{Signed: raw})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// done has k guardians sign the open request and the new key prove it.
func (r *rekeyOver) done(t *testing.T, q *identityv1.QuorumRequest) *identityv1.RekeyCAResponse {
	t.Helper()
	for i := range 3 {
		if _, err := r.sign(r.admin, q, i); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256(q.GetPayload())
	return r.signOffline(t, r.admin, &identityv1.RekeyCARequest{Proof: ed25519.Sign(r.next, sum[:])})
}

// A rekey opens as a quorum request in the guardian slot, the guardians sign it through the
// call they sign any request by, and the new key's proof completes it; the status then names
// the new CA, the entry, and the admin keys the rekey ended.
func TestRekeyCA(t *testing.T) {
	r := newRekeyOver(t)
	st, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{})
	if err != nil || st.GetRequest() != nil || st.GetRekeyAt() != 0 || len(st.GetFormerAdmins()) != 0 {
		t.Fatalf("status before: %v %v", st, err)
	}
	q := r.open(t)
	if q.GetKind() != identityv1.QuorumRequest_KIND_CA_REKEY || q.GetState() != identityv1.QuorumRequest_STATE_OPEN || q.GetThreshold() != 3 || q.GetProved() {
		t.Fatalf("open request %v", q)
	}
	parsed, network, err := p2p.ParseQuorum(q.GetPayload())
	if err != nil || network != "acme" || parsed.Kind != p2p.KindRekey || !bytes.Equal(parsed.Keys, r.key) {
		t.Fatalf("payload %+v of %q: %v", parsed, network, err)
	}
	l, err := r.client.ListGuardians(r.admin, &identityv1.ListGuardiansRequest{})
	if err != nil || len(l.GetOpenRequests()) != 1 || l.GetOpenRequests()[0].GetId() != q.GetId() {
		t.Fatalf("list: %v %v", l, err)
	}
	if got := r.log.Snapshot().Rotation().MinReader; got < p2p.RekeyReader {
		t.Fatalf("the log needs reader %d, has %d", p2p.RekeyReader, got)
	}

	// Two of three guardians and no proof change nothing; a guardian cannot sign twice.
	for i := range 2 {
		if got, err := r.sign(r.admin, q, i); err != nil || got.GetState() != identityv1.QuorumRequest_STATE_OPEN {
			t.Fatalf("guardian %d: %v %v", i, got, err)
		}
	}
	if _, err := r.sign(r.admin, q, 0); err == nil {
		t.Fatal("a guardian signed twice")
	}
	if _, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{Proof: make([]byte, 64), Delegate: r.key}); err == nil {
		t.Fatal("a proof and a delegation in one call")
	}
	if _, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{Proof: make([]byte, 64)}); err == nil {
		t.Fatal("a proof signed on the gateway")
	}
	if _, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{NewCa: make([]byte, 33)}); err == nil {
		t.Fatal("an untagged new key")
	}

	// A signature by another key is refused and leaves the request open.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{Draft: true, Proof: ed25519.Sign(other, []byte("x"))}); err != nil {
		t.Fatalf("a draft of a bad proof is only a draft: %v", err)
	}
	bad := r.draftSigned(t, ed25519.Sign(other, []byte("x")))
	if _, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{Signed: bad}); err == nil {
		t.Fatal("a proof by another key was taken")
	}

	if _, err := r.sign(r.admin, q, 2); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(q.GetPayload())
	res := r.signOffline(t, r.admin, &identityv1.RekeyCARequest{Proof: ed25519.Sign(r.next, sum[:])})
	if !bytes.Equal(res.GetCa(), r.key) || res.GetRekeyAt() == 0 || len(res.GetFormerAdmins()) == 0 || res.GetRequest() != nil {
		t.Fatalf("after: %v", res)
	}
	if _, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{NewCa: r.key}); err == nil {
		t.Fatal("this node's admin key still writes after the rekey")
	}
}

// draftSigned is a proof entry with sig, signed by the new key, in a draft for the open request.
func (r *rekeyOver) draftSigned(t *testing.T, sig []byte) []byte {
	t.Helper()
	d, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{Draft: true, Proof: sig})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := p2p.SignOffline("acme", r.next, d.GetDraft())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A request in the guardian slot is cancelled by the admin that opened it; the rekey is
// cancelled the same way until it completes.
func TestRekeyCancel(t *testing.T) {
	r := newRekeyOver(t)
	q := r.open(t)
	res, err := r.client.CancelQuorumRequest(r.admin, &identityv1.CancelQuorumRequestRequest{Id: q.GetId()})
	if err != nil || res.GetRequest().GetState() != identityv1.QuorumRequest_STATE_CANCELLED {
		t.Fatalf("cancel: %v %v", res, err)
	}
	if st, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{}); err != nil || st.GetRequest() != nil {
		t.Fatalf("status after cancel: %v %v", st, err)
	}
}

// After the rekey the new CA delegates an admin key again, offline, and that key writes.
func TestRekeyRedelegate(t *testing.T) {
	r := newRekeyOver(t)
	dev := r.person(t, "p3", RoleAdmin, "")
	q := r.open(t)
	r.done(t, q)
	r.clock = r.clock.Add(time.Minute)
	r.admin = ctx(origin, sessionID(t, r.session(t, dev)))
	_, ak, _ := ed25519.GenerateKey(rand.Reader)
	adminKey, _ := p2p.KeyV2(ak)
	if _, err := r.log.Add(ak, p2p.Draft{Kind: p2p.KindPolicy, Time: uint64(r.clock.Unix()), F: [][]byte{[]byte("enterprise"), {0}}}); err == nil {
		t.Fatal("a fenced admin key wrote")
	}
	// The gateway drafts the delegation under the new CA, whose key it does not hold.
	r.signOffline(t, r.admin, &identityv1.RekeyCARequest{Delegate: adminKey})
	if _, err := r.log.Add(ak, p2p.Draft{Kind: p2p.KindPolicy, Time: uint64(r.clock.Unix()) + 1, F: [][]byte{[]byte("enterprise"), {0}}}); err != nil {
		t.Fatalf("the delegated admin key: %v", err)
	}
	_, err := r.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{Draft: true, Delegate: []byte{p2p.KeyP256}})
	code(t, err, codes.InvalidArgument)
}

// A session made before the rekey completed is void from then on, and a session made after
// it is not: the rekey answers a leaked key, which may have opened sessions.
func TestRekeyVoidsSessions(t *testing.T) {
	f := newFixture(t)
	f.writes()
	f.svc.Checkpoints = logCommitter{f.log}
	r := &rekeyOver{fixture: f}
	_, r.next, _ = ed25519.GenerateKey(rand.Reader)
	r.key = append([]byte{p2p.KeyEd25519}, r.next.Public().(ed25519.PublicKey)...)

	dev := f.person(t, "p1", RoleAdmin, "")
	before := ctx(origin, sessionID(t, f.session(t, dev)))
	if _, err := f.client.GetSession(before, &identityv1.GetSessionRequest{}); err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(time.Minute)
	r.admin = ctx(origin, sessionID(t, f.session(t, f.person(t, "p2", RoleAdmin, ""))))
	q := r.open(t)
	f.clock = f.clock.Add(time.Minute)
	r.done(t, q)

	_, err := f.client.GetSession(before, &identityv1.GetSessionRequest{})
	code(t, err, codes.Unauthenticated)
	_, err = f.client.GetSession(r.admin, &identityv1.GetSessionRequest{})
	code(t, err, codes.Unauthenticated)

	f.clock = f.clock.Add(time.Minute)
	after := ctx(origin, sessionID(t, f.session(t, dev)))
	if _, err := f.client.GetSession(after, &identityv1.GetSessionRequest{}); err != nil {
		t.Fatalf("a session made after the rekey: %v", err)
	}
}
