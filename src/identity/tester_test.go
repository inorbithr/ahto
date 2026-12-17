package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// A tester is a person who may only read (atlas/prd/0017): Tester names them for the rate limits,
// and no one else, a caller with no session included.
func TestTesterTier(t *testing.T) {
	for _, r := range []struct {
		name  string
		roles p2p.RoleSet
		glob  string
		want  bool
	}{
		{"read only", RoleMember, "", true},
		{"read and network.read", RoleMember | RoleNetworkRead, "", true},
		{"admin", RoleAdmin, "", false},
		{"admin and read", RoleAdmin | RoleMember, "", false},
		{"read and tasks.write", RoleMember | RoleTasksWrite, "", false},
		{"read and source.write", RoleMember | RoleSourceWrite, "", false},
		{"read and runs.dispatch", RoleMember | RoleRunsDispatch, "", false},
		{"a write grant alone", RoleTasksWrite, "", false},
		{"scoped read", RoleMember, "github.com/acme/*", false},
	} {
		f := newFixture(t)
		dev := f.person(t, "p1", r.roles, r.glob)
		key, _ := p2p.KeyV2(dev)
		want := ""
		if r.want {
			want = string(key) // counted for the credential
		}
		if got := f.svc.Tester(caller(t, f.session(t, dev))); got != want {
			t.Errorf("%s: Tester = %q, want %q", r.name, got, want)
		}
	}
	// Two keys of one person are two buckets, and two sessions of one key are one.
	f := newFixture(t)
	d1 := f.person(t, "p1", RoleMember, "")
	_, d2, _ := ed25519.GenerateKey(rand.Reader)
	k2, _ := p2p.KeyV2(d2)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("p1"), k2, nil, nil}})
	a, b, again := f.svc.Tester(caller(t, f.session(t, d1))), f.svc.Tester(caller(t, f.session(t, d2))), f.svc.Tester(caller(t, f.session(t, d1)))
	if a == "" || b == "" || a == b || a != again {
		t.Errorf("per credential: %q %q %q", a, b, again)
	}
	f = newFixture(t)
	if got := f.svc.Tester(&protocol.Caller{}); got != "" {
		t.Errorf("no session: %q", got)
	}
	if got := f.svc.Tester(&protocol.Caller{HasSession: true}); got != "" {
		t.Errorf("unknown session: %q", got)
	}
}

// The whole flow of the PRD: an admin invites a tester, the invite lives 30 days, the tester joins
// and reads but cannot write, and revoking the credential drops them to a visitor and refuses them.
func TestTesterInviteReadRevoke(t *testing.T) {
	f := newFixture(t)
	f.writes()
	g, _ := f.gateway(t)
	admin := f.person(t, "p1", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))

	// 30 days by default for a read-only invite, 7 for every other; a ttl asked for wins.
	day := 24 * time.Hour
	for _, r := range []struct {
		req  *identityv1.CreateInviteRequest
		want time.Duration
	}{
		{&identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER}, 30 * day},
		{&identityv1.CreateInviteRequest{Grants: []string{"read"}}, 30 * day},
		{&identityv1.CreateInviteRequest{Grants: []string{"read", "tasks.write"}}, 7 * day},
		{&identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_ADMIN}, 7 * day},
		{&identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(time.Hour)}, time.Hour},
	} {
		inv, err := f.client.CreateInvite(as, r.req)
		if err != nil {
			t.Fatal(err)
		}
		if got := inv.GetInvite().GetExpiresAt().AsTime().Sub(f.clock); got != r.want {
			t.Errorf("%v: invite lives %v, want %v", r.req, got, r.want)
		}
	}

	inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
	if err != nil {
		t.Fatal(err)
	}
	dev := newDevice(t)
	resp, secret, err := f.accept(ctx(origin, ""), inv.GetToken(), dev, possession)
	if err != nil {
		t.Fatal(err)
	}
	tc := caller(t, secret)
	key, _ := p2p.KeyV2(dev)
	if got := f.svc.Tester(tc); got != string(key) {
		t.Fatalf("the invited person is not a tester: %q", got)
	}
	_ = resp
	// The invite works once.
	if _, _, err := f.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
		t.Errorf("a second join with the invite: %v", err)
	}

	// Reads pass; no write, no repository.
	ping, _ := g.Lookup("base.Ping")
	if _, err := f.svc.Authorize(tc, ping, nil); err != nil {
		t.Errorf("a read: %v", err)
	}
	addRepo := &transcode.Rpc{Backend: "source", Method: sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods().ByName("AddRepository"), Bindings: []transcode.Binding{{Verb: http.MethodPost}}}
	for name, rpc := range map[string]*transcode.Rpc{"add task": taskRpc(t, "AddTask"), "add repository": addRepo} {
		if _, err := f.svc.Authorize(tc, rpc, nil); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: %v, want PermissionDenied", name, err)
		}
	}

	// No invite, no key, no workload, by a tester: only an admin mints or binds.
	for _, name := range []string{"identity.CreateInvite", "identity.AddCredential", "identity.AdmitWorkload", "identity.GrantRole", "identity.ListInvites"} {
		rpc, ok := g.Lookup(name)
		if !ok {
			t.Fatalf("no rpc %s", name)
		}
		if _, err := f.svc.Authorize(tc, rpc, nil); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s by a tester: %v, want PermissionDenied", name, err)
		}
	}

	// Revoked: the tester is no longer counted as one (a visitor's limits by address) and every
	// call that needs a session is refused.
	if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(key)}}); err != nil {
		t.Fatal(err)
	}
	if got := f.svc.Tester(tc); got != "" {
		t.Errorf("a revoked tester is still counted as one: %q", got)
	}
	if _, err := f.svc.Authorize(tc, ping, nil); status.Code(err) != codes.Unauthenticated {
		t.Errorf("a call of a revoked tester: %v", err)
	}
}

// Every rpc the gateway serves, for a remote tester: only a read, a session or a network.read need is
// met, so no write, no admin call and no agent run, on every surface (they all call Authorize, ADR 0086);
// and the one session call that adds a key is refused (atlas/prd/0017).
func TestTesterReadOnlyByNeedClass(t *testing.T) {
	f := newFixture(t)
	tc := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	tc.Loopback = false // a caller of the network, held to the share list
	for _, rpc := range protocol.CatalogRpcs() {
		n := protocol.Needs(rpc)
		_, err := f.svc.Authorize(tc, rpc, nil)
		switch n {
		case optionsv1.Need_NEED_READ, optionsv1.Need_NEED_SESSION, optionsv1.Need_NEED_NETWORK_READ, optionsv1.Need_NEED_PUBLIC:
		default:
			if err == nil {
				t.Errorf("%s (needs %s) is open to a tester", rpc.Method.FullName(), protocol.NeedName(n))
			}
		}
		if rpc.Method.Name() == "AddCredential" && status.Code(err) != codes.PermissionDenied {
			t.Errorf("AddCredential by a tester: %v", err)
		}
	}
}
