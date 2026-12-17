package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
)

// `ahto identity join` and `login` against a running gateway: an admin's invite is redeemed with
// a new device key file (0600), the session secret is the only thing on stdout and opens the
// person's session, a second join with the same file is refused unless --force, a used invite
// and a wrong invite fail, and `login` signs in again with the same key (docs/identity.md,
// issue 1820, 2026-12-18).
func TestIdentityJoinLogin(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		run := func(args ...string) (stdout, stderr string, err error) {
			var out, errw bytes.Buffer
			root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &errw, Commands: []*ucli.Command{IdentityCommand()}}
			err = root.Run(ctx, append([]string{"ahto", "identity"}, args...))
			return out.String(), errw.String(), err
		}
		aud, err := identity.AudienceHTTP(ctx, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		admin, err := identity.SignInHTTP(ctx, srv.URL, m.key, "", aud)
		if err != nil {
			t.Fatal(err)
		}
		invite := func() string {
			t.Helper()
			var inv identityv1.CreateInviteResponse
			if _, err := identity.CallJSON(ctx, http.MethodPost, srv.URL+"/v1/identity/invites", admin, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER}, &inv); err != nil {
				t.Fatal(err)
			}
			return inv.GetToken()
		}
		file := filepath.Join(t.TempDir(), "keys", "tester.key")
		token := invite()

		out, errText, err := run("join", "--url", srv.URL+"/", "--invite", token, "--key", file)
		if err != nil {
			t.Fatalf("join: %v\n%s", err, errText)
		}
		secret := strings.TrimSpace(out)
		if secret == "" || strings.ContainsAny(secret, " \n") || strings.Contains(errText, secret) {
			t.Fatalf("stdout %q must be the secret alone, stderr %q must not hold it", out, errText)
		}
		if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("key file: %v %v", fi, err)
		}
		var got identityv1.GetSessionResponse
		if _, err := identity.CallJSON(ctx, http.MethodGet, srv.URL+"/v1/identity/session", secret, nil, &got); err != nil || got.GetPerson().GetId() == "" {
			t.Fatalf("the secret opens no session: %v %v", err, &got)
		}

		peerFile := identity.PeerFile(file)
		if fi, err := os.Stat(peerFile); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("peer file: %v %v", fi, err)
		}
		if b, _ := os.ReadFile(peerFile); strings.TrimSpace(string(b)) != aud {
			t.Fatalf("the peer file holds %q, want %q", b, aud)
		}
		// A second join over the same file is refused and leaves the key alone.
		before, _ := os.ReadFile(file)
		if _, _, err := run("join", "--url", srv.URL, "--invite", invite(), "--key", file); err == nil || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("join over an existing key file: %v", err)
		}
		if after, _ := os.ReadFile(file); !bytes.Equal(before, after) {
			t.Fatal("the key file was overwritten without --force")
		}
		// The used invite works once; a wrong one fails.
		if _, _, err := run("join", "--url", srv.URL, "--invite", token, "--key", file+".2"); err == nil {
			t.Fatal("a used invite joined twice")
		}
		if _, _, err := run("join", "--url", srv.URL, "--invite", "not-an-invite", "--key", file+".3", "--force"); err == nil {
			t.Fatal("a wrong invite joined")
		}
		// --force makes a new key.
		if _, _, err := run("join", "--url", srv.URL, "--invite", invite(), "--key", file, "--force"); err != nil {
			t.Fatalf("join --force: %v", err)
		}
		if after, _ := os.ReadFile(file); bytes.Equal(before, after) {
			t.Fatal("--force kept the old key")
		}

		// (M3) A wrong pin at join: refused before the invite is spent, which a right pin then redeems.
		spare := invite()
		pinFile := filepath.Join(filepath.Dir(file), "pinned.key")
		if _, _, err := run("join", "--url", srv.URL, "--invite", spare, "--key", pinFile, "--peer", "12D3KooWwrong"); err == nil {
			t.Fatal("join with a wrong pin")
		}
		if _, _, err := run("join", "--url", srv.URL, "--invite", spare, "--key", pinFile+"2", "--peer", aud); err != nil {
			t.Fatalf("the invite was spent by the wrong-pin join: %v", err)
		}
		// (d) join --force replaces the sidecar with the key: a new key never inherits an old pin.
		if err := os.Remove(peerFile); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(peerFile, []byte("12D3KooWold\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := run("join", "--url", srv.URL, "--invite", invite(), "--key", file, "--force"); err != nil {
			t.Fatalf("join --force: %v", err)
		}
		if b, _ := os.ReadFile(peerFile); strings.TrimSpace(string(b)) != aud {
			t.Fatalf("join --force kept the old pin: %q", b)
		}

		// login: a new session for the key, pinned or by trust on first use; a wrong peer, a missing key and a loose file are refused.
		for _, extra := range [][]string{nil, {"--peer", aud}} {
			out, _, err := run(append([]string{"login", "--url", srv.URL, "--key", file}, extra...)...)
			again := strings.TrimSpace(out)
			if err != nil || again == "" || again == secret {
				t.Fatalf("login %v: %q %v", extra, out, err)
			}
			if _, err := identity.CallJSON(ctx, http.MethodGet, srv.URL+"/v1/identity/session", again, nil, &got); err != nil {
				t.Fatalf("login's secret: %v", err)
			}
		}
		if out, _, err := run("login", "--url", srv.URL, "--key", file, "--peer", "12D3KooWwrong"); err == nil || out != "" {
			t.Fatalf("login with a wrong peer: %q %v", out, err)
		}
		// (L4) A swapped gateway: the stored pin names another peer, so login is refused until --peer or --force says otherwise.
		write := func(content string, mode os.FileMode) {
			t.Helper()
			_ = os.Remove(peerFile)
			if err := os.WriteFile(peerFile, []byte(content), mode); err != nil {
				t.Fatal(err)
			}
		}
		write("12D3KooWswapped\n", 0o600)
		if out, _, err := run("login", "--url", srv.URL, "--key", file); err == nil || out != "" || !strings.Contains(err.Error(), "not the one pinned") {
			t.Fatalf("login at a swapped gateway: %q %v", out, err)
		}
		if _, _, err := run("login", "--url", srv.URL, "--key", file, "--peer", aud); err != nil {
			t.Fatalf("login with --peer over a stale pin: %v", err)
		}
		// (c) --force says it replaced the stored pin, and stores the one the gateway answers with.
		if out, errText, err := run("login", "--url", srv.URL, "--key", file, "--force"); err != nil || out == "" || !strings.Contains(errText, "replaced the stored pin 12D3KooWswapped with "+aud) {
			t.Fatalf("login --force: %q %q %v", out, errText, err)
		}
		if b, _ := os.ReadFile(peerFile); strings.TrimSpace(string(b)) != aud {
			t.Fatalf("--force did not store the new pin: %q", b)
		}
		// (a) a sidecar others can write is refused, like the key.
		write(aud+"\n", 0o666)
		_ = os.Chmod(peerFile, 0o666)
		if _, _, err := run("login", "--url", srv.URL, "--key", file); err == nil || !strings.Contains(err.Error(), "written by others") {
			t.Fatalf("login with a writable .peer: %v", err)
		}
		// (b) no sidecar (a key made before it existed): ask the gateway, say so, and do not fail.
		_ = os.Remove(peerFile)
		if out, errText, err := run("login", "--url", srv.URL, "--key", file); err != nil || out == "" || !strings.Contains(errText, "asking the gateway") {
			t.Fatalf("login with no .peer: %q %q %v", out, errText, err)
		}
		if _, err := os.Stat(peerFile); err == nil {
			t.Fatal("login wrote a .peer file on its own")
		}
		write(aud+"\n", 0o600)
		// (H1) plain http to another machine is refused before any request, with no flag.
		if _, _, err := run("login", "--url", "http://203.0.113.5:1", "--key", file); err == nil || !strings.Contains(err.Error(), "insecure-http") {
			t.Fatalf("plain http to another machine: %v", err)
		}
		if _, _, err := run("login", "--url", srv.URL, "--key", file+".none"); err == nil {
			t.Fatal("login with no key file")
		}
		if err := os.Chmod(file, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := run("login", "--url", srv.URL, "--key", file); err == nil {
			t.Fatal("login with a world-readable key")
		}
		if _, _, err := run("login", "--url", "demo.example", "--key", file); err == nil {
			t.Fatal("login with a URL with no scheme")
		}
	})
}
