package identity

import (
	"testing"

	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// legacyAllows is what the four name lists of authorize.go decided before every rpc
// declared its need (atlas/rfc/0047, chunk 2), for a static request: kept only to show the
// option decides every rpc the same way, then deleted with the lists.
func legacyAllows(rpc string, own, readOnly bool, name protoreflect.Name, full protoreflect.FullName, role string) bool {
	adminRead := name == "ListInvites" || name == "ListWorkloads" || name == "ListAuditEvents" || name == "ExportAuditEvents" || name == "ListGuardians" || name == "RekeyCA" || name == "CheckpointLog"
	adminOnly := false
	switch full.Parent() {
	case "ahto.agent.v1.AgentService", "ahto.decide.v1.DecideService", "ahto.p2p.v1.P2PService":
		adminOnly = true
	}
	switch full {
	case "ahto.debug.v1.DebugService.GetNodeStats", "ahto.debug.v1.DebugService.ListAgentTraffic", "ahto.debug.v1.DebugService.WatchAgentTraffic", "ahto.debug.v1.DebugService.ListAgentSessions", "ahto.debug.v1.DebugService.GetAgentSession", "ahto.debug.v1.DebugService.GetAgentTurn", "ahto.debug.v1.DebugService.GetAgentEfficiency":
		adminOnly = true
	}
	if own && (name == "GetSession" || name == "SignOut" || name == "SignQuorumRequest") {
		return role != ""
	}
	switch role {
	case "admin":
		return true
	case "member":
		if adminOnly || (own && adminRead) {
			return false
		}
		return readOnly || (own && (name == "RevokeSession" || name == "AddCredential"))
	}
	return false
}

// Every rpc the gateway can serve is decided by its declared need as the old lists decided
// it, for a member and an admin session and, in public mode, for a visitor.
func TestOptionMatchesLegacyLists(t *testing.T) {
	f := newFixture(t)
	member := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	admin := caller(t, f.session(t, f.person(t, "p2", RoleAdmin, "")))
	visitor := &protocol.Caller{Loopback: true}
	for _, rpc := range protocol.CatalogRpcs() {
		own := rpc.Method.Parent().FullName() == service
		if own && open(rpc.Method.Name()) {
			continue // no session: the public rpcs
		}
		for _, c := range []struct {
			who string
			c   *protocol.Caller
			ro  bool
		}{{"member", member, false}, {"admin", admin, false}} {
			_, err := f.svc.Authorize(c.c, rpc, nil)
			if want := legacyAllows("", own, protocol.ReadOnly(rpc), rpc.Method.Name(), rpc.Method.FullName(), c.who); (err == nil) != want {
				t.Errorf("%s as %s: allowed %v, the old lists said %v (%v)", rpc.Method.FullName(), c.who, err == nil, want, err)
			}
		}
		f.svc.Public = true
		_, err := f.svc.Authorize(visitor, rpc, nil)
		f.svc.Public = false
		want := !own && protocol.ReadOnly(rpc) && legacyAllows("", own, true, rpc.Method.Name(), rpc.Method.FullName(), "member")
		if (err == nil) != want {
			t.Errorf("%s as a visitor in public mode: allowed %v, the old lists said %v", rpc.Method.FullName(), err == nil, want)
		}
	}
}
