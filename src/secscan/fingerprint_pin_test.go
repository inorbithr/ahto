package secscan

import "testing"

// Fingerprints identify findings across runs: the value must not move when its code does.
func TestFingerprintPinned(t *testing.T) {
	if got, want := fingerprint("aws", "AKIA0000"), "sha256:b1d2dcf11cd8a7cd"; got != want {
		t.Errorf("fingerprint = %s, want %s", got, want)
	}
}
