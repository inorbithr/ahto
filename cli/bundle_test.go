package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/p2p"
)

func bundleTestKey(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, p2p.FormatCA(pub)
}

// bundleKeys trusts the flag keys first, then the environment's, then the build's.
func TestBundleKeysOrder(t *testing.T) {
	f1, f1s := bundleTestKey(t)
	e1, e1s := bundleTestKey(t)
	e2, e2s := bundleTestKey(t)
	c1, c1s := bundleTestKey(t)
	t.Setenv(envBundleKeys, e1s+", "+e2s)
	old := trustedBundleKeys
	trustedBundleKeys = []string{c1s}
	t.Cleanup(func() { trustedBundleKeys = old })

	got, err := bundleKeys([]string{f1s})
	if err != nil {
		t.Fatal(err)
	}
	want := []ed25519.PublicKey{f1, e1, e2, c1}
	if len(got) != len(want) {
		t.Fatalf("got %d keys, want %d", len(got), len(want))
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Errorf("key %d is out of order", i)
		}
	}
}

func TestBundleKeysRefusals(t *testing.T) {
	t.Setenv(envBundleKeys, "")
	old := trustedBundleKeys
	trustedBundleKeys = nil
	t.Cleanup(func() { trustedBundleKeys = old })

	if _, err := bundleKeys([]string{"not-a-key"}); err == nil {
		t.Error("a malformed key was accepted")
	}
	t.Setenv(envBundleKeys, "ed25519:!!!")
	if _, err := bundleKeys(nil); err == nil {
		t.Error("a malformed environment key was accepted")
	}
	t.Setenv(envBundleKeys, "")
	_, err := bundleKeys(nil)
	if err == nil || !strings.Contains(err.Error(), "--key") || !strings.Contains(err.Error(), "AHTO_BUNDLE_TRUSTED_KEYS") {
		t.Fatalf("no-key error = %v, want a hint naming --key and AHTO_BUNDLE_TRUSTED_KEYS", err)
	}
}

// With no --dir the lake lands under the data folder's bundles directory, one folder per
// prefix, and with no data folder the command asks for --dir.
func TestBundleDefaultDir(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	want := filepath.Join(data, "ahto", "bundles", "crawls", "ahto")
	if got := lakedir.Bundles("crawls/ahto"); got != want {
		t.Fatalf("default dir = %q, want %q", got, want)
	}
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	if got := lakedir.Bundles("crawls/ahto"); got != "" {
		t.Fatalf("with no data folder the default dir = %q, want empty (the command asks for --dir)", got)
	}
}
