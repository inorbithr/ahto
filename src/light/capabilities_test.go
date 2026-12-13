package light

import (
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/buildinfo"
)

// The light binary has no upgrade command, and package cli (which declares the capability)
// is not linked into it, so the capabilities its gateway answers in GetInfo are the base
// list only. Run it with and without -tags ahto_light.
func TestLightCapabilitiesHaveNoUpgrade(t *testing.T) {
	if got := buildinfo.Capabilities(); slices.Contains(got, "upgrade") || !slices.Contains(got, "version-fields") {
		t.Errorf("light capabilities %v", got)
	}
}
