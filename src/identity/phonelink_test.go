package identity

import (
	"slices"
	"testing"

	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The phone.link grant (atlas/rfc/0047, atlas/rfc/0052, issue 1580): the five calls of
// PhoneLinkService, met by its bit or by network.admin. read alone does not meet them, and
// nothing in P2PService or any other service is reachable by the bit.
func TestPhoneLinkGrant(t *testing.T) {
	f := newFixture(t)
	sign := func(id string, roles p2p.RoleSet) *protocol.Caller {
		return caller(t, f.session(t, f.person(t, id, roles, "")))
	}
	reader, phone, only, admin := sign("p1", RoleMember), sign("p2", RoleMember|RolePhoneLink), sign("p3", RolePhoneLink), sign("p4", RoleAdmin)
	pl := p2pv1.File_ahto_p2p_v1_phonelink_proto.Services().ByName("PhoneLinkService").Methods()
	if pl.Len() != 5 {
		t.Fatalf("PhoneLinkService has %d methods, the grant was written for 5", pl.Len())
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
