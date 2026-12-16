package identity

import (
	"testing"

	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The network.read grant (atlas/rfc/0047): the four listing calls of P2PService, met by its
// bit or by network.admin. read alone does not meet them (they show peer and listen
// addresses), and no p2p call that changes anything is reachable by it.
func TestNetworkReadGrant(t *testing.T) {
	f := newFixture(t)
	ms := p2pv1.File_ahto_p2p_v1_p2p_proto.Services().ByName("P2PService").Methods()
	sign := func(id string, roles p2p.RoleSet) *protocol.Caller {
		return caller(t, f.session(t, f.person(t, id, roles, "")))
	}
	reader, netread, admin := sign("p1", RoleMember), sign("p2", RoleMember|RoleNetworkRead), sign("p3", RoleAdmin)
	reads := map[protoreflect.Name]bool{"ListNetworks": true, "GetSelf": true, "ListPeers": true, "ListMembers": true}
	for i := 0; i < ms.Len(); i++ {
		m := ms.Get(i)
		rpc := rpcOf(t, "p2p", m)
		if got, want := protocol.Needs(rpc) == optionsv1.Need_NEED_NETWORK_READ, reads[m.Name()]; got != want {
			t.Errorf("%s declares network.read: %v, want %v", m.Name(), got, want)
		}
		for _, c := range []struct {
			name string
			c    *protocol.Caller
			ok   bool
		}{{"read only", reader, false}, {"network.read", netread, reads[m.Name()]}, {"admin", admin, true}} {
			_, err := f.svc.Authorize(c.c, rpc, nil)
			if (err == nil) != c.ok || (err != nil && status.Code(err) != codes.PermissionDenied) {
				t.Errorf("%s as %s: %v, want allowed %v", m.Name(), c.name, err, c.ok)
			}
			if hide := f.svc.Hide(c.c, rpc); hide == c.ok {
				t.Errorf("Hide(%s, %s) = %v, want %v", c.name, m.Name(), hide, !c.ok)
			}
		}
	}
	if _, err := f.svc.Authorize(reader, rpcOf(t, "p2p", ms.ByName("ListPeers")), nil); status.Convert(err).Message() != "needs network.read; you hold read" {
		t.Errorf("refusal: %v", err)
	}
	// A need no grant serves yet stays admin only.
	if !adminNeed(optionsv1.Need_NEED_UNSPECIFIED) || !adminNeed(optionsv1.Need(99)) || adminNeed(optionsv1.Need_NEED_NETWORK_READ) {
		t.Error("an unknown need must be admin only, network.read must not")
	}
}
