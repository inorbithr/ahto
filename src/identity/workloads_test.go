package identity

import (
	"crypto/rand"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
)

func newPeer(t *testing.T) peer.ID {
	t.Helper()
	_, pub, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := peer.IDFromPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// An admin admits a workload (the entry has no person and names the admin), lists it,
// grants it a role, and revokes it; a repeat, a bad id and a bad name are refused.
func TestAdmitListWorkloads(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	akey, _ := p2p.KeyV2(admin)
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	pid := newPeer(t)

	resp, err := f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), Name: "ci", TransportRole: identityv1.TransportRole_TRANSPORT_ROLE_RELAY})
	if err != nil {
		t.Fatal(err)
	}
	if e := f.lastEntry(t); e.Kind != p2p.KindAdmit || len(e.F[2]) != 0 || string(e.Actor()) != string(akey) {
		t.Fatalf("the admit entry is %v, person %q, actor %x", e.Kind, e.F[2], e.Actor())
	}
	w := resp.GetWorkload()
	if w.GetPeerId() != pid.String() || w.GetName() != "ci" || w.GetOwnerPersonId() != "p1" ||
		w.GetState() != identityv1.State_STATE_ACTIVE || w.GetTransportRole() != identityv1.TransportRole_TRANSPORT_ROLE_RELAY || len(w.GetGrants()) != 0 {
		t.Fatalf("workload %v", w)
	}
	// The gateway keeps a member out; here the service itself is called, so the check is
	// the gateway rule: ListWorkloads is an admin read.
	if !adminRead("ListWorkloads") {
		t.Fatal("ListWorkloads is open to a member")
	}
	if g, _ := f.log.Snapshot().Lookup(pid); !g.Live {
		t.Fatal("the workload is not admitted")
	}

	_, err = f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), Name: "again"})
	code(t, err, codes.FailedPrecondition)
	_, err = f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: "nope", Name: "x"})
	code(t, err, codes.InvalidArgument)
	_, err = f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: newPeer(t).String()})
	code(t, err, codes.InvalidArgument)
	_, err = f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: newPeer(t).String(), Name: "x", TransportRole: 99})
	code(t, err, codes.InvalidArgument)

	// A peer that is live as a person's device is not rebound to a workload.
	person := newPeer(t)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindAdmit, Arg: 1, F: [][]byte{[]byte(person), []byte("laptop"), []byte("p1")}})
	if g, _ := f.log.Snapshot().Lookup(person); !g.Live {
		t.Fatal("the person's peer is not admitted")
	}
	_, err = f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: person.String(), Name: "takeover"})
	code(t, err, codes.FailedPrecondition)

	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: pid.String(), Role: identityv1.Role_ROLE_MEMBER}); err != nil {
		t.Fatal(err)
	}
	list, err := f.client.ListWorkloads(as, &identityv1.ListWorkloadsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if list.GetTotalSize() != 1 || len(list.GetWorkloads()[0].GetGrants()) != 1 {
		t.Fatalf("list %v", list)
	}

	if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_WorkloadId{WorkloadId: pid.String()}}); err != nil {
		t.Fatal(err)
	}
	list, _ = f.client.ListWorkloads(as, &identityv1.ListWorkloadsRequest{})
	if list.GetWorkloads()[0].GetState() != identityv1.State_STATE_REVOKED {
		t.Fatalf("the revoked workload is %v", list.GetWorkloads()[0].GetState())
	}
	// A revoked peer may be admitted again.
	if _, err := f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), Name: "ci2"}); err != nil {
		t.Fatal(err)
	}
}
