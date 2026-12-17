package identity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Adding a credential does not end the sessions of the person's other credentials, and
// SessionError (what the MCP transports answer a 401 on) stays nil for them; revoking a
// credential ends its session, and an unknown or absent session is told apart (2026-12-17).
func TestSessionSurvivesAddCredential(t *testing.T) {
	f := newFixture(t)
	f.writes()
	g, _ := f.gateway(t)
	ping, _ := g.Lookup("base.Ping")
	dev := f.person(t, "owner", RoleAdmin, "")
	secret := f.session(t, dev)
	c := caller(t, secret)
	rc := ctx(origin, sessionID(t, secret))
	if err := f.svc.SessionError(c); err != nil {
		t.Fatalf("a live session: %v", err)
	}

	ch, err := f.client.CreateSignInChallenge(rc, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pk, _ := p2p.KeyV2(k)
	digest := sha256.Sum256(PossessionText(ch.GetNetworkFingerprint(), ch.GetNonce(), pk))
	r, ss, _ := ecdsa.Sign(rand.Reader, k, digest[:])
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	ss.FillBytes(sig[32:])
	_, err = f.client.AddCredential(rc, &identityv1.AddCredentialRequest{Nonce: ch.GetNonce(), Credential: &identityv1.NewCredential{
		Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{KeyType: identityv1.KeyType(pk[0]), PublicKey: pk[1:], Signature: sig}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SessionError(c); err != nil {
		t.Fatalf("the session after AddCredential: %v", err)
	}
	if _, err := f.svc.Authorize(c, ping, nil); err != nil {
		t.Fatalf("a call after AddCredential: %v", err)
	}

	// Negative control: revoking a credential ends the session it opened, and only that one.
	other := f.person(t, "p2", RoleMember, "")
	own := caller(t, f.session(t, other))
	if err := f.svc.SessionError(own); err != nil {
		t.Fatalf("p2 before the revoke: %v", err)
	}
	okey, _ := p2p.KeyV2(other)
	if _, err := f.client.Revoke(rc, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(okey)}}); err != nil {
		t.Fatal(err)
	}
	if got := status.Code(f.svc.SessionError(own)); got != codes.Unauthenticated {
		t.Fatalf("the session of a revoked credential: %v", got)
	}
	if _, err := f.svc.Authorize(own, ping, nil); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("a call of a revoked credential: %v", err)
	}
	if err := f.svc.SessionError(c); err != nil {
		t.Fatalf("the first credential's session after the revoke: %v", err)
	}
	// An unknown session is refused; a caller with none is left to the call.
	if got := status.Code(f.svc.SessionError(&protocol.Caller{HasSession: true})); got != codes.Unauthenticated {
		t.Fatalf("an unknown session: %v", got)
	}
	if err := f.svc.SessionError(&protocol.Caller{}); err != nil {
		t.Fatalf("no session: %v", err)
	}
}
