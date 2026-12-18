package identity

import (
	"crypto/mldsa"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/durationpb"
)

// An ML-DSA-65 device key joins and signs in once the network has said every reader takes
// wide entries (KindMinReader 3); before that the credential entry is refused, so no older
// node stalls on it.
func TestDeviceKeyMLDSA(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	invite := func() string {
		t.Helper()
		inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, AccessTtl: durationpb.New(0)}) // no end: a tester default would fence the log to reader 7
		if err != nil {
			t.Fatal(err)
		}
		return inv.GetToken()
	}
	dev, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}
	c := ctx(origin, "")

	_, _, err = f.accept(c, invite(), dev, possession)
	code(t, err, codes.FailedPrecondition)

	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindMinReader, Arg: 3}) // the reader that parses wide entries, not the newest, which also bounds entry time
	if _, _, err := f.accept(c, invite(), dev, possession); err != nil {
		t.Fatalf("an ML-DSA-65 device key after reader 3: %v", err)
	}
	resp, secret, err := f.signIn(c, dev, origin)
	if err != nil || secret == "" || resp.GetSession().GetPersonId() == "" {
		t.Fatalf("sign-in with the ML-DSA-65 key: %v, %v", resp, err)
	}
}
