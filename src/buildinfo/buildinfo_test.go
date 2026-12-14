package buildinfo

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/upgrade"
)

// With no -ldflags (go build, go test) the binary says it is a build from source.
func TestUnsetDefaults(t *testing.T) {
	if Channel("dev") != Source || Origin() != Local || Signer() != "none" {
		t.Errorf("channel %q origin %q signer %q", Channel("dev"), Origin(), Signer())
	}
	if !strings.HasSuffix(Build(), " local") {
		t.Errorf("Build() = %q", Build())
	}
}

func TestStampedValues(t *testing.T) {
	commit, origin, signer = strings.Repeat("ab", 20), CI, "TEAM123456"
	t.Cleanup(func() { commit, origin, signer = "", "", "" })
	if Origin() != CI || Signer() != "TEAM123456" {
		t.Errorf("origin %q signer %q", Origin(), Signer())
	}
	if got, want := Build(), strings.Repeat("ab", 6)+" ci"; got != want {
		t.Errorf("Build() = %q, want %q", got, want)
	}
	if c, _ := VCS(); c != commit {
		t.Errorf("VCS commit = %q, want the stamped one", c)
	}
	commit = strings.Repeat("ab", 20) + "-dirty" // a build from a changed tree says so
	if got, want := Build(), strings.Repeat("ab", 6)+"-dirty ci"; got != want {
		t.Errorf("dirty Build() = %q, want %q", got, want)
	}
}

// The channel and `ahto upgrade` read the one detector, so they agree on every kind of version.
func TestChannelAgreesWithUpgrade(t *testing.T) {
	cases := []struct {
		version, channel string
		release, stable  bool
	}{
		{"v0.3.0", Stable, true, true},
		{"v0.3.0-edge.4", Edge, true, false},
		{"v0.3.0-rc.1", Source, false, false},
		{"v0.3.0-3-gb937550", Source, false, false},
		{"v0.3.0-3-gb937550-dirty", Source, false, false},
		{"dev", Source, false, false},
		{"", Source, false, false},
	}
	for _, c := range cases {
		if got := Channel(c.version); got != c.channel {
			t.Errorf("Channel(%q) = %q, want %q", c.version, got, c.channel)
		}
		if upgrade.IsRelease(c.version) != c.release || upgrade.IsStable(c.version) != c.stable {
			t.Errorf("%q: IsRelease/IsStable moved from %v/%v", c.version, c.release, c.stable)
		}
		// A release is stable or edge exactly when upgrade says it is a release; stable exactly
		// when upgrade says stable.
		if (Channel(c.version) != Source) != upgrade.IsRelease(c.version) || (Channel(c.version) == Stable) != upgrade.IsStable(c.version) {
			t.Errorf("%q: channel %q disagrees with upgrade", c.version, Channel(c.version))
		}
	}
}

// Term ignores a capability it does not know, so each one must be one plain word, in order,
// with no comma (the version output joins them with one).
func TestCapabilitiesAreWords(t *testing.T) {
	word := regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	caps := Capabilities()
	if !slices.IsSorted(caps) || len(slices.Compact(slices.Clone(caps))) != len(caps) {
		t.Errorf("capabilities not sorted and unique: %v", caps)
	}
	for _, c := range caps {
		if !word.MatchString(c) {
			t.Errorf("capability %q", c)
		}
	}
	c := Capabilities()
	c[0] = "changed"
	if Capabilities()[0] == "changed" {
		t.Error("Capabilities returned the list itself")
	}
	if APILevel < 1 {
		t.Error("APILevel starts at 1")
	}
}

// Every installed-by answer, with the filesystem probes injected.
func TestInstalledByRules(t *testing.T) {
	rel, src := "v0.3.0", "v0.3.0-3-gb937550"
	cases := []struct {
		name    string
		p       probe
		version string
		want    string
	}{
		{"homebrew", probe{pkg: "homebrew"}, rel, "homebrew"},
		{"apt", probe{pkg: "apt", container: true}, rel, "apt"},
		{"source", probe{}, src, "source"},
		{"source in a container", probe{container: true}, src, "source"},
		{"release in a container", probe{container: true}, rel, "container"},
		{"script", probe{script: true}, rel, "script"},
		{"edge script", probe{script: true}, "v0.3.0-edge.1", "script"},
		{"manual", probe{}, rel, "manual"},
	}
	for _, c := range cases {
		if got := installedBy(c.p, c.version); got != c.want {
			t.Errorf("%s: installedBy = %q, want %q", c.name, got, c.want)
		}
	}
}

// Container detection reads Kubernetes' variable too (Docker and Podman markers are files).
func TestInContainerKubernetes(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
	if !inContainer() {
		t.Error("KUBERNETES_SERVICE_HOST set, inContainer false")
	}
}

// The filesystem is read once: the probe is the same value every time, and the running
// binary built by go test is a source build whatever the machine is.
func TestProbeOnce(t *testing.T) {
	first, second := probed(), probed()
	if first != second {
		t.Error("probe differs between calls")
	}
	if got := InstalledBy("dev"); got != "source" {
		t.Errorf("InstalledBy(dev) = %q, want source", got)
	}
	f := Fields("dev")
	if f[len(f)-2].Name != "api-level" || f[len(f)-2].Version != strconv.Itoa(APILevel) {
		t.Errorf("fields: %v", f)
	}
}

func TestDeclare(t *testing.T) {
	t.Cleanup(func() { capMu.Lock(); capabilities = []string{"version-fields"}; capMu.Unlock() })
	Declare("zz-new", "upgrade", "upgrade")
	if got, want := Capabilities(), []string{"upgrade", "version-fields", "zz-new"}; !slices.Equal(got, want) {
		t.Errorf("capabilities %v, want %v", got, want)
	}
}

// What GetInfo and `ahto version` call on every request.
func BenchmarkFields(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_ = Fields("v0.3.0")
	}
}
