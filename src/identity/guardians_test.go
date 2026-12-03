package identity

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"slices"
	"strings"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// guardian is the fixture's guardian i, 0 to 3, as its holder runs it.
func guardian(i int) (*authority.Guardian, ed25519.PublicKey) {
	k := p2ptest.Guardian(i)
	return authority.NewGuardian(nil, "acme", k), k.Public().(ed25519.PublicKey)
}

// signWith has the holder of key k sign request r, a guardian in force or one it proposes.
func (f *fixture) signWith(c context.Context, r *identityv1.QuorumRequest, k ed25519.PrivateKey) (*identityv1.QuorumRequest, error) {
	sig, err := authority.NewGuardian(nil, "acme", k).SignQuorum(r.GetPayload(), f.clock)
	if err != nil {
		return nil, err
	}
	resp, err := f.client.SignQuorumRequest(c, &identityv1.SignQuorumRequestRequest{Id: r.GetId(), Fingerprint: guardianID(k.Public().(ed25519.PublicKey)), Signature: sig})
	return resp.GetRequest(), err
}

// sign has guardian i sign request r and hands the signature in through c.
func (f *fixture) sign(c context.Context, r *identityv1.QuorumRequest, i int) (*identityv1.QuorumRequest, error) {
	g, pub := guardian(i)
	sig, err := g.SignQuorum(r.GetPayload(), f.clock)
	if err != nil {
		return nil, err
	}
	resp, err := f.client.SignQuorumRequest(c, &identityv1.SignQuorumRequestRequest{Id: r.GetId(), Fingerprint: guardianID(pub), Signature: sig})
	return resp.GetRequest(), err
}

// Only an admin reads the guardians or opens a request; any signed-in principal may hand
// in a guardian's signature, since the signature, not the caller, is the authority; a call
// without a session is refused.
func TestGuardiansAuthorize(t *testing.T) {
	f := newFixture(t)
	g, _ := f.gateway(t)
	m := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	a := caller(t, f.session(t, f.person(t, "p2", RoleAdmin, "")))
	n := caller(t, f.session(t, f.person(t, "p3", 0, "")))
	anon := &protocol.Caller{Loopback: true}
	for _, r := range []struct {
		c    *protocol.Caller
		rpc  string
		want codes.Code
	}{
		{m, "identity.ListGuardians", codes.PermissionDenied},
		{m, "identity.SetGuardians", codes.PermissionDenied},
		{m, "identity.StartRecoveryRehearsal", codes.PermissionDenied},
		{m, "identity.CancelQuorumRequest", codes.PermissionDenied},
		{m, "identity.SignQuorumRequest", codes.OK},
		{n, "identity.ListGuardians", codes.PermissionDenied},
		{n, "identity.SignQuorumRequest", codes.OK},
		{a, "identity.ListGuardians", codes.OK},
		{a, "identity.SetGuardians", codes.OK},
		{a, "identity.StartRecoveryRehearsal", codes.OK},
		{a, "identity.CancelQuorumRequest", codes.OK},
		{a, "identity.SignQuorumRequest", codes.OK},
		{anon, "identity.SignQuorumRequest", codes.Unauthenticated},
		{anon, "identity.ListGuardians", codes.Unauthenticated},
	} {
		rpc, ok := g.Lookup(r.rpc)
		if !ok {
			t.Fatalf("no rpc %s", r.rpc)
		}
		_, err := f.svc.Authorize(r.c, rpc, nil)
		if r.want == codes.OK && err != nil {
			t.Fatalf("%s: %v", r.rpc, err)
		}
		if r.want != codes.OK {
			code(t, err, r.want)
		}
	}
}

// SetGuardians refuses a set the log would refuse, before it writes anything.
func TestSetGuardiansRefused(t *testing.T) {
	f := newFixture(t)
	f.writes()
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	keys := make([]*identityv1.Guardian, 33)
	for i := range keys {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		keys[i] = &identityv1.Guardian{KeyType: identityv1.KeyType_KEY_TYPE_ED25519, PublicKey: pub}
	}
	with := func(g *identityv1.Guardian, rest ...*identityv1.Guardian) []*identityv1.Guardian {
		return append([]*identityv1.Guardian{g}, rest...)
	}
	n := f.log.Len()
	for name, req := range map[string]*identityv1.SetGuardiansRequest{
		"no guardians":    {Threshold: 1},
		"k of 0":          {Guardians: keys[:3], Threshold: 0},
		"k at half":       {Guardians: keys[:4], Threshold: 2},
		"k past n":        {Guardians: keys[:3], Threshold: 4},
		"k negative":      {Guardians: keys[:3], Threshold: -1},
		"1 of 1":          {Guardians: keys[:1], Threshold: 1},
		"2 of 3":          {Guardians: keys[:3], Threshold: 2},
		"3 of 3":          {Guardians: keys[:3], Threshold: 3},
		"3 of 5":          {Guardians: keys[:5], Threshold: 3},
		"33 guardians":    {Guardians: keys, Threshold: 17},
		"duplicate key":   {Guardians: with(keys[0], keys[0], keys[1]), Threshold: 2},
		"P-256 key":       {Guardians: with(&identityv1.Guardian{KeyType: identityv1.KeyType_KEY_TYPE_P256, PublicKey: make([]byte, 65)}), Threshold: 1},
		"no key type":     {Guardians: with(&identityv1.Guardian{PublicKey: keys[0].GetPublicKey()}), Threshold: 1},
		"short key":       {Guardians: with(&identityv1.Guardian{KeyType: identityv1.KeyType_KEY_TYPE_ED25519, PublicKey: make([]byte, 31)}), Threshold: 1},
		"label too long":  {Guardians: with(&identityv1.Guardian{KeyType: identityv1.KeyType_KEY_TYPE_ED25519, PublicKey: keys[0].GetPublicKey(), Label: strings.Repeat("a", p2p.MaxLabel+1)}), Threshold: 1},
		"label a newline": {Guardians: with(&identityv1.Guardian{KeyType: identityv1.KeyType_KEY_TYPE_ED25519, PublicKey: keys[0].GetPublicKey(), Label: "a\nb"}), Threshold: 1},
	} {
		_, err := f.client.SetGuardians(as, req)
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}
	if f.log.Len() != n {
		t.Fatalf("a refused set wrote %d entries", f.log.Len()-n)
	}
}

// The whole round: an admin proposes a set and starts a rehearsal, the guardians sign each
// payload they can read, the rehearsal passes at k and changes nothing else, the change
// applies at k and voids what is still open, and a request past its expiry is hidden and takes no
// signature.
func TestGuardianQuorum(t *testing.T) {
	f := newFixture(t)
	f.writes()
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	ms := ctx(origin, sessionID(t, f.session(t, f.person(t, "p2", RoleMember, ""))))

	list := func() *identityv1.ListGuardiansResponse {
		t.Helper()
		resp, err := f.client.ListGuardians(as, &identityv1.ListGuardiansRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	l := list()
	if len(l.GetGuardians()) != 4 || l.GetThreshold() != 3 || l.GetLastRehearsalAt() != nil || len(l.GetOpenRequests()) != 0 {
		t.Fatalf("founding guardians %v", l)
	}
	for i, g := range l.GetGuardians() {
		_, pub := guardian(i)
		if g.GetKeyType() != identityv1.KeyType_KEY_TYPE_ED25519 || !bytes.Equal(g.GetPublicKey(), pub) || g.GetFingerprint() != guardianID(pub) || g.GetLabel() != "" || g.GetLastSignedAt() != nil {
			t.Fatalf("guardian %d: %v", i, g)
		}
	}

	var next []*identityv1.Guardian
	var nextKeys []byte
	var nextPriv []ed25519.PrivateKey
	for _, label := range []string{"Ana", "Ivo", "", "Eli"} {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		nextPriv = append(nextPriv, priv)
		next = append(next, &identityv1.Guardian{Label: label, KeyType: identityv1.KeyType_KEY_TYPE_ED25519, PublicKey: pub})
		nextKeys = append(nextKeys, pub...)
	}
	set, err := f.client.SetGuardians(as, &identityv1.SetGuardiansRequest{Guardians: next, Threshold: 3})
	if err != nil {
		t.Fatal(err)
	}
	change := set.GetRequest()
	q, network, err := p2p.ParseQuorum(change.GetPayload())
	exp := f.clock.Add(p2p.MaxQuorumAge)
	if err != nil || network != "acme" || q.Kind != p2p.KindGuardians || hex.EncodeToString(q.ID[:]) != change.GetId() ||
		!bytes.Equal(q.Keys, nextKeys) || q.K != 3 || !slices.Equal(q.Labels, []string{"Ana", "Ivo", "", "Eli"}) || q.Expires != exp.Unix() {
		t.Fatalf("payload %+v of %q: %v", q, network, err)
	}
	if change.GetKind() != identityv1.QuorumRequest_KIND_GUARDIAN_CHANGE || change.GetState() != identityv1.QuorumRequest_STATE_OPEN ||
		change.GetThreshold() != 3 || len(change.GetSigners()) != 0 || !change.GetExpiresAt().AsTime().Equal(exp) {
		t.Fatalf("change request %v", change)
	}

	// One guardian signs through a member's session; the set holds until k.
	f.clock = f.clock.Add(time.Minute)
	r, err := f.sign(ms, change, 0)
	_, pub0 := guardian(0)
	if err != nil || r.GetState() != identityv1.QuorumRequest_STATE_OPEN || !slices.Equal(r.GetSigners(), []string{guardianID(pub0)}) {
		t.Fatalf("first signature: %v, %v", r, err)
	}
	if _, err := f.sign(ms, change, 0); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a second signature of guardian 0: %v", err)
	}
	stranger := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	sig, _ := authority.NewGuardian(nil, "acme", stranger).SignQuorum(change.GetPayload(), f.clock)
	if _, err := f.client.SignQuorumRequest(ms, &identityv1.SignQuorumRequestRequest{Id: change.GetId(), Fingerprint: guardianID(stranger.Public().(ed25519.PublicKey)), Signature: sig}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a stranger's signature: %v", err)
	}
	g1, pub1 := guardian(1)
	sig1, _ := g1.SignQuorum(change.GetPayload(), f.clock)
	for name, req := range map[string]*identityv1.SignQuorumRequestRequest{
		"id not hex":           {Id: "zz", Fingerprint: guardianID(pub1), Signature: sig1},
		"id short":             {Id: change.GetId()[:62], Fingerprint: guardianID(pub1), Signature: sig1},
		"fingerprint not hex":  {Id: change.GetId(), Fingerprint: "zz", Signature: sig1},
		"fingerprint untagged": {Id: change.GetId(), Fingerprint: hex.EncodeToString(pub1), Signature: sig1},
		"fingerprint P-256":    {Id: change.GetId(), Fingerprint: hex.EncodeToString(append([]byte{p2p.KeyP256}, make([]byte, 65)...)), Signature: sig1},
		"signature short":      {Id: change.GetId(), Fingerprint: guardianID(pub1), Signature: sig1[:63]},
	} {
		if _, err := f.client.SignQuorumRequest(ms, req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}

	// The rehearsal: a throwaway successor, signed by k guardians, changes nothing else.
	reh, err := f.client.StartRecoveryRehearsal(as, &identityv1.StartRecoveryRehearsalRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rq, _, err := p2p.ParseQuorum(reh.GetRequest().GetPayload())
	if err != nil || rq.Kind != p2p.KindRehearsal || rq.K != 1 || len(rq.Keys) != ed25519.PublicKeySize || reh.GetRequest().GetKind() != identityv1.QuorumRequest_KIND_REHEARSAL {
		t.Fatalf("rehearsal %v: %+v, %v", reh, rq, err)
	}
	if got := list().GetOpenRequests(); len(got) != 2 || got[0].GetId() != change.GetId() || got[1].GetId() != reh.GetRequest().GetId() {
		t.Fatalf("open requests %v", got)
	}
	f.clock = f.clock.Add(time.Minute)
	for i := range 3 {
		r, err := f.sign(ms, reh.GetRequest(), i+1)
		want := identityv1.QuorumRequest_STATE_OPEN
		if i == 2 {
			want = identityv1.QuorumRequest_STATE_DONE
		}
		if err != nil || r.GetState() != want || len(r.GetSigners()) != i+1 {
			t.Fatalf("rehearsal signature %d: %v, %v", i+1, r, err)
		}
	}
	l = list()
	if !l.GetLastRehearsalAt().AsTime().Equal(f.clock) || len(l.GetGuardians()) != 4 || l.GetThreshold() != 3 ||
		len(l.GetOpenRequests()) != 1 || l.GetOpenRequests()[0].GetId() != change.GetId() || len(l.GetOpenRequests()[0].GetSigners()) != 1 {
		t.Fatalf("after the rehearsal: %v", l)
	}
	if !l.GetGuardians()[1].GetLastSignedAt().AsTime().Equal(f.clock) || l.GetGuardians()[0].GetLastSignedAt().AsTime().Equal(f.clock) {
		t.Fatalf("last signed: %v", l.GetGuardians())
	}

	// A second change is opened; the first reaches k and voids it.
	var otherSet []*identityv1.Guardian
	for i := 4; i < 8; i++ {
		_, pub := guardian(i)
		otherSet = append(otherSet, &identityv1.Guardian{KeyType: identityv1.KeyType_KEY_TYPE_ED25519, PublicKey: pub})
	}
	other, err := f.client.SetGuardians(as, &identityv1.SetGuardiansRequest{Guardians: otherSet, Threshold: 3})
	if err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(time.Minute)
	if r, err := f.sign(ms, change, 1); err != nil || r.GetState() != identityv1.QuorumRequest_STATE_OPEN {
		t.Fatalf("second signature: %v, %v", r, err)
	}
	// k old guardians alone do not apply it: every proposed key proves it holds its secret.
	if r, err := f.sign(ms, change, 2); err != nil || r.GetState() != identityv1.QuorumRequest_STATE_OPEN {
		t.Fatalf("third signature: %v, %v", r, err)
	}
	for i, k := range nextPriv {
		r, err := f.signWith(ms, change, k)
		want := identityv1.QuorumRequest_STATE_OPEN
		if i == len(nextPriv)-1 {
			want = identityv1.QuorumRequest_STATE_DONE
		}
		if err != nil || r.GetState() != want {
			t.Fatalf("new guardian %d signature: %v, %v", i, r, err)
		}
	}
	l = list()
	if len(l.GetGuardians()) != 4 || l.GetThreshold() != 3 || len(l.GetOpenRequests()) != 0 {
		t.Fatalf("after the change: %v", l)
	}
	for i, g := range l.GetGuardians() {
		if !bytes.Equal(g.GetPublicKey(), next[i].GetPublicKey()) || g.GetLabel() != next[i].GetLabel() || g.GetLastSignedAt() == nil {
			t.Fatalf("new guardian %d: %v", i, g)
		}
	}
	if _, err := f.sign(ms, other.GetRequest(), 3); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a signature on a voided request: %v", err)
	}

	// A request past its expiry is not listed and takes no signature.
	f.clock = f.clock.Add(time.Minute)
	late, err := f.client.StartRecoveryRehearsal(as, &identityv1.StartRecoveryRehearsalRequest{})
	if err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(p2p.MaxQuorumAge)
	if got := list().GetOpenRequests(); len(got) != 0 {
		t.Fatalf("an expired request is listed: %v", got)
	}
	if _, err := f.client.SignQuorumRequest(ms, &identityv1.SignQuorumRequestRequest{Id: late.GetRequest().GetId(), Fingerprint: guardianID(nextKeys[:32]), Signature: make([]byte, 64)}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a signature after expiry: %v", err)
	}

	// The audit names each request and signature.
	all, err := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{PageSize: 200})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, ev := range all.GetEvents() {
		seen[ev.GetAction()]++
		if ev.GetAction() == "guardians.propose" && ev.GetActorPersonId() != "p1" {
			t.Fatalf("proposal by %q", ev.GetActorPersonId())
		}
		if ev.GetAction() == "quorum.sign" && ev.GetActorPersonId() != "p2" {
			t.Fatalf("signature handed in by %q", ev.GetActorPersonId())
		}
	}
	if seen["guardians.propose"] != 2 || seen["rehearsal.start"] != 2 || seen["quorum.sign"] != 10 || seen["unknown"] != 0 {
		t.Fatalf("audit actions %v", seen)
	}
}

// An admin cancels an open request and its slot frees; a member is refused, a request
// cancelled already is not found, and a cancelled request takes no signature.
func TestCancelQuorumRequest(t *testing.T) {
	f := newFixture(t)
	f.writes()
	g, _ := f.gateway(t)
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	ms := ctx(origin, sessionID(t, f.session(t, f.person(t, "p2", RoleMember, ""))))
	reh, err := f.client.StartRecoveryRehearsal(as, &identityv1.StartRecoveryRehearsalRequest{})
	if err != nil {
		t.Fatal(err)
	}
	id := reh.GetRequest().GetId()
	rpc, _ := g.Lookup("identity.CancelQuorumRequest")
	if _, err := f.svc.Authorize(caller(t, f.session(t, f.person(t, "p3", RoleMember, ""))), rpc, nil); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a member's cancel: %v", err)
	}
	if _, err := f.client.CancelQuorumRequest(as, &identityv1.CancelQuorumRequestRequest{Id: "zz"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a bad id: %v", err)
	}
	r, err := f.client.CancelQuorumRequest(as, &identityv1.CancelQuorumRequestRequest{Id: id})
	if err != nil || r.GetRequest().GetState() != identityv1.QuorumRequest_STATE_CANCELLED || r.GetRequest().GetId() != id {
		t.Fatalf("cancel: %v, %v", r, err)
	}
	if l, _ := f.client.ListGuardians(as, &identityv1.ListGuardiansRequest{}); len(l.GetOpenRequests()) != 0 {
		t.Fatalf("still open: %v", l)
	}
	if _, err := f.client.CancelQuorumRequest(as, &identityv1.CancelQuorumRequestRequest{Id: id}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("cancelling twice: %v", err)
	}
	if _, err := f.sign(ms, reh.GetRequest(), 0); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a signature on a cancelled request: %v", err)
	}
}

// What SignQuorumRequest reports once the log no longer holds the request is what became of
// it: done when its effect is in the log, failed when another change voided it.
func TestSignOutcome(t *testing.T) {
	f := newFixture(t)
	snap := f.log.Snapshot()
	keys, k := snap.Guardians()
	applied := p2p.Quorum{Kind: p2p.KindGuardians, Keys: keys, K: k}
	if st, msg := f.svc.outcome(applied, 0); st != identityv1.QuorumRequest_STATE_DONE || msg != "" {
		t.Errorf("an applied change: %v %q", st, msg)
	}
	_, p5 := guardian(5)
	_, p6 := guardian(6)
	other := append(slices.Clone(p5), p6...)
	voided := p2p.Quorum{Kind: p2p.KindGuardians, Keys: other, K: 2}
	if st, msg := f.svc.outcome(voided, 0); st != identityv1.QuorumRequest_STATE_FAILED || msg == "" {
		t.Errorf("a voided change: %v %q", st, msg)
	}
	if st, _ := f.svc.outcome(p2p.Quorum{Kind: p2p.KindRehearsal}, 0); st != identityv1.QuorumRequest_STATE_FAILED {
		t.Errorf("a rehearsal that never passed: %v", st)
	}
}
