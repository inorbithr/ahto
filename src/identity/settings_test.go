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
