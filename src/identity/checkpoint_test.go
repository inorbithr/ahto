package identity

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
)

// fakeCheckpointer records the key it signs with and answers errs in turn.
type fakeCheckpointer struct {
	errs []error
	key  crypto.Signer
	n    int
}

func (c *fakeCheckpointer) Checkpoint(key crypto.Signer, _ time.Duration) error {
	c.key = key
	c.n++
	if c.n <= len(c.errs) {
		return c.errs[c.n-1]
	}
	return nil
}

// CheckpointLog is refused for a member, and on a node without the CA key; an admin on a
// CA holder gets one signed with the CA key, asked again while another entry took its index.
func TestCheckpointLog(t *testing.T) {
	f := newFixture(t)
	admin := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	_, err := f.client.CheckpointLog(admin, &identityv1.CheckpointLogRequest{})
	code(t, err, codes.FailedPrecondition)

	g, _ := f.gateway(t)
	member := caller(t, f.session(t, f.person(t, "p2", RoleMember, "")))
	rpc, ok := g.Lookup("identity.CheckpointLog")
	if !ok {
		t.Fatal("no rpc identity.CheckpointLog")
	}
	_, err = f.svc.Authorize(member, rpc, nil)
	code(t, err, codes.PermissionDenied)
	if _, err = f.svc.Authorize(caller(t, f.session(t, f.person(t, "p3", RoleAdmin, ""))), rpc, nil); err != nil {
		t.Fatal(err)
	}

	cp := &fakeCheckpointer{errs: []error{p2p.ErrFork}}
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	f.svc.Checkpoints, f.svc.CA = cp, ca
	res, err := f.client.CheckpointLog(admin, &identityv1.CheckpointLogRequest{})
	if err != nil || cp.n != 2 || !ca.Equal(cp.key) || res.GetEntries() != f.log.Len() {
		t.Fatalf("res %v err %v calls %d", res, err, cp.n)
	}

	cp.errs, cp.n = []error{errors.New("no leader"), errors.New("no leader"), errors.New("no leader")}, 0
	_, err = f.client.CheckpointLog(admin, &identityv1.CheckpointLogRequest{})
	code(t, err, codes.Unavailable)
}
