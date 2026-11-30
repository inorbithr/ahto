// Package depwatch watches the package registries for new versions of what the lake's
// repositories use, and plans the updates ahto would propose (atlas/rfc/0027, chunk 1).
//
// It reads and plans only: a sync writes the registries' versions to package_versions
// and the updates it would have proposed to deps_shadow, and nothing is written to a
// repository. The readers ask the Go module proxy (and the module index for what changed),
// the npm registry, git ls-remote for GitHub Actions and mise ls-remote for mise tools.
package depwatch

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/lake"
)

// Want is one version of a package a repository uses directly: a module in go.mod, a
// package in package.json, an action a workflow calls or a tool mise.toml installs.
type Want struct {
	Ecosystem string
	Name      string
	Current   string
	// Paths are the files that pin it.
	Paths []string
	// Fixes are the advisories the repository is exposed to through this version, each
	// with the lowest version that fixes it.
	Fixes []Fix
}

// Fix is an advisory and the version that fixes it.
type Fix struct {
	ID      string
	Version string
}

// Target is one repository to plan: its direct dependencies at a commit and its policy.
type Target struct {
	Repo   string
	Commit string
	Policy Policy
	Wants  []Want
}

// Release is one version a registry lists.
type Release struct {
	Version string
	// Published is when the registry published it; zero when the registry gives no date.
	Published time.Time
	// Yanked is a version its publisher retracted, deprecated or yanked.
	Yanked bool
}

// Query asks a reader for the versions of one package.
type Query struct {
	Name string
	// Dated are the versions whose publication date is kept already, so a reader that
	// pays a request per date (the Go proxy) can skip them.
	Dated map[string]bool
}

// Reader lists the versions of the packages of one ecosystem.
type Reader interface {
	// Ecosystem is the ecosystem it reads, as package_versions names it.
	Ecosystem() string
	// Source is where it reads, for package_versions.source.
	Source() string
	// Releases lists every version of the package q names.
	Releases(ctx context.Context, q Query) ([]Release, error)
}

// key names a package of an ecosystem.
type key struct{ eco, name string }

// Index is package_versions by package, each package's versions oldest first.
type Index map[key][]lake.PackageVersionRow

// NewIndex indexes rows.
func NewIndex(rows []lake.PackageVersionRow) Index {
	ix := Index{}
	for _, r := range rows {
		k := key{r.Ecosystem, r.Name}
		ix[k] = append(ix[k], r)
	}
	for k, rs := range ix {
		slices.SortFunc(rs, func(a, b lake.PackageVersionRow) int { return deps.Compare(k.eco, a.Version, b.Version) })
	}
	return ix
}

// Versions are the versions kept for a package, oldest first; nil before its first sync.
func (ix Index) Versions(eco, name string) []lake.PackageVersionRow { return ix[key{eco, name}] }

// Rows are every row of the index, by ecosystem, name and version.
func (ix Index) Rows() []lake.PackageVersionRow {
	keys := make([]key, 0, len(ix))
	for k := range ix {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key) int { return cmp.Or(cmp.Compare(a.eco, b.eco), cmp.Compare(a.name, b.name)) })
	var out []lake.PackageVersionRow
	for _, k := range keys {
		out = append(out, ix[k]...)
	}
	return out
}

// micros is t in microseconds since 1970 UTC; nil when t is zero.
func micros(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	v := t.UnixMicro()
	return &v
}

// fromMicros is the time of a microsecond count; zero for nil.
func fromMicros(v *int64) time.Time {
	if v == nil {
		return time.Time{}
	}
	return time.UnixMicro(*v).UTC()
}
