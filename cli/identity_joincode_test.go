package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
)

// `ahto identity join` on an invite with a code, against a real in-process gateway (not a fake): the
// code from stdin (--code -) is sent in the proto field and the join succeeds; with no code the gateway's
// answer for a missing one makes the command ask on the terminal (replaced here) and retry; five wrong
// codes burn the invite, so the right one is refused after them. The code is never on stdout or stderr.
func TestIdentityJoinCodeInviteAtGateway(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		dir := t.TempDir()
		n := 0
		run := func(stdin string, args ...string) (string, string, error) {
			n++
			var out, errw bytes.Buffer
			root := &ucli.Command{Name: "ahto", Reader: strings.NewReader(stdin), Writer: &out, ErrWriter: &errw, Commands: []*ucli.Command{IdentityCommand()}}
			a := append([]string{"ahto", "identity", "join", "--url", srv.URL, "--key", filepath.Join(dir, fmt.Sprintf("k%d.key", n))}, args...)
			// A fresh context: urfave takes the parent command from the one it is given, and its Reader is not this root's.
			err := root.Run(context.Background(), a)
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
		invite := func() (token, code string) {
			t.Helper()
			var inv identityv1.CreateInviteResponse
			if _, err := identity.CallJSON(ctx, http.MethodPost, srv.URL+"/v1/identity/invites", admin, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, RequireCode: true}, &inv); err != nil {
				t.Fatal(err)
			}
			if len(inv.GetCode()) != 6 {
				t.Fatalf("code %q", inv.GetCode())
			}
			return inv.GetToken(), inv.GetCode()
		}
		wrongTo := func(code string) string {
			if code == "000000" {
				return "000001"
			}
			return "000000"
		}

		// The code on stdin.
		token, code := invite()
		out, errText, err := run(code+"\n", "--invite", token, "--code", "-")
		if err != nil {
			t.Fatalf("join with the code on stdin: %v\n%s", err, errText)
		}
		if strings.Contains(out+errText, code) || strings.TrimSpace(out) == "" {
			t.Fatalf("stdout %q stderr %q: the secret alone on stdout, and no code anywhere", out, errText)
		}

		// No code: the gateway's answer for a missing one makes the command ask, and the retry joins.
		token, code = invite()
		old := readCode
		readCode = func() (string, error) { return code, nil }
		t.Cleanup(func() { readCode = old })
		if out, errText, err = run("", "--invite", token); err != nil {
			t.Fatalf("join asked for the code: %v\n%s", err, errText)
		}
		if strings.Contains(out+errText, code) {
			t.Fatal("the code was printed")
		}

		// Five wrong codes burn the invite; the right one is refused after them.
		token, code = invite()
		for i := range codeTriesForTest {
			if _, _, err := run("", "--invite", token, "--code", wrongTo(code)); err == nil {
				t.Fatalf("wrong code %d joined", i+1)
			}
		}
		if _, _, err := run("", "--invite", token, "--code", code); err == nil {
			t.Fatal("the right code joined a burned invite")
		}
	})
}

// codeTriesForTest is how many wrong codes burn an invite (identity.codeTries, which the package keeps to itself).
const codeTriesForTest = 5
