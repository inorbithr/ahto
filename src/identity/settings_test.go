package identity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadClientSecret(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const key = "identity.sso.google.client_secret_file"
	if s, err := (SSOProvider{}).ReadClientSecret(key); s != "" || err != nil {
		t.Errorf("not set: %q, %v (the provider is off)", s, err)
	}
	s, err := SSOProvider{ClientSecretFile: write("ok", "  CANARY-secret-value\n")}.ReadClientSecret(key)
	if err != nil || s.Reveal() != "CANARY-secret-value" || strings.Contains(s.String(), "CANARY") {
		t.Errorf("a file: %q, %v", s.Reveal(), err)
	}
	for name, p := range map[string]string{"empty": write("empty", " \n"), "missing": filepath.Join(dir, "none")} {
		_, err := SSOProvider{ClientSecretFile: p}.ReadClientSecret(key)
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: err = %v, want one that names %s", name, err, key)
		}
	}
}

// A client id from the setting wins over the build's own, which is the default; the Google secret
// is the file's, else the one the release build set with -ldflags -X; SecretSource says which
// and never holds it.
func TestBuiltInApps(t *testing.T) {
	oldID, oldSecret := builtInGitHubClientID, builtInGoogleSecret
	t.Cleanup(func() { builtInGitHubClientID, builtInGoogleSecret = oldID, oldSecret })
	builtInGitHubClientID, builtInGoogleSecret = "built-in-id", "CANARY-built-in-secret"
	if got := (SSOProvider{}).ClientIDFor("github"); got != "built-in-id" {
		t.Errorf("default id = %q", got)
	}
	if got := (SSOProvider{ClientID: "mine"}).ClientIDFor("github"); got != "mine" {
		t.Errorf("configured id = %q", got)
	}
	if got := (SSOProvider{}).ClientIDFor("google"); got != "" {
		t.Errorf("no google app registered yet: %q", got)
	}
	if s, err := (SSOProvider{}).Secret("google"); err != nil || s.Reveal() != "CANARY-built-in-secret" {
		t.Errorf("built-in secret = %v, %v", s, err)
	}
	if s, err := (SSOProvider{}).Secret("github"); err != nil || s != "" {
		t.Errorf("github has no built-in secret: %v, %v", s, err)
	}
	f := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(f, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := (SSOProvider{ClientSecretFile: f}).Secret("google"); err != nil || s.Reveal() != "from-file" {
		t.Errorf("a file wins: %v, %v", s, err)
	}
	for p, want := range map[string]string{f: "file", "": "built in"} {
		if got := (SSOProvider{ClientSecretFile: p}).SecretSource("google"); got != want || strings.Contains(got, "CANARY") {
			t.Errorf("source = %q, want %q", got, want)
		}
	}
	builtInGoogleSecret = ""
	if got := (SSOProvider{}).SecretSource("google"); got != "none" {
		t.Errorf("source = %q", got)
	}
}

// The release build sets the Google secret with -ldflags -X on exactly this variable:
//
//	go test ./src/identity -run TestLdflagsSecret -ldflags "-X github.com/inorbithr/ahto/src/identity.builtInGoogleSecret=ldflag-canary"
//
// Without the flag (a build from source) the variable is empty and the test has nothing to say.
func TestLdflagsSecret(t *testing.T) {
	if builtInGoogleSecret == "" {
		t.Skip("no -ldflags -X for builtInGoogleSecret: a build from source")
	}
	if s, _ := (SSOProvider{}).Secret("google"); s.Reveal() != builtInGoogleSecret || (SSOProvider{}).SecretSource("google") != "built in" {
		t.Fatal("the -X value is not what the node uses")
	}
}
