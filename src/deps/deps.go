// Package deps reads the dependency manifests and lockfiles of a repository into the
// packages it depends on, and compares package versions the way each ecosystem does, so
// an advisory's ranges can be checked against them (atlas/rfc/0009, step B).
//
// It reads bytes only: the caller finds the files at a commit and hands them over.
package deps

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
)

// Ecosystem names, spelled as OSV spells them.
const (
	Go        = "Go"
	NPM       = "npm"
	Crates    = "crates.io"
	PyPI      = "PyPI"
	Packagist = "Packagist"
	RubyGems  = "RubyGems"
)

// Ecosystems are the ecosystems of the manifests Parse reads (the pins are apart).
var Ecosystems = []string{Go, NPM, Crates, PyPI, Packagist, RubyGems}

// Dependency is one package a manifest pins.
type Dependency struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	// Direct is true when the project names the package itself, not only through
	// another package. A lockfile with no project file beside it says false.
	Direct bool `json:"direct"`
	// Dev is true when the manifest itself marks the package as used for development only
	// (package-lock and pnpm "dev", composer "packages-dev", Pipfile "develop", poetry's
	// "dev" category or group). False where the format has no mark: that counts as shipped.
	// It is never guessed from a path or a name.
	Dev bool `json:"dev,omitempty"`
	// Local is true when the manifest replaces the package with a folder of the project
	// (a go.mod replace to a path). It is listed and counted, but never matched against
	// advisories or watched for updates: the version it names is not the code that builds.
	Local bool `json:"local,omitempty"`
	// Path is the manifest the dependency was read from.
	Path string `json:"path"`
}

// Sibling reads another file in the same directory as the manifest, by base name; nil
// when there is none.
type Sibling func(name string) []byte

// kinds are the files Parse reads, by base name, and what each holds.
var kinds = []struct {
	re        *regexp.Regexp
	ecosystem string
	parse     func(data []byte, sib Sibling) ([]Dependency, error)
}{
	{regexp.MustCompile(`^go\.mod$`), Go, parseGoMod},
	{regexp.MustCompile(`^(package-lock|npm-shrinkwrap)\.json$`), NPM, parsePackageLock},
	{regexp.MustCompile(`^yarn\.lock$`), NPM, parseYarnLock},
	{regexp.MustCompile(`^pnpm-lock\.yaml$`), NPM, parsePnpmLock},
	{regexp.MustCompile(`^Cargo\.lock$`), Crates, parseCargoLock},
	{regexp.MustCompile(`^poetry\.lock$`), PyPI, parsePoetryLock},
	{regexp.MustCompile(`^uv\.lock$`), PyPI, parseUvLock},
	{regexp.MustCompile(`^Pipfile\.lock$`), PyPI, parsePipfileLock},
	{regexp.MustCompile(`^requirements([._-][A-Za-z0-9._-]*)?\.txt$`), PyPI, parseRequirements},
	{regexp.MustCompile(`^composer\.lock$`), Packagist, parseComposerLock},
	{regexp.MustCompile(`^Gemfile\.lock$`), RubyGems, parseGemfileLock},
}

// Siblings are the project files Parse may ask for beside a lockfile, to tell direct
// dependencies from the rest.
var Siblings = []string{"package.json", "Cargo.toml", "pyproject.toml", "Pipfile", "composer.json"}

// Kind is the ecosystem of the manifest at p, and whether Parse reads it.
func Kind(p string) (string, bool) {
	base := path.Base(p)
	for _, k := range kinds {
		if k.re.MatchString(base) {
			return k.ecosystem, true
		}
	}
	return "", false
}

// Counts is how many direct and indirect dependencies the manifest at p names, as its
// reader counts its lines. A go.mod require a replace points at a local folder counts too:
// Parse keeps it, marked Local.
func Counts(p string, data []byte, sib Sibling) (direct, indirect int, err error) {
	ds, err := Parse(p, data, sib)
	for _, d := range ds {
		if d.Direct {
			direct++
		} else {
			indirect++
		}
	}
	return direct, indirect, err
}

// skipped are directories whose manifests are not the project's own and that filerole's
// vendor rule does not name: test fixtures, Python installs and git's own folder. Vendored
// copies (vendor, node_modules, bower_components, third_party) are filerole.VendorDir (not
// filerole.Of, whose go-enry patterns also match a project's own dist/, deps/ or external/).
var skipped = map[string]bool{"testdata": true, ".git": true, "site-packages": true, ".venv": true,
	"__fixtures__": true, "fixtures": true}

// Skip says whether a manifest at p belongs to something other than the project.
func Skip(p string) bool {
	if filerole.VendorDir(p) {
		return true
	}
	for d := range strings.SplitSeq(path.Dir(p), "/") {
		if skipped[d] {
			return true
		}
	}
	return false
}

// NamePattern is a regular expression over base names that matches every manifest Parse
// reads and every sibling it asks for, for a query that lists them at a commit.
const NamePattern = `^(go\.mod|package-lock\.json|npm-shrinkwrap\.json|yarn\.lock|pnpm-lock\.yaml|Cargo\.lock|` +
	`poetry\.lock|uv\.lock|Pipfile\.lock|requirements([._-][A-Za-z0-9._-]*)?\.txt|composer\.lock|Gemfile\.lock|` +
	`package\.json|Cargo\.toml|pyproject\.toml|Pipfile|composer\.json)$`

// notItself is an error when a file is not what its name says: a line-based format would give
// no package and no error for it.
func notItself(data []byte) error {
	if _, _, ok := git.ParseLFSPointer(data); ok {
		return errors.New("a Git LFS pointer, not the file")
	}
	if bytes.HasPrefix(data, []byte("<<<<<<< ")) || bytes.Contains(data, []byte("\n<<<<<<< ")) {
		return errors.New("holds a merge conflict")
	}
	return nil
}

// Parse reads the manifest at p. Every dependency it returns has Path set to p and a
// version; a package the manifest does not pin to one version is left out.
func Parse(p string, data []byte, sib Sibling) (_ []Dependency, err error) {
	defer func() { // a fault of a reader is an error of this file
		if r := recover(); r != nil {
			kind := fmt.Sprintf("%T", r)
			if e, ok := r.(runtime.Error); ok { // Go's own words: an index, a type, never what the file holds
				kind = e.Error()
			}
			log.Error().Str("manifest", p).Str("fault", kind).Bytes("stack", debug.Stack()).Msg("deps: a manifest reader failed; the file counts as not read")
			err = fmt.Errorf("%s: could not be read", p)
		}
	}()
	if sib == nil {
		sib = func(string) []byte { return nil }
	}
	base := path.Base(p)
	for _, k := range kinds {
		if !k.re.MatchString(base) {
			continue
		}
		ds, err := []Dependency(nil), notItself(data)
		if err == nil {
			ds, err = k.parse(data, sib)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out := ds[:0]
		seen := map[[2]string]int{}
		for _, d := range ds {
			if d.Name == "" || d.Version == "" {
				continue
			}
			d.Ecosystem, d.Path = k.ecosystem, p
			key := [2]string{d.Name, d.Version}
			if i, ok := seen[key]; ok {
				out[i].Direct = out[i].Direct || d.Direct
				out[i].Local = out[i].Local && d.Local
				out[i].Dev = out[i].Dev && d.Dev // one shipped use is enough
				continue
			}
			seen[key] = len(out)
			out = append(out, d)
		}
		return out, nil
	}
	return nil, fmt.Errorf("%s: not a manifest ahto reads", p)
}

// ShipUsed clears Dev on every entry of a package (ecosystem, normalised name and
// version) that any of the entries uses as shipped, so that a package used both ways, in
// one lockfile or in several, counts as shipped everywhere.
func ShipUsed(ds []Dependency) {
	if !slices.ContainsFunc(ds, func(d Dependency) bool { return d.Dev }) {
		return
	}
	type key struct{ eco, name, version string }
	of := func(d *Dependency) key { return key{d.Ecosystem, NormalName(d.Ecosystem, d.Name), d.Version} }
	shipped := map[key]bool{}
	for i := range ds {
		if !ds[i].Dev {
			shipped[of(&ds[i])] = true
		}
	}
	for i := range ds {
		if ds[i].Dev && shipped[of(&ds[i])] {
			ds[i].Dev = false
		}
	}
}

// NormalName is the name a package is compared by: PyPI names are case-insensitive and
// treat runs of '-', '_' and '.' as one '-' (PEP 503); crates.io takes no second crate that differs
// only in case or in '-' and '_', and advisories write either; Packagist names are lowercase; the
// others are compared as written.
func NormalName(ecosystem, name string) string {
	switch ecosystem {
	case PyPI:
		return pep503.ReplaceAllString(strings.ToLower(name), "-")
	case Crates:
		return strings.ReplaceAll(strings.ToLower(name), "_", "-")
	case Packagist:
		return strings.ToLower(name)
	}
	return name
}

var pep503 = regexp.MustCompile(`[-_.]+`)
