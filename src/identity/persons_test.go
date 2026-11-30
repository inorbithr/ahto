package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
)

// A sign-in and a session answer with the person as the log has them: owner, grants and
// state. An admin lists and reads everyone, a member only themselves, and a revoked person
// is listed only on request.
func TestPersons(t *testing.T) {
	f := newFixture(t)
	boss := f.person(t, "boss", RoleAdmin, "")
	mia := f.person(t, "mia", RoleMember, "acme/*")
	_ = f.person(t, "gone", RoleMember, "")

	// Revoke "gone" by the hash of the entry that admitted them.
	var adm [32]byte
	for _, raw := range f.log.Since(0) {
		if e, err := p2p.ParseV2(raw); err == nil && e.Kind == p2p.KindPerson && string(e.F[0]) == "gone" {
			adm = sha256.Sum256(raw)
		}
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindRevokePerson, F: [][]byte{[]byte("gone"), adm[:]}})

	in, secret, err := f.signIn(ctx(origin, ""), boss, origin)
	if err != nil {
		t.Fatal(err)
	}
	p := in.GetPerson()
	if p.GetId() != "boss" || !p.GetOwner() || p.GetState() != identityv1.State_STATE_ACTIVE || p.GetCreatedAt() == nil ||
		len(p.GetGrants()) != 1 || p.GetGrants()[0].GetRole() != identityv1.Role_ROLE_ADMIN || p.GetGrants()[0].GetPrincipalId() != "boss" {
		t.Fatalf("VerifySignIn person: %v", p)
	}
	if _, err := hex.DecodeString(p.GetGrants()[0].GetId()); err != nil || len(p.GetGrants()[0].GetId()) != 64 {
		t.Fatalf("grant id is not an entry hash: %q", p.GetGrants()[0].GetId())
	}
	admin := ctx(origin, sessionID(t, secret))
	got, err := f.client.GetSession(admin, &identityv1.GetSessionRequest{})
	if err != nil || !got.GetPerson().GetOwner() || len(got.GetPerson().GetGrants()) != 1 {
		t.Fatalf("GetSession person: %v %v", got, err)
	}

	all, err := f.client.ListPersons(admin, &identityv1.ListPersonsRequest{})
	if err != nil || all.GetTotalSize() != 2 || all.GetPersons()[0].GetId() != "boss" || all.GetPersons()[1].GetId() != "mia" {
		t.Fatalf("ListPersons: %v %v", all, err)
	}
	if m := all.GetPersons()[1]; m.GetOwner() || m.GetGrants()[0].GetRole() != identityv1.Role_ROLE_MEMBER || m.GetGrants()[0].GetResource() != "acme/*" {
		t.Fatalf("member as listed: %v", m)
	}
	page, err := f.client.ListPersons(admin, &identityv1.ListPersonsRequest{IncludeRevoked: true, PageSize: 2})
	if err != nil || page.GetTotalSize() != 3 || len(page.GetPersons()) != 2 || page.GetNextPageToken() == "" {
		t.Fatalf("first page with revoked: %v %v", page, err)
	}
	rest, err := f.client.ListPersons(admin, &identityv1.ListPersonsRequest{IncludeRevoked: true, PageSize: 2, PageToken: page.GetNextPageToken()})
	if err != nil || len(rest.GetPersons()) != 1 || rest.GetPersons()[0].GetState() != identityv1.State_STATE_REVOKED {
		t.Fatalf("revoked person: %v %v", rest, err)
	}
	one, err := f.client.GetPerson(admin, &identityv1.GetPersonRequest{Id: "mia"})
	if err != nil || one.GetPerson().GetId() != "mia" {
		t.Fatalf("admin GetPerson: %v %v", one, err)
	}
	_, err = f.client.GetPerson(admin, &identityv1.GetPersonRequest{Id: "nobody"})
	code(t, err, codes.NotFound)
	_, err = f.client.GetPerson(admin, &identityv1.GetPersonRequest{})
	code(t, err, codes.InvalidArgument)

	_, secret, err = f.signIn(ctx(origin, ""), mia, origin)
	if err != nil {
		t.Fatal(err)
	}
	member := ctx(origin, sessionID(t, secret))
	mine, err := f.client.ListPersons(member, &identityv1.ListPersonsRequest{IncludeRevoked: true})
	if err != nil || mine.GetTotalSize() != 1 || mine.GetPersons()[0].GetId() != "mia" {
		t.Fatalf("member ListPersons: %v %v", mine, err)
	}
	if self, err := f.client.GetPerson(member, &identityv1.GetPersonRequest{Id: "mia"}); err != nil || self.GetPerson().GetOwner() {
		t.Fatalf("member reads self: %v %v", self, err)
	}
	_, err = f.client.GetPerson(member, &identityv1.GetPersonRequest{Id: "boss"})
	code(t, err, codes.NotFound)
	_, err = f.client.ListPersons(ctx(origin, ""), &identityv1.ListPersonsRequest{})
	code(t, err, codes.Unauthenticated)
}
