package lake

import (
	"errors"
	"fmt"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// Location is a lake directory other than lake.dir that a crawl writes some
// repositories into: the ones it names, and the ones under the organizations it names.
// Each location is a whole lake of its own, with its own marker, lock, manifest, mirrors
// and tables (atlas/rfc/0004, Locations).
type Location struct {
	// Dir is the lake directory. Required.
	Dir string `yaml:"dir"`
	// Repos are repositories, as a URL or host and path: github.com/torvalds/linux.
	Repos []string `yaml:"repos"`
	// Orgs are organizations or groups, as host and path: github.com/rust-lang. A
	// repository anywhere below one belongs to it. A local directory works too.
	Orgs []string `yaml:"orgs"`
}

// Placement is where a crawl writes one repository, and why.
type Placement struct {
	// Dir is the lake directory.
	Dir string
	// By is "repo", "org" or "default".
	By string
	// Match is the repository or organization that matched; empty for the default.
	Match string
}

// DirFor is the lake a crawl of the repository with this identity key writes into: the
// location that names the repository, else the location with the longest organization
// that holds it, else lake.dir.
func (s Settings) DirFor(identityKey string) Placement {
	best := Placement{Dir: s.Dir, By: "default"}
	for _, l := range s.Locations {
		for _, r := range l.Repos {
			if k, err := locationKey(r); err == nil && k == identityKey {
				return Placement{Dir: l.Dir, By: "repo", Match: k}
			}
		}
		for _, o := range l.Orgs {
			k, err := locationKey(o)
			if err == nil && strings.HasPrefix(identityKey, k+"/") && (best.By != "org" || len(k) > len(best.Match)) {
				best = Placement{Dir: l.Dir, By: "org", Match: k}
			}
		}
	}
	return best
}

// locationKey reads a repository or organization the way crawl reads its argument, so it
// compares with an identity key: host lower case, no scheme, no user, no trailing "/" or
// ".git". Host and path without a scheme is read as https.
func locationKey(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("empty")
	}
	raw := s
	if !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, ".") && !strings.Contains(s, ":") {
		raw = "https://" + s
	}
	n, err := git.NormalizeURL(raw)
	if err != nil {
		return "", err
	}
	return n.IdentityKey, nil
}

// validateLocations reports a location with no directory or nothing to hold, an entry
// that does not read as a repository or organization, and a repository or organization
// two locations both claim.
func (s Settings) validateLocations() []error {
	var errs []error
	seen := map[string]string{}
	for i, l := range s.Locations {
		at := fmt.Sprintf("lake.locations[%d]", i)
		if l.Dir == "" {
			errs = append(errs, fmt.Errorf("%s.dir: empty", at))
		}
		if len(l.Repos)+len(l.Orgs) == 0 {
			errs = append(errs, fmt.Errorf("%s: names no repos and no orgs", at))
		}
		for kind, list := range map[string][]string{"repos": l.Repos, "orgs": l.Orgs} {
			for j, e := range list {
				k, err := locationKey(e)
				if err == nil && kind == "repos" && !strings.Contains(k, "/") {
					err = errors.New("names a host, not a repository")
				}
				if err != nil {
					errs = append(errs, fmt.Errorf("%s.%s[%d]: %q: %w", at, kind, j, e, err))
					continue
				}
				key := kind + " " + k
				if prev, ok := seen[key]; ok {
					errs = append(errs, fmt.Errorf("%s.%s[%d]: %s is in %s too", at, kind, j, k, prev))
				}
				seen[key] = at
			}
		}
	}
	return errs
}
