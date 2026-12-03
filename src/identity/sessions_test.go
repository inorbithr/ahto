package identity

import (
	"strings"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

// A person reads, lists, revokes and signs out of their sessions; an ended session is
// gone for every later call.
func TestSessionRPCs(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	var ids []string
	for range 3 {
		_, secret, err := f.signIn(ctx(origin, ""), dev, origin)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sessionID(t, secret))
		f.clock = f.clock.Add(time.Second)
	}
	me := ctx(origin, ids[2])

	got, err := f.client.GetSession(me, &identityv1.GetSessionRequest{})
	if err != nil || got.GetSession().GetId() != ids[2] || !got.GetSession().GetCurrent() || got.GetPerson().GetId() != "p1" {
		t.Fatalf("GetSession: %v %v", got, err)
	}

	page, err := f.client.ListSessions(me, &identityv1.ListSessionsRequest{PageSize: 2})
	if err != nil || page.GetTotalSize() != 3 || len(page.GetSessions()) != 2 || page.GetNextPageToken() == "" {
		t.Fatalf("first page: %v %v", page, err)
	}
	if page.GetSessions()[0].GetId() != ids[2] || !page.GetSessions()[0].GetCurrent() || page.GetSessions()[1].GetCurrent() {
		t.Fatal("not newest first, or current is wrong")
	}
	rest, err := f.client.ListSessions(me, &identityv1.ListSessionsRequest{PageSize: 2, PageToken: page.GetNextPageToken()})
	if err != nil || len(rest.GetSessions()) != 1 || rest.GetSessions()[0].GetId() != ids[0] || rest.GetNextPageToken() != "" {
		t.Fatalf("second page: %v %v", rest, err)
	}
	// An oversized page is the largest one (AIP-158); a negative size is refused.
	if all, err := f.client.ListSessions(me, &identityv1.ListSessionsRequest{PageSize: 201}); err != nil || len(all.GetSessions()) != 3 {
		t.Fatalf("oversized page: %v %v", all, err)
	}
	_, err = f.client.ListSessions(me, &identityv1.ListSessionsRequest{PageSize: -1})
	code(t, err, codes.InvalidArgument)
	// The token is the one paging rule's (ADR 0004), not a bare offset.
	_, err = f.client.ListSessions(me, &identityv1.ListSessionsRequest{PageSize: 2, PageToken: "2"})
	code(t, err, codes.InvalidArgument)

	if _, err := f.client.RevokeSession(me, &identityv1.RevokeSessionRequest{Id: ids[0]}); err != nil {
		t.Fatal(err)
	}
	_, err = f.client.RevokeSession(me, &identityv1.RevokeSessionRequest{Id: ids[0]})
	code(t, err, codes.NotFound)
	_, err = f.client.GetSession(ctx(origin, ids[0]), &identityv1.GetSessionRequest{})
	code(t, err, codes.Unauthenticated)

	var hdr metadata.MD
	if _, err := f.client.SignOut(me, &identityv1.SignOutRequest{}, grpc.Header(&hdr)); err != nil {
		t.Fatal(err)
	}
	if v := hdr.Get(protocol.MDSetSession); len(v) != 1 || v[0] != "" {
		t.Fatalf("sign-out did not clear the secret: %v", hdr)
	}
	_, err = f.client.GetSession(me, &identityv1.GetSessionRequest{})
	code(t, err, codes.Unauthenticated)
	left, err := f.client.ListSessions(ctx(origin, ids[1]), &identityv1.ListSessionsRequest{})
	if err != nil || len(left.GetSessions()) != 1 || !strings.EqualFold(left.GetSessions()[0].GetId(), ids[1]) {
		t.Fatalf("left: %v %v", left, err)
	}
}
