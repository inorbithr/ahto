package identity

import (
	"strings"
	"testing"

	settingsv1 "github.com/inorbithr/ahto/sdk/go/ahto/settings/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// RestartGateway needs network.admin, the same as UpdateSettings (atlas/rfc/0011): a member
// is refused with a 403 that names the grant, no session with a 401, an admin may call it.
func TestRestartGatewayIsAdminOnly(t *testing.T) {
	f := newFixture(t)
	md := settingsv1.File_ahto_settings_v1_settings_proto.Services().ByName("SettingsService").Methods()
	rpc := rpcOf(t, "settings", md.ByName("RestartGateway"))
	member := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	tasks := caller(t, f.session(t, f.person(t, "p2", RoleMember|RoleTasksWrite, "")))
	admin := caller(t, f.session(t, f.person(t, "p3", RoleAdmin, "")))
	for _, c := range []struct {
		name string
		who  *protocol.Caller
		code codes.Code
	}{{"member", member, codes.PermissionDenied}, {"tasks writer", tasks, codes.PermissionDenied}, {"admin", admin, codes.OK}} {
		_, err := f.svc.Authorize(c.who, rpc, nil)
		if status.Code(err) != c.code || (c.code != codes.OK && !strings.Contains(err.Error(), "needs network.admin")) {
			t.Errorf("%s: %v, want %v", c.name, err, c.code)
		}
	}
	if _, err := f.svc.Authorize(&protocol.Caller{Loopback: true}, rpc, nil); status.Code(err) != codes.Unauthenticated {
		t.Errorf("no session: %v, want Unauthenticated", err)
	}
}
