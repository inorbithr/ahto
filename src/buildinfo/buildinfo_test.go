package buildinfo

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// With no -ldflags (go build, go test) the binary says it is a build from source.
func TestUnsetDefaults(t *testing.T) {
	if Channel() != Source || Origin() != Local || Signer() != "none" {
		t.Errorf("channel %q origin %q signer %q", Channel(), Origin(), Signer())
	}
	if !strings.HasSuffix(Build(), " local") {
		t.Errorf("Build() = %q", Build())
	}
}

func TestStampedValues(t *testing.T) {
	channel, commit, origin, signer = Edge, strings.Repeat("ab", 20), CI, "TEAM123456"
	t.Cleanup(func() { channel, commit, origin, signer = "", "", "", "" })
	if Channel() != Edge || Origin() != CI || Signer() != "TEAM123456" {
		t.Errorf("channel %q origin %q signer %q", Channel(), Origin(), Signer())
	}
	if got, want := Build(), strings.Repeat("ab", 6)+" ci"; got != want {
		t.Errorf("Build() = %q, want %q", got, want)
	}
	if c, _ := VCS(); c != commit {
		t.Errorf("VCS commit = %q, want the stamped one", c)
	}
	channel = "nightly" // not a channel: never repeated
	if Channel() != Source {
		t.Errorf("unknown channel read as %q", Channel())
	}
}

// Term ignores a capability it does not know, so each one must be one plain word, in order,
// with no comma (the version output joins them with one).
func TestCapabilitiesAreWords(t *testing.T) {
	word := regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	if !slices.IsSorted(capabilities) || len(slices.Compact(slices.Clone(capabilities))) != len(capabilities) {
		t.Errorf("capabilities not sorted and unique: %v", capabilities)
	}
	for _, c := range capabilities {
		if !word.MatchString(c) {
			t.Errorf("capability %q", c)
		}
	}
	c := Capabilities()
	c[0] = "changed"
	if capabilities[0] == "changed" {
		t.Error("Capabilities returned the list itself")
	}
	if APILevel < 1 {
		t.Error("APILevel starts at 1")
	}
}

func TestInstalledBy(t *testing.T) {
	cases := []struct{ exe, version, want string }{
		{"/opt/homebrew/Cellar/ahto/0.3.0/bin/ahto", "v0.3.0", "homebrew"},
		{"/tmp/x/ahto", "v0.3.0-3-gb937550", "source"},
		{"/tmp/x/ahto", "dev", "source"},
	}
	for _, c := range cases {
		if got := InstalledBy(c.exe, c.version); got != c.want && (c.want != "source" || got != "container") {
			t.Errorf("InstalledBy(%q, %q) = %q, want %q", c.exe, c.version, got, c.want)
		}
	}
	f := Fields("/tmp/x/ahto", "dev")
	if f[len(f)-2].Name != "api-level" || f[len(f)-2].Version != strconv.Itoa(APILevel) {
		t.Errorf("fields: %v", f)
	}
}
