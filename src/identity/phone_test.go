package identity

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// idrpc is the identity rpc named "identity.<Method>", as the gateway hands it to Authorize.
func idrpc(t *testing.T, name string) *transcode.Rpc {
	t.Helper()
	m := identityv1.File_ahto_identity_v1_identity_proto.Services().ByName("IdentityService").Methods().ByName(protoreflect.Name(strings.TrimPrefix(name, "identity.")))
	return rpcOf(t, "identity", m)
}

// Phone sign-in (atlas/rfc/0047, issue #1265): a client that is not on loopback, a phone
// at an https origin, joins through an invite link and registers a passkey, then signs in
// with it, while the one-time code of `ahto ui` stays refused to it.
func TestPhoneJoinsRemotely(t *testing.T) {
	f, as := passkeyFixture(t)
	phone := &protocol.Caller{} // not loopback, no session
	step := func(name, method string, req *identityv1.AcceptInviteRequest, want codes.Code) {
		t.Helper()
		if _, err := f.svc.Authorize(phone, idrpc(t, method), req); status.Code(err) != want {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	// The one-time code is refused to it, minted or redeemed.
	step("mint", "identity.CreateOneTimeCode", nil, codes.PermissionDenied)
	if _, err := f.svc.Authorize(phone, idrpc(t, "identity.VerifySignIn"), dyn(t, codeReq("x"))); status.Code(err) != codes.PermissionDenied {
		t.Errorf("redeem: %v", err)
	}
	// The invite path is open to it with no session.
	step("challenge", "identity.CreateSignInChallenge", nil, codes.OK)
	step("accept", "identity.AcceptInvite", &identityv1.AcceptInviteRequest{}, codes.OK)

	// The same calls, run: the invite the owner made, accepted at the https origin with a
	// passkey whose user.id is the new person's id, and a later sign-in with that passkey.
	pk := newPasskey(t, false)
	p, secret := f.join(t, as, pk)
	if secret == "" {
		t.Fatal("the join gave no session")
	}
	c := ctx(origin, "")
	resp, s2, err := f.passkeyIn(c, pk, f.nonce(t, c))
	if err != nil || resp.GetPerson().GetId() != p || s2 == "" {
		t.Fatalf("passkey sign-in: %v %q %v", resp, s2, err)
	}
	if g, ok := f.log.Snapshot().Credential(pk.tagged()); !ok || g.Roles != RoleMember {
		t.Fatalf("the phone is bound as %v %v, want a member", g, ok)
	}
	// An origin that protocol.origins does not list gets no passkey join.
	evil := ctx("https://evil.example", "")
	if _, err := f.client.CreateSignInChallenge(evil, &identityv1.CreateSignInChallengeRequest{}); err != nil {
		t.Fatal(err)
	}
	bad := *pk
	bad.origin, bad.rp = "https://evil.example", "evil.example"
	_, _, err = f.passkeyIn(evil, &bad, f.nonce(t, evil))
	code(t, err, codes.PermissionDenied)
}
