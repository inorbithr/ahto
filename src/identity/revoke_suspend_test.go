package identity

import (
	"crypto"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
)

// holderNet is the fixture at the sign-in reader with four holders h1 to h4 (k 3), and the
// admin "p1", a person who holds no holder key.
type holderNet struct {
	*fixture
	keys map[string]crypto.Signer
}

func newHolderNet(t *testing.T) *holderNet {
	t.Helper()
	t.Cleanup(p2p.AllowReaderForTest())
	f := newFixtureAt(t, time.Now().Truncate(time.Second))
	f.writes()
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.SsoReader})
	h := &holderNet{fixture: f, keys: map[string]crypto.Signer{}}
	var hashes []byte
	for _, id := range []string{"h1", "h2", "h3", "h4"} {
		h.keys[id] = f.person(t, id, RoleMember, "")
		k, _ := p2p.KeyV2(h.keys[id])
		hh := p2p.HolderHash(k)
		hashes = append(hashes, hh[:]...)
	}
	h.keys["p1"] = f.person(t, "p1", RoleAdmin, "")
	h.keys["p2"] = f.person(t, "p2", RoleAdmin, "")
	h.keys["m1"] = f.person(t, "m1", RoleMember, "")
	if _, err := f.log.Add(f.ca, p2p.Draft{Kind: p2p.KindHolders, Arg: 3, F: [][]byte{hashes}}); err != nil {
		t.Fatal(err)
	}
	return h
}

func revokePerson(id string) *identityv1.RevokeRequest {
	return &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: id}}
}

// An admin is suspended by the first Revoke; the second writes the final KindRevokePerson, so
// the log answers with the need for k approvals instead of refusing a second suspension as
// "not live". Before the fix the second Revoke wrote KindSuspend again and no admin could
// ever finish the removal.
func TestRevokeOfSuspendedAdminWritesFinalRemoval(t *testing.T) {
	h := newHolderNet(t)
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
	if _, err := h.client.Revoke(as, revokePerson("p2")); err != nil {
		t.Fatal(err)
	}
	if e := h.lastEntry(t); e.Kind != p2p.KindSuspend {
		t.Fatalf("the first revoke of an admin wrote kind %d, want a suspension", e.Kind)
	}
	if _, ok := h.log.Snapshot().Suspension("p2"); !ok {
		t.Fatal("the admin is not suspended")
	}
	n := h.log.Len()
	_, err := h.client.Revoke(as, revokePerson("p2"))
	code(t, err, codes.FailedPrecondition)
	if h.log.Len() != n {
		t.Fatal("the second revoke wrote an entry without k approvals")
	}
	// The refusal is the one of a removal that needs approvals, not of a second suspension:
	// ask the log for exactly that entry.
	snap := h.log.Snapshot()
	if _, held := snap.Suspension("p2"); !held || snap.PersonRemoval("p2") != p2p.RemovalSuspend {
		t.Fatal("the fixture lost its suspension")
	}
	d, err := h.svc.revoke(revokePerson("p2"))
	if err != nil || d.Kind != p2p.KindRevokePerson {
		t.Fatalf("revoke of a suspended admin builds kind %d, %v; want the final KindRevokePerson", d.Kind, err)
	}
}
