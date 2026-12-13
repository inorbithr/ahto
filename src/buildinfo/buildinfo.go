// Package buildinfo is what one ahto binary knows about itself, answered with no network
// call and no config file (RFC 0054, section 3): the channel it was built for, the commit and
// who built it, the API level and the capabilities Term and other clients read, and how it
// was installed. `ahto version -o json` and GetInfo both read it, so the two cannot differ.
//
// Build time sets four strings (scripts/build.sh, `-X .../src/buildinfo.<name>=...`): channel,
// commit, origin and signer. A build that sets none of them (go build, go run, go test) says
// so: channel "source", build "unknown local", signer "none".
package buildinfo

import (
	"os"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/upgrade"
)

// Set by -ldflags "-X"; empty in a build from source.
var (
	channel string // stable or edge, set by a release build only
	commit  string // the full commit hash
	origin  string // ci or local
	signer  string // the Developer ID Team ID the binary is signed with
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

// capabilities are the optional things this build does, sorted, each one a word of letters,
// digits and "-". A later change appends its own (RFC 0054: service, upgrade-channels,
// path-install); a client ignores the ones it does not know.
var capabilities = []string{"upgrade", "version-fields"}

// Capabilities is a copy of the capability list.
func Capabilities() []string { return append([]string(nil), capabilities...) }

// Channel is stable, edge or source.
func Channel() string {
	switch channel {
	case Stable, Edge:
		return channel
	}
	return Source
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
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range bi.Settings {
			switch kv.Key {
			case "vcs.revision":
				commitHash = kv.Value
			case "vcs.time":
				builtAt = kv.Value
			}
		}
	}
	if commit != "" {
		commitHash = commit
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

func short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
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

// InstalledBy says how this binary got where it is, best effort and with no command run:
// homebrew or apt (the path, through upgrade.PackageManaged), container, source (a build
// that is not a release), script (the place scripts/get.sh installs to), or manual.
func InstalledBy(exe, version string) string {
	if cmd, ok := upgrade.PackageManaged(exe, upgrade.DpkgInfo); ok {
		if strings.HasPrefix(cmd, "brew") {
			return "homebrew"
		}
		return "apt"
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "container"
	}
	if !upgrade.IsRelease(version) {
		return "source"
	}
	if home, err := os.UserHomeDir(); err == nil && datadir.Real(exe) == datadir.Real(home+"/.local/bin/ahto") {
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
// binary at exe whose version string is version.
func Fields(exe, version string) []Field {
	return []Field{
		{"channel", Channel()},
		{"installed-by", InstalledBy(exe, version)},
		{"build", Build()},
		{"signer", Signer()},
		{"api-level", strconv.Itoa(APILevel)},
		{"capabilities", strings.Join(capabilities, ",")},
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
