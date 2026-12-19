package identity

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"sync/atomic"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
)

// holderNet is the fixture at the sign-in reader with four holders h1 to h4 (k 3), and the
// admin "p1", a person who holds no holder key.
type holderNet struct {
	*fixture
	keys map[string]crypto.Signer
	off  atomic.Int64 // nanoseconds the log's and the service's clocks are ahead of the real one
}

func newHolderNet(t *testing.T) *holderNet {
	t.Helper()
	h := newHolderNetAt(t, time.Now().Truncate(time.Second))
	// The service clock was fixed at the start while the log's entries kept the real one, so a test that
	// crossed a second boundary (slow under -race) wrote an entry dated before the ones already in the log,
	// which the log refuses. One clock, the real one, for both.
	h.clockOn(t)
	return h
}

// newHolderNetAt is newHolderNet with the log's clock at start, which a test of many removals
// sets far in the past so it can move the clock on by an hour without passing the real one.
func newHolderNetAt(t *testing.T, start time.Time) *holderNet {
	t.Helper()
	t.Cleanup(p2p.AllowReaderForTest())
	f := newFixtureAt(t, start)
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
	resp, err := h.client.Revoke(as, revokePerson("p2"))
	if err != nil || resp.GetOutcome() != identityv1.RevokeResponse_OUTCOME_NEEDS_APPROVAL || resp.GetApprovalsNeeded() != 3 || resp.GetApprovalsHave() != 0 {
		t.Fatalf("the second revoke answers %v, %v; want NEEDS_APPROVAL with 0 of 3", resp, err)
	}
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

// hourOn moves the clocks the log and the service stamp entries with an hour on, so the log's
// hourly limit of removals starts again (see clockOn).
func (h *holderNet) hourOn() { h.off.Add(int64(time.Hour)) }

// clockOn makes the log's wall clock and the service's follow h.off. Call it before anything
// is written at a time the real clock would not give.
func (h *holderNet) clockOn(t *testing.T) {
	t.Helper()
	now := func() time.Time { return time.Now().Add(time.Duration(h.off.Load())) }
	t.Cleanup(p2p.SetClockForTest(now))
	h.svc.setNow(now)
}

// personNow adds a person with one device at the service's clock, so a test that moves the
// clock keeps the log's entry times in order.
func (h *holderNet) personNow(t *testing.T, id string) crypto.Signer {
	t.Helper()
	_, dev, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := p2p.KeyV2(dev)
	at := uint64(h.svc.now().Unix()) //nolint:gosec // a test time
	h.add(t, h.admin, p2p.Draft{Kind: p2p.KindPerson, Time: at, F: [][]byte{[]byte(id), []byte(id)}})
	h.add(t, h.admin, p2p.Draft{Kind: p2p.KindCredential, Time: at, F: [][]byte{[]byte(id), key, nil, nil}})
	h.add(t, h.admin, p2p.Draft{Kind: p2p.KindGrant, Time: at, Arg: uint64(RoleMember), F: [][]byte{[]byte(id), nil}})
	return dev
}
