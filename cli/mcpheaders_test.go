package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// mcpCall is a tools/call at the gateway's /mcp, with the session header when given.
func mcpCall(t *testing.T, base, session string) string {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"source_list_repositories","arguments":{}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set(protocol.SessionHeader, session)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

// ahto mcp-headers on a gateway with identity on signs in with the node's key, so an MCP
// call that "sign in first" refused goes through, and it keeps the session and reuses it.
func TestMCPHeadersSignsInAndReusesTheSession(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, _ *member, h http.Handler) {
		srv := httptest.NewUnstartedServer(h)
		var protocols http.Protocols
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true) // gRPC on a plain port, as the gateway serves it
		srv.Config.Protocols = &protocols
		srv.Start()
		defer srv.Close()
		addr := strings.TrimPrefix(srv.URL, "http://")
		cfg := Settings{P2P: p2p.Settings{Dir: identityDir, Networks: []p2p.Network{{ID: "acme"}}}}
		cache := filepath.Join(t.TempDir(), "state", "mcp-session")

		if out := mcpCall(t, srv.URL, ""); !strings.Contains(out, "sign in first") {
			t.Fatalf("a call with no session: %s", out)
		}
		first, err := mcpHeadersOn(ctx, cfg, dial(t, addr), addr, cache)
		if err != nil {
			t.Fatal(err)
		}
		s := first[protocol.SessionHeader]
		if len(s) != 64 || len(first) != 1 {
			t.Fatalf("headers %d keys, session %d chars", len(first), len(s))
		}
		if out := mcpCall(t, srv.URL, s); strings.Contains(out, "sign in first") || !strings.Contains(out, `"result"`) {
			t.Fatalf("a call with the session: %s", out)
		}
		if fi, err := os.Stat(cache); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("kept session: %v %v", fi, err)
		}

		again, err := mcpHeadersOn(ctx, cfg, dial(t, addr), addr, cache)
		if err != nil || again[protocol.SessionHeader] != s {
			t.Fatalf("second call did not reuse the session: %v", err)
		}

		// A session the gateway does not know is replaced, not sent.
		if err := os.WriteFile(cache, []byte(`{"addr":"`+addr+`","session":"`+strings.Repeat("ab", 32)+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		fresh, err := mcpHeadersOn(ctx, cfg, dial(t, addr), addr, cache)
		if err != nil || fresh[protocol.SessionHeader] == "" || fresh[protocol.SessionHeader] == strings.Repeat("ab", 32) {
			t.Fatalf("an unknown kept session: %v %v", fresh, err)
		}

		// A gateway that does not answer is an error that names the address and no secret.
		_, err = mcpHeadersOn(ctx, cfg, dial(t, "127.0.0.1:1"), "127.0.0.1:1", cache)
		if err == nil || strings.Contains(err.Error(), fresh[protocol.SessionHeader]) {
			t.Fatalf("unreachable gateway: %v", err)
		}
	})
}

func dial(t *testing.T, addr string) *grpc.ClientConn {
	t.Helper()
	c, err := gatewayConn(addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// With identity off the headers are the write token, or none, and no session is kept.
func TestMCPHeadersIdentityOff(t *testing.T) {
	off := stubConn{status.Error(codes.FailedPrecondition, "identity is off on this node")}
	cache := filepath.Join(t.TempDir(), "mcp-session")
	h, err := mcpHeadersOn(t.Context(), Settings{Protocol: protocol.Settings{WriteToken: "tok"}}, off, "127.0.0.1:1", cache)
	if err != nil || len(h) != 1 || h[protocol.WriteHeader] != "tok" {
		t.Fatalf("write token: %v %v", h, err)
	}
	if _, err := os.Stat(cache); err == nil {
		t.Fatal("a session was kept with identity off")
	}
	// A gateway open to remote callers mints its token as a loopback one does (ADR 0071),
	// and the headers carry the one kept under the data dir.
	t.Setenv("AHTO_WRITE_TOKEN", "")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	h, err = mcpHeadersOn(t.Context(), Settings{Protocol: protocol.Settings{AllowRemote: true}}, off, "127.0.0.1:1", "")
	if err != nil || len(h) != 1 || h[protocol.WriteHeader] == "" || h[protocol.WriteHeader] != lakedir.ReadWriteToken(lakedir.Default()) {
		t.Fatalf("allow_remote: %v %v", h, err)
	}
}

// A gateway that is not on this machine is refused, with no token minted.
func TestMCPHeadersRefusesARemoteGateway(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("AHTO_WRITE_TOKEN", "")
	if _, err := mcpHeaders(t.Context(), Settings{}, "ahto.example:8080", nil); err == nil {
		t.Fatal("a remote gateway was accepted")
	}
	if _, err := os.Stat(lakedir.DefaultWriteToken()); err == nil {
		t.Fatal("a write token was minted")
	}
}

// With --member the session is an agent credential of its own, admitted as a member: it reads
// (the MCP call goes through), it cannot invite (an owner call), it is made once and reused,
// and a key an owner removed is not admitted again.
var memberGrants = func() identity.AgentGrants { g, _ := identity.ParseAgentGrants("member"); return g }()

func TestMCPHeadersMemberCredential(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, _ *member, h http.Handler) {
		srv := httptest.NewUnstartedServer(h)
		var protocols http.Protocols
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		srv.Config.Protocols = &protocols
		srv.Start()
		defer srv.Close()
		addr := strings.TrimPrefix(srv.URL, "http://")
		cfg := Settings{P2P: p2p.Settings{Dir: identityDir, Networks: []p2p.Network{{ID: "acme"}}}}
		dir := t.TempDir()
		keyPath, cache := filepath.Join(dir, "agent-key"), filepath.Join(dir, "mcp-session-member")
		sign := func(ctx context.Context) (string, error) {
			return memberSession(ctx, cfg, dial(t, addr), addr, keyPath, memberGrants)
		}

		first, err := headersWith(ctx, cfg, dial(t, addr), addr, cache, sign)
		if err != nil {
			t.Fatal(err)
		}
		s := first[protocol.SessionHeader]
		if len(s) != 64 {
			t.Fatalf("session %q", s)
		}
		if fi, err := os.Stat(keyPath); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("agent key: %v %v", fi, err)
		}
		if out := mcpCall(t, srv.URL, s); strings.Contains(out, "sign in first") || !strings.Contains(out, `"result"`) {
			t.Fatalf("a member's read: %s", out)
		}
		_, err = identityv1.NewIdentityServiceClient(dial(t, addr)).CreateInvite(
			metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, s),
			&identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("a member invited: %v", err)
		}

		// Same key, new sign-in after the kept session is gone: no second member is made.
		key1, _ := os.ReadFile(keyPath)
		if err := os.Remove(cache); err != nil {
			t.Fatal(err)
		}
		again, err := headersWith(ctx, cfg, dial(t, addr), addr, cache, sign)
		if err != nil || again[protocol.SessionHeader] == "" {
			t.Fatalf("second sign-in: %v %v", again, err)
		}
		if key2, _ := os.ReadFile(keyPath); string(key1) != string(key2) {
			t.Fatal("the agent key was replaced")
		}

		// Several first calls at once (Claude Code may start more than one helper): one makes and
		// admits the key, the others find it, and none removes it.
		racing := filepath.Join(dir, "racing-key")
		const n = 4
		got := make(chan error, n)
		for range n {
			go func() {
				s, err := memberSession(ctx, cfg, dial(t, addr), addr, racing, memberGrants)
				if err == nil && s == "" {
					err = errors.New("no session")
				}
				got <- err
			}()
		}
		for range n {
			if err := <-got; err != nil {
				t.Fatalf("a concurrent first call: %v", err)
			}
		}
		if _, err := os.Stat(racing); err != nil {
			t.Fatalf("the key the winner admitted is gone: %v", err)
		}
		if _, err := memberSession(ctx, cfg, dial(t, addr), addr, racing, memberGrants); err != nil {
			t.Fatalf("the admitted key signs in: %v", err)
		}

		// A key the gateway does not know is refused, and the file stays (never re-admitted).
		other := filepath.Join(dir, "other-key")
		if _, _, err := p2p.LoadKey(other, true); err != nil {
			t.Fatal(err)
		}
		_, err = memberSession(ctx, cfg, dial(t, addr), addr, other, memberGrants)
		if err == nil || !strings.Contains(err.Error(), "removed") {
			t.Fatalf("an unknown agent key: %v", err)
		}
		if _, serr := os.Stat(other); serr != nil {
			t.Fatal("the refused key was deleted")
		}
	})
}

// With identity off the member credential makes nothing.
func TestMemberSessionIdentityOff(t *testing.T) {
	off := stubConn{status.Error(codes.FailedPrecondition, "identity is off on this node")}
	keyPath := filepath.Join(t.TempDir(), "agent-key")
	cfg := Settings{P2P: p2p.Settings{Dir: identityDir, Networks: []p2p.Network{{ID: "acme"}}}}
	s, err := memberSession(t.Context(), cfg, off, "127.0.0.1:1", keyPath, memberGrants)
	if err != nil || s != "" {
		t.Fatalf("%q %v", s, err)
	}
	if _, err := os.Stat(keyPath); err == nil {
		t.Fatal("an agent key was made with identity off")
	}
}

// signInOutcome is the one reading of a sign-in answer, for the owner and the member alike.
func TestSignInOutcome(t *testing.T) {
	for _, c := range []struct {
		err     error
		session string
		refused bool
		fails   bool
	}{
		{nil, "s", false, false},
		{status.Error(codes.FailedPrecondition, "off"), "", false, false},
		{status.Error(codes.Unimplemented, "off"), "", false, false},
		{status.Error(codes.Unavailable, "down"), "", false, true},
		{status.Error(codes.PermissionDenied, "no"), "", true, true},
	} {
		s := "s"
		if c.err != nil {
			s = ""
		}
		got, refused, err := signInOutcome(s, c.err)
		if got != c.session || refused != c.refused || (err != nil) != c.fails {
			t.Errorf("%v: %q %v %v", c.err, got, refused, err)
		}
	}
}

// toolNames is the tools tools/list shows the session.
func toolNames(t *testing.T, base, session string) string {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/mcp?tools=task,full",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set(protocol.SessionHeader, session)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

// The tasks preset admits a credential of its own with read and tasks.write: its tool list
// has the task writes a member's lacks, it still cannot invite, and its key and session are
// not the member's, so the two never share rights.
func TestMCPHeadersTasksCredential(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, _ *member, h http.Handler) {
		srv := httptest.NewUnstartedServer(h)
		var protocols http.Protocols
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		srv.Config.Protocols = &protocols
		srv.Start()
		defer srv.Close()
		addr := strings.TrimPrefix(srv.URL, "http://")
		cfg := Settings{P2P: p2p.Settings{Dir: identityDir, Networks: []p2p.Network{{ID: "acme"}}}}
		dir := t.TempDir()
		tasks, err := identity.ParseAgentGrants("tasks")
		if err != nil {
			t.Fatal(err)
		}
		mk, tk := filepath.Join(dir, "agent-key"), filepath.Join(dir, "agent-key-tasks")
		ms, err := memberSession(ctx, cfg, dial(t, addr), addr, mk, memberGrants)
		if err != nil || ms == "" {
			t.Fatalf("member: %q %v", ms, err)
		}
		ts, err := memberSession(ctx, cfg, dial(t, addr), addr, tk, tasks)
		if err != nil || ts == "" {
			t.Fatalf("tasks: %q %v", ts, err)
		}
		if ms == ts {
			t.Fatal("two credentials share a session")
		}
		m, tl := toolNames(t, srv.URL, ms), toolNames(t, srv.URL, ts)
		if strings.Contains(m, `"task_set_state"`) || !strings.Contains(tl, `"task_set_state"`) {
			t.Fatalf("member has the task write %v, tasks has it %v; tasks list: %.300s", strings.Contains(m, `"task_set_state"`), strings.Contains(tl, `"task_set_state"`), tl)
		}
		_, err = identityv1.NewIdentityServiceClient(dial(t, addr)).CreateInvite(
			metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, ts),
			&identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("a tasks credential invited: %v", err)
		}
	})
}

func TestAgentGrantsFlags(t *testing.T) {
	run := func(args ...string) (*identity.AgentGrants, error) {
		var got *identity.AgentGrants
		cmd := &ucli.Command{Name: "x", Flags: []ucli.Flag{memberFlag, grantsFlag}, Action: func(_ context.Context, c *ucli.Command) (err error) {
			got, err = agentGrantsOf(c)
			return err
		}}
		err := cmd.Run(t.Context(), append([]string{"x"}, args...))
		return got, err
	}
	for _, tc := range []struct {
		args []string
		key  string // "" is the node key; "!" an error
	}{
		{nil, ""}, {[]string{"--member"}, "member"}, {[]string{"--grants", "member"}, "member"},
		{[]string{"--grants", "tasks"}, "tasks"}, {[]string{"--grants", "tasks.write,read"}, "tasks"},
		{[]string{"--member", "--grants", "tasks"}, "!"}, {[]string{"--grants", "bogus"}, "!"}, {[]string{"--grants", "network.admin"}, "!"},
	} {
		g, err := run(tc.args...)
		switch {
		case tc.key == "!" && err == nil, tc.key != "!" && err != nil, tc.key == "" && g != nil, tc.key != "" && tc.key != "!" && (g == nil || g.Key != tc.key):
			t.Errorf("%v: %+v %v", tc.args, g, err)
		}
	}
	if _, err := run("--grants", "bogus"); err == nil || !strings.Contains(err.Error(), "member, tasks") || !strings.Contains(err.Error(), "tasks.write") {
		t.Errorf("an unknown value does not list the valid ones: %v", err)
	}
	if k, m := lakedir.AgentKey("tasks"), lakedir.DefaultAgentKey(); k == m || filepath.Base(k) != "agent-key-tasks" || filepath.Base(m) != "agent-key" ||
		filepath.Base(lakedir.AgentSession("tasks")) != "mcp-session-tasks" || filepath.Base(lakedir.DefaultMemberSession()) != "mcp-session-member" {
		t.Errorf("credential files: %q %q", k, m)
	}
}

// A machine with no network key (the CLI on a host, the gateway in a container) that asks a
// gateway with identity on for headers gets an error that says what to run, not a write
// token the gateway ignores; and a gateway with identity off still gets its write token.
func TestMCPHeadersWithoutAKeyNamesTheFix(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, _ *member, h http.Handler) {
		srv := httptest.NewUnstartedServer(h)
		var protocols http.Protocols
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		srv.Config.Protocols = &protocols
		srv.Start()
		defer srv.Close()
		addr := strings.TrimPrefix(srv.URL, "http://")
		t.Setenv("XDG_DATA_HOME", t.TempDir()) // an empty home: no config, no key
		for name, agent := range map[string]*identity.AgentGrants{"owner": nil, "member": &memberGrants} {
			hdr, err := mcpHeaders(ctx, Settings{}, addr, agent)
			if err == nil || len(hdr) != 0 || !strings.Contains(err.Error(), "--helper-prefix") || !strings.Contains(err.Error(), "asks for a sign-in") {
				t.Errorf("%s: %v, %v", name, hdr, err)
			}
		}
	})
}

// The run's credential (RFC 0030, issue 1253, chunk 3): a new member that holds read on the
// one repository and nothing network-wide, a different one per run, ended by its revoke, and
// none with identity off. The node's own key and session are not touched.
func TestRunCredential(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	held := liveKeys() // other tests may hold keys of their own
	serveIdentity(t, false, true, func(ctx context.Context, _ *member, h http.Handler) {
		srv := httptest.NewUnstartedServer(h)
		var protocols http.Protocols
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		srv.Config.Protocols = &protocols
		srv.Start()
		defer srv.Close()
		addr := strings.TrimPrefix(srv.URL, "http://")
		cfg := Settings{P2P: p2p.Settings{Dir: identityDir, Networks: []p2p.Network{{ID: "acme"}}}}
		resolve := func(repo string) (string, bool) { return "example.com/" + repo, repo == "acme/app" }
		mint := runCredential(cfg, dial(t, addr), addr, resolve)
		owner, err := localSession(ctx, cfg, dial(t, addr), addr)
		if err != nil || owner == "" {
			t.Fatalf("owner: %q %v", owner, err)
		}
		ic := identityv1.NewIdentityServiceClient(dial(t, addr))
		with := func(s string) context.Context {
			return metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, s)
		}

		s1, revoke1, err := mint(ctx, "acme/app", time.Hour)
		if err != nil || s1 == "" {
			t.Fatalf("credential: %q %v", s1, err)
		}
		got, err := ic.GetSession(with(s1), &identityv1.GetSessionRequest{})
		if err != nil {
			t.Fatal(err)
		}
		var res []string
		for _, g := range got.GetPerson().GetGrants() {
			res = append(res, g.GetResource()+"|"+strings.Join(g.GetGrants(), ","))
		}
		if len(res) != 1 || res[0] != "example.com/acme/app|read" {
			t.Fatalf("the credential holds %v, want read on example.com/acme/app only", res)
		}
		if _, err := ic.CreateInvite(with(s1), &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("the credential invited: %v", err)
		}
		if _, err := ic.GetSession(with(owner), &identityv1.GetSessionRequest{}); err != nil {
			t.Fatalf("the owner's session was touched: %v", err)
		}

		s2, revoke2, err := mint(ctx, "acme/app", time.Hour)
		if err != nil || s2 == "" || s2 == s1 {
			t.Fatalf("second run: %q %v, first %q", s2, err, s1)
		}

		revoke1(ctx)
		if _, err := ic.GetSession(with(s1), &identityv1.GetSessionRequest{}); err == nil {
			t.Fatal("the first credential still works after its revoke")
		}
		if _, err := ic.GetSession(with(s2), &identityv1.GetSessionRequest{}); err != nil {
			t.Fatalf("revoking one run ended the other: %v", err)
		}
		revoke2(ctx)
		if _, err := ic.GetSession(with(s2), &identityv1.GetSessionRequest{}); err == nil {
			t.Fatal("the second credential still works after its revoke")
		}
		if _, err := ic.GetSession(with(owner), &identityv1.GetSessionRequest{}); err != nil {
			t.Fatalf("the owner's session ended: %v", err)
		}

		if left, _ := os.ReadDir(runCredentialsDir()); len(left) != 0 {
			t.Fatalf("folders left after both revokes: %d", len(left))
		}
		if n := liveKeys(); n != held {
			t.Fatalf("%d run keys held after both revokes, %d before", n, held)
		}
		// A repository the gateway does not know gets no credential (and leaves none behind).
		if s, _, err := mint(ctx, "other/repo", time.Hour); err == nil || s != "" {
			t.Fatalf("unknown repository: %q %v", s, err)
		}
	})
}

// With identity off no credential is made: the pin is the only protection.
func TestRunCredentialIdentityOff(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	off := stubConn{status.Error(codes.FailedPrecondition, "identity is off on this node")}
	mint := runCredential(Settings{}, off, "127.0.0.1:1", func(string) (string, bool) { return "k", true })
	s, revoke, err := mint(t.Context(), "r", time.Hour)
	if err != nil || s != "" {
		t.Fatalf("identity off: %q %v", s, err)
	}
	revoke(t.Context())
}

// faultConn is a gateway connection that fails one call: the nth call of method, with err
// (cancel, when set, runs first: a run that is cancelled in the middle of the admit).
type faultConn struct {
	grpc.ClientConnInterface
	method string
	nth    int
	err    error
	cancel func()
	seen   map[string]int
	lost   bool // the call goes through, but its answer is lost: err comes back instead
}

func (c *faultConn) Invoke(ctx context.Context, method string, in, out any, opts ...grpc.CallOption) error {
	if c.seen == nil {
		c.seen = map[string]int{}
	}
	c.seen[method]++
	if strings.HasSuffix(method, "/"+c.method) && c.seen[method] == c.nth {
		if c.cancel != nil {
			c.cancel()
		}
		if c.lost {
			_ = c.ClientConnInterface.Invoke(ctx, method, in, out, opts...)
		}
		return c.err
	}
	return c.ClientConnInterface.Invoke(ctx, method, in, out, opts...)
}

// activePersons is the ids of the persons in force.
func activePersons(t *testing.T, ctx context.Context, cc grpc.ClientConnInterface, owner string) map[string]bool {
	t.Helper()
	r, err := identityv1.NewIdentityServiceClient(cc).ListPersons(metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, owner), &identityv1.ListPersonsRequest{PageSize: 200})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, p := range r.GetPersons() {
		if p.GetState() == identityv1.State_STATE_ACTIVE {
			out[p.GetId()] = true
		}
	}
	return out
}

// liveKeys counts the run keys the process holds a lock for.
func liveKeys() (n int) {
	liveRunKeys.Range(func(any, any) bool { n++; return true })
	return n
}

// A credential that fails half-way leaves no person with a grant: the sign-in after the
// join fails, the session lookup fails, or the run is cancelled in the middle of the admit.
// Each time the key's folder is gone too.
func TestRunCredentialFailsClean(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	held := liveKeys() // other tests may hold keys of their own
	serveIdentity(t, false, true, func(ctx context.Context, _ *member, h http.Handler) {
		srv := httptest.NewUnstartedServer(h)
		var protocols http.Protocols
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		srv.Config.Protocols = &protocols
		srv.Start()
		defer srv.Close()
		addr := strings.TrimPrefix(srv.URL, "http://")
		cfg := Settings{P2P: p2p.Settings{Dir: identityDir, Networks: []p2p.Network{{ID: "acme"}}}}
		resolve := func(string) (string, bool) { return "example.com/acme/app", true }
		owner, err := localSession(ctx, cfg, dial(t, addr), addr)
		if err != nil || owner == "" {
			t.Fatalf("owner: %q %v", owner, err)
		}
		before := activePersons(t, ctx, dial(t, addr), owner)
		boom := status.Error(codes.Internal, "boom")
		for _, c := range []struct {
			name           string
			method         string
			nth            int
			cancelMidAdmit bool
		}{
			{"the sign-in after the join fails", "VerifySignIn", 2, false}, // 1 is the owner's, 2 the new key's
			{"the session lookup fails", "GetSession", 1, false},
			{"the run is cancelled mid-admit", "VerifySignIn", 2, true},
			{"the scoping fails", "GrantRole", 1, false},
			{"the join's answer is lost after it happened", "AcceptInvite", 1, false},
		} {
			rctx, cancel := context.WithCancel(ctx)
			fc := &faultConn{ClientConnInterface: dial(t, addr), method: c.method, nth: c.nth, err: boom}
			fc.lost = c.method == "AcceptInvite"
			if c.cancelMidAdmit {
				fc.cancel, fc.err = cancel, context.Canceled
			}
			s, _, err := runCredential(cfg, fc, addr, resolve)(rctx, "acme/app", time.Hour)
			cancel()
			if err == nil || s != "" {
				t.Fatalf("%s: session %q, error %v", c.name, s, err)
			}
			if after := activePersons(t, ctx, dial(t, addr), owner); len(after) != len(before) {
				t.Errorf("%s: persons in force %v, were %v", c.name, after, before)
			}
			if left, _ := os.ReadDir(runCredentialsDir()); len(left) != 0 {
				t.Errorf("%s: %d key folders left", c.name, len(left))
			}
			if n := liveKeys(); n != held {
				t.Errorf("%s: %d run keys held, %d before", c.name, n, held)
			}
		}
	})
}

// A run killed with the gateway leaves its person and key folder; the next run's sweep
// revokes it and removes the folder. A run that lives (its lock is held) and a person that
// is no run credential (an agent member) are never touched.
func TestRunCredentialSweep(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	serveIdentity(t, false, true, func(ctx context.Context, _ *member, h http.Handler) {
		srv := httptest.NewUnstartedServer(h)
		var protocols http.Protocols
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		srv.Config.Protocols = &protocols
		srv.Start()
		defer srv.Close()
		addr := strings.TrimPrefix(srv.URL, "http://")
		cfg := Settings{P2P: p2p.Settings{Dir: identityDir, Networks: []p2p.Network{{ID: "acme"}}}}
		cc := dial(t, addr)
		mint := runCredential(cfg, cc, addr, func(string) (string, bool) { return "example.com/acme/app", true })
		ic := identityv1.NewIdentityServiceClient(cc)
		alive := func(s string) bool {
			_, err := ic.GetSession(metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, s), &identityv1.GetSessionRequest{})
			return err == nil
		}
		member, err := memberSession(ctx, cfg, cc, addr, filepath.Join(t.TempDir(), "agent-key"), memberGrants)
		if err != nil || member == "" {
			t.Fatalf("member: %q %v", member, err)
		}
		living, _, err := mint(ctx, "acme/app", time.Hour)
		if err != nil || living == "" {
			t.Fatal(err)
		}
		// A run killed after its credential was made: the same steps, then the lock goes.
		_, self, _ := nodeKey(cfg)
		rc, err := newRunKey()
		if err != nil {
			t.Fatal(err)
		}
		read, _ := identity.ParseAgentGrants("member")
		orphan, err := admitAgentKey(ctx, cfg, cc, addr, rc.keyPath(), self, read)
		if err != nil || orphan == "" {
			t.Fatalf("orphan: %q %v", orphan, err)
		}
		rc.release()
		if !alive(orphan) {
			t.Fatal("the orphan was not admitted")
		}
		// Make the old race certain: collect garbage (twice, and let finalizers run) so a lock
		// that only the run's dropped revoke func held would be closed before the sweep.
		for range 2 {
			runtime.GC()
			time.Sleep(50 * time.Millisecond)
		}
		fresh, revokeFresh, err := mint(ctx, "acme/app", time.Hour)
		if err != nil || fresh == "" {
			t.Fatal(err)
		}
		if alive(orphan) {
			t.Error("the orphan's person was not revoked by the sweep")
		}
		if _, err := os.Stat(rc.dir); err == nil {
			t.Error("the orphan's key folder is still there")
		}
		if !alive(living) || !alive(member) || !alive(fresh) {
			t.Error("a live run, the agent member or the new run was swept")
		}
		revokeFresh(ctx)
	})
}

// repoKey answers the identity key of a ResolveRepo, which answers (id, key, ok).
func TestRepoKey(t *testing.T) {
	k, ok := repoKey(func(r string) (string, string, bool) { return "id-" + r, "host/" + r, r == "a" })("a")
	if k != "host/a" || !ok {
		t.Errorf("%q %v", k, ok)
	}
	if _, ok := repoKey(func(string) (string, string, bool) { return "", "", false })("b"); ok {
		t.Error("an unknown repository resolved")
	}
}

// sandboxMCP gives a run ahto's MCP only through a plain http loopback gateway with a
// repository resolver; anything else leaves the base empty and the run is refused.
func TestSandboxMCPBase(t *testing.T) {
	resolve := func(string) (string, string, bool) { return "id", "key", true }
	var on, tls, remote, noResolve Settings
	on.Protocol.Listen, tls.Protocol.Listen, remote.Protocol.Listen, noResolve.Protocol.Listen = "127.0.0.1:8088", "127.0.0.1:8088", "192.0.2.1:8088", "127.0.0.1:8088"
	tls.Protocol.TLS.CertFile = "cert.pem"
	if base, mint := sandboxMCP(on, resolve); base != "http://127.0.0.1:8088" || mint == nil {
		t.Errorf("loopback: base %q", base)
	}
	if base, mint := sandboxMCP(Settings{Protocol: on.Protocol}, resolve); base == "" || mint == nil {
		t.Errorf("same listen: base %q", base)
	}
	for name, got := range map[string]string{
		"tls":        func() string { b, _ := sandboxMCP(tls, resolve); return b }(),
		"remote":     func() string { b, _ := sandboxMCP(remote, resolve); return b }(),
		"no resolve": func() string { b, _ := sandboxMCP(noResolve, nil); return b }(),
	} {
		if got != "" {
			t.Errorf("%s: base %q, want none", name, got)
		}
	}
}

// getSessionConn answers GetSession with sess (or err), as a gateway would.
type getSessionConn struct {
	grpc.ClientConnInterface
	sess *identityv1.Session
	err  error
}

func (c getSessionConn) Invoke(_ context.Context, _ string, _, reply any, _ ...grpc.CallOption) error {
	if c.err != nil {
		return c.err
	}
	proto.Merge(reply.(proto.Message), &identityv1.GetSessionResponse{Session: c.sess})
	return nil
}

// GetSession answers OK for a session idle past its limit, so liveSession reads the answer:
// an idle one is replaced by a new sign-in, a live one is kept, identity off is "".
func TestLiveSessionIdle(t *testing.T) {
	addr := "127.0.0.1:8080"
	kept := strings.Repeat("ab", 32)
	fresh := strings.Repeat("cd", 32)
	past, future := timestamppb.New(time.Now().Add(-time.Hour)), timestamppb.New(time.Now().Add(time.Hour))
	for _, tc := range []struct {
		name string
		conn getSessionConn
		want string
	}{
		{"idle past its limit", getSessionConn{sess: &identityv1.Session{IdleExpiresAt: past}}, fresh},
		{"needs reauth", getSessionConn{sess: &identityv1.Session{NeedsReauth: true, IdleExpiresAt: future}}, fresh},
		{"live", getSessionConn{sess: &identityv1.Session{IdleExpiresAt: future}}, kept},
		{"no idle limit", getSessionConn{sess: &identityv1.Session{}}, kept},
		{"identity off", getSessionConn{err: status.Error(codes.FailedPrecondition, "off")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := filepath.Join(t.TempDir(), "mcp-session")
			if err := os.WriteFile(cache, []byte(`{"addr":"`+addr+`","session":"`+kept+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := liveSession(t.Context(), tc.conn, addr, cache, func(context.Context) (string, error) { return fresh, nil })
			if err != nil || got != tc.want {
				t.Fatalf("liveSession = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	unavailable := getSessionConn{err: status.Error(codes.Unavailable, "down")}
	cache := filepath.Join(t.TempDir(), "mcp-session")
	_ = os.WriteFile(cache, []byte(`{"addr":"`+addr+`","session":"`+kept+`"}`), 0o600)
	if _, err := liveSession(t.Context(), unavailable, addr, cache, func(context.Context) (string, error) { return fresh, nil }); err == nil {
		t.Fatal("an unavailable gateway must be an error")
	}
}

// recordConn answers GetSession with an idle session (id "old") and counts the RevokeSession
// calls, with the session each was made under.
type recordConn struct {
	grpc.ClientConnInterface
	revokeErr error
	revoked   []string // "<ended id> by <session>"
}

func (c *recordConn) Invoke(ctx context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	switch {
	case strings.HasSuffix(method, "/GetSession"):
		proto.Merge(reply.(proto.Message), &identityv1.GetSessionResponse{Session: &identityv1.Session{Id: "old", NeedsReauth: true}})
	case strings.HasSuffix(method, "/RevokeSession"):
		md, _ := metadata.FromOutgoingContext(ctx)
		c.revoked = append(c.revoked, args.(*identityv1.RevokeSessionRequest).GetId()+" by "+strings.Join(md.Get(protocol.SessionHeader), ","))
		return c.revokeErr
	}
	return nil
}

// A sign-in that replaces an idle kept session ends that session, so sessions do not pile up
// per key; a failed end does not fail the sign-in; a live kept session is not touched.
func TestLiveSessionEndsTheSessionItReplaces(t *testing.T) {
	addr := "127.0.0.1:8080"
	kept, fresh := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	sign := func(context.Context) (string, error) { return fresh, nil }
	for name, tc := range map[string]struct {
		revokeErr error
		want      []string
	}{
		"ends the replaced session":  {nil, []string{"old by " + fresh}},
		"a failed end is no failure": {status.Error(codes.PermissionDenied, "no"), []string{"old by " + fresh}},
	} {
		t.Run(name, func(t *testing.T) {
			cache := filepath.Join(t.TempDir(), "mcp-session")
			if err := os.WriteFile(cache, []byte(`{"addr":"`+addr+`","session":"`+kept+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			conn := &recordConn{revokeErr: tc.revokeErr}
			got, err := liveSession(t.Context(), conn, addr, cache, sign)
			if err != nil || got != fresh {
				t.Fatalf("liveSession = %q, %v; want the new session", got, err)
			}
			if strings.Join(conn.revoked, ";") != strings.Join(tc.want, ";") {
				t.Fatalf("ended %v, want %v", conn.revoked, tc.want)
			}
			if b, _ := os.ReadFile(cache); !strings.Contains(string(b), fresh) {
				t.Fatalf("the new session was not kept: %s", b)
			}
		})
	}
	// No kept session: nothing is known to end.
	conn := &recordConn{}
	if _, err := liveSession(t.Context(), conn, addr, filepath.Join(t.TempDir(), "none"), sign); err != nil || len(conn.revoked) != 0 {
		t.Fatalf("no kept session: %v, ended %v", err, conn.revoked)
	}
}
