package identity

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
)

// TestSignKeyChallengeKeys signs in through SignKeyChallenge with each key type a device
// credential may hold in a log without KindMinReader. A P-256 signer used to answer DER,
// which the verifier refuses; through p2p.SignDomain it answers r || s. ML-DSA-65 is
// covered in p2p's TestSignDomainKeys.
func TestSignKeyChallengeKeys(t *testing.T) {
	f := newFixture(t)
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://ui.test"
	for id, dev := range map[string]crypto.Signer{"ed": ed, "p256": p256} {
		t.Run(id, func(t *testing.T) {
			f.personWith(t, id, dev, RoleMember, "")
			c := ctx(origin, "")
			ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
			if err != nil {
				t.Fatal(err)
			}
			proof, err := SignKeyChallenge(dev, ch.GetNetworkFingerprint(), ch.GetNonce(), origin, f.svc.Self)
			if err != nil {
				t.Fatal(err)
			}
			req := &identityv1.VerifySignInRequest{Nonce: ch.GetNonce(), Proof: &identityv1.VerifySignInRequest_Key{Key: proof}}
			if _, err := f.client.VerifySignIn(c, req); err != nil {
				t.Fatalf("a %s key signs in with SignKeyChallenge: %v", id, err)
			}
		})
	}
}
