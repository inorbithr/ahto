package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"
)

// rekeyGate runs the gateway's gate for call rpc of caller c.
func rekeyGate(t *testing.T, f *fixture, c *protocol.Caller, rpc string, req *identityv1.RekeyCARequest) error {
	t.Helper()
	g, _ := f.gateway(t)
	m, ok := g.Lookup(rpc)
	if !ok {
		t.Fatalf("no rpc %s", rpc)
	}
	if req == nil {
		_, err := f.svc.Authorize(c, m, nil)
		return err
	}
	// The gateway hands Authorize a dynamic message, not the generated type.
	dyn := dynamicpb.NewMessage(m.Method.Input())
	b, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(b, dyn); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Authorize(c, m, dyn)
	return err
}

// Guardians open a rekey, sign it and the new key proves it, each as an entry its own key
// signs, with no session at all; the gate lets those and nothing else through. A guardian
// opened rekey is not one an admin, who a leaked CA could have made, may cancel.
func TestRekeyByGuardians(t *testing.T) {
	f := newFixture(t)
	f.writes()
	f.svc.Checkpoints = logCommitter{f.log}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.RekeyReader})
	r := &rekeyOver{fixture: f}
	_, r.next, _ = ed25519.GenerateKey(rand.Reader)
	r.key, _ = p2p.KeyV2(r.next)
	r.admin = ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	anon := &protocol.Caller{Loopback: true}
	anonCtx := ctx(origin, "")
	g0, g1, g2 := p2ptest.Guardian(0), p2ptest.Guardian(1), p2ptest.Guardian(2)

	// A key that is no guardian opens nothing, and the gate says so before the service.
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	sp, _ := p2p.KeyV2(stranger)
	code(t, rekeyGate(t, f, anon, "identity.RekeyCA", &identityv1.RekeyCARequest{Draft: true, NewCa: r.key, Signer: sp}), codes.Unauthenticated)
	_, err := f.client.RekeyCA(anonCtx, &identityv1.RekeyCARequest{Draft: true, NewCa: r.key, Signer: sp})
	code(t, err, codes.Unauthenticated)
	// The admin's open, with no signer, stays behind the admin session.
	code(t, rekeyGate(t, f, anon, "identity.RekeyCA", &identityv1.RekeyCARequest{NewCa: r.key}), codes.Unauthenticated)

	step := func(req *identityv1.RekeyCARequest, key ed25519.PrivateKey) (*identityv1.RekeyCAResponse, error) {
		t.Helper()
		req.Draft = true
		req.Signer, _ = p2p.KeyV2(key)
		if err := rekeyGate(t, f, anon, "identity.RekeyCA", req); err != nil {
			return nil, err
		}
		d, err := f.client.RekeyCA(anonCtx, req)
		if err != nil {
			return nil, err
		}
		raw, err := p2p.SignOffline("acme", key, d.GetDraft())
		if err != nil {
			t.Fatal(err)
		}
		signed := &identityv1.RekeyCARequest{Signed: raw}
		if err := rekeyGate(t, f, anon, "identity.RekeyCA", signed); err != nil {
			return nil, err
		}
		return f.client.RekeyCA(anonCtx, signed)
	}
	res, err := step(&identityv1.RekeyCARequest{NewCa: r.key}, g0)
	if err != nil {
		t.Fatalf("a guardian opens the rekey: %v", err)
	}
	q := res.GetRequest()
	if q == nil || q.GetState() != identityv1.QuorumRequest_STATE_OPEN {
		t.Fatalf("no open request: %v", res)
	}

	// The CA, or an admin it made, cannot cancel it.
	if res, err := f.client.CancelQuorumRequest(r.admin, &identityv1.CancelQuorumRequestRequest{Id: q.GetId()}); err == nil {
		t.Fatalf("an admin cancelled a guardian's rekey: %v", res)
	}
	if st, _ := f.client.RekeyCA(r.admin, &identityv1.RekeyCARequest{}); st.GetRequest() == nil {
		t.Fatal("the rekey is gone after the refused cancel")
	}

	// One guardian opens one rekey.
	if _, err := step(&identityv1.RekeyCARequest{NewCa: r.key}, g0); err == nil {
		t.Fatal("one guardian opened two rekeys")
	}

	// Each guardian reads the request by its key, and signs the payload it holds.
	for _, g := range []ed25519.PrivateKey{g0, g1, g2} {
		pub, _ := p2p.KeyV2(g)
		st, err := f.client.RekeyCA(anonCtx, &identityv1.RekeyCARequest{Draft: true, Signer: pub})
		if err != nil || st.GetRequest() == nil {
			t.Fatalf("status by key: %v %v", st, err)
		}
		if _, err := step(&identityv1.RekeyCARequest{Signature: ed25519.Sign(g, st.GetRequest().GetPayload())}, g); err != nil {
			t.Fatalf("a guardian signs: %v", err)
		}
	}
	// A signature that is not the signer's over the payload is refused at the draft.
	if _, err = f.client.RekeyCA(anonCtx, &identityv1.RekeyCARequest{Draft: true, Signer: sp, Signature: make([]byte, 64)}); err == nil {
		t.Fatal("a stranger's signature was drafted")
	}

	// The new key proves it holds the private half, and that completes the rekey.
	sum := sha256.Sum256(q.GetPayload())
	res, err = step(&identityv1.RekeyCARequest{Proof: ed25519.Sign(r.next, sum[:])}, r.next)
	if err != nil {
		t.Fatalf("the new key proves itself: %v", err)
	}
	if string(res.GetCa()) != string(r.key) || res.GetRekeyAt() == 0 {
		t.Fatalf("the rekey did not complete: %v", res)
	}
	// A delegation stays behind an admin session: a key may not ask for it.
	code(t, rekeyGate(t, f, anon, "identity.RekeyCA", &identityv1.RekeyCARequest{Draft: true, Delegate: r.key, Signer: r.key}), codes.Unauthenticated)
}

// RekeyCA and CheckpointLog are admin calls: a member's session is refused for the status,
// for an admin's open and for a draft that names no signer, while the admin passes.
func TestRekeyAdminGate(t *testing.T) {
	f := newFixture(t)
	m := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	a := caller(t, f.session(t, f.person(t, "p2", RoleAdmin, "")))
	anon := &protocol.Caller{Loopback: true}
	for name, req := range map[string]*identityv1.RekeyCARequest{
		"status": {}, "open": {NewCa: make([]byte, 33)}, "draft no signer": {Draft: true, Delegate: make([]byte, 33)},
	} {
		code(t, rekeyGate(t, f, m, "identity.RekeyCA", req), codes.PermissionDenied)
		code(t, rekeyGate(t, f, anon, "identity.RekeyCA", req), codes.Unauthenticated)
		if err := rekeyGate(t, f, a, "identity.RekeyCA", req); err != nil {
			t.Fatalf("%s: the admin: %v", name, err)
		}
	}
	code(t, rekeyGate(t, f, m, "identity.CheckpointLog", nil), codes.PermissionDenied)
	if err := rekeyGate(t, f, a, "identity.CheckpointLog", nil); err != nil {
		t.Fatalf("checkpoint: the admin: %v", err)
	}
}

// A session made before a rekey is refused by the gateway's gate, not only by the calls that
// read the session themselves: the gate is where every other call is let in.
func TestAuthorizeOldSessionAfterRekey(t *testing.T) {
	f := newFixture(t)
	f.writes()
	f.svc.Checkpoints = logCommitter{f.log}
	r := &rekeyOver{fixture: f}
	_, r.next, _ = ed25519.GenerateKey(rand.Reader)
	r.key, _ = p2p.KeyV2(r.next)
	dev := f.person(t, "p1", RoleAdmin, "")
	old := caller(t, f.session(t, dev))
	if err := rekeyGate(t, f, old, "identity.ListGuardians", nil); err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(time.Minute)
	r.admin = ctx(origin, sessionID(t, f.session(t, f.person(t, "p2", RoleAdmin, ""))))
	q := r.open(t)
	f.clock = f.clock.Add(time.Minute)
	r.done(t, q)

	code(t, rekeyGate(t, f, old, "identity.ListGuardians", nil), codes.Unauthenticated)
	f.clock = f.clock.Add(time.Minute)
	fresh := caller(t, f.session(t, dev))
	if err := rekeyGate(t, f, fresh, "identity.ListGuardians", nil); err != nil {
		t.Fatalf("a session made after the rekey: %v", err)
	}
}
