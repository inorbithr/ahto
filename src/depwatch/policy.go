package depwatch

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/internal/words"
)

// PolicyPattern matches the paths of the files a repository's policy is read from: its
// own .ahto/deps.yaml first, else its .github/dependabot.yml, whose shape it shares.
const PolicyPattern = `^(\.ahto/deps\.ya?ml|\.github/dependabot\.ya?ml)$`

// DefaultCooldown is the days a version waits after its release when no policy names
// any: a compromised release usually surfaces within days.
const DefaultCooldown = 7

// The kinds of an update, as semver ranks them.
const (
	Major = "major"
	Minor = "minor"
	Patch = "patch"
)

// Policy is how a repository takes updates: how long each version waits (the cooldown)
// and which updates it never takes. Its zero value is the default: seven days for every
// update, nothing ignored.
type Policy struct {
	// Source is the file it was read from; empty for the default.
	Source string
	// Cooldown is the top-level cooldown of .ahto/deps.yaml, for every ecosystem.
	Cooldown *Cooldown
	// Ecosystems are each ecosystem's entry, by package_versions' name.
	Ecosystems map[string]Entry
}

// Entry is one ecosystem's entry of updates.
type Entry struct {
	Cooldown *Cooldown
	Ignore   []Ignore
}

// Cooldown is Dependabot's cooldown: days per kind of update, with the packages it covers.
type Cooldown struct {
	Default int      `yaml:"default-days"`
	Major   *int     `yaml:"semver-major-days"`
	Minor   *int     `yaml:"semver-minor-days"`
	Patch   *int     `yaml:"semver-patch-days"`
	Include []string `yaml:"include"`
	Exclude []string `yaml:"exclude"`
}

// Ignore is Dependabot's ignore: the updates of the packages it names that are never
// taken, by version range or kind; neither ignores the package.
type Ignore struct {
	Name        string   `yaml:"dependency-name"`
	Versions    []string `yaml:"versions"`
	UpdateTypes []string `yaml:"update-types"`
}

// update is one entry of Dependabot's updates. The YAML reader names its type at each value that is none, so it has a name.
type update struct {
	Ecosystem string    `yaml:"package-ecosystem"`
	Cooldown  *Cooldown `yaml:"cooldown"`
	Ignore    []Ignore  `yaml:"ignore"`
}

// ecosystems maps Dependabot's package-ecosystem names to package_versions'.
var ecosystems = map[string]string{
	"gomod": deps.Go, "npm": deps.NPM, "github-actions": deps.Actions, "mise": deps.Mise,
}

// ParsePolicy reads the policy file at source.
func ParsePolicy(source string, data []byte) (Policy, error) {
	var f struct {
		Cooldown *Cooldown `yaml:"cooldown"`
		Updates  []update  `yaml:"updates"`
	}
	if err := deps.ReadYAML(data, &f); err != nil {
		return Policy{}, fmt.Errorf("%s: %s", source, words.Clip(err.Error(), 400)) // it has a line for each fault
	}
	p := Policy{Source: source, Cooldown: f.Cooldown, Ecosystems: map[string]Entry{}}
	for _, u := range f.Updates {
		eco, ok := ecosystems[u.Ecosystem]
		if _, seen := p.Ecosystems[eco]; !ok || seen {
			continue // an ecosystem ahto does not watch, or one with several directories: the first wins
		}
		p.Ecosystems[eco] = Entry{Cooldown: u.Cooldown, Ignore: u.Ignore}
	}
	return p, nil
}

// LoadPolicy reads the policy among files (path to contents, of the paths PolicyPattern
// matches): .ahto/deps.yaml first, then .github/dependabot.yml, else the default.
func LoadPolicy(files map[string][]byte) (Policy, error) {
	for _, p := range []string{".ahto/deps.yaml", ".ahto/deps.yml", ".github/dependabot.yml", ".github/dependabot.yaml"} {
		if data, ok := files[p]; ok {
			return ParsePolicy(p, data)
		}
	}
	return Policy{}, nil
}

// cooldown is the cooldown that applies to an ecosystem: its entry's, else the top-level.
func (p Policy) cooldown(eco string) *Cooldown {
	if c := p.Ecosystems[eco].Cooldown; c != nil {
		return c
	}
	return p.Cooldown
}

// Days is how many days an update of kind to package name waits after its release.
func (p Policy) Days(eco, name, kind string) int {
	c := p.cooldown(eco)
	if c == nil {
		return DefaultCooldown
	}
	if (len(c.Include) > 0 && !matchAny(c.Include, name)) || matchAny(c.Exclude, name) {
		return 0
	}
	for _, k := range []struct {
		kind string
		days *int
	}{{Major, c.Major}, {Minor, c.Minor}, {Patch, c.Patch}} {
		if k.kind == kind && k.days != nil {
			return *k.days
		}
	}
	return c.Default
}

// Ignored says whether the policy never takes version of package name as an update of kind.
func (p Policy) Ignored(eco, name, version, kind string) bool {
	for _, ig := range p.Ecosystems[eco].Ignore {
		if !match(ig.Name, name) {
			continue
		}
		if len(ig.Versions) == 0 && len(ig.UpdateTypes) == 0 {
			return true
		}
		for _, t := range ig.UpdateTypes {
			if strings.TrimPrefix(t, "version-update:semver-") == kind {
				return true
			}
		}
		for _, r := range ig.Versions {
			if inRange(eco, version, r) {
				return true
			}
		}
	}
	return false
}

// match says whether name matches a Dependabot dependency-name, where * matches any
// run of characters, slashes included, and case does not count.
func match(pattern, name string) bool {
	if !strings.Contains(pattern, "*") {
		return strings.EqualFold(pattern, name)
	}
	parts := strings.Split(pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	ok, _ := regexp.MatchString("(?i)^"+strings.Join(parts, ".*")+"$", name)
	return ok
}

func matchAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if match(p, name) {
			return true
		}
	}
	return false
}

// inRange says whether version falls in a Dependabot versions range: an exact version,
// a list of comparisons such as ">= 2.0, < 3" or a wildcard such as 4.x or 4.*.
func inRange(eco, version, r string) bool {
	r = strings.TrimSpace(r)
	if strings.HasSuffix(r, ".x") || strings.HasSuffix(r, ".*") {
		prefix := strings.TrimPrefix(r[:len(r)-2], "v")
		return strings.HasPrefix(strings.TrimPrefix(version, "v")+".", prefix+".")
	}
	for _, part := range strings.Split(r, ",") {
		part = strings.TrimSpace(part)
		v := strings.TrimLeft(part, "<>=!~^ ")
		op := strings.TrimSpace(part[:len(part)-len(v)])
		c := deps.Compare(eco, version, v)
		ok := false
		switch op {
		case "", "=", "==":
			ok = c == 0
		case "!=":
			ok = c != 0
		case "<":
			ok = c < 0
		case "<=":
			ok = c <= 0
		case ">":
			ok = c > 0
		case ">=":
			ok = c >= 0
		default:
			return false // ~ and ^ ranges are not read; they ignore nothing
		}
		if !ok {
			return false
		}
	}
	return true
}

// canon is a version as golang.org/x/mod/semver reads it.
func canon(v string) string {
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return v
}

// Kind is the kind of the update from one version to another, major, minor or patch,
// read literally as Dependabot reads it (0.1 to 0.2 is minor).
func Kind(from, to string) string {
	f, t := canon(from), canon(to)
	switch {
	case semver.Major(f) != semver.Major(t):
		return Major
	case semver.MajorMinor(f) != semver.MajorMinor(t):
		return Minor
	}
	return Patch
}
