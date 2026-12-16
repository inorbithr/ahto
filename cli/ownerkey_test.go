package cli

import (
	"bytes"
	"context"
	"crypto"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// The way back in after the node key is lost as a credential: `add-key --new-key` makes a key
// file and prints the block an admin client binds; GetInfo names the gateway's node key;
// Revoke refuses that key; and once it is revoked anyway (a gateway from before the guard),
// the sign-in is refused with the cause from the local log, and identity.owner_key_file signs
// in with the bound key instead.
func TestOwnerKeyFile(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		cfg, _ := config.FromContext[Settings](ctx)
		keyFile := filepath.Join(t.TempDir(), "owner.key")

		var out bytes.Buffer
		root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &bytes.Buffer{}, Commands: []*ucli.Command{IdentityCommand()}}
		if err := root.Run(ctx, []string{"ahto", "identity", "add-key", "--listen", strings.TrimPrefix(srv.URL, "http://"), "--new-key", keyFile}); err != nil {
			t.Fatalf("--new-key: %v\n%s", err, out.String())
		}
		field := func(name string) []byte {
			t.Helper()
			mt := regexp.MustCompile(`(?m)^` + name + `: ([0-9a-f]+)$`).FindStringSubmatch(out.String())
			if mt == nil {
				t.Fatalf("no %s in the block:\n%s", name, out.String())
			}
			b, _ := hex.DecodeString(mt[1])
			return b
		}
		cred, nonce, sig := field("credential_id"), field("nonce"), field("signature")
		if fi, err := os.Stat(keyFile); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("key file: %v %v", fi, err)
		}
		if strings.Contains(out.String(), "PRIVATE") || len(cred) != 33 || cred[0] != 1 {
			t.Fatalf("the block is not a public Ed25519 credential id:\n%s", out.String())
		}

		// The admin client: the node key's owner session binds exactly those three values.
		session, err := ownerSession(ctx, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		add := &identityv1.AddCredentialRequest{Nonce: nonce, Credential: &identityv1.NewCredential{
			Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{KeyType: identityv1.KeyType(cred[0]), PublicKey: cred[1:], Signature: sig}},
		}}
		if _, err := callProto(ctx, http.MethodPost, srv.URL+"/v1/identity/credentials", session, add, &identityv1.AddCredentialResponse{}); err != nil {
			t.Fatalf("AddCredential with the block: %v", err)
		}

		// GetInfo names the gateway's node key, the form Revoke takes; Revoke refuses it.
		var info basev1.GetInfoResponse
		if _, err := callProto(ctx, http.MethodGet, srv.URL+"/v1/base/info", session, nil, &info); err != nil || info.GetNodeCredentialId() != hex.EncodeToString(m.owner) {
			t.Fatalf("node_credential_id %q, want %x (%v)", info.GetNodeCredentialId(), m.owner, err)
		}
		revoke := &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: info.GetNodeCredentialId()}}
		var se *identity.StatusError
		if _, err := callProto(ctx, http.MethodPost, srv.URL+"/v1/identity/revoke", session, revoke, &identityv1.RevokeResponse{}); !errors.As(err, &se) || se.Code != "failed_precondition" {
			t.Fatalf("revoking the node key: %v", err)
		}
		if _, err := ownerSession(ctx, srv.URL); err != nil {
			t.Fatalf("the node key stopped signing in after a refused revoke: %v", err)
		}

		// A gateway without the guard: the key is revoked, and the sign-in says why.
		m.svc.Owner = nil
		if _, err := callProto(ctx, http.MethodPost, srv.URL+"/v1/identity/revoke", session, revoke, &identityv1.RevokeResponse{}); err != nil {
			t.Fatal(err)
		}
		_, err = ownerSession(ctx, srv.URL)
		if err == nil || !strings.Contains(err.Error(), "this node's key was revoked at entry") || !strings.Contains(err.Error(), "identity.owner_key_file") ||
			!strings.Contains(err.Error(), "live credential") {
			t.Fatalf("the refusal: %v", err)
		}

		// With the bound key named, the sign-in works, as that key.
		cfg.Identity.OwnerKeyFile = keyFile
		s2, err := ownerSession(config.WithContext(ctx, cfg), srv.URL)
		if err != nil {
			t.Fatalf("sign-in with identity.owner_key_file: %v", err)
		}
		var cur identityv1.GetSessionResponse
		if _, err := callProto(ctx, http.MethodGet, srv.URL+"/v1/identity/session", s2, nil, &cur); err != nil || cur.GetSession().GetCredentialId() != hex.EncodeToString(cred) {
			t.Fatalf("session credential %q, want %x (%v)", cur.GetSession().GetCredentialId(), cred, err)
		}

		// A key file that does not load is its own error, not "no network key".
		cfg.Identity.OwnerKeyFile = filepath.Join(t.TempDir(), "missing.key")
		if _, err := ownerSession(config.WithContext(ctx, cfg), srv.URL); err == nil || errors.Is(err, errNoNodeKey) || !strings.Contains(err.Error(), "identity.owner_key_file") {
			t.Fatalf("a missing owner key file: %v", err)
		}
	})
}

// BenchmarkOwnerSignIn is the command line's key choice and key read (ownerSignIn with a
// stub sign), which a sign-in pays once per command, not per request: the node key, then
// the key of identity.owner_key_file.
func BenchmarkOwnerSignIn(b *testing.B) {
	dir := b.TempDir()
	if _, _, err := p2p.LoadKey(filepath.Join(dir, "acme.key"), true); err != nil {
		b.Fatal(err)
	}
	var cfg Settings
	cfg.P2P.Dir, cfg.P2P.Networks = dir, []p2p.Network{{ID: "acme"}}
	sign := func(crypto.Signer, string) (string, error) { return "session", nil }
	b.Run("node_key", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ownerSignIn(cfg, "127.0.0.1:8080", sign); err != nil {
				b.Fatal(err)
			}
		}
	})
	cfg.Identity.OwnerKeyFile = filepath.Join(dir, "owner.key")
	if _, _, err := p2p.LoadKey(cfg.Identity.OwnerKeyFile, true); err != nil {
		b.Fatal(err)
	}
	b.Run("owner_key_file", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ownerSignIn(cfg, "127.0.0.1:8080", sign); err != nil {
				b.Fatal(err)
			}
		}
	})
}
