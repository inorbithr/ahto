package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// `ahto identity add-key` against a running gateway: --begin, the app signs, --finish adds
// the key to the node owner's person; then the key signs in and carries the owner's grants,
// a second add of it is refused, and the add is in the journal (RFC 0047, 2026-12-12).
func TestIdentityAddKey(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		listen := strings.TrimPrefix(srv.URL, "http://")
		run := func(listen string, args ...string) (string, error) {
			var out bytes.Buffer
			root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &bytes.Buffer{}, Commands: []*ucli.Command{IdentityCommand()}}
			err := root.Run(ctx, append([]string{"ahto", "identity", "add-key", "--listen", listen}, args...))
			return out.String(), err
		}
		begin := func() (fp string, nonce []byte) {
			t.Helper()
			out, err := run(listen, "--begin")
			if err != nil {
				t.Fatalf("--begin: %v\n%s", err, out)
			}
			fp = regexp.MustCompile(`fingerprint: ([0-9a-f]+)`).FindStringSubmatch(out)[1]
			nonce, _ = hex.DecodeString(regexp.MustCompile(`nonce: ([0-9a-f]+)`).FindStringSubmatch(out)[1])
			return fp, nonce
		}
		// what the app does: sign the possession text with the new key, show the code.
		app := func(k ed25519.PrivateKey, fp string, nonce []byte) (args []string, code string) {
			key, _ := p2p.KeyV2(k)
			digest := sha256.Sum256(identity.PossessionText(fp, nonce, key))
			sig := ed25519.Sign(k, digest[:])
			code = identity.AddKeyCode(nonce, key)
			return []string{"--finish", "--key", hex.EncodeToString(key), "--signature", hex.EncodeToString(sig), "--nonce", hex.EncodeToString(nonce)}, code
		}
		_, dev, _ := ed25519.GenerateKey(rand.Reader)
		fp, nonce := begin()
		args, code := app(dev, fp, nonce)

		if out, err := run(listen, append(args, "--code", "00000-00000")...); err == nil || !strings.Contains(err.Error(), "nothing was added") {
			t.Fatalf("a wrong code: %v\n%s", err, out)
		}
		_, other, _ := ed25519.GenerateKey(rand.Reader)
		bad, _ := app(other, fp, nonce) // another key's signature over this key's id
		bad[2] = args[2]                // this key, with another key's signature
		if out, err := run(listen, append(bad, "--code", code)...); err == nil || !strings.Contains(err.Error(), "does not prove this key") {
			t.Fatalf("a wrong proof: %v\n%s", err, out)
		}
		if out, err := run("203.0.113.9:8080", append(args, "--code", code)...); err == nil || !strings.Contains(err.Error(), "not on this machine") {
			t.Fatalf("a gateway elsewhere: %v\n%s", err, out)
		}
		out, err := run(listen, append(args, "--code", code)...)
		if err != nil || !strings.Contains(out, "added:") || !strings.Contains(out, identity.KeyFingerprint(append([]byte{1}, dev.Public().(ed25519.PublicKey)...))) {
			t.Fatalf("add: %v\n%s", err, out)
		}

		// The key signs in as the owner and carries the owner's grants: admin-only reads work.
		cfg, _ := config.FromContext[Settings](ctx)
		_, self, err := nodeKey(cfg)
		if err != nil {
			t.Fatal(err)
		}
		session, err := identity.SignInHTTP(ctx, srv.URL, dev, "", self)
		if err != nil {
			t.Fatalf("the new key's sign-in: %v", err)
		}
		var cl identityv1.ListCredentialsResponse
		if _, err := callProto(ctx, http.MethodGet, srv.URL+"/v1/identity/credentials", session, nil, &cl); err != nil || len(cl.GetCredentials()) < 2 {
			t.Fatalf("credentials as the new key: %v %v", cl.GetCredentials(), err)
		}
		var au identityv1.ListAuditEventsResponse
		if _, err := callProto(ctx, http.MethodGet, srv.URL+"/v1/identity/audit?action=credential.add", session, nil, &au); err != nil {
			t.Fatal(err)
		}
		id := hex.EncodeToString(append([]byte{1}, dev.Public().(ed25519.PublicKey)...))
		found := false
		for _, e := range au.GetEvents() {
			found = found || (e.GetTarget() == id && e.GetActorPersonId() == "owner" && e.GetOutcome() == identityv1.AuditEvent_OUTCOME_OK)
		}
		if !found {
			t.Fatalf("no journal entry for the add: %v", au.GetEvents())
		}

		// The same key again, over a new challenge, is refused.
		fp2, nonce2 := begin()
		args2, code2 := app(dev, fp2, nonce2)
		if out, err := run(listen, append(args2, "--code", code2)...); err == nil || !strings.Contains(err.Error(), "credential already") {
			t.Fatalf("a key that is a credential: %v\n%s", err, out)
		}
	})
}
