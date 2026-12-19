package identity

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The audit events are the log's entries: who, what, when and the reason given, newest
// first through the one paging rule, oldest first in an export; never a name or a token.
func TestAuditEvents(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	f.person(t, "p2", RoleMember, "")
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte("p9"), []byte("Ana Kovač")}})
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	akey, _ := p2p.KeyV2(admin)

	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Role: identityv1.Role_ROLE_ADMIN}); err != nil {
		t.Fatal(err)
	}
	inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
	if err != nil {
		t.Fatal(err)
	}
	id := inv.GetInvite().GetId()
	if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_InviteId{InviteId: id}, Reason: "sent to the wrong team"}); err != nil {
		t.Fatal(err)
	}

	all, err := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{PageSize: 200})
	if err != nil {
		t.Fatal(err)
	}
	evs := all.GetEvents()
	head := f.lastEntry(t)
	// Every entry, and this node's one event: the admin's sign-in.
	var node []*identityv1.AuditEvent
	for _, ev := range evs {
		if ev.GetScope() == identityv1.AuditEvent_SCOPE_NODE {
			node = append(node, ev)
		}
	}
	if n := len(f.log.Since(0)) + 1; len(evs) != n || all.GetTotalSize() != int64(n) || all.GetNextPageToken() != "" {
		t.Fatalf("%d events of %d entries and one sign-in, total %d", len(evs), n-1, all.GetTotalSize())
	}
	if len(node) != 1 || node[0].GetAction() != "session.sign_in" || node[0].GetActorPersonId() != "p1" || node[0].GetOutcome() != identityv1.AuditEvent_OUTCOME_OK {
		t.Fatalf("node events %v", node)
	}
	last := evs[0]
	if last.GetSeq() != head.Index || last.GetAction() != "invite.revoke" || last.GetTarget() != id || last.GetReason() != "sent to the wrong team" ||
		last.GetActorPersonId() != "p1" || last.GetActorCredentialId() != hex.EncodeToString(akey) ||
		last.GetOutcome() != identityv1.AuditEvent_OUTCOME_OK || last.GetScope() != identityv1.AuditEvent_SCOPE_NETWORK || len(last.GetEntryHash()) != 32 {
		t.Fatalf("newest event %v", last)
	}
	token, _ := base64.RawURLEncoding.DecodeString(inv.GetToken())
	for _, ev := range evs {
		txt := prototext.Format(ev)
		for _, secret := range []string{inv.GetToken(), hex.EncodeToString(token), "Ana Kovač"} {
			if strings.Contains(txt, secret) {
				t.Fatalf("event %v carries %q", ev, secret)
			}
		}
	}

	for _, c := range []struct {
		name string
		req  *identityv1.ListAuditEventsRequest
		want int
	}{
		{"action", &identityv1.ListAuditEventsRequest{Action: "invite.create"}, 1},
		// p1 made the grant, the invite, the minimum reader 7 a tester invite's 90 days of access fences the log to, and the revoke.
		{"person", &identityv1.ListAuditEventsRequest{PersonId: "p1"}, 5},
		{"future", &identityv1.ListAuditEventsRequest{Since: timestamppb.New(f.clock.Add(time.Hour))}, 0},
		{"past", &identityv1.ListAuditEventsRequest{Until: timestamppb.New(time.Unix(1, 0))}, 0},
	} {
		got, err := f.client.ListAuditEvents(as, c.req)
		if err != nil || len(got.GetEvents()) != c.want {
			t.Errorf("%s: %d events, want %d: %v", c.name, len(got.GetEvents()), c.want, err)
		}
	}

	page, err := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{PageSize: 2})
	if err != nil || len(page.GetEvents()) != 2 || page.GetNextPageToken() == "" {
		t.Fatalf("first page %v %v", page, err)
	}
	next, err := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{PageSize: 2, PageToken: page.GetNextPageToken()})
	if err != nil || next.GetEvents()[0].GetSeq() != evs[2].GetSeq() {
		t.Fatalf("second page %v %v", next, err)
	}

	stream, err := f.client.ExportAuditEvents(as, &identityv1.ExportAuditEventsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var seqs []uint64
	for {
		r, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, r.GetEvent().GetSeq())
	}
	if len(seqs) != len(evs) || seqs[0] != evs[len(evs)-1].GetSeq() || seqs[len(seqs)-1] != head.Index {
		t.Fatalf("exported %v", seqs)
	}
}
