package git

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Version is a Git release.
type Version struct{ Major, Minor, Patch int }

// MinVersion is the oldest Git ahto runs (atlas/rfc/0004, decision 2).
var MinVersion = Version{2, 42, 0}

// FixedVersion is the first release line known to fix CVE-2026-111760 on every line
// after it.
var FixedVersion = Version{2, 56, 1}

// patched are releases that carry the fix for CVE-2026-111760 on an older line: a
// version is patched when it is on the same major.minor line and not older.
//
// The list starts with the three releases named in atlas/rfc/0004 (2026-11-23). The
// backports in between are to be copied from the Git security advisory; that copy was
// not made yet (not verified), so other lines get the warning even when patched.
var patched = []Version{{2, 50, 2}, {2, 55, 1}, {2, 56, 1}}

var versionRE = regexp.MustCompile(`^git version (\d+)\.(\d+)(?:\.(\d+))?`)

// ParseVersion reads the output of `git version`: "git version 2.55.0", with vendor
// suffixes such as " (Apple Git-146)" or ".windows.1" ignored.
func ParseVersion(out string) (Version, error) {
	m := versionRE.FindStringSubmatch(strings.TrimSpace(out))
	if m == nil {
		return Version{}, fmt.Errorf("git: cannot read the version from %q", strings.TrimSpace(out))
	}
	var v Version
	v.Major, _ = strconv.Atoi(m[1])
	v.Minor, _ = strconv.Atoi(m[2])
	if m[3] != "" {
		v.Patch, _ = strconv.Atoi(m[3])
	}
	return v, nil
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Compare returns -1, 0 or +1 as v is older than, equal to or newer than w.
func (v Version) Compare(w Version) int {
	for _, d := range [3]int{v.Major - w.Major, v.Minor - w.Minor, v.Patch - w.Patch} {
		if d < 0 {
			return -1
		}
		if d > 0 {
			return 1
		}
	}
	return 0
}

// Version runs `git version`.
func (r *Runner) Version(ctx context.Context) (Version, error) {
	out, err := r.Run(ctx, "", nil, "version")
	if err != nil {
		return Version{}, err
	}
	return ParseVersion(string(out))
}

// CVEFixed reports whether v has the fix for CVE-2026-111760 (fixed) and whether that
// answer is certain (known): a version on a line with a listed backport is known either
// way; a version on another line older than FixedVersion is not known.
func CVEFixed(v Version) (fixed, known bool) {
	if v.Compare(FixedVersion) >= 0 {
		return true, true
	}
	for _, p := range patched {
		if v.Major == p.Major && v.Minor == p.Minor {
			return v.Patch >= p.Patch, true
		}
	}
	return false, false
}

// CheckLevel is the result of a check: ok, a warning or an error.
type CheckLevel string

const (
	CheckOK    CheckLevel = "ok"
	CheckWarn  CheckLevel = "warn"
	CheckError CheckLevel = "error"
)

// CheckVersion says whether ahto can run with Git v, and why not.
func CheckVersion(v Version) (CheckLevel, string) {
	if v.Compare(MinVersion) < 0 {
		return CheckError, fmt.Sprintf("Git %s or newer is needed (found %s)", MinVersion, v)
	}
	if fixed, _ := CVEFixed(v); fixed {
		return CheckOK, "Git " + v.String()
	}
	return CheckWarn, fmt.Sprintf("Git %s may lack the fix for CVE-2026-111760; upgrade to %s", v, FixedVersion)
}

// RequireVersion returns the Git version, or an error when it is older than MinVersion.
func (r *Runner) RequireVersion(ctx context.Context) (Version, error) {
	v, err := r.Version(ctx)
	if err != nil {
		return v, err
	}
	if level, msg := CheckVersion(v); level == CheckError {
		return v, fmt.Errorf("git: %s", msg)
	}
	return v, nil
}
