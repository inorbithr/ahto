package identity

import (
	"context"
	"crypto/sha256"
	"slices"
	"strings"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"

	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The phone.link grant (atlas/rfc/0047, atlas/rfc/0052, issue 1580): the calls of
// PhoneLinkService (PublishAgents, PublishStatus, PublishShares and PushTerminalFrame are publisher calls like PublishItems), met by its bit or by network.admin. read alone does not meet them, and
// nothing in P2PService or any other service is reachable by the bit.
func TestPhoneLinkGrant(t *testing.T) {
	f := newFixture(t)
	sign := func(id string, roles p2p.RoleSet) *protocol.Caller {
		return caller(t, f.session(t, f.person(t, id, roles, "")))
	}
	reader, phone, only, admin := sign("p1", RoleMember), sign("p2", RoleMember|RolePhoneLink), sign("p3", RolePhoneLink), sign("p4", RoleAdmin)
	pl := p2pv1.File_ahto_p2p_v1_phonelink_proto.Services().ByName("PhoneLinkService").Methods()
	// Every call is a publisher or phone call and carries the one phone.link grant (the loop
	// below asserts it per method); a new call must be added here on purpose, so it is
	// never granted by accident.
	want := []string{"ListPhones", "PublishAgents", "PublishDetail", "PublishItems", "PublishOffers", "PublishShares", "PublishStatus", "PushTerminalFrame", "ResolveAnswer", "ResolvePhoneRequest", "WatchLink"}
	var have []string
	for i := 0; i < pl.Len(); i++ {
		have = append(have, string(pl.Get(i).Name()))
	}
	slices.Sort(have)
	if !slices.Equal(have, want) {
		t.Fatalf("PhoneLinkService has %v, the grant was written for %v", have, want)
	}
	for i := 0; i < pl.Len(); i++ {
		m := pl.Get(i)
		rpc := rpcOf(t, "p2p", m)
		if protocol.Needs(rpc) != optionsv1.Need_NEED_PHONE_LINK {
			t.Errorf("%s declares %v, want phone.link", m.Name(), protocol.Needs(rpc))
		}
		for _, c := range []struct {
			name string
			c    *protocol.Caller
			ok   bool
		}{{"read only", reader, false}, {"read and phone.link", phone, true}, {"phone.link only", only, true}, {"admin", admin, true}} {
			_, err := f.svc.Authorize(c.c, rpc, nil)
			if (err == nil) != c.ok || (err != nil && status.Code(err) != codes.PermissionDenied) {
				t.Errorf("%s as %s: %v, want allowed %v", m.Name(), c.name, err, c.ok)
			}
			if hide := f.svc.Hide(c.c, rpc); hide == c.ok {
				t.Errorf("Hide(%s, %s) = %v, want %v", c.name, m.Name(), hide, !c.ok)
			}
		}
	}
	if _, err := f.svc.Authorize(reader, rpcOf(t, "p2p", pl.ByName("PublishItems")), nil); status.Convert(err).Message() != "needs phone.link; you hold read" {
		t.Errorf("refusal: %v", err)
	}
	// The bit opens nothing else: every P2PService call (the admin calls such as CreateInvite
	// and AdmitMember, and the network.read listing) and a task write are refused.
	p2m := p2pv1.File_ahto_p2p_v1_p2p_proto.Services().ByName("P2PService").Methods()
	for i := 0; i < p2m.Len(); i++ {
		m := p2m.Get(i)
		for name, c := range map[string]*protocol.Caller{"read and phone.link": phone, "phone.link only": only} {
			if _, err := f.svc.Authorize(c, rpcOf(t, "p2p", m), nil); status.Code(err) != codes.PermissionDenied {
				t.Errorf("%s as %s: %v, want PermissionDenied", m.Name(), name, err)
			}
		}
	}
	for _, name := range []string{"CreateInvite", "AdmitMember"} {
		if p2m.ByName(protoreflect.Name(name)) == nil {
			t.Errorf("P2PService has no %s: the test lost its target", name)
		}
	}
	if _, err := f.svc.Authorize(phone, taskRpc(t, "AddTask"), &taskv1.AddTaskRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("AddTask with phone.link: %v, want PermissionDenied", err)
	}
	// A credential may hold it (only network.admin is refused to an agent), and the preset has it.
	for _, in := range []string{"phone", "read,phone.link", "phone.link"} {
		g, err := ParseAgentGrants(in)
		if err != nil || !slices.Contains(g.Grants, "phone.link") {
			t.Errorf("ParseAgentGrants(%q) = %+v, %v", in, g, err)
		}
	}
	// One credential holds read, network.read and phone.link together (a list): it passes a
	// listing call and a phone link call, and still no P2P write.
	g, err := ParseAgentGrants("read,network.read,phone.link")
	if err != nil || !slices.Equal(g.Grants, []string{"read", "network.read", "phone.link"}) {
		t.Fatalf("combined list: %+v %v", g, err)
	}
	both := sign("p5", RoleMember|RoleNetworkRead|RolePhoneLink)
	for name, rpc := range map[string]*transcode.Rpc{"ListPeers": rpcOf(t, "p2p", p2m.ByName("ListPeers")), "PublishItems": rpcOf(t, "p2p", pl.ByName("PublishItems"))} {
		if _, err := f.svc.Authorize(both, rpc, nil); err != nil {
			t.Errorf("%s with read, network.read and phone.link: %v", name, err)
		}
	}
	for _, name := range []string{"CreateInvite", "AdmitMember"} {
		if _, err := f.svc.Authorize(both, rpcOf(t, "p2p", p2m.ByName(protoreflect.Name(name))), nil); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s with the combined list: %v", name, err)
		}
	}
	if _, err := ParseAgentGrants("phone.link,network.admin"); err == nil {
		t.Error("network.admin in a list must still be refused")
	}
}

// phoneStub serves the PhoneLinkService calls without a phone hub: WatchLink stays open
// until its caller ends it, so a test sees only what the gateway does to the stream.
type phoneStub struct {
	p2pv1.UnimplementedPhoneLinkServiceServer
}

func (phoneStub) WatchLink(_ *p2pv1.WatchLinkRequest, s grpc.ServerStreamingServer[p2pv1.WatchLinkResponse]) error {
	<-s.Context().Done()
	return s.Context().Err()
}

// An open WatchLink ends when phone.link is taken back. Every stream is rechecked by the
// gateway (protocol.Options.Recheck is identity's Reauthorize, wired in cli/settings.go) on
// each message and at least every RecheckEvery while idle (30 s by default, 20 ms here), so
// the stream needs no check of its own (atlas/studies/0085).
func TestWatchLinkEndsWhenPhoneLinkIsTakenBack(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	e, err := f.log.Add(f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RolePhoneLink), F: [][]byte{[]byte("p1"), nil}})
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(e)
	c := caller(t, f.session(t, dev))
	watch := rpcOf(t, "phonelink", p2pv1.File_ahto_p2p_v1_phonelink_proto.Services().ByName("PhoneLinkService").Methods().ByName("WatchLink"))
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{
		Version: "test", Environment: "development", Logger: f.logger,
		Local:     []protocol.Local{f.svc.Local(), {Name: "phonelink", Desc: &p2pv1.PhoneLinkService_ServiceDesc, Impl: phoneStub{}}},
		Authorize: f.svc.Authorize, Recheck: f.svc.Reauthorize, RecheckEvery: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := g.Invoke(protocol.WithCaller(ctx, c), "test", watch, &p2pv1.WatchLinkRequest{Network: "n"})
	if err != nil {
		t.Fatalf("open with phone.link: %v", err)
	}
	defer s.Close()
	got := make(chan error, 1)
	go func() { _, err := s.Recv(); got <- err }()
	select {
	case err := <-got:
		t.Fatalf("the stream ended before the revoke: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindUngrant, F: [][]byte{[]byte("p1"), h[:]}})
	select {
	case err := <-got:
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("the stream ended with %v, want PermissionDenied", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the open WatchLink was not ended by the recheck")
	}
}

// phone.link is network-wide: a resource glob names no repository, so a scoped grant would
// allow nothing and is refused, as runs.dispatch is (a list with it too). Without a glob it grants.
func TestGrantRolePhoneLinkIsNetworkWide(t *testing.T) {
	f := newFixture(t)
	f.writes()
	f.person(t, "p2", RoleMember, "")
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	for _, grants := range [][]string{{"phone.link"}, {"read", "phone.link"}} {
		_, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Grants: grants, Resource: "github.com/acme/*"})
		if status.Code(err) != codes.InvalidArgument || !strings.Contains(status.Convert(err).Message(), "phone.link is network-wide") {
			t.Errorf("scoped %v: %v, want InvalidArgument network-wide", grants, err)
		}
	}
	if _, err := f.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Grants: []string{"phone.link"}}); err != nil {
		t.Errorf("network-wide phone.link: %v", err)
	}
}

// A call of phone.link that changes state is journaled as a write; the listing is a read and
// is not (atlas/rfc/0047, D7).
func TestPhoneLinkJournalsWritesNotReads(t *testing.T) {
	f := newFixture(t)
	c := caller(t, f.session(t, f.person(t, "p1", RoleMember|RolePhoneLink, "")))
	pl := p2pv1.File_ahto_p2p_v1_phonelink_proto.Services().ByName("PhoneLinkService").Methods()
	for _, name := range []string{"PublishItems", "ListPhones"} {
		if _, err := f.svc.Authorize(c, rpcOf(t, "p2p", pl.ByName(protoreflect.Name(name))), nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var writes, reads int
	for _, e := range journaled(t, f) {
		switch {
		case e.GetAction() == "call.write" && e.GetTarget() == "ahto.p2p.v1.PhoneLinkService.PublishItems":
			writes++
		case e.GetAction() == "call.write" && e.GetTarget() == "ahto.p2p.v1.PhoneLinkService.ListPhones":
			reads++
		}
	}
	if writes != 1 || reads != 0 {
		t.Errorf("%d call.write of PublishItems (want 1) and %d of ListPhones (want 0)", writes, reads)
	}
}
