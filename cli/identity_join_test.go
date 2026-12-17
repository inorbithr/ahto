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
