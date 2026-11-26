package lake

import "testing"

// The checksum is stored in every manifest: the value must not move when its code does.
func TestManifestSumPinned(t *testing.T) {
	got, err := Manifest{}.sum()
	if want := "sha256:abca5ec832e8822415dd5d5c3fa45e83d04af6a15073ef18e5759d510cac3637"; err != nil || got != want {
		t.Errorf("sum = %s %v, want %s", got, err, want)
	}
}
