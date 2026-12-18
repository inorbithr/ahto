package identity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The config folder helpers: XDG first, the key and session names per gateway, a private
// folder made 0700 and refused when it is a symlink or others can write it, a session file
// that is written 0600 and read back only while it stays private.
func TestRemoteFiles(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	dir, err := RemoteDir()
	if err != nil || dir != filepath.Join(cfg, "ahto") {
		t.Fatalf("RemoteDir %q %v", dir, err)
	}
	if err := EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("folder %v %v", fi, err)
	}
	for base, want := range map[string]string{
		"https://demo.example":      "demo.example.key",
		"https://Demo.Example":      "demo.example.key",
		"https://demo.example:443":  "demo.example.key",
		"http://demo.example:80":    "demo.example.key",
		"https://demo.example:8443": "demo.example_8443.key",
		"http://127.0.0.1:8088":     "127.0.0.1_8088.key",
		"http://demo.example:443":   "demo.example_443.key",
	} {
		got, err := DefaultKeyFile(dir, base)
		if err != nil || filepath.Base(got) != want {
			t.Fatalf("DefaultKeyFile(%s) = %q %v, want %s", base, got, err, want)
		}
	}
	if got, err := DefaultKeyFile(dir, "https://[::1]:9"); err == nil {
		t.Fatalf("an IPv6 host named a key file %q", got)
	}
	key := filepath.Join(dir, "demo.example.key")
	if _, ok, err := LoadSession(key); ok || err != nil {
		t.Fatalf("no session yet: %v %v", ok, err)
	}
	if err := SaveSession(key, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := SaveSession(key, "s2"); err != nil {
		t.Fatal(err)
	}
	if s, ok, err := LoadSession(key); s != "s2" || !ok || err != nil {
		t.Fatalf("LoadSession %q %v %v", s, ok, err)
	}
	if fi, _ := os.Stat(SessionFile(key)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("session mode %v", fi.Mode().Perm())
	}
	if err := os.Chmod(SessionFile(key), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadSession(key); err == nil {
		t.Fatal("a group-readable session was read")
	}
	if err := os.Chmod(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDir(dir); err == nil {
		t.Fatal("a group-writable folder was accepted")
	}
	link := filepath.Join(cfg, "link")
	if err := os.Symlink(cfg, link); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDir(link); err == nil {
		t.Fatal("a symlink was accepted")
	}
}

// Where the owner of a file cannot be read (not unix), the default folder and the kept session are
// refused, with the way out; the seam stands in for that platform.
func TestNoOwnerCheck(t *testing.T) {
	old := ownerChecked
	ownerChecked = false
	t.Cleanup(func() { ownerChecked = old })
	dir := t.TempDir()
	for name, err := range map[string]error{
		"EnsurePrivateDir": EnsurePrivateDir(dir),
		"LoadSession":      func() error { _, _, err := LoadSession(filepath.Join(dir, "x.key")); return err }(),
	} {
		if err == nil || !strings.Contains(err.Error(), "no owner check on this platform yet; pass --key and --print") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
