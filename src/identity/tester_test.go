package identity

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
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

const day = 24 * time.Hour

// A tester is a person who may only read (atlas/prd/0017): Tester names them for the rate limits, and
// no one else. Their keys share one name, and a caller with no session or an unknown one has none.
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
		want := ""
		if r.want {
			want = "p1"
		}
		if got := f.svc.Tester(caller(t, f.session(t, f.person(t, "p1", r.roles, r.glob)))); got != want {
			t.Errorf("%s: Tester = %q, want %q", r.name, got, want)
		}
	}
	// Two keys of one person are one bucket; two people are two.
	f := newFixture(t)
	d1 := f.person(t, "p1", RoleMember, "")
	_, d2, _ := ed25519.GenerateKey(rand.Reader)
	k2, _ := p2p.KeyV2(d2)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("p1"), k2, nil, nil}})
	other := f.person(t, "p2", RoleMember, "")
	a, b, o := f.svc.Tester(caller(t, f.session(t, d1))), f.svc.Tester(caller(t, f.session(t, d2))), f.svc.Tester(caller(t, f.session(t, other)))
	if a != "p1" || b != "p1" || o != "p2" {
		t.Errorf("per person: %q %q %q", a, b, o)
	}
	if got := f.svc.Tester(&protocol.Caller{}); got != "" {
		t.Errorf("no session: %q", got)
	}
	if got := f.svc.Tester(&protocol.Caller{HasSession: true}); got != "" {
		t.Errorf("unknown session: %q", got)
	}
}

// joinTester mints a tester invite for the role member with the access ttl and joins with a new device key.
func (f *fixture) joinTester(t *testing.T, as context.Context, access time.Duration) (dev crypto.Signer, secret, person string) {
	t.Helper()
	req := &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(30 * day)}
	if access != 0 {
		req.AccessTtl = durationpb.New(access)
	}
	inv, err := f.client.CreateInvite(as, req)
	if err != nil {
		t.Fatal(err)
	}
	dev = newDevice(t)
	resp, secret, err := f.accept(ctx(origin, ""), inv.GetToken(), dev, possession)
	if err != nil {
		t.Fatal(err)
	}
	return dev, secret, resp.GetPerson().GetId()
}

// The flow of the PRD: an admin invites a tester for the role member alone, the invite lives 30 days
// and works once, the tester reads and cannot write, add a repository, make an invite or grant
// themselves anything, and revoking them ends the session at once.
func TestTesterInviteReadRevoke(t *testing.T) {
	f := newFixture(t)
	f.writes()
	g, _ := f.gateway(t)
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))

	// The default invite life is 7 days, 72 hours for a tester (read and nothing else); the tester invite
	// may name 30; a ttl over 30 is refused.
	for _, r := range []struct {
		req  *identityv1.CreateInviteRequest
		want time.Duration
	}{
		{&identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER}, 3 * day},
		{&identityv1.CreateInviteRequest{Grants: []string{"read"}}, 3 * day},
		{&identityv1.CreateInviteRequest{Grants: []string{"read", "tasks.write"}}, 7 * day},
		{&identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(30 * day)}, 30 * day},
	} {
		inv, err := f.client.CreateInvite(as, r.req)
		if err != nil {
			t.Fatal(err)
		}
		if got := inv.GetInvite().GetExpiresAt().AsTime().Sub(f.clock); got != r.want {
			t.Errorf("%v: invite lives %v, want %v", r.req, got, r.want)
		}
	}
	if _, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(31 * day)}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a 31 day invite: %v", err)
	}

	// A tester invite carries member alone (read, not network.read), and its access ends.
	inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(30 * day), AccessTtl: durationpb.New(30 * day)})
	if err != nil {
		t.Fatal(err)
	}
	if got := inv.GetInvite().GetGrants(); len(got) != 1 || got[0] != "read" || inv.GetInvite().GetAccessTtl().AsDuration() != 30*day {
		t.Fatalf("the tester invite: %v", inv.GetInvite())
	}
	dev := newDevice(t)
	resp, secret, err := f.accept(ctx(origin, ""), inv.GetToken(), dev, possession)
	if err != nil {
		t.Fatal(err)
	}
	tc := caller(t, secret)
	if got := f.svc.Tester(tc); got != resp.GetPerson().GetId() {
		t.Fatalf("the invited person is not a tester: %q", got)
	}
	// The invite works once.
	if _, _, err := f.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
		t.Errorf("a second join with the invite: %v", err)
	}

	// Reads pass; no write, no repository, no invite, no grant, no workload.
	ping, _ := g.Lookup("base.Ping")
	if _, err := f.svc.Authorize(tc, ping, nil); err != nil {
		t.Errorf("a read: %v", err)
	}
	addRepo := &transcode.Rpc{Backend: "source", Method: sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods().ByName("AddRepository"), Bindings: []transcode.Binding{{Verb: http.MethodPost}}}
	denied := map[string]*transcode.Rpc{"add task": taskRpc(t, "AddTask"), "add repository": addRepo}
	for _, name := range []string{"identity.CreateInvite", "identity.GrantRole", "identity.RevokeRole", "identity.AdmitWorkload", "identity.ListInvites"} {
		rpc, ok := g.Lookup(name)
		if !ok {
			t.Fatalf("no rpc %s", name)
		}
		denied[name] = rpc
	}
	for name, rpc := range denied {
		if _, err := f.svc.Authorize(tc, rpc, nil); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s by a tester: %v, want PermissionDenied", name, err)
		}
	}

	// Revoked: the session ends at once, the tester drops to the visitor tier and every call is refused.
	key, _ := p2p.KeyV2(dev)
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

// The access of a tester ends 30 days after the join, as a timed grant does: the credential and its
// session stay but hold nothing, so Tester names no one (the visitor tier) and Authorize refuses every
// call (PermissionDenied: signed in, holding nothing). A second key of the person shares the same
// ending, so adding one renews nothing; a person admitted by another invite is another person.
func TestTesterAccessEnds(t *testing.T) {
	f := newFixture(t)
	f.writes()
	g, _ := f.gateway(t)
	ping, _ := g.Lookup("base.Ping")
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	_, secret, person := f.joinTester(t, as, 30*day)
	tc := caller(t, secret)

	// A second key of the tester, as AddCredential or a provider sign-in would leave it.
	_, d2, _ := ed25519.GenerateKey(rand.Reader)
	k2, _ := p2p.KeyV2(d2)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte(person), k2, nil, nil}})
	tc2 := caller(t, f.session(t, d2))

	now := f.clock
	defer p2p.SetClockForTest(func() time.Time { return now })()
	for _, c := range []*protocol.Caller{tc, tc2} {
		if f.svc.Tester(c) != person {
			t.Fatalf("before the end the tester is %q", f.svc.Tester(c))
		}
		if _, err := f.svc.Authorize(c, ping, nil); err != nil {
			t.Fatalf("before the end: %v", err)
		}
	}
	now = f.clock.Add(30*day - time.Minute)
	if f.svc.Tester(tc) == "" {
		t.Error("a tester 1 minute before the end")
	}
	now = f.clock.Add(30*day + time.Minute)
	for name, c := range map[string]*protocol.Caller{"first key": tc, "second key": tc2} {
		got := f.svc.Tester(c)
		_, err := f.svc.Authorize(c, ping, nil)
		if got != "" || status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s after the end: Tester %q, call %v; want the visitor tier and PermissionDenied", name, got, err)
		}
	}
}

// Revoked, ended and suspended persons each fall out of the tester tier at once and are refused.
func TestTesterLivenessEveryWay(t *testing.T) {
	h := newHolderNet(t)
	g, _ := h.gateway(t)
	ping, _ := g.Lookup("base.Ping")
	as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))

	// A tester that is suspended: written as a suspension of the log, which an admin or holder gets first.
	_, sk, _ := ed25519.GenerateKey(rand.Reader)
	stk, _ := p2p.KeyV2(sk)
	at := uint64(h.svc.now().Unix()) //nolint:gosec // a test time
	raw, err := h.log.Add(h.admin, p2p.Draft{Kind: p2p.KindPerson, Time: at, F: [][]byte{[]byte("s1"), []byte("s1")}})
	if err != nil {
		t.Fatal(err)
	}
	adm := sha256.Sum256(raw)
	h.add(t, h.admin, p2p.Draft{Kind: p2p.KindCredential, Time: at, F: [][]byte{[]byte("s1"), stk, nil, nil}})
	h.add(t, h.admin, p2p.Draft{Kind: p2p.KindGrant, Time: at, Arg: uint64(RoleMember), F: [][]byte{[]byte("s1"), nil}})
	sc := caller(t, h.session(t, sk))
	rc := caller(t, h.session(t, h.keys["m1"]))
	for name, c := range map[string]*protocol.Caller{"suspended": sc, "revoked": rc} {
		if h.svc.Tester(c) == "" {
			t.Fatalf("%s: not a tester before", name)
		}
		if _, err := h.svc.Authorize(c, ping, nil); err != nil {
			t.Fatalf("%s before: %v", name, err)
		}
	}
	h.add(t, h.admin, p2p.Draft{Kind: p2p.KindSuspend, Time: at, F: [][]byte{[]byte("s1"), adm[:]}})
	if _, err := h.client.Revoke(as, revokePerson("m1")); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*protocol.Caller{"suspended": sc, "revoked": rc} {
		if got := h.svc.Tester(c); got != "" {
			t.Errorf("%s still has the tester tier: %q", name, got)
		}
		if _, err := h.svc.Authorize(c, ping, nil); status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: a call is %v, want Unauthenticated", name, err)
		}
	}
}

// A tester sees themself in the person calls and no one else: with two testers, A lists and gets A, and
// B is not there (NotFound, so ids are not probed).
func TestTestersDoNotSeeEachOther(t *testing.T) {
	f := newFixture(t)
	f.writes()
	as := ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	_, sa, a := f.joinTester(t, as, 30*day)
	_, _, b := f.joinTester(t, as, 30*day)
	actx := ctx(origin, sessionID(t, sa))
	list, err := f.client.ListPersons(actx, &identityv1.ListPersonsRequest{})
	if err != nil || len(list.GetPersons()) != 1 || list.GetPersons()[0].GetId() != a {
		t.Fatalf("A lists %v %v, want A alone", list.GetPersons(), err)
	}
	if got, err := f.client.GetPerson(actx, &identityv1.GetPersonRequest{Id: a}); err != nil || got.GetPerson().GetId() != a {
		t.Errorf("A gets A: %v %v", got, err)
	}
	if _, err := f.client.GetPerson(actx, &identityv1.GetPersonRequest{Id: b}); status.Code(err) != codes.NotFound {
		t.Errorf("A gets B: %v, want NotFound", err)
	}
}

// Every rpc the gateway serves, for a remote tester: only a read, a session, a network.read or a public
// need is met, so no write and no admin call, on every surface (they all call Authorize, ADR 0086).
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
	}
}
