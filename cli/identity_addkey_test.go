package cli

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		app := func(k crypto.Signer, fp string, nonce []byte) (args []string, code string) {
			return addKeyApp(k, fp, nonce)
		}
		_, dev, _ := ed25519.GenerateKey(rand.Reader)
		fp, nonce := begin()
		args, code := app(dev, fp, nonce)

		if out, err := run(listen, append(args, "--code", "00000-00000")...); err == nil || !strings.Contains(err.Error(), "code does not match") {
			t.Fatalf("a wrong code: %v\n%s", err, out)
		} else if strings.Contains(err.Error()+out, code) {
			// A swapped key's code must never be read back from the command (security read, 2026-12-12).
			t.Fatalf("the mismatch shows the code %s:\n%v\n%s", code, err, out)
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
		if strings.Contains(out, code) {
			t.Fatalf("the success shows the code %s:\n%s", code, out)
		}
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

		// The owner session each run opened is ended, whether the add worked or not: the only
		// session the owner has is the one this test signed in with.
		var ls identityv1.ListSessionsResponse
		if _, err := callProto(ctx, http.MethodGet, srv.URL+"/v1/identity/sessions?person_id=owner", session, nil, &ls); err != nil || len(ls.GetSessions()) != 1 || !ls.GetSessions()[0].GetCurrent() {
			t.Fatalf("sessions left by the command: %v %v", ls.GetSessions(), err)
		}

		// A replayed nonce: the first add spent it, so another key with a correct proof and code is refused.
		_, third, _ := ed25519.GenerateKey(rand.Reader)
		replay, rcode := app(third, fp, nonce)
		if out, err := run(listen, append(replay, "--code", rcode)...); err == nil || !strings.Contains(err.Error(), "used already") {
			t.Fatalf("a replayed nonce: %v\n%s", err, out)
		}
		// A nonce the gateway never made, as one from another network or origin would be.
		forged := append([]byte{}, nonce...)
		forged[len(forged)-1] ^= 1
		fa, fcode := app(third, fp, forged)
		if out, err := run(listen, append(fa, "--code", fcode)...); err == nil || strings.Contains(out, "added:") {
			t.Fatalf("a forged nonce: %v\n%s", err, out)
		}

		// --begin is for this machine too, as --finish is.
		if out, err := run("203.0.113.9:8080", "--begin"); err == nil || !strings.Contains(err.Error(), "not on this machine") {
			t.Fatalf("--begin at a gateway elsewhere: %v\n%s", err, out)
		}
	})
}

// addKeyApp is what the terminal app does: sign the possession text with the new key (an
// Ed25519 signature, or P-256 as r||s) and work out the code its screen shows.
func addKeyApp(k crypto.Signer, fp string, nonce []byte) (args []string, code string) {
	key, _ := p2p.KeyV2(k)
	digest := sha256.Sum256(identity.PossessionText(fp, nonce, key))
	var sig []byte
	switch k := k.(type) {
	case ed25519.PrivateKey:
		sig = ed25519.Sign(k, digest[:])
	case *ecdsa.PrivateKey:
		r, ss, _ := ecdsa.Sign(rand.Reader, k, digest[:])
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		ss.FillBytes(sig[32:])
	}
	return []string{"--finish", "--key", hex.EncodeToString(key), "--signature", hex.EncodeToString(sig), "--nonce", hex.EncodeToString(nonce)}, identity.AddKeyCode(nonce, key)
}

// A P-256 key, the terminal app's type, is added; the key, signature, nonce and code come from
// stdin and from a file, not from arguments; and the add is over when the owner session it
// opened is ended (RFC 0047, 2026-12-12).
func TestIdentityAddKeyP256FromStdinAndFile(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		listen := strings.TrimPrefix(srv.URL, "http://")
		run := func(stdin string, args ...string) (string, error) {
			var out bytes.Buffer
			root := &ucli.Command{Name: "ahto", Reader: strings.NewReader(stdin), Writer: &out, ErrWriter: &bytes.Buffer{}, Commands: []*ucli.Command{IdentityCommand()}}
			err := root.Run(ctx, append([]string{"ahto", "identity", "add-key", "--listen", listen}, args...))
			return out.String(), err
		}
		lines := func(args []string, code string) string {
			var b strings.Builder
			for i := 2; i < len(args); i += 2 {
				b.WriteString(strings.TrimPrefix(args[i-1], "--") + ": " + args[i] + "\n")
			}
			return b.String() + "code: " + code + "\n"
		}
		challenge := func() (string, []byte) {
			out, err := run("", "--begin")
			if err != nil {
				t.Fatal(err)
			}
			nonce, _ := hex.DecodeString(regexp.MustCompile(`nonce: ([0-9a-f]+)`).FindStringSubmatch(out)[1])
			return regexp.MustCompile(`fingerprint: ([0-9a-f]+)`).FindStringSubmatch(out)[1], nonce
		}

		p256, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		fp, nonce := challenge()
		args, code := addKeyApp(p256, fp, nonce)
		out, err := run(lines(args, code), "--finish", "--from", "-")
		if err != nil || !strings.Contains(out, "added:") || strings.Contains(out, code) {
			t.Fatalf("a P-256 key from stdin: %v\n%s", err, out)
		}
		cfg, _ := config.FromContext[Settings](ctx)
		_, self, _ := nodeKey(cfg)
		session, err := identity.SignInHTTP(ctx, srv.URL, p256, "", self)
		if err != nil {
			t.Fatalf("the P-256 key's sign-in: %v", err)
		}
		var ls identityv1.ListSessionsResponse
		if _, err := callProto(ctx, http.MethodGet, srv.URL+"/v1/identity/sessions?person_id=owner", session, nil, &ls); err != nil || len(ls.GetSessions()) != 1 {
			t.Fatalf("sessions left by the command: %v %v", ls.GetSessions(), err)
		}

		// From a file, with the code on a flag: the flag and the file are read together.
		_, ed, _ := ed25519.GenerateKey(rand.Reader)
		fp, nonce = challenge()
		args, code = addKeyApp(ed, fp, nonce)
		f := filepath.Join(t.TempDir(), "add.txt")
		if err := os.WriteFile(f, []byte(lines(args, "")), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := run("", "--finish", "--from", f, "--code", code); err != nil || !strings.Contains(out, "added:") {
			t.Fatalf("a key from a file: %v\n%s", err, out)
		}
	})
}
