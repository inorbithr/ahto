package identity

import (
	"net/http"
	"strconv"
	"testing"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Every rpc the gateway can serve is decided by its declared need alone (atlas/rfc/0047,
// P4): for a reader, a writer without read, both, an admin and, in public mode, a visitor.
// The expectation is written from the need, not from the code, and the rows below pin the
// ones that matter by name, so a wrong option in a proto fails here and in docs/grants.md.
func TestEveryRpcAuthorize(t *testing.T) {
	f := newFixture(t)
	type who struct {
		name  string
		c     *protocol.Caller
		roles p2p.RoleSet
	}
	people := []who{
		{"read", nil, RoleMember},
		{"tasks only", nil, RoleTasksWrite},
		{"read and tasks", nil, RoleMember | RoleTasksWrite},
		{"source only", nil, RoleSourceWrite},
		{"read and source", nil, RoleMember | RoleSourceWrite},
		{"runs only", nil, RoleRunsDispatch},
		{"read and runs", nil, RoleMember | RoleRunsDispatch},
		{"network read", nil, RoleMember | RoleNetworkRead},
		{"network read only", nil, RoleNetworkRead},
		{"phone link", nil, RoleMember | RolePhoneLink},
		{"phone link only", nil, RolePhoneLink},
		{"admin", nil, RoleAdmin},
	}
	for i := range people {
		people[i].c = caller(t, f.session(t, f.person(t, "p"+strconv.Itoa(i), people[i].roles, "")))
	}
	visitor := &protocol.Caller{Loopback: true}
	for _, rpc := range protocol.CatalogRpcs() {
		full, n, own := rpc.Method.FullName(), protocol.Needs(rpc), rpc.Method.Parent().FullName() == service
		if n == optionsv1.Need_NEED_PUBLIC {
			if _, err := f.svc.Authorize(visitor, rpc, nil); own && err != nil && status.Code(err) != codes.PermissionDenied {
				t.Errorf("%s: a public rpc is refused a visitor: %v", full, err)
			}
			continue
		}
		for _, p := range people {
			// Written from the need, not from the code: admin meets all; a session need is met
			// by any grant; read by read; tasks.write, source.write and runs.dispatch by their bits; admin only
			// for the rest.
			want := p.roles&RoleAdmin != 0
			switch n {
			case optionsv1.Need_NEED_SESSION:
				want = true
				// A person who only reads adds no key (ADR 0090).
				if full == "ahto.identity.v1.IdentityService.AddCredential" && p.roles&RoleMember != 0 && p.roles&^(RoleMember|RoleNetworkRead) == 0 {
					want = false
				}
			case optionsv1.Need_NEED_READ:
				want = p.roles&RoleMember != 0 || want
			case optionsv1.Need_NEED_TASKS_WRITE:
				want = p.roles&RoleTasksWrite != 0 || want
			case optionsv1.Need_NEED_SOURCE_WRITE:
				want = p.roles&RoleSourceWrite != 0 || want
			case optionsv1.Need_NEED_PHONE_LINK:
				want = p.roles&RolePhoneLink != 0 || want
			case optionsv1.Need_NEED_NETWORK_READ:
				want = p.roles&RoleNetworkRead != 0 || want
			case optionsv1.Need_NEED_RUNS_DISPATCH:
				want = p.roles&RoleRunsDispatch != 0 || want
			}
			if _, err := f.svc.Authorize(p.c, rpc, nil); (err == nil) != want {
				t.Errorf("%s needs %s: %s allowed %v (%v), want %v", full, protocol.NeedName(n), p.name, err == nil, err, want)
			} else if err != nil && !own && status.Code(err) != codes.PermissionDenied {
				t.Errorf("%s: %s refused with %v", full, p.name, err)
			}
		}
		f.svc.Public = true
		_, err := f.svc.Authorize(visitor, rpc, nil)
		f.svc.Public = false
		if want := !own && n == optionsv1.Need_NEED_READ && protocol.ReadOnly(rpc); (err == nil) != want {
			t.Errorf("%s as a visitor of a public gateway: allowed %v, want %v", full, err == nil, want)
		}
	}
}

// FunctionService.Call declares runs.dispatch and the request lowers it to read for a
// built-in; a wasm function keeps the stronger need, so a read-only credential is refused
// on it (atlas/rfc/0047, P3).
func TestFunctionCallLowersToRead(t *testing.T) {
	f := newFixture(t)
	f.svc.Builtin = func(name string) bool { return name == "builtin" }
	reader := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	writer := caller(t, f.session(t, f.person(t, "p2", RoleTasksWrite, "")))
	admin := caller(t, f.session(t, f.person(t, "p3", RoleAdmin, "")))
	md := functionv1.File_ahto_function_v1_service_proto.Services().ByName("FunctionService").Methods().ByName("Call")
	call := &transcode.Rpc{Backend: "function", Method: md, Bindings: []transcode.Binding{{Verb: http.MethodPost}}}
	for _, r := range []struct {
		name string
		c    *protocol.Caller
		fn   string
		ok   bool
	}{
		{"reader built-in", reader, "builtin", true},
		{"reader wasm", reader, "wasm", false},
		{"writer built-in", writer, "builtin", false}, // no read
		{"admin wasm", admin, "wasm", true},
	} {
		_, err := f.svc.Authorize(r.c, call, &functionv1.CallRequest{Name: r.fn})
		if (err == nil) != r.ok {
			t.Errorf("%s: %v, want allowed %v", r.name, err, r.ok)
		}
	}
	if f.svc.Hide(reader, call) {
		t.Error("function_call is hidden from a reader, who may call a built-in")
	}
}

// AnnounceJoin sends a join request and GetJoinStatus reads its answer: both carry the need
// JoinNetwork has (network.admin), so a reader, a network reader or a phone link is refused.
func TestAnnounceJoinNeedsAdmin(t *testing.T) {
	f := newFixture(t)
	admin := caller(t, f.session(t, f.person(t, "a", RoleAdmin, "")))
	others := map[string]*protocol.Caller{
		"read":         caller(t, f.session(t, f.person(t, "r", RoleMember, ""))),
		"network read": caller(t, f.session(t, f.person(t, "n", RoleMember|RoleNetworkRead, ""))),
		"phone link":   caller(t, f.session(t, f.person(t, "p", RoleMember|RolePhoneLink, ""))),
	}
	seen := 0
	for _, rpc := range protocol.CatalogRpcs() {
		name := string(rpc.Method.Name())
		if rpc.Method.Parent().FullName() != "ahto.p2p.v1.P2PService" || (name != "AnnounceJoin" && name != "GetJoinStatus") {
			continue
		}
		seen++
		if n := protocol.Needs(rpc); n != optionsv1.Need_NEED_ADMIN {
			t.Errorf("%s needs %s, want admin like JoinNetwork", name, protocol.NeedName(n))
		}
		if _, err := f.svc.Authorize(admin, rpc, nil); err != nil {
			t.Errorf("%s: admin refused: %v", name, err)
		}
		for who, c := range others {
			if _, err := f.svc.Authorize(c, rpc, nil); status.Code(err) != codes.PermissionDenied {
				t.Errorf("%s: %s got %v, want PermissionDenied", name, who, err)
			}
		}
	}
	if seen != 2 {
		t.Errorf("found %d of the 2 rpcs", seen)
	}
}
