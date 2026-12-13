package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/bundle"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/invite"
)

// setBuild sets what scripts/build.sh compiles in, for one test.
func setBuild(t *testing.T, key, revoked, floor string) {
	t.Helper()
	k, r, f := publisherKey, revokedKeys, buildFloor
	t.Cleanup(func() { publisherKey, revokedKeys, buildFloor = k, r, f })
	publisherKey, revokedKeys, buildFloor = key, revoked, floor
}

func TestReleaseTrustCompiledIn(t *testing.T) {
	pub, s := bundleTestKey(t)
	setBuild(t, s, " "+strings.ToUpper(bundle.KeyID(pub))+" ", "2026-12-01T00:00:00Z")
	tr, err := releaseTrust()
	if err != nil || len(tr.Keys) != 1 || !tr.Keys[0].Equal(pub) || !tr.Floor.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("trust = %+v, %v", tr, err)
	}
	if len(tr.Revoked) != 1 || tr.Revoked[0] != bundle.KeyID(pub) {
		t.Errorf("an upper-case, padded revoked id was not read as the id: %v", tr.Revoked)
	}
}

// An empty or a malformed compiled key leaves no key, so every release is refused; a build
// with no floor keeps a zero floor, which the check refuses; a malformed revoked list is an error.
func TestReleaseTrustRefusalsAtTheCli(t *testing.T) {
	for _, key := range []string{"", "ed25519:!!!", "rsa:AAAA", "ed25519:AAAA"} {
		setBuild(t, key, "", "2026-12-01T00:00:00Z")
		if tr, err := releaseTrust(); err != nil || len(tr.Keys) != 0 {
			t.Errorf("key %q: keys = %d, err = %v", key, len(tr.Keys), err)
		}
	}
	_, s := bundleTestKey(t)
	setBuild(t, s, "", "")
	if tr, err := releaseTrust(); err != nil || !tr.Floor.IsZero() {
		t.Errorf("no floor: %+v, %v", tr, err)
	}
	setBuild(t, s, "", "yesterday")
	if tr, err := releaseTrust(); err != nil || !tr.Floor.IsZero() {
		t.Errorf("a floor that does not parse must stay zero: %+v, %v", tr, err)
	}
	setBuild(t, s, "abc", "2026-12-01T00:00:00Z")
	if _, err := releaseTrust(); err == nil {
		t.Error("a revoked id that is not 16 hex was ignored")
	}
}

// One key signs bundles and releases, so one revoked list covers both: a bundle key on it is
// refused by `bundle fetch` too.
func TestBundleKeysRefuseRevoked(t *testing.T) {
	t.Setenv(envBundleKeys, "")
	pub, s := bundleTestKey(t)
	setBuild(t, s, bundle.KeyID(pub), "2026-12-01T00:00:00Z")
	if _, err := bundleKeys(nil); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("a revoked compiled-in key was trusted for a bundle: %v", err)
	}
	if _, err := bundleKeys([]string{p2p.FormatCA(pub)}); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("a revoked key given by flag was trusted: %v", err)
	}
	other, otherKey := bundleTestKey(t)
	got, err := bundleKeys([]string{otherKey})
	if err != nil || len(got) != 1 || !got[0].Equal(other) {
		t.Fatalf("a key that is not revoked: %v, %v", got, err)
	}
}

// The upgrade tests cannot import src/p2p/invite, so they spell its prefix: keep the two the same.
func TestInvitePrefixIsTheOneTheUpgradeTestsUse(t *testing.T) {
	if invite.Domain != "ahto/p2p-invite/v1\n" {
		t.Fatalf("invite.Domain = %q: update the literal in src/upgrade/signed_test.go", invite.Domain)
	}
}
