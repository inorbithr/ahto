//go:build linux

package cli

import (
	"strings"
	"testing"
)

// The test binary sits in a folder the user made, so the host refuses to run from it and
// says how to install a root-owned copy.
func TestCheckHostBinary(t *testing.T) {
	err := checkHostBinary("someone")
	if err == nil {
		t.Skip("the test binary is root-owned here")
	}
	for _, want := range []string{"runs as root from", "someone can change", "sudo install -m 0755 -o root -g root"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}
