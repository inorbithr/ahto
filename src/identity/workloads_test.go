package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"slices"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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
	// The gateway keeps a member out of ListWorkloads (an admin need, see TestEveryRpcAuthorize).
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

// The key of a node admitted only as relay and bootstrap is a live member of the network and
// nothing else: it is no credential, so it cannot sign in as a person, get a session, or pass
// Authorize as a member (RFC 0008, 2026-12-17).
func TestNodeKeyOfRelayBootstrapNodeIsNoPerson(t *testing.T) {
	f, rpc, _, _, _ := neverFixture(t)
	_, node, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	lp, err := crypto.UnmarshalEd25519PublicKey(node.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := peer.IDFromPublicKey(lp)
	if err != nil {
		t.Fatal(err)
	}
	bits := uint64(1<<slices.Index(p2p.Roles, p2p.RoleRelay) | 1<<slices.Index(p2p.Roles, p2p.RoleBootstrap))
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindAdmit, Arg: bits, F: [][]byte{[]byte(pid), []byte("relay"), nil}})
	if g, ok := f.log.Snapshot().Lookup(pid); !ok || !g.Live {
		t.Fatal("the relay node is not a live member")
	}

	// It cannot sign in: its key is no credential of any person.
	_, secret, err := f.signIn(ctx(origin, ""), node, origin)
	if err == nil || secret != "" {
		t.Fatalf("the node key signed in (session %q, err %v)", secret, err)
	}
	key, _ := p2p.KeyV2(node)
	if g, ok := f.log.Snapshot().Credential(key); ok {
		t.Fatalf("the node key is a credential: %+v", g)
	}

	// With no session it passes no Authorize, a read of a repository included.
	for name, c := range map[string]*protocol.Caller{"remote": {}, "forged session": {Session: [32]byte{1}, HasSession: true}} {
		if _, err := f.svc.Authorize(c, rpc("ListRepositories"), &sourcev1.ListRepositoriesRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: Authorize = %v, want Unauthenticated", name, err)
		}
	}
}

// transportOf is the transport roles the log holds for pid, by name.
func transportOf(t *testing.T, f *fixture, pid peer.ID) []string {
	t.Helper()
	g, ok := f.log.Snapshot().Lookup(pid)
	if !ok || !g.Live {
		t.Fatalf("%s is not a live member", pid)
	}
	var out []string
	for i, r := range p2p.Roles {
		if g.Transport&(1<<i) != 0 {
			out = append(out, r)
		}
	}
	return out
}

// A workload holds several transport roles at once (a public relay node is bootstrap, relay
// and member), ListWorkloads names them all, the single field still works alone and beside
// the list, and client is refused beside another role.
func TestAdmitWorkloadSeveralRoles(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	tr := identityv1.TransportRole_TRANSPORT_ROLE_MEMBER
	boot, relay, client := identityv1.TransportRole_TRANSPORT_ROLE_BOOTSTRAP, identityv1.TransportRole_TRANSPORT_ROLE_RELAY, identityv1.TransportRole_TRANSPORT_ROLE_CLIENT

	pid := newPeer(t)
	resp, err := f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), Name: "edge", TransportRoles: []identityv1.TransportRole{boot, relay, tr}})
	if err != nil {
		t.Fatal(err)
	}
	if got := transportOf(t, f, pid); !slices.Equal(got, []string{p2p.RoleMember, p2p.RoleBootstrap, p2p.RoleRelay}) {
		t.Fatalf("the log holds %v", got)
	}
	if got := resp.GetWorkload().GetTransportRoles(); !slices.Equal(got, []identityv1.TransportRole{tr, boot, relay}) || resp.GetWorkload().GetTransportRole() != tr {
		t.Fatalf("the answer names %v, first %v", got, resp.GetWorkload().GetTransportRole())
	}
	list, err := f.client.ListWorkloads(as, &identityv1.ListWorkloadsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := list.GetWorkloads()[0].GetTransportRoles(); len(got) != 3 {
		t.Fatalf("ListWorkloads names %v", got)
	}

	// The old field alone, and with the list (the two are ORed); neither means member.
	for name, tc := range map[string]struct {
		req  *identityv1.AdmitWorkloadRequest
		want []string
	}{
		"old field":  {&identityv1.AdmitWorkloadRequest{TransportRole: relay}, []string{p2p.RoleRelay}},
		"both":       {&identityv1.AdmitWorkloadRequest{TransportRole: relay, TransportRoles: []identityv1.TransportRole{boot}}, []string{p2p.RoleBootstrap, p2p.RoleRelay}},
		"unspecfied": {&identityv1.AdmitWorkloadRequest{}, []string{p2p.RoleMember}},
		"client":     {&identityv1.AdmitWorkloadRequest{TransportRoles: []identityv1.TransportRole{client}}, []string{p2p.RoleClient}},
	} {
		p := newPeer(t)
		tc.req.PeerId, tc.req.Name = p.String(), name
		if _, err := f.client.AdmitWorkload(as, tc.req); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := transportOf(t, f, p); !slices.Equal(got, tc.want) {
			t.Errorf("%s: the log holds %v, want %v", name, got, tc.want)
		}
	}

	// Refused: client beside another role (either field), an unknown role, an unspecified one in the list.
	for name, r := range map[string]*identityv1.AdmitWorkloadRequest{
		"client+member": {TransportRoles: []identityv1.TransportRole{client, tr}},
		"client+old":    {TransportRole: tr, TransportRoles: []identityv1.TransportRole{client}},
		"unknown":       {TransportRoles: []identityv1.TransportRole{99}},
		"unspecified":   {TransportRoles: []identityv1.TransportRole{tr, identityv1.TransportRole_TRANSPORT_ROLE_UNSPECIFIED}},
	} {
		p := newPeer(t)
		r.PeerId, r.Name = p.String(), name
		_, err := f.client.AdmitWorkload(as, r)
		code(t, err, codes.InvalidArgument)
		if _, ok := f.log.Snapshot().Lookup(p); ok {
			t.Errorf("%s: the log admitted the peer", name)
		}
	}
}

// An admin changes the roles of a live workload in one call: the log gets a revoke of the
// admission and an admit with the new roles, the same name and expiry; a replace of a peer
// that is not an admitted workload is refused (the admin-only check is the gateway's, as for admit).
func TestAdmitWorkloadReplace(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	boot, relay, mem := identityv1.TransportRole_TRANSPORT_ROLE_BOOTSTRAP, identityv1.TransportRole_TRANSPORT_ROLE_RELAY, identityv1.TransportRole_TRANSPORT_ROLE_MEMBER

	pid := newPeer(t)
	if _, err := f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), Name: "edge", TransportRole: relay}); err != nil {
		t.Fatal(err)
	}
	// An admit of the live peer is refused, as before; replace is the way.
	_, err := f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), Name: "edge", TransportRoles: []identityv1.TransportRole{boot, relay, mem}})
	code(t, err, codes.FailedPrecondition)
	before := f.log.Len()

	resp, err := f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), TransportRoles: []identityv1.TransportRole{boot, relay, mem}, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.log.Len() - before; n != 2 {
		t.Fatalf("replace wrote %d entries, want a revoke and an admit", n)
	}
	e := f.lastEntry(t)
	if e.Kind != p2p.KindAdmit || e.Arg != 0b111 || string(e.F[1]) != "edge" || e.Expires != 0 {
		t.Fatalf("the admit entry is kind %v, roles %b, name %q, expires %d", e.Kind, e.Arg, e.F[1], e.Expires)
	}
	w := resp.GetWorkload()
	if w.GetState() != identityv1.State_STATE_ACTIVE || w.GetName() != "edge" || len(w.GetTransportRoles()) != 3 {
		t.Fatalf("workload %v", w)
	}
	if got := transportOf(t, f, pid); !slices.Equal(got, []string{p2p.RoleMember, p2p.RoleBootstrap, p2p.RoleRelay}) {
		t.Fatalf("the log holds %v", got)
	}
	list, err := f.client.ListWorkloads(as, &identityv1.ListWorkloadsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var live int
	for _, x := range list.GetWorkloads() {
		if x.GetPeerId() == pid.String() && x.GetState() == identityv1.State_STATE_ACTIVE {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("%d active rows for the peer", live)
	}

	// A granted workload keeps its grants across a replace: the same roles, resource and expiry.
	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: pid.String(), Role: identityv1.Role_ROLE_MEMBER}); err != nil {
		t.Fatal(err)
	}
	if r, err := f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), TransportRoles: []identityv1.TransportRole{relay, mem}, Replace: true}); err != nil ||
		len(r.GetWorkload().GetGrants()) != 1 || r.GetWorkload().GetGrants()[0].GetRole() != identityv1.Role_ROLE_MEMBER {
		t.Fatalf("grants after replace: %v, %v", r, err)
	}
	if g, _ := f.log.Snapshot().Lookup(pid); g.Roles == 0 {
		t.Fatal("the log gives the workload no role after the replace")
	}

	// A new name goes along; a peer never admitted, a revoked one and a person's device are refused.
	if r, err := f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), Name: "edge-2", TransportRole: relay, Replace: true}); err != nil || r.GetWorkload().GetName() != "edge-2" {
		t.Fatalf("rename: %v, %v", r, err)
	}
	_, err = f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: newPeer(t).String(), Name: "x", Replace: true})
	code(t, err, codes.FailedPrecondition)
	if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_WorkloadId{WorkloadId: pid.String()}}); err != nil {
		t.Fatal(err)
	}
	_, err = f.client.AdmitWorkload(as, &identityv1.AdmitWorkloadRequest{PeerId: pid.String(), Replace: true})
	code(t, err, codes.FailedPrecondition)
}
