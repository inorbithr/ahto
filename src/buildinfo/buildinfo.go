// Package buildinfo is what one ahto binary knows about itself, answered with no network
// call and no config file (RFC 0054, section 3): the channel it was built for, the commit and
// who built it, the API level and the capabilities Term and other clients read, and how it
// was installed. `ahto version -o json` and GetInfo both read it, so the two cannot differ.
//
// Build time sets three strings (scripts/build.sh, `-X .../src/buildinfo.<name>=...`): commit,
// origin and signer. The channel is not stamped: it is read from the version string with the
// one detector `ahto upgrade` uses (upgrade.IsRelease), so the two cannot disagree. A build that
// sets none of them (go build, go run, go test) says so: channel "source", build "unknown
// local", signer "none".
//
// What the filesystem says (the path of the binary, the package manager, a container, the
// install place) cannot change within a process, so it is read once, on first use.
package buildinfo

import (
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/upgrade"
)

// Set by -ldflags "-X"; empty in a build from source.
var (
	commit string // the full commit hash
	origin string // ci or local
	signer string // the Developer ID Team ID the binary is signed with
)

// Channels, and the values of Origin.
const (
	Stable = "stable"
	Edge   = "edge"
	Source = "source"
	CI     = "ci"
	Local  = "local"
)

// APILevel is raised by one whenever behaviour Term (or another client that reads it)
// can see changes: a field removed or its meaning changed, a command it calls changed. A new
// field or a new capability does not raise it. Level 1 is the first one that says so.
//
// The range rule for a client (docs/commands.md#ahto-version): the client names the lowest and the
// highest level it was written for. Below the lowest it refuses and says to update ahto. Above
// the highest it still runs, and uses only the capabilities it knows: it ignores the others.
const APILevel = 1

// The capabilities are what the running binary registers, not what the source tree has: the
// base list is what every build has (the version fields themselves), and a package that adds a
// command or a service declares it from its init with Declare (package cli declares "upgrade";
// the light build does not link it, so it never says it). RFC 0054 later appends service,
// upgrade-channels and path-install the same way. Each one is a word of letters, digits and "-";
// a client ignores the ones it does not know, and a published name never changes meaning.
var (
	capMu        sync.Mutex
	capabilities = []string{"version-fields"}
)

// Declare adds capabilities this binary has. Call it from init.
func Declare(names ...string) {
	capMu.Lock()
	defer capMu.Unlock()
	for _, n := range names {
		if !slices.Contains(capabilities, n) {
			capabilities = append(capabilities, n)
		}
	}
	slices.Sort(capabilities)
}

// Capabilities is a sorted copy of the capability list.
func Capabilities() []string {
	capMu.Lock()
	defer capMu.Unlock()
	return slices.Clone(capabilities)
}

// Channel is stable, edge or source, read from version with the detector `ahto upgrade`
// uses: a release tag (vX.Y.Z) is stable, an edge prerelease is edge, anything else (a
// describe string, -dirty, -rc.N, dev) is source. It is information; update logic reads
// upgrade.IsRelease and IsStable itself.
func Channel(version string) string {
	if !upgrade.IsRelease(version) {
		return Source
	}
	if upgrade.ChannelOf(version) == Edge {
		return Edge
	}
	return Stable
}

// Origin says who built the binary: ci, or local (also when the build did not say).
func Origin() string {
	if origin == CI {
		return CI
	}
	return Local
}

// Signer is the Team ID the binary is signed with, "none" until a Developer ID signs it.
func Signer() string {
	if signer == "" {
		return "none"
	}
	return signer
}

// VCS is the commit and the commit time the binary was built from: the commit the build
// stamped, else Go's own stamp (go build in a git checkout); empty when the build has none.
func VCS() (commitHash, builtAt string) {
	var dirty bool
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range bi.Settings {
			switch kv.Key {
			case "vcs.revision":
				commitHash = kv.Value
			case "vcs.time":
				builtAt = kv.Value
			case "vcs.modified":
				dirty = kv.Value == "true"
			}
		}
	}
	if dirty && commitHash != "" {
		commitHash += dirtySuffix
	}
	if commit != "" {
		commitHash = commit // stamped by build.sh, with the suffix when the tree was dirty
	}
	return commitHash, builtAt
}

// Build is "<commit> <ci|local>", the commit in 12 characters or "unknown".
func Build() string {
	c, _ := VCS()
	if c == "" {
		c = "unknown"
	}
	return short(c) + " " + Origin()
}

const dirtySuffix = "-dirty"

// short is the commit in 12 characters; a build from a changed tree keeps its -dirty mark.
func short(c string) string {
	base := strings.TrimSuffix(c, dirtySuffix)
	if len(base) > 12 {
		base = base[:12]
	}
	return base + c[len(strings.TrimSuffix(c, dirtySuffix)):]
}

// CGO is Go's CGO_ENABLED setting of this build, "unknown" when it is not recorded.
func CGO() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "CGO_ENABLED" {
				return s.Value
			}
		}
	}
	return "unknown"
}

// probe is what the filesystem says about the running binary, read once.
type probe struct {
	exe       string // resolved path, "" when unknown
	pkg       string // homebrew or apt when a package manager owns the path, else ""
	container bool   // a container runtime marker is present
	script    bool   // the binary is where scripts/get.sh puts it
}

// readProbe reads the dpkg list, the container markers and the home directory; it runs once.
func readProbe() probe {
	exe := Exe()
	p := probe{exe: exe, container: inContainer()}
	if cmd, ok := upgrade.PackageManaged(exe, upgrade.DpkgInfo); ok {
		p.pkg = "apt"
		if strings.HasPrefix(cmd, "brew") {
			p.pkg = "homebrew"
		}
	}
	name := "ahto"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if home, err := os.UserHomeDir(); err == nil {
		p.script = datadir.Real(exe) == datadir.Real(home+"/.local/bin/"+name)
	}
	return p
}

// inContainer is true when Docker (/.dockerenv), Podman (/run/.containerenv) or Kubernetes
// (KUBERNETES_SERVICE_HOST) says so.
func inContainer() bool {
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return os.Getenv("KUBERNETES_SERVICE_HOST") != ""
}

var probed = sync.OnceValue(readProbe)

// InstalledBy says how the running binary got where it is, best effort and with no command
// run: homebrew or apt (the path, through upgrade.PackageManaged), source (a build that is
// not a release, in a container or not), container (a release in a container), script (the
// place scripts/get.sh installs to) or manual. The filesystem is read once per process.
func InstalledBy(version string) string { return installedBy(probed(), version) }

func installedBy(p probe, version string) string {
	switch {
	case p.pkg != "":
		return p.pkg
	case !upgrade.IsRelease(version):
		return "source"
	case p.container:
		return "container"
	case p.script:
		return "script"
	}
	return "manual"
}

// Field is one entry of `ahto version -o json`.
type Field struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Fields are the entries RFC 0054 appends to `ahto version`, in order, for the running
// binary whose version string is version.
func Fields(version string) []Field {
	return []Field{
		{"channel", Channel(version)},
		{"installed-by", InstalledBy(version)},
		{"build", Build()},
		{"signer", Signer()},
		{"api-level", strconv.Itoa(APILevel)},
		{"capabilities", strings.Join(Capabilities(), ",")},
	}
}

// Exe is the resolved path of the running binary, "" when it cannot be found.
func Exe() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return datadir.Real(p)
}
