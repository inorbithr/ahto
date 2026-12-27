package identity

import (
	"crypto/rand"
	"strings"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A revoked person or credential loses its open session at the next call; the entry
// names the admin and keeps the reason; the last admin cannot be revoked.
func TestRevoke(t *testing.T) {
	f := newFixture(t)
	f.writes()
	g, _ := f.gateway(t)
	ping, _ := g.Lookup("base.Ping")
	admin := f.person(t, "p1", RoleAdmin, "")
	akey, _ := p2p.KeyV2(admin)
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	call := func(c *protocol.Caller) codes.Code {
		_, err := f.svc.Authorize(c, ping, nil)
		return status.Code(err)
	}

	p2 := caller(t, f.session(t, f.person(t, "p2", RoleMember, "")))
	dev := f.person(t, "p3", RoleMember, "")
	p3 := caller(t, f.session(t, dev))
	if call(p2) != codes.OK || call(p3) != codes.OK {
		t.Fatal("the members do not call before the revoke")
	}
	if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: "p2"}, Reason: "left the team"}); err != nil {
		t.Fatal(err)
	}
	if e := f.lastEntry(t); e.Kind != p2p.KindRevokePerson || string(e.Actor()) != string(akey) || string(e.Note()) != "left the team" {
		t.Fatalf("the revoke entry is %v, actor %x, note %q", e.Kind, e.Actor(), e.Note())
	}
	key, _ := p2p.KeyV2(dev)
	resp, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(key)}})
	if err != nil {
		t.Fatal(err)
	}
	if e := f.lastEntry(t); e.Kind != p2p.KindRevokeCredential || resp.GetSeq() != e.Index {
		t.Fatalf("seq %d for entry %v at %d", resp.GetSeq(), e.Kind, e.Index)
	}
	for name, c := range map[string]*protocol.Caller{"person": p2, "credential": p3} {
		if got := call(c); got != codes.Unauthenticated {
			t.Errorf("a revoked %s calls: %v", name, got)
		}
		if (*f.svc.sessions.all.Load())[c.Session] != nil {
			t.Errorf("the session of a revoked %s is kept", name)
		}
	}

	_, err = f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: "p1"}})
	code(t, err, codes.FailedPrecondition)
	_, err = f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(akey)}})
	code(t, err, codes.FailedPrecondition)

	// A workload ends with its node's admission.
	_, pub, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := peer.IDFromPublicKey(pub)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindAdmit, Arg: 1, F: [][]byte{[]byte(pid), []byte("ci"), nil}})
	if g, _ := f.log.Snapshot().Lookup(pid); !g.Live {
		t.Fatal("the workload is not admitted")
	}
	if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_WorkloadId{WorkloadId: pid.String()}}); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.log.Snapshot().Lookup(pid); g.Live {
		t.Fatal("the revoked workload is still admitted")
	}

	for _, r := range []struct {
		req  *identityv1.RevokeRequest
		want codes.Code
	}{
		{&identityv1.RevokeRequest{}, codes.InvalidArgument},
		{&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: "nobody"}}, codes.NotFound},
		{&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: "zz"}}, codes.NotFound},
		{&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_WorkloadId{WorkloadId: "not a peer"}}, codes.InvalidArgument},
		{&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: "p3"}, Reason: strings.Repeat("x", p2p.MaxNote+1)}, codes.InvalidArgument},
		{&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: "p3"}, Reason: "a\nb"}, codes.InvalidArgument},
	} {
		_, err := f.client.Revoke(as, r.req)
		code(t, err, r.want)
	}
}

// A revoked invite admits no one and lists as revoked; it is revoked once.
func TestRevokeInvite(t *testing.T) {
	f := newFixture(t)
	f.writes()
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
	if err != nil {
		t.Fatal(err)
	}
	target := &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_InviteId{InviteId: inv.GetInvite().GetId()}}
	if _, err := f.client.Revoke(as, target); err != nil {
		t.Fatal(err)
	}
	list, err := f.client.ListInvites(as, &identityv1.ListInvitesRequest{})
	if err != nil || len(list.GetInvites()) != 1 || list.GetInvites()[0].GetState() != identityv1.State_STATE_REVOKED {
		t.Fatalf("invites %v %v", list, err)
	}
	_, _, err = f.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession)
	code(t, err, codes.Unauthenticated)
	_, err = f.client.Revoke(as, target)
	code(t, err, codes.FailedPrecondition)
	_, err = f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_InviteId{InviteId: hexKey(make([]byte, 32))}})
	code(t, err, codes.NotFound)
	_, err = f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_InviteId{InviteId: "zz"}})
	code(t, err, codes.InvalidArgument)
}

// The gateway's own node key is the key the command line signs in with, and a revoked key is
// never bound again: Revoke refuses it with own_node_key while another admin is live (so
// ErrLastAdmin does not), writes nothing, and still ends any other credential.
func TestRevokeOwnNodeKey(t *testing.T) {
	f := newFixture(t)
	f.writes()
	node := f.person(t, "owner", RoleAdmin, "")
	admin := f.person(t, "p2", RoleAdmin, "")
	nk, _ := p2p.KeyV2(node)
	ak, _ := p2p.KeyV2(admin)
	f.svc.Owner = nk
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	before := f.lastEntry(t).Index

	_, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(nk)}})
	code(t, err, codes.FailedPrecondition)
	if got := protocol.Reason(err); got != ReasonOwnNodeKey {
		t.Fatalf("reason %q, want %q (%v)", got, ReasonOwnNodeKey, err)
	}
	if !strings.Contains(err.Error(), "revoke the person") {
		t.Errorf("the refusal does not say what to do: %v", err)
	}
	if got := f.lastEntry(t).Index; got != before {
		t.Fatalf("the refused revoke wrote an entry (%d, was %d)", got, before)
	}
	if _, ok := f.log.Snapshot().Credential(nk); !ok {
		t.Fatal("the node key is no longer a live credential")
	}
	// Any other credential still ends: the guard names one key only.
	if _, err := f.client.Revoke(ctx(origin, sessionID(t, f.session(t, node))), &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(ak)}}); err != nil {
		t.Fatal(err)
	}
}

// admitWorkload admits a new peer as the caller as, with one transport role, and returns its id.
func admitWorkload(t *testing.T, f *fixture, as, name string, tr identityv1.TransportRole) string {
	t.Helper()
	id := newPeer(t).String()
	if _, err := f.client.AdmitWorkload(ctx(origin, as), &identityv1.AdmitWorkloadRequest{PeerId: id, Name: name, TransportRole: tr}); err != nil {
		t.Fatal(err)
	}
	return id
}

// staying is the names of the workloads the answer lists, in order.
func staying(r *identityv1.RevokeResponse) string {
	var out []string
	for _, w := range r.GetStayingWorkloads() {
		out = append(out, w.GetName())
	}
	return strings.Join(out, " ")
}

// The answer that ends a person's access names the phones and workloads still admitted: phones
// first, then what the person admitted, with who admitted each. Other revokes list nothing.
func TestRevokeNamesWhatStays(t *testing.T) {
	const phone, member = identityv1.TransportRole_TRANSPORT_ROLE_CLIENT, identityv1.TransportRole_TRANSPORT_ROLE_MEMBER
	f := newFixture(t)
	f.writes()
	leaver, admin := f.person(t, "p1", RoleAdmin, ""), f.person(t, "p2", RoleAdmin, "")
	tester := f.person(t, "p3", RoleMember, "")
	p1, p2 := sessionID(t, f.session(t, leaver)), sessionID(t, f.session(t, admin))
	admitWorkload(t, f, p2, "node", member)
	admitWorkload(t, f, p1, "node-of-p1", member)
	admitWorkload(t, f, p2, "phone", phone)
	admitWorkload(t, f, p1, "phone-by-p1", phone)
	gone := admitWorkload(t, f, p2, "gone", phone)

	r, err := f.client.Revoke(ctx(origin, p2), &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_WorkloadId{WorkloadId: gone}})
	if err != nil || r.GetStayingWorkloadsTotal() != 0 || staying(r) != "" {
		t.Fatalf("the revoke of a workload lists %q of %d, %v", staying(r), r.GetStayingWorkloadsTotal(), err)
	}
	r, err = f.client.Revoke(ctx(origin, p2), revokePerson("p1"))
	const want = "phone-by-p1 phone node-of-p1 node"
	if err != nil || staying(r) != want || r.GetStayingWorkloadsTotal() != 4 {
		t.Fatalf("the removal lists %q of %d, %v; want %q", staying(r), r.GetStayingWorkloadsTotal(), err, want)
	}
	if a, b := r.GetStayingWorkloads()[0].GetOwnerPersonId(), r.GetStayingWorkloads()[1].GetOwnerPersonId(); a != "p1" || b != "p2" {
		t.Errorf("admitted by %q and %q, want p1 and p2", a, b)
	}
	// The last credential of a person ends their access as a removal does.
	key, _ := p2p.KeyV2(tester)
	r, err = f.client.Revoke(ctx(origin, p2), &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(key)}})
	if err != nil || r.GetStayingWorkloadsTotal() != 4 {
		t.Errorf("the revoke of a last credential lists %d, %v; want 4", r.GetStayingWorkloadsTotal(), err)
	}
}
