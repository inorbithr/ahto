package identity

import (
	"crypto/sha256"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
)

// lastEntry is the newest entry of the fixture's log.
func (f *fixture) lastEntry(t *testing.T) p2p.EntryV2 {
	t.Helper()
	all := f.log.Since(0)
	e, err := p2p.ParseV2(all[len(all)-1])
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// An admin grants and revokes roles through the log; the entries name the admin's
// credential; the last admin keeps admin.
func TestGrantRevokeRole(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	member := f.person(t, "p2", RoleMember, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	akey, _ := p2p.KeyV2(admin)
	mkey, _ := p2p.KeyV2(member)

	g, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Role: identityv1.Role_ROLE_ADMIN})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := f.log.Snapshot().Credential(mkey); got.Roles&RoleAdmin == 0 {
		t.Fatalf("p2 holds %v after the grant", got.Roles)
	}
	if e := f.lastEntry(t); e.Kind != p2p.KindGrant || string(e.Actor()) != string(akey) {
		t.Fatalf("the grant entry is %v, actor %x", e.Kind, e.Actor())
	}
	if gr := g.GetGrant(); len(gr.GetId()) != 64 || gr.GetPrincipalId() != "p2" || gr.GetRole() != identityv1.Role_ROLE_ADMIN {
		t.Fatalf("grant %v", gr)
	}

	_, err = f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{GrantId: g.GetGrant().GetId()})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := f.log.Snapshot().Credential(mkey); got.Roles&RoleAdmin != 0 {
		t.Fatalf("p2 still holds admin: %v", got.Roles)
	}
	if e := f.lastEntry(t); e.Kind != p2p.KindUngrant || string(e.Actor()) != string(akey) {
		t.Fatalf("the ungrant entry is %v, actor %x", e.Kind, e.Actor())
	}

	// p1's own admin grant is the last one: refused, and p1 keeps admin.
	var own []byte
	for _, raw := range f.log.Since(0) {
		if e, _ := p2p.ParseV2(raw); e.Kind == p2p.KindGrant && string(e.F[0]) == "p1" {
			h := sha256.Sum256(raw)
			own = h[:]
		}
	}
	_, err = f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{GrantId: hexKey(own)})
	code(t, err, codes.FailedPrecondition)
	if got, _ := f.log.Snapshot().Credential(akey); got.Roles&RoleAdmin == 0 {
		t.Fatal("the last admin lost admin")
	}

	_, err = f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{GrantId: hexKey(make([]byte, 32))})
	code(t, err, codes.NotFound)
	_, err = f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{GrantId: "zz"})
	code(t, err, codes.InvalidArgument)
	_, err = f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2"})
	code(t, err, codes.InvalidArgument)
	_, err = f.client.GrantRole(as, &identityv1.GrantRoleRequest{Role: identityv1.Role_ROLE_MEMBER})
	code(t, err, codes.InvalidArgument)
}

// Two admins taking admin from each other at once: both drafts are built against one
// snapshot, where each sees the other admin left. The log takes the first and refuses the
// second when it applies, so the network keeps one admin.
func TestLastAdminAtApply(t *testing.T) {
	grantOf := func(f *fixture, id string) string {
		var h [32]byte
		for _, raw := range f.log.Since(0) {
			if e, _ := p2p.ParseV2(raw); e.Kind == p2p.KindGrant && string(e.F[0]) == id {
				h = sha256.Sum256(raw)
			}
		}
		return hexKey(h[:])
	}
	for name, draft := range map[string]func(f *fixture, id string) (p2p.Draft, error){
		"revoke person": func(f *fixture, id string) (p2p.Draft, error) {
			return f.svc.revoke(&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: id}})
		},
		"revoke role": func(f *fixture, id string) (p2p.Draft, error) {
			st, err := f.svc.ungrant(grantOf(f, id))
			return st.draft, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.writes()
			k1, _ := p2p.KeyV2(f.person(t, "p1", RoleAdmin, ""))
			k2, _ := p2p.KeyV2(f.person(t, "p2", RoleAdmin, ""))
			d1, err1 := draft(f, "p1")
			d2, err2 := draft(f, "p2")
			if err1 != nil || err2 != nil {
				t.Fatal(err1, err2)
			}
			if _, err := f.svc.write(d1, k1, ""); err != nil {
				t.Fatal(err)
			}
			_, err := f.svc.write(d2, k2, "")
			code(t, err, codes.FailedPrecondition)
			if g, _ := f.log.Snapshot().Credential(k2); g.Roles&RoleAdmin == 0 || !g.Live {
				t.Fatalf("the second revoke took the last admin: %+v", g)
			}
		})
	}
}

// RevokeRole takes back the one grant it names: roles another grant gives, granted before
// or after it, stay; a grant taken back already is refused.
func TestRevokeRoleTakesOneGrant(t *testing.T) {
	f := newFixture(t)
	f.writes()
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	mkey, _ := p2p.KeyV2(f.person(t, "p2", RoleMember, ""))
	grant := func(r identityv1.Role) string {
		t.Helper()
		g, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Role: r})
		if err != nil {
			t.Fatal(err)
		}
		return g.GetGrant().GetId()
	}
	revoke := func(id string, want p2p.RoleSet) {
		t.Helper()
		if _, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{GrantId: id}); err != nil {
			t.Fatal(err)
		}
		if g, _ := f.log.Snapshot().Credential(mkey); g.Roles != want {
			t.Fatalf("after revoking %s… p2 holds %v, want %v", id[:8], g.Roles, want)
		}
	}

	member, admin := grant(identityv1.Role_ROLE_MEMBER), grant(identityv1.Role_ROLE_ADMIN)
	revoke(member, RoleAdmin|RoleMember) // the first member grant still gives member
	again := grant(identityv1.Role_ROLE_ADMIN)
	revoke(admin, RoleAdmin|RoleMember) // the later admin grant still gives admin
	revoke(again, RoleMember)
	_, err := f.client.RevokeRole(as, &identityv1.RevokeRoleRequest{GrantId: again})
	code(t, err, codes.FailedPrecondition)
}
