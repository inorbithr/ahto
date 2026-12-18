package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/protocol"
)

// hostSide is a machine that has an owner key file and no network key, next to a gateway
// "in a container" (the in-process node that holds the network): its own empty config and data
// folders, and the settings with only identity.owner_key_file.
type hostSide struct {
	srv       *httptest.Server
	addr      string
	cfg       Settings
	ownerFile string
	session   func(file string) string // a session the key in file signs in with, at the gateway
}

// newHostSide binds a new key as ownerRole at the gateway (invited by the node's own key) and
// sets it as identity.owner_key_file of a machine with no other key.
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
	owner := filepath.Join(t.TempDir(), "owner.key")
	if err := joinHostAgent(t.Context(), srv.URL, owner, inv.GetToken(), aud); err != nil {
		t.Fatal(err)
	}
	var cfg Settings
	cfg.Identity.OwnerKeyFile = owner
	return &hostSide{srv: srv, addr: strings.TrimPrefix(srv.URL, "http://"), cfg: cfg, ownerFile: owner,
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

// A machine with only identity.owner_key_file, next to a gateway that runs elsewhere: ahto setup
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
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, say); err != nil {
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
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, say); err != nil || strings.Count(said.String(), "admitted") != 1 || !strings.Contains(said.String(), "is kept") {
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
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &tasks, say); err != nil {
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
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, func(string, ...any) {}); err != nil {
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
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, func(string, ...any) {}); err != nil || !bytes.Equal(before, mustRead(t, file)) {
			t.Fatalf("setup replaced a key the gateway refused: %v", err)
		}
	})
}

// With no identity.owner_key_file nothing is admitted and the answer is the old one, which
// names the container way; an owner key that is not an admin says so and keeps no key.
func TestHostAgentKeyWithoutAnAdmin(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		hs := newHostSide(t, ctx, m, h, identityv1.Role_ROLE_MEMBER) // the owner key file holds a member
		file, _ := hostAgentKeyFile("http://"+hs.addr, &memberGrants)

		err := admitHostAgent(ctx, hs.cfg, hs.addr, &memberGrants, func(string, ...any) {})
		if err == nil || !strings.Contains(err.Error(), "not an admin") || fileExists(file) {
			t.Fatalf("a member as owner key: %v (key kept: %v)", err, fileExists(file))
		}

		none := hs.cfg
		none.Identity.OwnerKeyFile = ""
		if err := admitHostAgent(ctx, none, hs.addr, &memberGrants, func(string, ...any) {}); err != nil || fileExists(file) {
			t.Fatalf("no owner_key_file: %v", err)
		}
		_, err = mcpHeaders(ctx, none, hs.addr, &memberGrants)
		if err == nil || !strings.Contains(err.Error(), "--helper-prefix") || !strings.Contains(err.Error(), "asks for a sign-in") || !strings.Contains(err.Error(), "identity.owner_key_file") {
			t.Fatalf("no owner_key_file: %v", err)
		}
		// The owner's role is never admitted here: the helper has no key to sign in with.
		if err := admitHostAgent(ctx, hs.cfg, hs.addr, nil, func(string, ...any) {}); err != nil || fileExists(file) {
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
