package identity

import (
	"context"
	"crypto"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// ErrOtherNetwork is SignIn's error for a gateway whose challenge names another network
// than the one asked for: nothing was signed.
var ErrOtherNetwork = status.Error(codes.PermissionDenied, "the gateway serves another network")

// ErrOtherPeer is SignIn's error for a gateway whose challenge names another node than the
// one asked for, as a node relaying another's challenge does: nothing was signed.
var ErrOtherPeer = status.Error(codes.PermissionDenied, "the challenge is for another node than the one dialed")

// SignIn signs in at the gateway behind cc with the device key k, the way `ahto ui` and
// a gateway calling a peer do (RFC 0030), and answers the session secret to send in the
// protocol.SessionHeader metadata of later calls. peer is the peer id of the node meant: a
// challenge that names another audience is refused before k signs anything, so a gateway
// that relays another node's challenge never gets a signature to sign in there with. With
// network set, a gateway whose challenge names another network fingerprint is refused the
// same way. A gateway with identity off answers FAILED_PRECONDITION, which SignIn returns
// as is.
func SignIn(ctx context.Context, cc grpc.ClientConnInterface, k crypto.Signer, network, peer string) (string, error) {
	c := identityv1.NewIdentityServiceClient(cc)
	ch, err := c.CreateSignInChallenge(ctx, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		return "", err
	}
	if network != "" && ch.GetNetworkFingerprint() != network {
		return "", ErrOtherNetwork
	}
	if peer == "" || ch.GetAudience() != peer {
		return "", ErrOtherPeer
	}
	// No Origin header goes out over gRPC, so the challenge is bound to the empty origin.
	proof, err := SignKeyChallenge(k, ch.GetNetworkFingerprint(), ch.GetNonce(), "", peer)
	if err != nil {
		return "", err
	}
	var md metadata.MD
	req := &identityv1.VerifySignInRequest{Nonce: ch.GetNonce(), Proof: &identityv1.VerifySignInRequest_Key{Key: proof}}
	if _, err := c.VerifySignIn(ctx, req, grpc.Header(&md)); err != nil {
		return "", err
	}
	v := md.Get(protocol.SessionHeader)
	if len(v) == 0 || v[0] == "" {
		return "", fmt.Errorf("identity: the gateway signed in without a session")
	}
	return v[0], nil
}
