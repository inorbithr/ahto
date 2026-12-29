package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// hostSide is a machine that has an owner key file and no network key, next to a gateway
// "in a container" (the in-process node that holds the network): its own empty config and data
// folders, and an owner key file with the pin of the gateway.
type hostSide struct {
	srv       *httptest.Server
	addr      string
	cfg       Settings
	pin       hostAdmit // the owner key file and the gateway's peer id and network fingerprint, as given from outside
	ownerFile string
	session   func(file string) string // a session the key in file signs in with, at the gateway
}

// newHostSide binds a new key as ownerRole at the gateway (invited by the node's own key) and
// keeps it as the owner key file of a machine with no other key.
func newHostSide(t *testing.T, ctx context.Context, m *member, h http.Handler, ownerRole identityv1.Role) *hostSide {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	aud, err := identity.AudienceHTTP(ctx, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	node, err := identity.SignInHTTP(ctx, srv.URL, m.key, "", aud)
	if err != nil {
		t.Fatal(err)
	}
	var inv identityv1.CreateInviteResponse
	if _, err := identity.CallJSON(ctx, http.MethodPost, srv.URL+"/v1/identity/invites", node, &identityv1.CreateInviteRequest{Role: ownerRole}, &inv); err != nil {
		t.Fatal(err)
	}
	var ch identityv1.CreateSignInChallengeResponse
	if _, err := identity.CallJSON(ctx, http.MethodPost, srv.URL+"/v1/identity/signin/challenge", "", &identityv1.CreateSignInChallengeRequest{}, &ch); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(t.TempDir(), "owner.key")
	if _, err := joinHostAgent(t.Context(), srv.URL, owner, inv.GetToken(), hostAdmit{peer: aud, network: ch.GetNetworkFingerprint()}); err != nil {
		t.Fatal(err)
	}
	var cfg Settings // the owner key is not a setting here: it is given to setup once
	return &hostSide{srv: srv, addr: strings.TrimPrefix(srv.URL, "http://"), cfg: cfg, ownerFile: owner,
		pin: hostAdmit{ownerKeyFile: owner, peer: aud, network: ch.GetNetworkFingerprint()},
		session: func(file string) string {
			t.Helper()
			s, err := signInRemote(ctx, srv.URL, file, aud)
			if err != nil {
				t.Fatalf("sign in with %s: %v", filepath.Base(file), err)
			}
			return s
		}}
}

func (h *hostSide) who(ctx context.Context, t *testing.T, session string) *identityv1.GetSessionResponse {
	t.Helper()
	var got identityv1.GetSessionResponse
	if _, err := identity.CallJSON(ctx, http.MethodGet, h.srv.URL+"/v1/identity/session", session, nil, &got); err != nil {
		t.Fatal(err)
	}
	return &got
}

// A machine with only an owner key file given to setup, next to a gateway that runs elsewhere: ahto setup
// admits the agent's own key (owner key signs in once, to invite), and mcp-headers then signs in
// with that key and never with the owner's: the session is the agent's person and credential,
// reads only, and no key or session secret is printed (ADR 0062, 2026-12-18).
func TestHostAgentKeyAdmittedByTheOwnerKey(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		hs := newHostSide(t, ctx, m, h, identityv1.Role_ROLE_ADMIN)
		var said bytes.Buffer
		say := func(f string, a ...any) { _, _ = said.WriteString(strings.TrimSpace(fmt.Sprintf(f, a...)) + "\n") }

		// Before setup: no key kept, the old error.
		if _, err := mcpHeaders(ctx, hs.cfg, hs.addr, &memberGrants); err == nil || !strings.Contains(err.Error(), "asks for a sign-in") {
			t.Fatalf("before setup: %v", err)
		}
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, say); err != nil {
			t.Fatal(err)
		}
		file, err := hostAgentKeyFile("http://"+hs.addr, &memberGrants)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{file, identity.SessionFile(file), identity.PeerFile(file)} {
			if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s: %v %v", filepath.Base(f), fi, err)
			}
		}
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, say); err != nil || strings.Count(said.String(), "admitted") != 1 || !strings.Contains(said.String(), "is kept") {
			t.Fatalf("a second setup must keep the key: %q", said.String())
		}

		hdr, err := mcpHeaders(ctx, hs.cfg, hs.addr, &memberGrants)
		if err != nil {
			t.Fatal(err)
		}
		agent := hdr[protocol.SessionHeader]
		if len(agent) != 64 || len(hdr) != 1 {
			t.Fatalf("headers: %d keys, session %d chars", len(hdr), len(agent))
		}
		owner := hs.session(hs.ownerFile)
		got, ownerWho := hs.who(ctx, t, agent), hs.who(ctx, t, owner)
		if got.GetPerson().GetId() == "" || got.GetPerson().GetId() == ownerWho.GetPerson().GetId() || got.GetSession().GetCredentialId() == ownerWho.GetSession().GetCredentialId() {
			t.Fatalf("the agent's session is the owner's: person %q credential %q", got.GetPerson().GetId(), got.GetSession().GetCredentialId())
		}
		if out := mcpCall(t, hs.srv.URL, agent); strings.Contains(out, "sign in first") || !strings.Contains(out, `"result"`) {
			t.Fatalf("the agent's read: %s", out)
		}
		var inv identityv1.CreateInviteResponse
		_, err = identity.CallJSON(ctx, http.MethodPost, hs.srv.URL+"/v1/identity/invites", agent, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER}, &inv)
		var se *identity.StatusError
		if !errors.As(err, &se) || se.Status != http.StatusForbidden {
			t.Fatalf("the agent invited someone: %v", err)
		}
		// The kept session is reused while the gateway holds it.
		if again, err := mcpHeaders(ctx, hs.cfg, hs.addr, &memberGrants); err != nil || again[protocol.SessionHeader] != agent {
			t.Fatalf("second call: %v", err)
		}
		// A tasks role is another key of its own, not the member's.
		tasks, _ := identity.ParseAgentGrants("tasks")
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &tasks, hs.pin, say); err != nil {
			t.Fatal(err)
		}
		if tf, _ := hostAgentKeyFile("http://"+hs.addr, &tasks); tf == file || !fileExists(tf) {
			t.Fatalf("tasks key file %s", tf)
		}

		// Nothing printed holds a secret: not the sessions, not either key.
		keys := [][]byte{mustRead(t, file), mustRead(t, hs.ownerFile)}
		for _, secret := range [][]byte{[]byte(agent), []byte(owner), keys[0], keys[1]} {
			if len(bytes.TrimSpace(secret)) > 0 && bytes.Contains(said.Bytes(), bytes.TrimSpace(secret)) {
				t.Fatalf("setup printed a secret: %q", said.String())
			}
		}
	})
}

// A key the gateway no longer knows (an owner removed the agent) is a plain error that names
// the file, never a fresh admission and never the owner's key.
func TestHostAgentKeyRevoked(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		hs := newHostSide(t, ctx, m, h, identityv1.Role_ROLE_ADMIN)
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
		hdr, err := mcpHeaders(ctx, hs.cfg, hs.addr, &memberGrants)
		if err != nil {
			t.Fatal(err)
		}
		person := hs.who(ctx, t, hdr[protocol.SessionHeader]).GetPerson().GetId()
		admin := hs.session(hs.ownerFile)
		if _, err := identity.CallJSON(ctx, http.MethodPost, hs.srv.URL+"/v1/identity/revoke", admin,
			&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: person}, Reason: "test"}, &identityv1.RevokeResponse{}); err != nil {
			t.Fatal(err)
		}
		file, _ := hostAgentKeyFile("http://"+hs.addr, &memberGrants)
		before := mustRead(t, file)
		hdr, err = mcpHeaders(ctx, hs.cfg, hs.addr, &memberGrants)
		if err == nil || len(hdr) != 0 || !strings.Contains(err.Error(), "refused this machine's agent key") || !strings.Contains(err.Error(), file) {
			t.Fatalf("revoked agent key: %v %v", hdr, err)
		}
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, func(string, ...any) {}); err != nil || !bytes.Equal(before, mustRead(t, file)) {
			t.Fatalf("setup replaced a key the gateway refused: %v", err)
		}
	})
}

// With no owner key file nothing is admitted and the answer is the old one, which
// names the container way; an owner key that is not an admin says so and keeps no key.
func TestHostAgentKeyWithoutAnAdmin(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		hs := newHostSide(t, ctx, m, h, identityv1.Role_ROLE_MEMBER) // the owner key file holds a member
		file, _ := hostAgentKeyFile("http://"+hs.addr, &memberGrants)

		err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, func(string, ...any) {})
		if err == nil || !strings.Contains(err.Error(), "not an admin") || fileExists(file) {
			t.Fatalf("a member as owner key: %v (key kept: %v)", err, fileExists(file))
		}

		none := hs.cfg
		none.Identity.OwnerKeyFile = ""
		if err := admitHostAgent(ctx, none, hs.addr, &memberGrants, hostAdmit{}, func(string, ...any) {}); err != nil || fileExists(file) {
			t.Fatalf("no owner_key_file: %v", err)
		}
		_, err = mcpHeaders(ctx, none, hs.addr, &memberGrants)
		if err == nil || !strings.Contains(err.Error(), "--helper-prefix") || !strings.Contains(err.Error(), "asks for a sign-in") || !strings.Contains(err.Error(), "--owner-key") {
			t.Fatalf("no owner_key_file: %v", err)
		}
		// The owner's role is never admitted here: the helper has no key to sign in with.
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, nil, hs.pin, func(string, ...any) {}); err != nil || fileExists(file) {
			t.Fatalf("owner role: %v", err)
		}
	})
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// gatewayWatch wraps a gateway's handler to see what a test needs from outside it: the session
// secrets sent to the invite route (the owner's), and the failures it is told to make.
type gatewayWatch struct {
	h              http.Handler
	mu             sync.Mutex
	inviteSessions []string
	failAccept     bool // answer 500 to the join
	failSignIn     bool // answer 500 to a sign-in once the join succeeded
	joined         bool
}

func (g *gatewayWatch) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	switch {
	case r.URL.Path == "/v1/identity/invites" && r.Method == http.MethodPost:
		g.inviteSessions = append(g.inviteSessions, r.Header.Get(protocol.SessionHeader))
	case r.URL.Path == "/v1/identity/invites/accept" && g.failAccept,
		r.URL.Path == "/v1/identity/signin" && g.failSignIn && g.joined:
		g.mu.Unlock()
		http.Error(w, "down", http.StatusInternalServerError)
		return
	}
	g.mu.Unlock()
	if r.URL.Path == "/v1/identity/invites/accept" {
		defer func() { g.mu.Lock(); g.joined = true; g.mu.Unlock() }()
	}
	g.h.ServeHTTP(w, r)
}

// The owner session ends with the invite: the secret the invite was made with is refused
// afterwards, and the agent key's session is the only one left.
func TestHostAgentOwnerSessionEndsWithTheInvite(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		w := &gatewayWatch{h: h}
		hs := newHostSide(t, ctx, m, w, identityv1.Role_ROLE_ADMIN)
		w.mu.Lock()
		w.inviteSessions = nil // the invite that bound the owner key is the test's own
		w.mu.Unlock()
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
		if len(w.inviteSessions) != 1 || w.inviteSessions[0] == "" {
			t.Fatalf("invite sessions: %q", w.inviteSessions)
		}
		var got identityv1.GetSessionResponse
		_, err := identity.CallJSON(ctx, http.MethodGet, hs.srv.URL+"/v1/identity/session", w.inviteSessions[0], nil, &got)
		var se *identity.StatusError
		if !errors.As(err, &se) || se.Status != http.StatusUnauthorized {
			t.Fatalf("the owner session still works after the invite: %v", err)
		}
	})
}

// The owner key is not used before the gateway is pinned: no peer id or no fingerprint is a
// plain refusal that says how to get them, a wrong one signs nothing, and no key is kept.
func TestHostAgentKeyNeedsThePin(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		w := &gatewayWatch{h: h}
		hs := newHostSide(t, ctx, m, w, identityv1.Role_ROLE_ADMIN)
		file, _ := hostAgentKeyFile("http://"+hs.addr, &memberGrants)
		w.mu.Lock()
		w.inviteSessions = nil
		w.mu.Unlock()
		for name, pin := range map[string]hostAdmit{
			"no peer":       {ownerKeyFile: hs.ownerFile, network: hs.pin.network},
			"other peer":    {ownerKeyFile: hs.ownerFile, peer: "12D3KooWOtherPeer", network: hs.pin.network},
			"other network": {ownerKeyFile: hs.ownerFile, peer: hs.pin.peer, network: "00ff"},
		} {
			err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, pin, func(string, ...any) {})
			if err == nil || fileExists(file) || len(w.inviteSessions) != 0 {
				t.Fatalf("%s: %v (key kept %v, invites %d)", name, err, fileExists(file), len(w.inviteSessions))
			}
			if strings.HasPrefix(name, "no ") && !strings.Contains(err.Error(), "ahto p2p id --network") {
				t.Fatalf("%s: the refusal does not say how to get the pin: %v", name, err)
			}
		}
		// The sign-in fingerprint `ahto p2p network` prints is the one the challenge names, on
		// the node that founded the network; a member that holds no genesis file prints a hint.
		p2pCfg, _ := config.FromContext[Settings](ctx)
		n, err := keyNetwork(p2pCfg.P2P)
		if err != nil {
			t.Fatal(err)
		}
		if fp, err := signInFingerprint(p2pCfg.P2P, n); err != nil || fp != hs.pin.network {
			t.Fatalf("p2p network prints sign-in fingerprint %q (%v), the challenge names %q", fp, err, hs.pin.network)
		}
		member := p2pCfg.P2P
		member.Dir = t.TempDir() // a node that did not found the network: no genesis file here
		if fp, err := signInFingerprint(member, n); err != nil || fp != "" {
			t.Fatalf("a node with no genesis file reported sign-in fingerprint %q (%v)", fp, err)
		}
		// The peer id alone is enough: the challenge is for that node only. Setup shows the
		// network it signed into, which is the one `p2p network` prints.
		var said strings.Builder
		say := func(f string, a ...any) { fmt.Fprintf(&said, f+"\n", a...) }
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hostAdmit{ownerKeyFile: hs.ownerFile, peer: hs.pin.peer}, say); err != nil || !fileExists(file) {
			t.Fatalf("peer pin only: %v (key kept %v)", err, fileExists(file))
		}
		if !strings.Contains(said.String(), "sign-in fingerprint "+hs.pin.network) {
			t.Fatalf("setup did not say which network it signed into: %q", said.String())
		}
		// The pin from settings fills what a flag leaves out.
		cfg := hs.cfg
		cfg.Identity.GatewayPeer, cfg.Identity.GatewayNetwork = " "+hs.pin.peer, strings.ToUpper(hs.pin.network)
		if got := hostAdmitOf(cfg, hs.ownerFile, "", ""); got != hs.pin {
			t.Fatalf("settings pin: %+v, want %+v", got, hs.pin)
		}
	})
}

// A gateway on the loopback port that is not the one pinned (it passes the sign-in challenge on
// to gateway B of the same network, with no forwarding headers, keeps the session cookie B sets
// and answers the invite with 403) gets no owner session: the owner key signs nothing because
// the challenge names B, and B holds no session of the owner. Without the pin check the same
// relay yields an owner session at B (the control at the end).
func TestHostAgentRelayToAnotherGateway(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, mA *member, hA http.Handler) {
		hs := newHostSide(t, ctx, mA, hA, identityv1.Role_ROLE_ADMIN) // gateway A, the one pinned
		oldDir := identityDir
		defer func() { identityDir = oldDir }()
		serveIdentity(t, false, true, func(ctx context.Context, mB *member, hB http.Handler) {
			b := httptest.NewServer(hB)
			defer b.Close()
			// The same owner key is an admin of B too.
			audB, err := identity.AudienceHTTP(ctx, b.URL)
			if err != nil {
				t.Fatal(err)
			}
			nodeB, err := identity.SignInHTTP(ctx, b.URL, mB.key, "", audB)
			if err != nil {
				t.Fatal(err)
			}
			var inv identityv1.CreateInviteResponse
			if _, err := identity.CallJSON(ctx, http.MethodPost, b.URL+"/v1/identity/invites", nodeB, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_ADMIN}, &inv); err != nil {
				t.Fatal(err)
			}
			ownerKey, _, err := p2p.LoadEd25519(hs.ownerFile, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := identity.JoinHTTP(ctx, b.URL, ownerKey, inv.GetToken(), "", audB); err != nil {
				t.Fatal(err)
			}

			var mu sync.Mutex
			var cookie string // the session cookie B set to the relay's sign-in
			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/identity/invites" {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
				req, err := http.NewRequestWithContext(r.Context(), r.Method, b.URL+r.URL.Path, r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadGateway)
					return
				}
				req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadGateway)
					return
				}
				defer func() { _ = res.Body.Close() }()
				for _, c := range res.Cookies() {
					if c.Name == protocol.SessionCookie {
						mu.Lock()
						cookie = c.Value
						mu.Unlock()
					}
				}
				for k, v := range res.Header {
					w.Header()[k] = v
				}
				w.WriteHeader(res.StatusCode)
				_, _ = io.Copy(w, res.Body)
			}))
			defer relay.Close()
			relayAddr := strings.TrimPrefix(relay.URL, "http://")

			err = admitHostAgent(ctx, hs.cfg, relayAddr, &memberGrants, hs.pin, func(string, ...any) {})
			if err == nil || !strings.Contains(err.Error(), "not the one named") {
				t.Fatalf("setup against a relay to another gateway: %v", err)
			}
			if file, _ := hostAgentKeyFile(relay.URL, &memberGrants); fileExists(file) {
				t.Fatal("a key was kept for the relay")
			}
			// With the peer pin only (no network pin) the relay is refused the same way.
			peerOnly := hostAdmit{ownerKeyFile: hs.ownerFile, peer: hs.pin.peer}
			err = admitHostAgent(ctx, hs.cfg, relayAddr, &memberGrants, peerOnly, func(string, ...any) {})
			if err == nil || !strings.Contains(err.Error(), "not the one named") {
				t.Fatalf("setup against a relay with the peer pin only: %v", err)
			}
			if file, _ := hostAgentKeyFile(relay.URL, &memberGrants); fileExists(file) {
				t.Fatal("a key was kept for the relay with the peer pin only")
			}
			mu.Lock()
			got := cookie
			mu.Unlock()
			if got != "" {
				t.Fatalf("gateway B holds a session after the refused setup")
			}

			// The control: a sign-in trusting the audience the listener reports (what the step
			// did before it was pinned) gets the relay an owner session at B.
			rep, err := identity.AudienceHTTP(ctx, relay.URL)
			if err != nil {
				t.Fatal(err)
			}
			s, err := identity.SignInHTTP(ctx, relay.URL, ownerKey, "", rep)
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			got = cookie
			mu.Unlock()
			if got == "" || got != s {
				t.Fatalf("the control relay did not reach B: %q", got)
			}
			if _, err := identity.CallJSON(ctx, http.MethodPost, b.URL+"/v1/identity/invites", got, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER}, &identityv1.CreateInviteResponse{}); err != nil {
				t.Fatalf("the control: B did not take the relayed owner session: %v", err)
			}
		})
	})
}

// A join the gateway refused leaves no key behind; a join that succeeded but whose first
// sign-in failed keeps the key (the gateway holds its credential) and says how to retry, and
// the retry signs in with it.
func TestHostAgentKeyKeptAfterTheJoin(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		w := &gatewayWatch{h: h}
		hs := newHostSide(t, ctx, m, w, identityv1.Role_ROLE_ADMIN)
		file, _ := hostAgentKeyFile("http://"+hs.addr, &memberGrants)
		say := func(string, ...any) {}

		w.mu.Lock()
		w.failAccept = true
		w.mu.Unlock()
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, say); err == nil || fileExists(file) || fileExists(identity.PeerFile(file)) {
			t.Fatalf("a refused join: %v (key kept %v)", err, fileExists(file))
		}

		w.mu.Lock()
		w.failAccept, w.failSignIn, w.joined = false, true, false
		w.mu.Unlock()
		err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, say)
		if err == nil || !strings.Contains(err.Error(), "run ahto setup --identity on again") || !strings.Contains(err.Error(), file) {
			t.Fatalf("a failed first sign-in: %v", err)
		}
		if !fileExists(file) || !fileExists(identity.PeerFile(file)) {
			t.Fatal("the key of an admitted credential was deleted")
		}
		if peer, ok, _ := identity.LoadPeer(file); !ok || peer != hs.pin.peer {
			t.Fatalf("the kept pin is %q, want the given %q", peer, hs.pin.peer)
		}

		w.mu.Lock()
		w.failSignIn = false
		w.mu.Unlock()
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, hs.pin, say); err != nil {
			t.Fatal(err)
		}
		if hdr, err := mcpHeaders(ctx, hs.cfg, hs.addr, &memberGrants); err != nil || len(hdr[protocol.SessionHeader]) != 64 {
			t.Fatalf("the retry: %v", err)
		}
	})
}
