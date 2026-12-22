package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/identity"
)

// The provider sign-in reads each client secret from the file the setting names, takes the
// gateway's port from protocol.listen and the sealing seed from the node key, leaves a provider
// with no file off, and an unreadable or empty file stops the start without printing its text.
func TestWireSignIn(t *testing.T) {
	dir := t.TempDir()
	google := filepath.Join(dir, "google.secret")
	if err := os.WriteFile(google, []byte("  canary-client-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	m := &member{network: "acme", svc: &identity.Service{}, key: k}
	var cfg Settings
	cfg.Protocol.Listen = "127.0.0.1:8123"
	cfg.Identity.SSO.Google.ClientSecretFile = google

	sf, err := wireSignIn(cfg, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sf.Name() != "signin" || sf.Path() != "/signin/" {
		t.Fatalf("surface = %s %s", sf.Name(), sf.Path())
	}
	in := m.svc.SignIn
	if in.Port != 8123 || len(in.Secrets) != 1 || in.Secrets["google"].Reveal() != "canary-client-secret" || string(in.Seed) != string(k.Seed()) {
		t.Fatalf("config = port %d, %d secrets", in.Port, len(in.Secrets))
	}

	cfg.Identity.SSO.GitHub.ClientSecretFile = filepath.Join(dir, "missing")
	if _, err := wireSignIn(cfg, m, nil); err == nil || !strings.Contains(err.Error(), "identity.sso.github") {
		t.Fatalf("a missing secret file: %v", err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Identity.SSO.GitHub.ClientSecretFile = empty
	if _, err := wireSignIn(cfg, m, nil); err == nil || strings.Contains(err.Error(), "canary") {
		t.Fatalf("an empty secret file: %v", err)
	}
	cfg.Identity.SSO.GitHub.ClientSecretFile = ""
	cfg.Protocol.Listen = "nonsense"
	if _, err := wireSignIn(cfg, m, nil); err == nil {
		t.Fatal("a listen address with no port")
	}
}

// With no client secret set, sign-in is off: a listen value main accepts (a unix socket, a name
// with no numeric port) does not stop the start, no surface is mounted and SignIn stays nil.
func TestWireSignInOff(t *testing.T) {
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	for _, listen := range []string{"unix:/run/ahto.sock", "nonsense", ""} {
		m := &member{network: "acme", svc: &identity.Service{}, key: k}
		var cfg Settings
		cfg.Protocol.Listen = listen
		sf, err := wireSignIn(cfg, m, nil)
		if err != nil || sf != nil || m.svc.SignIn != nil {
			t.Fatalf("listen %q: surface %v, err %v, SignIn %v", listen, sf, err, m.svc.SignIn)
		}
	}
}

// GitHub signs in by a code and needs no client secret: a client id alone (the setting's, or
// the build's own) mounts the sign-in, and the secrets stay empty. Google with an id and no
// secret mounts nothing. The setting's id and the device switch reach the service.
func TestWireSignInGitHubByCode(t *testing.T) {
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	m := &member{network: "acme", svc: &identity.Service{}, key: k}
	var cfg Settings
	cfg.Protocol.Listen = "127.0.0.1:8123"
	cfg.Identity.SSO.Google.ClientID = "google-id"
	if sf, err := wireSignIn(cfg, m, nil); err != nil || sf != nil || m.svc.SignIn != nil {
		t.Fatalf("a Google id with no secret: surface %v, err %v", sf, err)
	}
	cfg.Identity.SSO.GitHub.ClientID = "github-id"
	cfg.Identity.SSO.GitHub.Device = true
	sf, err := wireSignIn(cfg, m, nil)
	if err != nil || sf == nil || sf.Path() != "/signin/" {
		t.Fatalf("a GitHub id with no secret: surface %v, err %v", sf, err)
	}
	in := m.svc.SignIn
	if len(in.Secrets) != 0 || in.ClientIDs["github"] != "github-id" || !in.Device {
		t.Fatalf("config = %d secrets, ids %v, device %v", len(in.Secrets), in.ClientIDs, in.Device)
	}
}
