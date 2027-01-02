package identity

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// gateway serves the fixture's identity service behind a gateway that authorizes with it,
// and returns the gateway and its URL.
func (f *fixture) gateway(t testing.TB) (*protocol.Gateway, string) {
	t.Helper()
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{
		Version: "test", Environment: "development", Logger: f.logger,
		Local:    []protocol.Local{f.svc.Local()},
		Identity: protocol.Identity{Authorize: f.svc.Authorize, NamesVisible: f.svc.MayListRepositories},
		Builds:   f.builds.Builds, SpillHits: f.builds.SpillCapHits,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g.Router())
	t.Cleanup(func() { srv.Close(); g.Close() })
	return g, srv.URL
}

// caller is the Caller the guard makes of a loopback request carrying secret.
func caller(t testing.TB, secret string) *protocol.Caller {
	t.Helper()
	b, err := hex.DecodeString(secret)
	if err != nil || len(b) != 32 {
		t.Fatalf("not a session secret: %q", secret)
	}
	return &protocol.Caller{Session: sha256.Sum256(b), HasSession: true, Loopback: true}
}

// codeReq is a sign-in with the one-time code c.
func codeReq(c string) *identityv1.VerifySignInRequest {
	return &identityv1.VerifySignInRequest{Proof: &identityv1.VerifySignInRequest_OneTimeCode{OneTimeCode: c}}
}

// dyn is m as the gateway hands it to Authorize: a dynamic message of the same type.
func dyn(t testing.TB, m proto.Message) proto.Message {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	d := dynamicpb.NewMessage(m.ProtoReflect().Descriptor())
	if err := proto.Unmarshal(b, d); err != nil {
		t.Fatal(err)
	}
	return d
}

// session signs dev in and returns its secret.
func (f *fixture) session(t testing.TB, dev crypto.Signer) string {
	t.Helper()
	_, secret, err := f.signIn(ctx(origin, ""), dev, origin)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

// The rule table of RFC 0014's authorization, one row per rule: who may call what, as
// whom, and the status of a refusal.
func TestAuthorize(t *testing.T) {
	f := newFixture(t)
	g, _ := f.gateway(t)
	agents := agentv1.File_ahto_agent_v1_agent_proto.Services().ByName("AgentService")
	decides := decidev1.File_ahto_decide_v1_decide_proto.Services().ByName("DecideService")
	debugs := debugv1.File_ahto_debug_v1_debug_proto.Services().ByName("DebugService")
	rpc := func(name string) *transcode.Rpc {
		// The test gateway serves identity and base only; an agent rpc is built from its
		// descriptor with the GET binding its read has in the proto.
		if method, ok := strings.CutPrefix(name, "agent."); ok {
			md := agents.Methods().ByName(protoreflect.Name(method))
			if md == nil {
				t.Fatalf("no rpc %s", name)
			}
			verb := http.MethodPost
			if strings.HasPrefix(method, "List") || strings.HasPrefix(method, "Get") {
				verb = http.MethodGet
			}
			return &transcode.Rpc{Backend: "agent", Method: md, Bindings: []transcode.Binding{{Verb: verb}}}
		}
		if method, ok := strings.CutPrefix(name, "debug."); ok {
			md := debugs.Methods().ByName(protoreflect.Name(method))
			if md == nil {
				t.Fatalf("no rpc %s", name)
			}
			return &transcode.Rpc{Backend: "debug", Method: md, Bindings: []transcode.Binding{{Verb: http.MethodGet}}}
		}
		if method, ok := strings.CutPrefix(name, "decide."); ok {
			md := decides.Methods().ByName(protoreflect.Name(method))
			if md == nil {
				t.Fatalf("no rpc %s", name)
			}
			return &transcode.Rpc{Backend: "decide", Method: md, Bindings: []transcode.Binding{{Verb: http.MethodPost}}}
		}
		if name == "function.Call" {
			md := functionv1.File_ahto_function_v1_service_proto.Services().ByName("FunctionService").Methods().ByName("Call")
			return &transcode.Rpc{Backend: "function", Method: md, Bindings: []transcode.Binding{{Verb: http.MethodPost}}}
		}
		r, ok := g.Lookup(name)
		if !ok {
			t.Fatalf("no rpc %s", name)
		}
		return r
	}
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.Builtin = func(name string) bool { return name == "explain_symbol" }
	builtin := &functionv1.CallRequest{Name: "explain_symbol"}
	wasm := &functionv1.CallRequest{Name: "mine"}
	member := f.person(t, "p1", RoleMember, "")
	admin := f.person(t, "p2", RoleAdmin, "")
	scoped := f.person(t, "p3", RoleAdmin, "github.com/acme/*")
	none := f.person(t, "p4", 0, "")
	m, a, sc, n := caller(t, f.session(t, member)), caller(t, f.session(t, admin)), caller(t, f.session(t, scoped)), caller(t, f.session(t, none))
	theirs := hex.EncodeToString(a.Session[:])
	mine := hex.EncodeToString(m.Session[:])
	anon := &protocol.Caller{Loopback: true}
	remote := &protocol.Caller{Session: m.Session, HasSession: true}
	far := &protocol.Caller{}

	type row struct {
		name   string
		c      *protocol.Caller
		rpc    string
		req    proto.Message
		person string
		code   codes.Code
	}
	check := func(rows []row) {
		t.Helper()
		for _, r := range rows {
			person, err := f.svc.Authorize(r.c, rpc(r.rpc), r.req)
			if status.Code(err) != r.code || person != r.person {
				t.Errorf("%s: %q %v; want %q %v", r.name, person, err, r.person, r.code)
			}
		}
	}
	check([]row{
		// Without a session: the sign-in methods only.
		{"anon challenge", anon, "identity.CreateSignInChallenge", nil, "", codes.OK},
		{"anon verify", anon, "identity.VerifySignIn", nil, "", codes.OK},
		{"anon accept", anon, "identity.AcceptInvite", nil, "", codes.OK},
		{"anon read", anon, "base.Ping", nil, "", codes.Unauthenticated},
		{"anon session", anon, "identity.GetSession", nil, "", codes.Unauthenticated},
		{"no caller", nil, "identity.VerifySignIn", nil, "", codes.OK},
		// MQTT calls carry no Caller: only what needs no session passes (RFC 0014 d2).
		{"no caller read", nil, "base.Ping", nil, "", codes.Unauthenticated},
		{"no caller write", nil, "identity.AdmitWorkload", nil, "", codes.Unauthenticated},
		{"unknown secret", caller(t, strings.Repeat("00", 32)), "base.Ping", nil, "", codes.Unauthenticated},
		// A member: reads, and only its own sessions and credentials.
		{"member read", m, "base.Ping", nil, "p1", codes.OK},
		{"member identity read", m, "identity.ListPersons", nil, "p1", codes.OK},
		{"member own sessions", m, "identity.ListSessions", &identityv1.ListSessionsRequest{PersonId: "p1"}, "p1", codes.OK},
		{"member other sessions", m, "identity.ListSessions", &identityv1.ListSessionsRequest{PersonId: "p2"}, "", codes.PermissionDenied},
		{"member other credentials", m, "identity.ListCredentials", &identityv1.ListCredentialsRequest{PersonId: "p2"}, "", codes.PermissionDenied},
		{"member revoke own", m, "identity.RevokeSession", &identityv1.RevokeSessionRequest{Id: mine}, "p1", codes.OK},
		{"member revoke other", m, "identity.RevokeSession", &identityv1.RevokeSessionRequest{Id: theirs}, "", codes.PermissionDenied},
		{"member add credential", m, "identity.AddCredential", &identityv1.AddCredentialRequest{}, "p1", codes.OK},
		{"member built-in call", m, "function.Call", builtin, "p1", codes.OK},
		{"member wasm call", m, "function.Call", wasm, "", codes.PermissionDenied},
		{"member write", m, "identity.AdmitWorkload", &identityv1.AdmitWorkloadRequest{}, "", codes.PermissionDenied},
		{"member list workloads", m, "identity.ListWorkloads", &identityv1.ListWorkloadsRequest{}, "", codes.PermissionDenied},
		{"member sign out", m, "identity.SignOut", nil, "p1", codes.OK},
		{"member grant role", m, "identity.GrantRole", &identityv1.GrantRoleRequest{PrincipalId: "p1"}, "", codes.PermissionDenied},
		{"member revoke", m, "identity.Revoke", &identityv1.RevokeRequest{}, "", codes.PermissionDenied},
		{"member revoke role", m, "identity.RevokeRole", &identityv1.RevokeRoleRequest{}, "", codes.PermissionDenied},
		{"member set policy", m, "identity.SetNetworkPolicy", &identityv1.SetNetworkPolicyRequest{}, "", codes.PermissionDenied},
		{"member get policy", m, "identity.GetNetworkPolicy", &identityv1.GetNetworkPolicyRequest{}, "p1", codes.OK},
		{"member audit", m, "identity.ListAuditEvents", &identityv1.ListAuditEventsRequest{}, "", codes.PermissionDenied},
		{"member audit export", m, "identity.ExportAuditEvents", &identityv1.ExportAuditEventsRequest{}, "", codes.PermissionDenied},
		// The agent service keeps every prompt and tool result: admins only, reads included.
		{"member list runs", m, "agent.ListRuns", nil, "", codes.PermissionDenied},
		{"member get run", m, "agent.GetRun", nil, "", codes.PermissionDenied},
		{"member run events", m, "agent.ListRunEvents", nil, "", codes.PermissionDenied},
		{"member list agents", m, "agent.ListAgents", nil, "", codes.PermissionDenied},
		{"member ask", m, "agent.Ask", nil, "", codes.PermissionDenied},
		{"member decide", m, "decide.Decide", nil, "", codes.PermissionDenied},
		{"member record outcome", m, "decide.RecordOutcome", nil, "", codes.PermissionDenied},
		{"admin decide", a, "decide.Decide", nil, "p2", codes.OK},
		{"admin record outcome", a, "decide.RecordOutcome", nil, "p2", codes.OK},
		{"admin list runs", a, "agent.ListRuns", nil, "p2", codes.OK},
		{"admin run events", a, "agent.ListRunEvents", nil, "p2", codes.OK},
		{"admin ask", a, "agent.Ask", nil, "p2", codes.OK},
		// Agent traffic keeps the same: the headers, tools and prompts of local agents.
		{"member agent traffic", m, "debug.ListAgentTraffic", nil, "", codes.PermissionDenied},
		{"member watch agent traffic", m, "debug.WatchAgentTraffic", nil, "", codes.PermissionDenied},
		{"member agent turn", m, "debug.GetAgentTurn", nil, "", codes.PermissionDenied},
		{"member traces", m, "debug.FindTraces", nil, "p1", codes.OK},
		{"admin agent traffic", a, "debug.ListAgentTraffic", nil, "p2", codes.OK},
		{"admin watch agent traffic", a, "debug.WatchAgentTraffic", nil, "p2", codes.OK},
		{"member agent efficiency", m, "debug.GetAgentEfficiency", nil, "", codes.PermissionDenied},
		{"admin agent efficiency", a, "debug.GetAgentEfficiency", nil, "p2", codes.OK},
		// The agent session log keeps every MCP call a local agent made: admins only too.
		{"member agent sessions", m, "debug.ListAgentSessions", nil, "", codes.PermissionDenied},
		{"member agent session", m, "debug.GetAgentSession", nil, "", codes.PermissionDenied},
		{"admin agent sessions", a, "debug.ListAgentSessions", nil, "p2", codes.OK},
		{"admin agent session", a, "debug.GetAgentSession", nil, "p2", codes.OK},
		{"admin agent turn", a, "debug.GetAgentTurn", nil, "p2", codes.OK},
		// Dispatch runs an agent for another peer (RFC 0030): a signed-in admin only.
		{"anon dispatch", anon, "agent.Dispatch", nil, "", codes.Unauthenticated},
		{"unknown dispatch", caller(t, strings.Repeat("00", 32)), "agent.Dispatch", nil, "", codes.Unauthenticated},
		{"member dispatch", m, "agent.Dispatch", nil, "", codes.PermissionDenied},
		{"no role dispatch", n, "agent.Dispatch", nil, "", codes.PermissionDenied},
		{"admin dispatch", a, "agent.Dispatch", nil, "p2", codes.OK},
		// TestMCPServer connects out with saved headers: a signed-in admin only.
		{"anon test mcp", anon, "agent.TestMCPServer", nil, "", codes.Unauthenticated},
		{"member test mcp", m, "agent.TestMCPServer", nil, "", codes.PermissionDenied},
		{"admin test mcp", a, "agent.TestMCPServer", nil, "p2", codes.OK},
		// An admin calls everything; a grant with no role, only its own session.
		{"admin write", a, "identity.AdmitWorkload", &identityv1.AdmitWorkloadRequest{}, "p2", codes.OK},
		{"admin list workloads", a, "identity.ListWorkloads", &identityv1.ListWorkloadsRequest{}, "p2", codes.OK},
		{"admin grant role", a, "identity.GrantRole", &identityv1.GrantRoleRequest{}, "p2", codes.OK},
		{"admin revoke", a, "identity.Revoke", &identityv1.RevokeRequest{}, "p2", codes.OK},
		{"admin revoke role", a, "identity.RevokeRole", &identityv1.RevokeRoleRequest{}, "p2", codes.OK},
		{"admin set policy", a, "identity.SetNetworkPolicy", &identityv1.SetNetworkPolicyRequest{}, "p2", codes.OK},
		{"admin audit", a, "identity.ListAuditEvents", &identityv1.ListAuditEventsRequest{}, "p2", codes.OK},
		{"admin audit export", a, "identity.ExportAuditEvents", &identityv1.ExportAuditEventsRequest{}, "p2", codes.OK},
		{"admin other sessions", a, "identity.ListSessions", &identityv1.ListSessionsRequest{PersonId: "p1"}, "p2", codes.OK},
		{"no role read", n, "base.Ping", nil, "", codes.PermissionDenied},
		{"no role session", n, "identity.GetSession", nil, "p4", codes.OK},
		// A grant on a glob counts for a request whose repo matches it, nowhere else.
		{"scoped match", sc, "identity.AdmitWorkload", &sourcev1.SyncRepositoryRequest{Repo: "github.com/acme/api"}, "p3", codes.OK},
		{"scoped by name tail", sc, "identity.AdmitWorkload", &sourcev1.SyncRepositoryRequest{Repo: "acme/api"}, "p3", codes.OK},
		{"scoped miss", sc, "identity.AdmitWorkload", &sourcev1.SyncRepositoryRequest{Repo: "github.com/other/api"}, "", codes.PermissionDenied},
		{"scoped no repo", sc, "identity.AdmitWorkload", &identityv1.AdmitWorkloadRequest{}, "", codes.PermissionDenied},
		// The one-time code of `ahto ui`, minted or redeemed, is for loopback callers only;
		// a key sign-in stays open to remote ones. The gateway passes dynamic messages.
		{"local code mint", anon, "identity.CreateOneTimeCode", nil, "", codes.OK},
		{"local code redeem", anon, "identity.VerifySignIn", dyn(t, codeReq("x")), "", codes.OK},
		{"remote code mint", far, "identity.CreateOneTimeCode", nil, "", codes.PermissionDenied},
		{"remote code redeem", far, "identity.VerifySignIn", dyn(t, codeReq("x")), "", codes.PermissionDenied},
		{"remote empty code", far, "identity.VerifySignIn", codeReq(""), "", codes.PermissionDenied},
		{"no caller code", nil, "identity.CreateOneTimeCode", nil, "", codes.PermissionDenied},
		{"remote key sign-in", far, "identity.VerifySignIn", dyn(t, &identityv1.VerifySignInRequest{
			Proof: &identityv1.VerifySignInRequest_Key{Key: &identityv1.KeySignature{}},
		}), "", codes.OK},
	})

	// Public mode opens reads to everyone, never IdentityService.
	f.svc.Public = true
	check([]row{
		{"public read", anon, "base.Ping", nil, "", codes.OK},
		{"public identity read", anon, "identity.ListPersons", nil, "", codes.Unauthenticated},
		{"public run read", anon, "agent.ListRuns", nil, "", codes.Unauthenticated},
		{"public write", anon, "identity.AdmitWorkload", nil, "", codes.Unauthenticated},
		{"public built-in call", anon, "function.Call", builtin, "", codes.OK},
		{"public wasm call", anon, "function.Call", wasm, "", codes.Unauthenticated},
	})
	f.svc.Public = false

	// A remote call waits for the authority's lease; a loopback one never does.
	f.svc.lease.(*testLease).serving = false
	check([]row{
		{"remote, no lease", remote, "base.Ping", nil, "", codes.Unavailable},
		{"remote dispatch, no lease", remote, "agent.Dispatch", nil, "", codes.Unavailable},
		{"remote sign-in, no lease", &protocol.Caller{}, "identity.VerifySignIn", nil, "", codes.Unavailable},
		{"no caller, no lease", nil, "base.Ping", nil, "", codes.Unavailable},
		{"loopback, no lease", m, "base.Ping", nil, "p1", codes.OK},
	})
	f.svc.lease.(*testLease).serving = true
	check([]row{{"remote, lease", remote, "base.Ping", nil, "p1", codes.OK}})

	// A revoked credential ends its session at the next call.
	_, dev, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := p2p.KeyV2(dev)
	cred, err := f.log.Add(f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("p1"), key, nil, nil}})
	if err != nil {
		t.Fatal(err)
	}
	r := caller(t, f.session(t, dev))
	check([]row{{"before revoke", r, "base.Ping", nil, "p1", codes.OK}})
	h := sha256.Sum256(cred)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindRevokeCredential, F: [][]byte{key, h[:]}})
	check([]row{{"revoked", r, "base.Ping", nil, "", codes.Unauthenticated}, {"revoked dispatch", r, "agent.Dispatch", nil, "", codes.Unauthenticated}})
	if (*f.svc.sessions.all.Load())[r.Session] != nil {
		t.Error("the session of a revoked credential is kept")
	}

	// An idle session ends.
	f.clock = f.clock.Add(personalIdle + time.Second)
	check([]row{{"idle", m, "base.Ping", nil, "", codes.Unauthenticated}})

	// Off, the gateway lets every call through.
	off, err := New("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if person, err := off.Authorize(nil, rpc("identity.AdmitWorkload"), nil); person != "" || err != nil {
		t.Errorf("off: %q %v", person, err)
	}
}

// Over the gateway: a browser signs in over REST and gets the session as an HttpOnly
// cookie, calls with it, and signing out clears it.
func TestGatewaySession(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	_, url := f.gateway(t)
	post := func(path, body, cookie string) reply {
		t.Helper()
		return send(t, http.MethodPost, url+path, body, url, cookie)
	}

	res := post("/v1/identity/signin/challenge", "{}", "")
	var ch identityv1.CreateSignInChallengeResponse
	res.decode(t, &ch)
	key, _ := p2p.KeyV2(dev)
	digest := sha256.Sum256(SignText(ch.GetNetworkFingerprint(), ch.GetNonce(), url, ch.GetAudience()))
	sig, err := dev.Sign(rand.Reader, digest[:], crypto.Hash(0))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := protojson.Marshal(&identityv1.VerifySignInRequest{
		Nonce: ch.GetNonce(),
		Proof: &identityv1.VerifySignInRequest_Key{Key: &identityv1.KeySignature{CredentialId: hexKey(key), Signature: sig}},
	})
	res = post("/v1/identity/signin", string(body), "")
	res.decode(t, &identityv1.VerifySignInResponse{})
	ck := res.cookie
	if ck == nil || len(ck.Value) != 128 || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" || ck.MaxAge <= 0 {
		t.Fatalf("sign-in cookie: %+v", ck)
	}

	var got identityv1.GetSessionResponse
	send(t, http.MethodGet, url+"/v1/identity/session", "", url, ck.Value).decode(t, &got)
	if got.GetPerson().GetId() != "p1" || !got.GetSession().GetCurrent() {
		t.Fatalf("GetSession: %v", &got)
	}
	if res := send(t, http.MethodGet, url+"/v1/base/info", "", url, ""); res.code != http.StatusUnauthorized {
		t.Errorf("a read without a session: %d", res.code)
	}

	res = post("/v1/identity/signout", "{}", ck.Value)
	res.decode(t, &identityv1.SignOutResponse{})
	if out := res.cookie; out == nil || out.MaxAge >= 0 || out.Value != "" {
		t.Errorf("sign-out cookie: %+v", out)
	}
	if res := send(t, http.MethodGet, url+"/v1/identity/session", "", url, ck.Value); res.code != http.StatusUnauthorized {
		t.Errorf("a signed-out session: %d", res.code)
	}
}

// reply is what a test reads of an HTTP response: its status, body and session cookie.
type reply struct {
	path   string
	code   int
	body   string
	cookie *http.Cookie
}

// send makes one request and reads the whole reply, closing the body.
func send(t testing.TB, method, url, body, origin, cookie string) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", origin)
	if cookie != "" {
		asPage(req, cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	r := reply{path: req.URL.Path, code: res.StatusCode, body: string(b)}
	for _, c := range res.Cookies() {
		if strings.HasPrefix(c.Name, protocol.SessionCookie) {
			r.cookie = c
			c.Value += secondPart(b)
		}
	}
	return r
}

// asPage puts the session a page holds on req: the first part in the cookie of the gateway's port, the
// second in the header. secret is both, as send keeps them; one part is a program's, in its header.
func asPage(req *http.Request, secret string) {
	if len(secret) == 64 {
		req.Header.Set(protocol.SessionHeader, secret)
		return
	}
	port := req.URL.Port()
	if port == "" {
		port = "page"
	}
	req.AddCookie(&http.Cookie{Name: protocol.SessionCookie + "_" + port, Value: secret[:64]})
	req.Header.Set(protocol.PageHeader, secret[64:])
}

// secondPart is page_secret in the answer that opened a page's session, "" in any other.
func secondPart(body []byte) string {
	var a struct {
		Session struct {
			PageSecret string `json:"page_secret"`
		} `json:"session"`
	}
	_ = json.Unmarshal(body, &a)
	return a.Session.PageSecret
}

// decode reads a 200 reply's JSON into into.
func (r reply) decode(t testing.TB, into proto.Message) {
	t.Helper()
	if r.code != http.StatusOK {
		t.Fatalf("%s: %d %s", r.path, r.code, r.body)
	}
	if err := protojson.Unmarshal([]byte(r.body), into); err != nil {
		t.Fatal(err)
	}
}

// BenchmarkAuthorize is the per-call check of a member's read: session lookup, grant,
// roles. It must not allocate.
func BenchmarkAuthorize(b *testing.B) {
	f := newFixture(b)
	g, _ := f.gateway(b)
	rpc, _ := g.Lookup("base.Ping")
	c := caller(b, f.session(b, f.person(b, "p1", RoleMember, "")))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := f.svc.Authorize(c, rpc, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkAuthorizeAdmin is the same check for an admin: the path the share rule must not
// touch.
func BenchmarkAuthorizeAdmin(b *testing.B) {
	f := newFixture(b)
	g, _ := f.gateway(b)
	rpc, _ := g.Lookup("base.Ping")
	c := caller(b, f.session(b, f.person(b, "p1", RoleAdmin, "")))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := f.svc.Authorize(c, rpc, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSessionGet is the session lookup alone.
func BenchmarkSessionGet(b *testing.B) {
	f := newFixture(b)
	c := caller(b, f.session(b, f.person(b, "p1", RoleMember, "")))
	now := f.svc.now()
	idle, life := f.svc.limits()
	b.ReportAllocs()
	for b.Loop() {
		if s, _ := f.svc.sessions.get(c.Session, now, idle, life); s == nil {
			b.Fatal("no session")
		}
	}
}

// BenchmarkSessionError is the check the MCP transports make on a request that carries a
// session, before the call's own Authorize: it must not allocate.
func BenchmarkSessionError(b *testing.B) {
	f := newFixture(b)
	c := caller(b, f.session(b, f.person(b, "p1", RoleMember, "")))
	b.ReportAllocs()
	for b.Loop() {
		if err := f.svc.SessionError(c); err != nil {
			b.Fatal(err)
		}
	}
}

// The enterprise profile, set by a policy entry: a session ends a day after sign-in, and
// an hour idle refuses its calls, all but GetSession and SignOut, until its own key signs
// in again on it; another key of the same person may not.
func TestEnterpriseProfile(t *testing.T) {
	f := newFixture(t)
	g, _ := f.gateway(t)
	ping, ok := g.Lookup("base.Ping")
	if !ok {
		t.Fatal("no base.Ping")
	}
	a := f.person(t, "p1", RoleMember, "")
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, _ := p2p.KeyV2(other)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("p1"), otherKey, nil, nil}})
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPolicy, Arg: uint64(enterpriseIdle / time.Second), F: [][]byte{[]byte(enterprise), {0}}})

	start := f.clock
	resp, secret, err := f.signIn(ctx(origin, ""), a, origin)
	if err != nil {
		t.Fatal(err)
	}
	if s := resp.GetSession(); s.GetExpiresAt().AsTime().Sub(start) != enterpriseLife || s.GetIdleExpiresAt().AsTime().Sub(start) != enterpriseIdle || s.GetNeedsReauth() {
		t.Fatalf("enterprise limits: %v", s)
	}
	c, id := caller(t, secret), sessionID(t, secret)
	authorize := func(want codes.Code) {
		t.Helper()
		if _, err := f.svc.Authorize(c, ping, nil); status.Code(err) != want {
			t.Fatalf("Ping at %v: %v; want %v", f.clock.Sub(start), err, want)
		}
	}
	authorize(codes.OK)

	f.clock = start.Add(enterpriseIdle + time.Second)
	authorize(codes.Unauthenticated)
	got, err := f.client.GetSession(ctx(origin, id), &identityv1.GetSessionRequest{})
	if err != nil || got.GetSession().GetId() != id || !got.GetSession().GetNeedsReauth() {
		t.Fatalf("an idle session's GetSession: %v %v", got, err)
	}
	_, _, err = f.signIn(ctx(origin, id), other, origin)
	code(t, err, codes.PermissionDenied)
	authorize(codes.Unauthenticated)
	resp, again, err := f.signIn(ctx(origin, id), a, origin)
	if err != nil {
		t.Fatal(err)
	}
	if again != "" || resp.GetSession().GetId() != id || resp.GetSession().GetNeedsReauth() || len(f.svc.sessions.of("")) != 1 {
		t.Fatalf("reauth did not keep the session: %q %v", again, resp.GetSession())
	}
	authorize(codes.OK)

	f.clock = start.Add(enterpriseLife)
	authorize(codes.Unauthenticated)
	if len(f.svc.sessions.of("")) != 0 {
		t.Fatal("a session past its life is still kept")
	}
	// Back to personal: thirty idle days, no life.
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPolicy, Arg: 0, F: [][]byte{[]byte(p2p.ProfilePersonal), {0}}})
	resp, _, err = f.signIn(ctx(origin, ""), a, origin)
	if err != nil {
		t.Fatal(err)
	}
	if s := resp.GetSession(); s.GetExpiresAt() != nil || s.GetIdleExpiresAt().AsTime().Sub(f.clock) != personalIdle {
		t.Fatalf("personal limits: %v", s)
	}
}

// TestRecheck: a running call's caller is rechecked against the log as it is now: an
// admin passes; a member, a revoked credential, an idle session and no session do not.
func TestRecheck(t *testing.T) {
	f := newFixture(t)
	in := func(secret string) context.Context {
		md := metadata.Pairs(protocol.MDOrigin, origin)
		if secret != "" {
			md.Set(protocol.MDSession, sessionID(t, secret))
		}
		return metadata.NewIncomingContext(context.Background(), md)
	}
	_, admin, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := p2p.KeyV2(admin)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte("p-admin"), []byte("p-admin")}})
	cred, err := f.log.Add(f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("p-admin"), key, nil, nil}})
	if err != nil {
		t.Fatal(err)
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RoleAdmin), F: [][]byte{[]byte("p-admin"), nil}})
	member := f.person(t, "p-member", RoleMember, "")
	f.person(t, "p-other", RoleAdmin, "") // the network keeps an admin once p-admin's key goes
	a, m := in(f.session(t, admin)), in(f.session(t, member))
	if err := f.svc.Recheck(a); err != nil {
		t.Fatalf("admin: %v", err)
	}
	if err := f.svc.Recheck(m); status.Code(err) != codes.PermissionDenied {
		t.Errorf("member: %v", err)
	}
	if err := f.svc.Recheck(in("")); status.Code(err) != codes.Unauthenticated {
		t.Errorf("no session: %v", err)
	}

	// Standing says who the caller is and whether it is an admin, for the run built-ins
	// that let a member read its own runs (RFC 0042, G23).
	if p, adm, err := f.svc.Standing(a); err != nil || p != "p-admin" || !adm {
		t.Errorf("admin standing: %q %v %v", p, adm, err)
	}
	if p, adm, err := f.svc.Standing(m); err != nil || p != "p-member" || adm {
		t.Errorf("member standing: %q %v %v", p, adm, err)
	}
	if _, _, err := f.svc.Standing(in("")); status.Code(err) != codes.Unauthenticated {
		t.Errorf("no session standing: %v", err)
	}

	// The admin's credential is revoked while its call runs.
	h := sha256.Sum256(cred)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindRevokeCredential, F: [][]byte{key, h[:]}})
	if err := f.svc.Recheck(a); status.Code(err) != codes.Unauthenticated {
		t.Errorf("revoked admin: %v", err)
	}

	off, err := New("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := off.Recheck(m); err != nil {
		t.Errorf("off: %v", err)
	}
	if p, adm, err := off.Standing(m); err != nil || p != "" || !adm {
		t.Errorf("off standing: %q %v %v", p, adm, err)
	}
}

// scopeRepos is the catalog the scope tests resolve a request's repo in.
type scopeRepos struct{ c *crawl.Catalog }

func scopeCatalog() scopeRepos {
	return scopeRepos{crawl.NewCatalog(
		lake.RepositoryRow{RepoID: "1", IdentityKey: "github.com/acme/x", DisplayName: "github.com/acme/x"},
		lake.RepositoryRow{RepoID: "2", IdentityKey: "github.com/acme/api", DisplayName: "github.com/acme/api"},
		lake.RepositoryRow{RepoID: "3", IdentityKey: "github.com/other/secret", DisplayName: "github.com/other/secret"},
		lake.RepositoryRow{RepoID: "4", IdentityKey: "gitlab.example.com/other/api", DisplayName: "gitlab.example.com/other/api"},
		lake.RepositoryRow{RepoID: "5", IdentityKey: "/srv/secret", DisplayName: "secret"},
	)}
}

// resolve is source.Server.ResolveRepo over the test catalog.
func (r scopeRepos) resolve(repo string) (id, key string, ok bool) {
	row, err := r.c.Find(repo)
	return row.RepoID, row.IdentityKey, err == nil
}

// A scoped role holds for the repository a request will reach, not for the text of its repo
// field: the glob is matched on the resolved identity key.
func TestScopedRoleMatchesResolvedRepo(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	sc := caller(t, f.session(t, f.person(t, "p3", RoleAdmin, "github.com/acme/*")))
	rpc := &transcode.Rpc{Backend: "identity", Method: identityv1.File_ahto_identity_v1_identity_proto.Services().ByName("IdentityService").Methods().ByName("AdmitWorkload"), Bindings: []transcode.Binding{{Verb: http.MethodPost}}}
	for repo, want := range map[string]codes.Code{
		"github.com/acme/x":           codes.OK,
		"github.com/acme/api":         codes.OK,
		"acme/x":                      codes.OK, // a name tail that resolves to one in-scope repo
		"github.com/acme/x@secret":    codes.PermissionDenied,
		"github.com/acme/x@other":     codes.PermissionDenied,
		"secret":                      codes.PermissionDenied, // ends one repo outside the glob
		"api":                         codes.PermissionDenied, // ends two repos: ambiguous
		"github.com/acme/unknown":     codes.PermissionDenied,
		"github.com/acme/x.git":       codes.OK, // the same repository, found by its name
		"https://github.com/acme/x":   codes.OK,
		"github.com/acme/../other/x":  codes.PermissionDenied,
		"GITHUB.COM/acme/x":           codes.OK,
		"github.com/acme/x/":          codes.OK,
		"git@github.com:acme/x.git":   codes.OK,
		"user@github.com/acme/secret": codes.PermissionDenied,
		"/srv/secret":                 codes.PermissionDenied,
	} {
		_, err := f.svc.Authorize(sc, rpc, &sourcev1.SyncRepositoryRequest{Repo: repo})
		if got := status.Code(err); got != want {
			t.Errorf("repo %q: %v, want %v", repo, got, want)
		}
	}
	// The call is served for the repository that was checked: its field is the repo's id.
	req := &sourcev1.SyncRepositoryRequest{Repo: "acme/x"}
	if _, err := f.svc.Authorize(sc, rpc, req); err != nil || req.GetRepo() != "1" {
		t.Errorf("an allowed call names %q (%v), want the id 1", req.GetRepo(), err)
	}
	f.svc.Resolve = nil
	if _, err := f.svc.Authorize(sc, rpc, &sourcev1.SyncRepositoryRequest{Repo: "github.com/acme/x"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("no resolver: %v, want a refusal", err)
	}
}

// A node outside authority.voters never holds a lease; its remote calls say so and name the
// voters, while a voter that cannot reach the authority keeps the lease text (issue 495).
func TestAuthorizeNonVoter(t *testing.T) {
	f := newFixture(t)
	g, _ := f.gateway(t)
	ping, ok := g.Lookup("base.Ping")
	if !ok {
		t.Fatal("no rpc base.Ping")
	}
	l := f.svc.lease.(*testLease)
	l.serving = false
	for _, c := range []struct {
		name     string
		nonVoter bool
		code     codes.Code
		want     string
	}{
		{"voter without lease", false, codes.Unavailable, "remote calls wait for its lease"},
		{"non-voter", true, codes.FailedPrecondition, "authority.voters"},
	} {
		l.nonVoter = c.nonVoter
		_, err := f.svc.Authorize(&protocol.Caller{}, ping, nil)
		if status.Code(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %v containing %q", c.name, err, c.code, c.want)
		}
	}
	l.nonVoter = true
	// Loopback never waits on a lease: it is refused for its missing session, not its lease.
	if _, err := f.svc.Authorize(&protocol.Caller{Loopback: true}, ping, nil); errors.Is(err, errNotVoter) || errors.Is(err, errLease) {
		t.Errorf("loopback on a non-voter: %v", err)
	}
	// With allow_remote a local browser sends no write token, so the gateway marks it
	// SocketLocal only (atlas/adr/0071): the lease check still lets it through.
	if _, err := f.svc.Authorize(&protocol.Caller{SocketLocal: true}, ping, nil); errors.Is(err, errNotVoter) || errors.Is(err, errLease) {
		t.Errorf("a caller on this machine's socket without the token, on a non-voter: %v", err)
	}
}

// With allow_remote on, a member's read follows the node's share list unless the caller is
// Loopback (the flag the write token hardens). A caller on this machine's socket without the
// token (SocketLocal only) is held to the list, for a repository and for ListRepositories; the
// same member with Loopback is not.
func TestMemberReadsLocalSocketFollowShares(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.Network = "acme"
	f.svc.Shares = p2p.NewShares([]p2p.Network{{ID: "acme", Share: []p2p.Share{{Repo: "github.com/acme/*", Access: "read"}}}})
	src := sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods()
	rpc := func(name string) *transcode.Rpc {
		return rpcOf(t, "source", src.ByName(protoreflect.Name(name)))
	}
	secret := f.session(t, f.person(t, "p1", RoleMember, ""))
	socket := caller(t, secret)
	socket.Loopback, socket.SocketLocal = false, true
	token := caller(t, secret)
	token.SocketLocal = true
	for _, c := range []struct {
		name string
		who  *protocol.Caller
		rpc  string
		req  proto.Message
		want codes.Code
	}{
		{"socket only, unshared repo", socket, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/other/secret"}, codes.PermissionDenied},
		{"socket only, shared repo", socket, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/acme/x"}, codes.OK},
		{"socket only, list repositories", socket, "ListRepositories", &sourcev1.ListRepositoriesRequest{}, codes.PermissionDenied},
		{"with token, unshared repo", token, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/other/secret"}, codes.OK},
		{"with token, list repositories", token, "ListRepositories", &sourcev1.ListRepositoriesRequest{}, codes.OK},
	} {
		if _, err := f.svc.Authorize(c.who, rpc(c.rpc), c.req); status.Code(err) != c.want {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	ctxOf := func(c *protocol.Caller) context.Context {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDSession, hex.EncodeToString(c.Session[:])))
		return protocol.WithCaller(ctx, c)
	}
	if f.svc.MayListRepositories(ctxOf(socket)) {
		t.Error("socket only: names visible")
	}
	if !f.svc.MayListRepositories(ctxOf(token)) {
		t.Error("with token: names hidden")
	}
}

// The build record names repositories, so the names go only to a caller who may list them:
// /healthz?verbose and GetInfo answer anonymous callers too. An anonymous caller of a
// sign-in gateway, a signed-in caller with no read grant and one with a scoped grant only
// see kinds, counts, times and outcomes; a member sees the names; a public gateway lists
// repositories to everyone, so it shows them too.
func TestBuildRecordNamesFollowListRepositories(t *testing.T) {
	f := newFixture(t)
	f.builds.Record("search_index", "acme/secret-repo", errors.New("boom"))
	f.builds.Record("search_index", "acme/other-repo", errors.New("boom"))
	_, url := f.gateway(t)
	member := f.session(t, f.person(t, "p1", RoleMember, ""))
	scoped := f.session(t, f.person(t, "p3", RoleAdmin, "github.com/acme/*"))
	none := f.session(t, f.person(t, "p4", 0, ""))
	const name = "acme/secret-repo"
	for _, c := range []struct {
		who    string
		cookie string
		names  bool
	}{{"anonymous", "", false}, {"no grant", none, false}, {"scoped only", scoped, false}, {"member", member, true}} {
		for _, path := range []string{"/healthz?verbose", "/v1/base/info"} {
			r := send(t, http.MethodGet, url+path, "", url, c.cookie)
			if path == "/v1/base/info" && !c.names {
				// GetInfo needs read on a sign-in gateway: refused to the rest, so it names nothing.
				if r.code == 200 || strings.Contains(r.body, name) {
					t.Errorf("%s %s: %d %s", c.who, path, r.code, r.body)
				}
				continue
			}
			if r.code != 200 || !strings.Contains(r.body, "search_index") || !strings.Contains(r.body, "other") {
				t.Fatalf("%s %s: %d %s", c.who, path, r.code, r.body)
			}
			// Without names the repositories are merged per kind: two repositories, one entry.
			if n := strings.Count(r.body, `"kind":"search_index"`) + strings.Count(r.body, `"kind": "search_index"`); !c.names && path == "/healthz?verbose" && n != 1 {
				t.Errorf("%s %s: %d search_index entries, want 1: %s", c.who, path, n, r.body)
			}
			if got := strings.Contains(r.body, name); got != c.names {
				t.Errorf("%s %s: names shown = %v, want %v: %s", c.who, path, got, c.names, r.body)
			}
		}
	}
	f.svc.Public = true
	for _, path := range []string{"/healthz?verbose", "/v1/base/info"} {
		if r := send(t, http.MethodGet, url+path, "", url, ""); r.code != 200 || !strings.Contains(r.body, name) {
			t.Errorf("public %s: %d %s", path, r.code, r.body)
		}
	}
}

// A member's read of a repository goes only as far as the node's share list (RFC 0034): a
// remote member reads a shared repository and not another, nor a call that spans them; an
// admin, a caller on this machine's socket and a scoped member grant are not held to it.
func TestMemberReadFollowsShares(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.Network = "acme"
	f.svc.Shares = p2p.NewShares([]p2p.Network{{ID: "acme", Share: []p2p.Share{{Repo: "github.com/acme/*", Access: "read"}}}})
	src := sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods()
	rpc := func(name string) *transcode.Rpc {
		return rpcOf(t, "source", src.ByName(protoreflect.Name(name)))
	}
	remote := func(c *protocol.Caller) *protocol.Caller { x := *c; x.Loopback = false; return &x }
	member := remote(caller(t, f.session(t, f.person(t, "p1", RoleMember, ""))))
	admin := remote(caller(t, f.session(t, f.person(t, "p2", RoleAdmin, ""))))
	scoped := remote(caller(t, f.session(t, f.person(t, "p3", RoleMember, "github.com/other/*"))))
	local := caller(t, f.session(t, f.person(t, "p4", RoleMember, "")))
	svc := func(f protoreflect.FileDescriptor, name string) protoreflect.MethodDescriptors {
		return f.Services().ByName(protoreflect.Name(name)).Methods()
	}
	task := svc(taskv1.File_ahto_task_v1_task_proto, "TaskService")
	fn := svc(functionv1.File_ahto_function_v1_service_proto, "FunctionService")
	dbg := svc(debugv1.File_ahto_debug_v1_debug_proto, "DebugService")
	mon := svc(monitorv1.File_ahto_monitor_v1_monitor_proto, "MonitorService")
	base := svc(basev1.File_ahto_base_v1_base_proto, "BaseService")
	idn := svc(identityv1.File_ahto_identity_v1_identity_proto, "IdentityService")
	other := func(backend string, ms protoreflect.MethodDescriptors, name string) *transcode.Rpc {
		return rpcOf(t, backend, ms.ByName(protoreflect.Name(name)))
	}
	// Reads that name no shared repository are refused to a remote member; a node-level read
	// from nodeReads, and a read that names shared repositories, are answered.
	for _, r := range []struct {
		name string
		rpc  *transcode.Rpc
		req  proto.Message
		want codes.Code
	}{
		{"task list shared repository_id", other("task", task, "ListTasks"), &taskv1.ListTasksRequest{RepositoryId: "github.com/acme/x"}, codes.OK},
		{"task list unshared repository_id", other("task", task, "ListTasks"), &taskv1.ListTasksRequest{RepositoryId: "github.com/other/secret"}, codes.PermissionDenied},
		{"task list no repository", other("task", task, "ListTasks"), &taskv1.ListTasksRequest{}, codes.PermissionDenied},
		{"task get", other("task", task, "GetTask"), &taskv1.GetTaskRequest{Id: "t1"}, codes.PermissionDenied},
		{"function get run", other("function", fn, "GetRun"), &functionv1.GetRunRequest{}, codes.PermissionDenied},
		{"debug list logs", other("debug", dbg, "ListLogs"), &debugv1.ListLogsRequest{}, codes.PermissionDenied},
		{"monitor get", other("monitor", mon, "GetMonitor"), &monitorv1.GetMonitorRequest{}, codes.PermissionDenied},
		{"source get sync job", rpc("GetSyncJob"), &sourcev1.GetSyncJobRequest{Id: "j1"}, codes.PermissionDenied},
		{"function call", other("function", fn, "Call"), &functionv1.CallRequest{Name: "loc"}, codes.PermissionDenied},
		{"function call repositories, one unshared", other("function", fn, "Call"), &functionv1.CallRequest{Name: "loc", Repositories: []string{"github.com/acme/x", "github.com/other/secret"}}, codes.PermissionDenied},
		{"base ping", other("base", base, "Ping"), &basev1.PingRequest{}, codes.OK},
		{"base info", other("base", base, "GetInfo"), &basev1.GetInfoRequest{}, codes.OK},
		{"base list services", other("base", base, "ListServices"), &basev1.ListServicesRequest{}, codes.OK},
		{"base watch status", other("base", base, "WatchStatus"), &basev1.WatchStatusRequest{}, codes.OK},
		{"identity authority status", other("identity", idn, "GetAuthorityStatus"), &identityv1.GetAuthorityStatusRequest{}, codes.OK},
		{"base check update", other("base", base, "CheckUpdate"), &basev1.CheckUpdateRequest{}, codes.PermissionDenied},
	} {
		if _, err := f.svc.Authorize(member, r.rpc, r.req); status.Code(err) != r.want {
			t.Errorf("member, %s: %v, want %v", r.name, err, r.want)
		}
		if r.want == codes.PermissionDenied && r.name != "function call" && r.name != "function call repositories, one unshared" && !strings.HasPrefix(r.name, "task list") && !strings.HasPrefix(r.name, "base check") {
			// The same calls are not held to the share list for these callers.
			for who, c := range map[string]*protocol.Caller{"admin": admin, "own socket": local} {
				if _, err := f.svc.Authorize(c, r.rpc, r.req); err != nil {
					t.Errorf("%s, %s: %v", who, r.name, err)
				}
			}
		}
	}
	// A call that names repositories is served for the ids that were checked, all of them.
	call := &functionv1.CallRequest{Name: "loc", Repositories: []string{"acme/x", "acme/api"}}
	if _, err := f.svc.Authorize(member, other("function", fn, "Call"), call); status.Code(err) != codes.PermissionDenied {
		t.Errorf("function call, shared repositories, member without runs.dispatch: %v", err)
	}
	list := &taskv1.ListTasksRequest{RepositoryId: "acme/x"}
	if _, err := f.svc.Authorize(member, other("task", task, "ListTasks"), list); err != nil || list.GetRepositoryId() != "1" {
		t.Errorf("task list names %q (%v), want the id 1", list.GetRepositoryId(), err)
	}
	// Admin and a caller on this machine's socket meet the task list too.
	for who, c := range map[string]*protocol.Caller{"admin": admin, "own socket": local} {
		if _, err := f.svc.Authorize(c, other("task", task, "ListTasks"), &taskv1.ListTasksRequest{}); err != nil {
			t.Errorf("%s, task list: %v", who, err)
		}
	}
	// The lease serves, so a remote caller is answered.
	for _, r := range []struct {
		name string
		c    *protocol.Caller
		rpc  string
		req  proto.Message
		want codes.Code
	}{
		{"member shared repo", member, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/acme/x"}, codes.OK},
		{"member shared repo by name tail", member, "GetTree", &sourcev1.GetTreeRequest{Repo: "acme/api"}, codes.OK},
		{"member unshared repo", member, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/other/secret"}, codes.PermissionDenied},
		{"member unknown repo", member, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/acme/nope"}, codes.PermissionDenied},
		{"member search without repo", member, "Search", &sourcev1.SearchRequest{}, codes.PermissionDenied},
		{"member search shared repo", member, "Search", &sourcev1.SearchRequest{Repo: "github.com/acme/x"}, codes.OK},
		{"member search unshared repo", member, "Search", &sourcev1.SearchRequest{Repo: "github.com/other/secret"}, codes.PermissionDenied},
		{"member list repositories", member, "ListRepositories", &sourcev1.ListRepositoriesRequest{}, codes.PermissionDenied},
		{"member free query", member, "RunQuery", &sourcev1.RunQueryRequest{}, codes.PermissionDenied},
		{"admin unshared repo", admin, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/other/secret"}, codes.OK},
		{"admin list repositories", admin, "ListRepositories", &sourcev1.ListRepositoriesRequest{}, codes.OK},
		{"own socket unshared repo", local, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/other/secret"}, codes.OK},
		{"own socket list repositories", local, "ListRepositories", &sourcev1.ListRepositoriesRequest{}, codes.OK},
		{"scoped member covered repo", scoped, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/other/secret"}, codes.OK},
		{"scoped member, no network-wide role", scoped, "GetTree", &sourcev1.GetTreeRequest{Repo: "github.com/acme/x"}, codes.PermissionDenied},
		{"scoped member list", scoped, "ListRepositories", &sourcev1.ListRepositoriesRequest{}, codes.PermissionDenied},
	} {
		_, err := f.svc.Authorize(r.c, rpc(r.rpc), r.req)
		if got := status.Code(err); got != r.want {
			t.Errorf("%s: %v, want %v", r.name, err, r.want)
		}
	}
	// The call is served for the repository that was checked: its field is the repo's id.
	req := &sourcev1.GetTreeRequest{Repo: "acme/x"}
	if _, err := f.svc.Authorize(member, rpc("GetTree"), req); err != nil || req.GetRepo() != "1" {
		t.Errorf("an allowed call names %q (%v), want the id 1", req.GetRepo(), err)
	}
	// No share list shares nothing; a share is gone once the list is swapped.
	f.svc.Shares.Set([]p2p.Network{{ID: "acme"}})
	if _, err := f.svc.Authorize(member, rpc("GetTree"), &sourcev1.GetTreeRequest{Repo: "github.com/acme/x"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("after the share is removed: %v", err)
	}
	f.svc.Shares = nil
	if _, err := f.svc.Authorize(member, rpc("GetTree"), &sourcev1.GetTreeRequest{Repo: "github.com/acme/x"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("nil shares: %v", err)
	}
	// Every call nodeReads names exists and needs read.
	for name := range nodeReads {
		var found bool
		for _, ms := range []protoreflect.MethodDescriptors{base, idn} {
			for i := 0; i < ms.Len(); i++ {
				found = found || ms.Get(i).FullName() == name
			}
		}
		if !found {
			t.Errorf("nodeReads names %s, which is no rpc", name)
		}
	}
	// Every call spansRepos names exists in the proto.
	for name := range spansRepos {
		if src.ByName(protoreflect.Name(name[strings.LastIndex(string(name), ".")+1:])) == nil {
			t.Errorf("spansRepos names %s, which is no rpc", name)
		}
	}
}

// The repository names of the build record (GetInfo, WatchStatus, /healthz?verbose) need what
// ListRepositories needs: an admin, or a member on this machine's own socket. A member from
// another machine, a scoped role and a caller with no session see none.
func TestBuildRecordNamesNeedListRepositories(t *testing.T) {
	f := newFixture(t)
	ctxOf := func(c *protocol.Caller, remote bool) context.Context {
		x := *c
		x.Loopback = !remote
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDSession, hex.EncodeToString(x.Session[:])))
		return protocol.WithCaller(ctx, &x)
	}
	// A backend (GetInfo, WatchStatus) sees the caller as gateway metadata, not as a Caller.
	meta := func(c *protocol.Caller, remote bool) context.Context {
		kv := []string{protocol.MDSession, hex.EncodeToString(c.Session[:])}
		if !remote {
			kv = append(kv, protocol.MDLoopback, "1")
		}
		return metadata.NewIncomingContext(t.Context(), metadata.Pairs(kv...))
	}
	member := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	admin := caller(t, f.session(t, f.person(t, "p2", RoleAdmin, "")))
	scoped := caller(t, f.session(t, f.person(t, "p3", RoleMember, "github.com/acme/*")))
	for _, c := range []struct {
		name   string
		who    *protocol.Caller
		remote bool
		want   bool
	}{
		{"admin remote", admin, true, true},
		{"admin own socket", admin, false, true},
		{"member own socket", member, false, true},
		{"member remote", member, true, false},
		{"scoped member remote", scoped, true, false},
	} {
		if got := f.svc.MayListRepositories(ctxOf(c.who, c.remote)); got != c.want {
			t.Errorf("%s: names visible = %v, want %v", c.name, got, c.want)
		}
		if got := f.svc.MayListRepositories(meta(c.who, c.remote)); got != c.want {
			t.Errorf("%s, backend metadata: names visible = %v, want %v", c.name, got, c.want)
		}
	}
	if f.svc.MayListRepositories(t.Context()) {
		t.Error("no session: names visible")
	}
	f.svc.Public = true
	if !f.svc.MayListRepositories(t.Context()) {
		t.Error("public gateway: names hidden")
	}
}

// A repository on never_share leaves the node by no role (RFC 0062): a wide share, a scoped grant
// whose glob matches it, a remote admin and a public visitor are all refused it, and the calls
// that span repositories with it. The owner on this machine reads it, and a repository off the
// list still follows the rules it did.
func TestNeverShareHoldsForEveryRole(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.Network = "acme"
	f.svc.Shares = p2p.NewShares([]p2p.Network{{ID: "acme", Share: []p2p.Share{{Repo: "*/*/*", Access: "read"}}}})
	src := sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods()
	rpc := func(name string) *transcode.Rpc { return rpcOf(t, "source", src.ByName(protoreflect.Name(name))) }
	remote := func(c *protocol.Caller) *protocol.Caller { x := *c; x.Loopback = false; return &x }
	member := remote(caller(t, f.session(t, f.person(t, "p1", RoleMember, ""))))
	admin := remote(caller(t, f.session(t, f.person(t, "p2", RoleAdmin, ""))))
	scoped := remote(caller(t, f.session(t, f.person(t, "p3", RoleMember, "github.com/other/*"))))
	owner := caller(t, f.session(t, f.person(t, "p4", RoleMember, "")))
	const secret = "github.com/other/secret"
	read := func(c *protocol.Caller, repo string) codes.Code {
		_, err := f.svc.Authorize(c, rpc("GetTree"), &sourcev1.GetTreeRequest{Repo: repo})
		return status.Code(err)
	}
	// Before the list the wide share, the scoped grant and the admin all reach it.
	for name, c := range map[string]*protocol.Caller{"member": member, "admin": admin, "scoped": scoped} {
		if got := read(c, secret); got != codes.OK {
			t.Fatalf("setup: %s reads the repository with no list: %v", name, got)
		}
	}
	if err := f.svc.Shares.SetNever([]string{"github.com/other/*"}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*protocol.Caller{"member": member, "admin": admin, "scoped": scoped} {
		if got := read(c, secret); got != codes.PermissionDenied {
			t.Errorf("%s reads a never_share repository: %v", name, got)
		}
		if got := read(c, "github.com/acme/x"); got != codes.OK && name != "scoped" {
			t.Errorf("%s: a repository off the list: %v", name, got)
		}
	}
	// A name the caller writes differently still resolves to the barred repository.
	if got := read(admin, "other/secret"); got != codes.PermissionDenied {
		t.Errorf("admin, by a short name: %v", got)
	}
	// The owner on this machine still reads it.
	if got := read(owner, secret); got != codes.OK {
		t.Errorf("owner on loopback: %v", got)
	}
	// A public visitor is held to the list too.
	f.svc.Public = true
	visitor := &protocol.Caller{SocketLocal: true} // not Loopback: a visitor behind the proxy
	get := rpc("GetTree")
	get.Bindings = []transcode.Binding{{Verb: http.MethodGet}}
	pub := func(repo string) codes.Code {
		_, err := f.svc.Authorize(visitor, get, &sourcev1.GetTreeRequest{Repo: repo})
		return status.Code(err)
	}
	if got := pub(secret); got != codes.PermissionDenied {
		t.Errorf("public visitor: %v", got)
	}
	if got := pub("github.com/acme/x"); got != codes.OK {
		t.Errorf("public visitor, repository off the list: %v", got)
	}
}

// neverFixture is a gateway whose lake holds the test catalog and bars github.com/other/*.
func neverFixture(t testing.TB) (f *fixture, rpc func(string) *transcode.Rpc, admin, owner, visitor *protocol.Caller) {
	t.Helper()
	f = newFixture(t)
	cat := scopeCatalog()
	f.svc.Resolve = cat.resolve
	f.svc.AnyRepoKey = cat.c.AnyKey
	f.svc.Network = "acme"
	f.svc.Shares = p2p.NewShares(nil)
	if err := f.svc.Shares.SetNever([]string{"github.com/other/*"}); err != nil {
		t.Fatal(err)
	}
	src := sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods()
	rpc = func(name string) *transcode.Rpc {
		r := rpcOf(t, "source", src.ByName(protoreflect.Name(name)))
		r.Bindings = []transcode.Binding{{Verb: http.MethodGet}}
		return r
	}
	x := *caller(t, f.session(t, f.person(t, "p2", RoleAdmin, "")))
	x.Loopback = false
	admin = &x
	owner = caller(t, f.session(t, f.person(t, "p4", RoleMember, "")))
	visitor = &protocol.Caller{SocketLocal: true}
	return f, rpc, admin, owner, visitor
}

// MayReadRepo decides which names GetPulls and WatchPulls answer for, and every message of the
// stream is judged by never_share (atlas/rfc/0071).
func TestMayReadRepo(t *testing.T) {
	f, rpc, admin, owner, visitor := neverFixture(t)
	f.svc.Public = true
	for name, c := range map[string]*protocol.Caller{"owner here": {Loopback: true}, "admin": admin, "owner signed in here": owner, "visitor": visitor} {
		ctx := protocol.WithCaller(t.Context(), c)
		mine := strings.HasPrefix(name, "owner")
		for repo, want := range map[string]bool{"github.com/acme/x": true, "github.com/other/secret": mine, "github.com/acme/unheld": mine} {
			if got := f.svc.MayReadRepo(ctx, repo, ""); got != want {
				t.Errorf("%s reads %s: %v, want %v", name, repo, got, want)
			}
		}
		// Renamed since the crawl: to a name the lake does not know, and to one never_share lists.
		for now, want := range map[string]bool{"github.com/acme/x": true, "github.com/acme/new": true, "github.com/other/secret": mine, "github.com/Other/Secret": mine, "github.com/other/unheld": mine} {
			if got := f.svc.MayReadRepo(ctx, "github.com/acme/x", now); got != want {
				t.Errorf("%s reads what is now %s: %v, want %v", name, now, got, want)
			}
		}
	}
	for _, c := range []*protocol.Caller{admin, visitor} {
		redact := f.svc.Redact(c, rpc("WatchPulls"))
		if redact == nil {
			t.Fatal("no redaction of WatchPulls for a call off this machine")
		}
		if err := redact(&sourcev1.WatchPullsResponse{Repo: "github.com/acme/x"}); err != nil {
			t.Errorf("a listed repository's message is refused: %v", err)
		}
		if err := redact(&sourcev1.WatchPullsResponse{Repo: "github.com/other/secret"}); err == nil {
			t.Error("a barred repository's message passes")
		}
	}
}

// The calls that answer across repositories are served to a remote admin, the phone and a public
// visitor while a never_share list is set, with the barred repositories taken out of the answer
// (atlas/rfc/0062, M2 of the review of #1732): one entry must not break the list, the snapshots
// feed or a search. The owner on this machine gets the whole answer.
func TestNeverShareFiltersAnswers(t *testing.T) {
	f, rpc, admin, owner, visitor := neverFixture(t)
	f.svc.Public = true
	repos := func() *sourcev1.ListRepositoriesResponse {
		return &sourcev1.ListRepositoriesResponse{Repositories: []*sourcev1.Repository{
			{Id: "1", IdentityKey: "github.com/acme/x"}, {Id: "3", IdentityKey: "github.com/other/secret"}, {Id: "2", IdentityKey: "github.com/acme/api"}}}
	}
	for name, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		for _, m := range []string{"ListRepositories", "WatchSnapshots", "ListFolders", "Search"} {
			var req proto.Message
			switch m {
			case "ListRepositories":
				req = &sourcev1.ListRepositoriesRequest{}
			case "WatchSnapshots":
				req = &sourcev1.WatchSnapshotsRequest{}
			case "ListFolders":
				req = &sourcev1.ListFoldersRequest{}
			case "Search":
				req = &sourcev1.SearchRequest{Text: "main"}
			}
			if _, err := f.svc.Authorize(c, rpc(m), req); err != nil {
				t.Errorf("%s: %s is refused while a never_share list is set: %v", name, m, err)
			}
		}
		out := repos()
		redact := f.svc.Redact(c, rpc("ListRepositories"))
		if redact == nil {
			t.Fatalf("%s: no redaction for a call off this machine", name)
		}
		if err := redact(out); err != nil {
			t.Errorf("%s: the list is refused: %v", name, err)
		}
		if len(out.Repositories) != 2 || out.Repositories[0].Id != "1" || out.Repositories[1].Id != "2" {
			t.Errorf("%s: list repositories kept %v, want ids 1 and 2", name, out.Repositories)
		}
		snaps := &sourcev1.WatchSnapshotsResponse{Repositories: []*sourcev1.RepositorySnapshot{{Repo: "3", Snapshot: "a"}, {Repo: "1", Snapshot: "b"}}}
		if err := f.svc.Redact(c, rpc("WatchSnapshots"))(snaps); err != nil {
			t.Errorf("WatchSnapshots is refused: %v", err)
		}
		if len(snaps.Repositories) != 1 || snaps.Repositories[0].Repo != "1" {
			t.Errorf("%s: snapshots kept %v", name, snaps.Repositories)
		}
		found := &sourcev1.SearchResponse{Groups: []*sourcev1.SearchGroup{{Hits: []*sourcev1.SearchHit{
			{Repo: "github.com/other/secret"}, {Repo: "github.com/acme/x"}}}}}
		if err := f.svc.Redact(c, rpc("Search"))(found); err != nil {
			t.Errorf("Search is refused: %v", err)
		}
		if hits := found.Groups[0].Hits; len(hits) != 1 || hits[0].Repo != "github.com/acme/x" {
			t.Errorf("%s: search kept %v", name, hits)
		}
	}
	if f.svc.Redact(owner, rpc("ListRepositories")) != nil {
		t.Error("the owner on loopback is redacted")
	}
	if _, err := f.svc.Authorize(owner, rpc("RunQuery"), &sourcev1.RunQueryRequest{Sql: "select 1"}); err != nil {
		t.Errorf("owner on loopback, RunQuery: %v", err)
	}
	// No list, no redaction, and the answer is not touched.
	if err := f.svc.Shares.SetNever(nil); err != nil {
		t.Fatal(err)
	}
	if f.svc.Redact(admin, rpc("ListRepositories")) != nil {
		t.Error("redaction with no list")
	}
}

// A read that leaves its repository empty means every repository (atlas/rfc/0062, M1 of the review
// of #1732): Search and its kin must not reach a barred one, and a free SQL query cannot be
// narrowed, so it is refused, but only while the lake holds a barred repository.
func TestNeverShareEmptyRepoReads(t *testing.T) {
	f, rpc, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	code := func(c *protocol.Caller, m string, req proto.Message) codes.Code {
		_, err := f.svc.Authorize(c, rpc(m), req)
		return status.Code(err)
	}
	for name, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		for m, req := range map[string]proto.Message{
			"RunQuery":    &sourcev1.RunQueryRequest{Sql: "select 1"},
			"StreamQuery": &sourcev1.StreamQueryRequest{Sql: "select 1"},
			"ListAuthors": &sourcev1.ListAuthorsRequest{}, // an answer with no repository to filter
			"GetActivity": &sourcev1.GetActivityRequest{},
		} {
			if got := code(c, m, req); got != codes.PermissionDenied {
				t.Errorf("%s: %s with no repository while the lake holds a barred one: %v", name, m, got)
			}
		}
		if got := code(c, "ListAuthors", &sourcev1.ListAuthorsRequest{Repo: "github.com/acme/x"}); got != codes.OK {
			t.Errorf("%s: ListAuthors of an allowed repository: %v", name, got)
		}
		if got := code(c, "ListAuthors", &sourcev1.ListAuthorsRequest{Repo: "github.com/other/secret"}); got != codes.PermissionDenied {
			t.Errorf("%s: ListAuthors of a barred repository: %v", name, got)
		}
	}
	// The same entry with nothing barred in the lake costs a caller nothing.
	f.svc.AnyRepoKey = func(string, func(string) bool) bool { return false }
	for name, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		for m, req := range map[string]proto.Message{
			"RunQuery":    &sourcev1.RunQueryRequest{Sql: "select 1"},
			"ListAuthors": &sourcev1.ListAuthorsRequest{},
		} {
			if got := code(c, m, req); got != codes.OK {
				t.Errorf("%s: %s with a list that bars nothing in the lake: %v", name, m, got)
			}
		}
	}
}

// Task reads follow the repository of the task (review of #1732, round 2): a request that names a
// task of a barred repository is refused, a tree, a late list and a history are filtered by the
// task a row holds or names, and a watch of every task, which has nothing to filter, is refused.
func TestNeverShareTaskReads(t *testing.T) {
	f, _, admin, owner, _ := neverFixture(t)
	repoOf := map[string]string{"t1": "1", "t3": "3", "t0": ""} // task id -> repository id
	f.svc.TaskRepo = func(id string) (string, bool) { r, ok := repoOf[id]; return r, ok }
	tm := taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods()
	rpc := func(name string) *transcode.Rpc {
		r := rpcOf(t, "task", tm.ByName(protoreflect.Name(name)))
		r.Bindings = []transcode.Binding{{Verb: http.MethodGet}}
		return r
	}
	code := func(c *protocol.Caller, m string, req proto.Message) codes.Code {
		_, err := f.svc.Authorize(c, rpc(m), req)
		return status.Code(err)
	}
	for m, req := range map[string]proto.Message{
		"GetTask":     &taskv1.GetTaskRequest{Id: "t3"},
		"GetTree":     &taskv1.GetTreeRequest{Id: "t3"},
		"ListHistory": &taskv1.ListHistoryRequest{TaskId: "t3"},
		"ListLate":    &taskv1.ListLateRequest{RootId: "t3"},
		"WatchTasks":  &taskv1.WatchTasksRequest{TaskId: "t3"},
	} {
		if got := code(admin, m, req); got != codes.PermissionDenied {
			t.Errorf("%s of a barred task: %v", m, got)
		}
		if got := code(owner, m, req); got != codes.OK {
			t.Errorf("%s of a barred task by the owner: %v", m, got)
		}
	}
	if got := code(admin, "GetTask", &taskv1.GetTaskRequest{Id: "t1"}); got != codes.OK {
		t.Errorf("GetTask of an allowed task: %v", got)
	}
	if got := code(admin, "GetTask", &taskv1.GetTaskRequest{Id: "t0"}); got != codes.OK {
		t.Errorf("GetTask of a task with no repository: %v", got)
	}
	// Whole-tree reads are served and filtered; a watch of every task cannot be filtered.
	for _, m := range []string{"GetTree", "ListLate"} {
		if got := code(admin, m, map[string]proto.Message{"GetTree": &taskv1.GetTreeRequest{}, "ListLate": &taskv1.ListLateRequest{}}[m]); got != codes.OK {
			t.Errorf("%s from the root: %v", m, got)
		}
	}
	if got := code(admin, "ListHistory", &taskv1.ListHistoryRequest{}); got != codes.OK {
		t.Errorf("ListHistory of everything: %v", got)
	}
	if got := code(admin, "WatchTasks", &taskv1.WatchTasksRequest{}); got != codes.PermissionDenied {
		t.Errorf("WatchTasks of every task: %v", got)
	}
	tree := &taskv1.GetTreeResponse{Nodes: []*taskv1.TreeNode{
		{Task: &taskv1.Task{Id: "t1", RepositoryId: "1"}}, {Task: &taskv1.Task{Id: "t3", RepositoryId: "3"}}, {Task: &taskv1.Task{Id: "t0"}}}}
	if err := f.svc.Redact(admin, rpc("GetTree"))(tree); err != nil {
		t.Errorf("GetTree is refused: %v", err)
	}
	if len(tree.Nodes) != 2 || tree.Nodes[0].Task.Id != "t1" || tree.Nodes[1].Task.Id != "t0" {
		t.Errorf("tree kept %v", tree.Nodes)
	}
	late := &taskv1.ListLateResponse{Tasks: []*taskv1.Miss{{Task: &taskv1.Task{Id: "t3", RepositoryId: "3"}}, {Task: &taskv1.Task{Id: "t1", RepositoryId: "1"}}}}
	if err := f.svc.Redact(admin, rpc("ListLate"))(late); err != nil {
		t.Errorf("ListLate is refused: %v", err)
	}
	if len(late.Tasks) != 1 || late.Tasks[0].Task.Id != "t1" {
		t.Errorf("late kept %v", late.Tasks)
	}
	hist := &taskv1.ListHistoryResponse{Ops: []*taskv1.Op{{TaskId: "t3"}, {TaskId: "t1"}}}
	if err := f.svc.Redact(admin, rpc("ListHistory"))(hist); err != nil {
		t.Errorf("ListHistory is refused: %v", err)
	}
	if len(hist.Ops) != 1 || hist.Ops[0].TaskId != "t1" {
		t.Errorf("history kept %v", hist.Ops)
	}
}

// What a running service said is judged by the repository of its build. While there is a list, a
// record that names none, or one the lake no longer holds, is held back from a caller off this
// machine (atlas/rfc/0062).
func TestNeverShareDebugRecords(t *testing.T) {
	f, _, admin, owner, _ := neverFixture(t)
	methods := debugv1.File_ahto_debug_v1_debug_proto.Services().ByName("DebugService").Methods()
	edit := func(c *protocol.Caller, method string) func(proto.Message) error {
		return f.svc.Redact(c, readRPC(t, "debug", methods.ByName(protoreflect.Name(method))))
	}
	// "1" is held and open, "3" is on the list, "99" is gone from the lake. A build can be from none,
	// and its commit can be in more than one.
	for _, from := range [][]string{{"1"}, {"3"}, {"99"}, nil, {"1", "3"}, {"3", "1"}, {"1", "99"}, {"1", "1"}} {
		open := len(from) > 0 && !slices.ContainsFunc(from, func(r string) bool { return r != "1" })
		crashes := &debugv1.ListCrashesResponse{Crashes: []*debugv1.CrashSummary{{Id: "a", Panic: "boom", BuiltFrom: from}}}
		if err := edit(admin, "ListCrashes")(crashes); err != nil || (len(crashes.Crashes) == 1) != open {
			t.Errorf("built from %q: crashes %v, %v", from, crashes.Crashes, err)
		}
		crash := &debugv1.GetCrashResponse{Summary: &debugv1.CrashSummary{BuiltFrom: from}, Raw: "panic: boom"}
		if err := edit(admin, "GetCrash")(crash); (err == nil) != open {
			t.Errorf("built from %q: one crash: %v", from, err)
		}
		logs := &debugv1.ListLogsResponse{Logs: []*debugv1.LogRecord{{Body: "boom", BuiltFrom: from}}}
		if err := edit(admin, "ListLogs")(logs); err != nil || (len(logs.Logs) == 1) != open {
			t.Errorf("built from %q: logs %v, %v", from, logs.Logs, err)
		}
		probes := &debugv1.ListProbesResponse{Probes: []*debugv1.Probe{{Id: "p", BuiltFrom: from}}}
		if err := edit(admin, "ListProbes")(probes); err != nil || (len(probes.Probes) == 1) != open {
			t.Errorf("built from %q: probes %v, %v", from, probes.Probes, err)
		}
		sites := &debugv1.GetProbeSitesResponse{File: "a.go", BuiltFrom: from}
		if err := edit(admin, "GetProbeSites")(sites); (err == nil) != open {
			t.Errorf("built from %q: probe sites: %v", from, err)
		}
		targets := &debugv1.ListTargetsResponse{Targets: []*debugv1.Target{{Builds: []*debugv1.Build{{Version: "v", BuiltFrom: from}}}}}
		if err := edit(admin, "ListTargets")(targets); err != nil || (len(targets.Targets) == 1) != open {
			t.Errorf("built from %q: a service of one build %v, %v", from, targets.Targets, err)
		}
		// A service with an open build too stays, with that build.
		two := &debugv1.ListTargetsResponse{Targets: []*debugv1.Target{{Builds: []*debugv1.Build{{BuiltFrom: from}, {BuiltFrom: []string{"1"}}}}}}
		if err := edit(admin, "ListTargets")(two); err != nil || len(two.Targets) != 1 || (len(two.Targets[0].Builds) == 2) != open {
			t.Errorf("built from %q: a service of two builds %v, %v", from, two.Targets, err)
		}
		// One span or one log of another build holds back the whole trace.
		for name, tr := range map[string]*debugv1.GetTraceResponse{
			"span": {Summary: &debugv1.TraceSummary{BuiltFrom: []string{"1"}}, Spans: []*debugv1.Span{{BuiltFrom: []string{"1"}}, {BuiltFrom: from}}},
			"log":  {Summary: &debugv1.TraceSummary{BuiltFrom: []string{"1"}}, Spans: []*debugv1.Span{{BuiltFrom: []string{"1"}}}, Logs: []*debugv1.LogRecord{{BuiltFrom: from}}},
		} {
			err := edit(admin, "GetTrace")(tr)
			if (err == nil) != open || open && (len(tr.Spans) == 0 || name == "log" && len(tr.Logs) != 1 || name == "span" && len(tr.Spans) != 2) {
				t.Errorf("built from %q: trace by %s: %v %v", from, name, tr, err)
			}
		}
		// The error message of a summary is judged by the build it came from.
		found := &debugv1.FindTracesResponse{Traces: []*debugv1.TraceSummary{{BuiltFrom: []string{"1"}, ErrorMessage: "boom", ErrorBuiltFrom: from}}}
		if err := edit(admin, "FindTraces")(found); err != nil || (len(found.Traces) == 1) != open {
			t.Errorf("error built from %q: traces %v, %v", from, found.Traces, err)
		}
	}
	ok := &debugv1.FindTracesResponse{Traces: []*debugv1.TraceSummary{{BuiltFrom: []string{"1"}}}}
	if err := edit(admin, "FindTraces")(ok); err != nil || len(ok.Traces) != 1 {
		t.Errorf("a summary with no error: %v, %v", ok.Traces, err)
	}
	if edit(owner, "ListCrashes") != nil {
		t.Error("the owner on loopback is redacted")
	}
	if err := f.svc.Shares.SetNever(nil); err != nil {
		t.Fatal(err)
	}
	if edit(admin, "ListCrashes") != nil {
		t.Error("redaction with no list")
	}
}

// A list set while a stream is open holds for what the stream sends next, whether or not there
// was one when it opened (atlas/rfc/0062).
func TestNeverShareOpenStream(t *testing.T) {
	for name, before := range map[string][]string{"no list": nil, "another entry": {"github.com/nobody/*"}} {
		f, rpc, admin, _, _ := neverFixture(t)
		if err := f.svc.Shares.SetNever(before); err != nil {
			t.Fatal(err)
		}
		edit := f.svc.Redact(admin, rpc("WatchSnapshots"))
		if edit == nil {
			t.Fatalf("%s: a stream opened with no function", name)
		}
		send := func() []*sourcev1.RepositorySnapshot {
			m := &sourcev1.WatchSnapshotsResponse{Repositories: []*sourcev1.RepositorySnapshot{{Repo: "3"}, {Repo: "1"}}}
			if err := edit(m); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return m.Repositories
		}
		if got := send(); len(got) != 2 {
			t.Errorf("%s: before the list: %v", name, got)
		}
		if err := f.svc.Shares.SetNever([]string{"github.com/other/*"}); err != nil {
			t.Fatal(err)
		}
		if got := send(); len(got) != 1 || got[0].Repo != "1" {
			t.Errorf("%s: after the list was set: %v", name, got)
		}
		if err := f.svc.Shares.SetNever(nil); err != nil {
			t.Fatal(err)
		}
		if got := send(); len(got) != 2 {
			t.Errorf("%s: after the list was emptied: %v", name, got)
		}
	}
}
