package deps

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v4"
	"golang.org/x/mod/modfile"
)

// parseGoMod reads a go.mod. Since Go 1.17 it lists every module the build needs, the
// indirect ones marked. Versions are written without the "v", as OSV writes them. A
// replace by another module version counts as that module. A replace by a local folder
// keeps the required module and version, marked Local: the module is still a require
// the project names, but its code is the project's own folder.
//
// The standard library ("stdlib" in OSV) is not a dependency here: the go and toolchain
// lines name the lowest Go that may build the module, not the one that does, so every
// stdlib advisory fixed since would be reported against a module built with a newer Go.
func parseGoMod(data []byte, _ Sibling) ([]Dependency, error) {
	f, err := goModFile(data)
	if err != nil {
		return nil, err
	}
	type mod struct {
		path, version string
		local         bool
	}
	replaced := map[string]*mod{}
	exact := map[[2]string]*mod{}
	for _, r := range f.Replace {
		to := &mod{r.New.Path, r.New.Version, false}
		if r.New.Version == "" { // a folder
			to = &mod{local: true}
		}
		if r.Old.Version == "" {
			replaced[r.Old.Path] = to
		} else {
			exact[[2]string{r.Old.Path, r.Old.Version}] = to
		}
	}
	var out []Dependency
	for _, r := range f.Require {
		m := &mod{r.Mod.Path, r.Mod.Version, false}
		to, ok := exact[[2]string{m.path, m.version}]
		if !ok {
			to, ok = replaced[m.path]
		}
		switch {
		case !ok:
		case to.local:
			m.local = true
		default:
			m = to
		}
		out = append(out, Dependency{Name: m.path, Version: strings.TrimPrefix(m.version, "v"), Direct: !r.Indirect, Local: m.local})
	}
	return out, nil
}

// goModFile parses a go.mod, laxly when it has a directive this module version does not
// know yet.
func goModFile(data []byte) (*modfile.File, error) {
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return modfile.ParseLax("go.mod", data, nil)
	}
	return f, nil
}

// packageJSON is the part of a package.json that names direct dependencies.
type packageJSON struct {
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
}

func (p packageJSON) names() map[string]bool {
	out := map[string]bool{}
	for _, m := range []map[string]string{p.Dependencies, p.DevDependencies, p.OptionalDependencies, p.PeerDependencies} {
		for n := range m {
			out[n] = true
		}
	}
	return out
}

// npmDirect is the direct dependencies the package.json beside a lockfile names; nil when
// there is none.
func npmDirect(sib Sibling) map[string]bool {
	b := sib("package.json")
	if b == nil {
		return nil
	}
	var p packageJSON
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	return p.names()
}

// parsePackageLock reads package-lock.json and npm-shrinkwrap.json, lockfile versions 1 to 3.
func parsePackageLock(data []byte, sib Sibling) ([]Dependency, error) {
	var lock struct {
		Packages map[string]struct {
			packageJSON
			Name    string `json:"name"`
			Version string `json:"version"`
			Link    bool   `json:"link"`
			// Dev is npm's mark for "only devDependencies need it". devOptional (an optional
			// shipped package needs it too) carries no "dev", so it counts as shipped.
			Dev bool `json:"dev"`
		} `json:"packages"`
		Dependencies map[string]json.RawMessage `json:"dependencies"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	direct := npmDirect(sib)
	var out []Dependency
	if len(lock.Packages) > 0 {
		if root, ok := lock.Packages[""]; ok && direct == nil {
			direct = root.names()
		}
		for key, p := range lock.Packages {
			i := strings.LastIndex(key, "node_modules/")
			if key == "" || i < 0 || p.Link {
				continue
			}
			name := key[i+len("node_modules/"):]
			if p.Name != "" {
				name = p.Name
			}
			top := i == 0
			out = append(out, Dependency{Name: name, Version: p.Version, Direct: top && direct[name], Dev: p.Dev})
		}
		return out, nil
	}
	// Lockfile version 1: a tree of dependencies, each with its own nested ones.
	var walk func(m map[string]json.RawMessage, top bool) error
	walk = func(m map[string]json.RawMessage, top bool) error {
		for name, raw := range m {
			var d struct {
				Version      string                     `json:"version"`
				Dependencies map[string]json.RawMessage `json:"dependencies"`
				Dev          bool                       `json:"dev"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				return err
			}
			out = append(out, Dependency{Name: name, Version: d.Version, Direct: top && direct[name], Dev: d.Dev})
			if err := walk(d.Dependencies, false); err != nil {
				return err
			}
		}
		return nil
	}
	return out, walk(lock.Dependencies, true)
}

// yarnHeader is the first package spec of a yarn.lock entry: a name (scoped or not),
// then '@' and the range.
var yarnHeader = regexp.MustCompile(`^"?((?:@[^@/"]+/)?[^@"]+)@`)

// parseYarnLock reads yarn.lock, both the classic format and the YAML-like one of Yarn 2
// and later. Workspace and link entries are left out.
func parseYarnLock(data []byte, sib Sibling) ([]Dependency, error) {
	direct := npmDirect(sib)
	var out []Dependency
	name := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case line[0] != ' ':
			name = ""
			if strings.HasPrefix(line, "__metadata") || strings.Contains(line, "@workspace:") ||
				strings.Contains(line, "@link:") || strings.Contains(line, "@portal:") {
				continue
			}
			if m := yarnHeader.FindStringSubmatch(line); m != nil {
				name = m[1]
			}
		case name != "" && strings.HasPrefix(strings.TrimSpace(line), "version"):
			v := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "version"))
			v = strings.Trim(strings.TrimPrefix(v, ":"), ` "`)
			out = append(out, Dependency{Name: name, Version: v, Direct: direct[name]})
			name = ""
		}
	}
	return out, sc.Err()
}

// parsePnpmLock reads pnpm-lock.yaml, lockfile versions 5 to 9.
func parsePnpmLock(data []byte, _ Sibling) ([]Dependency, error) {
	var lock struct {
		Importers map[string]map[string]map[string]yaml.Node `yaml:"importers"`
		Packages  map[string]yaml.Node                       `yaml:"packages"`
		// Version 5 and 6 keep the root project's dependencies at the top.
		Dependencies    map[string]yaml.Node `yaml:"dependencies"`
		DevDependencies map[string]yaml.Node `yaml:"devDependencies"`
	}
	if err := yaml.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	// direct is the version each project names, by package: a package the project names at
	// one version can also sit in the lockfile at another, only through a dependency.
	direct := map[string]map[string]bool{}
	names := func(group map[string]yaml.Node) {
		for n, node := range group {
			if direct[n] == nil {
				direct[n] = map[string]bool{}
			}
			direct[n][pnpmVersion(node)] = true
		}
	}
	names(lock.Dependencies)
	names(lock.DevDependencies)
	for _, imp := range lock.Importers {
		for _, group := range []string{"dependencies", "devDependencies", "optionalDependencies"} {
			names(imp[group])
		}
	}
	var out []Dependency
	for key, node := range lock.Packages {
		k := strings.TrimPrefix(key, "/")
		if i := strings.IndexByte(k, '('); i > 0 { // peer suffix: name@1.0.0(react@18.0.0)
			k = k[:i]
		}
		// name@version (v6 and later) or name/version (v5); a scoped name starts with '@'.
		at := strings.LastIndexByte(k, '@')
		if at <= 0 {
			at = strings.LastIndexByte(k, '/')
		}
		if at <= 0 {
			continue
		}
		name, v := k[:at], k[at+1:]
		if strings.ContainsAny(v, ":/") { // a link, a file or a tarball URL, not a registry version
			continue
		}
		out = append(out, Dependency{Name: name, Version: v, Direct: direct[name][v] || direct[name][""], Dev: pnpmDev(node)})
	}
	return out, nil
}

// pnpmDev is the "dev: true" of a package entry, which lockfile versions 5 and 6 write;
// version 9 has no mark.
func pnpmDev(n yaml.Node) bool {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "dev" {
			return n.Content[i+1].Value == "true"
		}
	}
	return false
}

// pnpmVersion is the version an importer entry resolves to, without its peer suffix:
// "version: 1.0.0(react@18.0.0)" in lockfile 6 and later, a bare "1.0.0" in 5. It is ""
// when the entry has none.
func pnpmVersion(n yaml.Node) string {
	v := n.Value
	if n.Kind == yaml.MappingNode {
		v = ""
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "version" {
				v = n.Content[i+1].Value
			}
		}
	}
	if i := strings.IndexByte(v, '('); i > 0 {
		v = v[:i]
	}
	return v
}

// parseCargoLock reads Cargo.lock. Packages without a source are the workspace's own
// crates; what they depend on is direct.
func parseCargoLock(data []byte, _ Sibling) ([]Dependency, error) {
	var lock struct {
		Package []struct {
			Name         string   `toml:"name"`
			Version      string   `toml:"version"`
			Source       string   `toml:"source"`
			Dependencies []string `toml:"dependencies"`
		} `toml:"package"`
	}
	if err := toml.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	direct := map[string]bool{}
	for _, p := range lock.Package {
		if p.Source == "" {
			for _, d := range p.Dependencies {
				direct[strings.Fields(d)[0]] = true
			}
		}
	}
	var out []Dependency
	for _, p := range lock.Package {
		if p.Source == "" || !strings.HasPrefix(p.Source, "registry+") && !strings.HasPrefix(p.Source, "sparse+") {
			continue
		}
		out = append(out, Dependency{Name: p.Name, Version: p.Version, Direct: direct[p.Name]})
	}
	return out, nil
}

// pyDirect is the normalised names pyproject.toml (PEP 621 or Poetry) or Pipfile beside a
// lockfile asks for; nil when there is neither.
func pyDirect(sib Sibling) map[string]bool {
	out := map[string]bool{}
	add := func(spec string) {
		if m := pyName.FindString(strings.TrimSpace(spec)); m != "" {
			out[NormalName(PyPI, m)] = true
		}
	}
	if b := sib("pyproject.toml"); b != nil {
		var p struct {
			Project struct {
				Dependencies []string            `toml:"dependencies"`
				Optional     map[string][]string `toml:"optional-dependencies"`
			} `toml:"project"`
			Groups map[string][]any `toml:"dependency-groups"`
			Tool   struct {
				Poetry struct {
					Dependencies    map[string]any `toml:"dependencies"`
					DevDependencies map[string]any `toml:"dev-dependencies"`
					Group           map[string]struct {
						Dependencies map[string]any `toml:"dependencies"`
					} `toml:"group"`
				} `toml:"poetry"`
			} `toml:"tool"`
		}
		if toml.Unmarshal(b, &p) == nil {
			for _, s := range p.Project.Dependencies {
				add(s)
			}
			for _, g := range p.Project.Optional {
				for _, s := range g {
					add(s)
				}
			}
			for _, g := range p.Groups {
				for _, s := range g {
					if s, ok := s.(string); ok {
						add(s)
					}
				}
			}
			for n := range p.Tool.Poetry.Dependencies {
				add(n)
			}
			for n := range p.Tool.Poetry.DevDependencies {
				add(n)
			}
			for _, g := range p.Tool.Poetry.Group {
				for n := range g.Dependencies {
					add(n)
				}
			}
		}
	}
	if b := sib("Pipfile"); b != nil {
		var p struct {
			Packages    map[string]any `toml:"packages"`
			DevPackages map[string]any `toml:"dev-packages"`
		}
		if toml.Unmarshal(b, &p) == nil {
			for n := range p.Packages {
				add(n)
			}
			for n := range p.DevPackages {
				add(n)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var pyName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*`)

// parsePythonLock reads poetry.lock and uv.lock: both list [[package]] with a name and a
// version. uv marks the project itself with a virtual or editable source.
func parsePythonLock(data []byte, sib Sibling) ([]Dependency, error) {
	var lock struct {
		Package []struct {
			Name    string         `toml:"name"`
			Version string         `toml:"version"`
			Source  map[string]any `toml:"source"`
			// Poetry's marks: category up to lockfile 1.x, groups from 2.1. uv has none.
			Category string   `toml:"category"`
			Groups   []string `toml:"groups"`
		} `toml:"package"`
	}
	if err := toml.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	direct := pyDirect(sib)
	var out []Dependency
	for _, p := range lock.Package {
		if _, ok := p.Source["virtual"]; ok {
			continue
		}
		if _, ok := p.Source["editable"]; ok {
			continue
		}
		out = append(out, Dependency{Name: p.Name, Version: p.Version, Direct: direct[NormalName(PyPI, p.Name)],
			Dev: p.Category == "dev" || len(p.Groups) > 0 && !slices.ContainsFunc(p.Groups, func(g string) bool { return g != "dev" })})
	}
	return out, nil
}

// parsePipfileLock reads Pipfile.lock: default and develop, each version written "==x".
func parsePipfileLock(data []byte, _ Sibling) ([]Dependency, error) {
	var lock struct {
		Default map[string]struct {
			Version string `json:"version"`
		} `json:"default"`
		Develop map[string]struct {
			Version string `json:"version"`
		} `json:"develop"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	var out []Dependency
	for i, m := range [](map[string]struct {
		Version string `json:"version"`
	}){lock.Default, lock.Develop} {
		for n, p := range m {
			// Pipfile.lock holds the whole tree with no mark for the top; all are pinned.
			out = append(out, Dependency{Name: n, Version: strings.TrimPrefix(p.Version, "=="), Direct: false, Dev: i == 1})
		}
	}
	return out, nil
}

// requirement is one "name==version" line; extras and markers allowed.
var requirement = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:\[[^\]]*\])?\s*===?\s*([A-Za-z0-9.!+_-]+)`)

// parseRequirements reads a pip requirements file. Only exact pins (== or ===) are read: a
// range (or a wildcard pin, ==6.*) does not say which version is installed.
func parseRequirements(data []byte, _ Sibling) ([]Dependency, error) {
	var out []Dependency
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		if line == "" || line[0] == '#' || line[0] == '-' {
			continue
		}
		if m := requirement.FindStringSubmatch(line); m != nil {
			// "==6.*" is a wildcard, a range: it does not say which version is installed.
			if strings.HasPrefix(line[len(m[0]):], "*") {
				continue
			}
			out = append(out, Dependency{Name: m[1], Version: m[2], Direct: true})
		}
	}
	return out, sc.Err()
}

// parseComposerLock reads composer.lock; composer.json beside it names the direct ones.
func parseComposerLock(data []byte, sib Sibling) ([]Dependency, error) {
	type pkg struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	var lock struct {
		Packages    []pkg `json:"packages"`
		PackagesDev []pkg `json:"packages-dev"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	direct := map[string]bool{}
	if b := sib("composer.json"); b != nil {
		var c struct {
			Require    map[string]string `json:"require"`
			RequireDev map[string]string `json:"require-dev"`
		}
		if json.Unmarshal(b, &c) == nil {
			for n := range c.Require {
				direct[strings.ToLower(n)] = true
			}
			for n := range c.RequireDev {
				direct[strings.ToLower(n)] = true
			}
		}
	}
	var out []Dependency
	shipped := len(lock.Packages)
	for i, p := range append(lock.Packages, lock.PackagesDev...) {
		v := strings.TrimPrefix(p.Version, "v")
		if strings.HasPrefix(v, "dev-") { // a branch, not a release
			continue
		}
		out = append(out, Dependency{Name: p.Name, Version: v, Direct: direct[strings.ToLower(p.Name)], Dev: i >= shipped})
	}
	return out, nil
}

// gemSpec is a gem under "specs:" in Gemfile.lock: four spaces, a name, its version.
var gemSpec = regexp.MustCompile(`^    ([A-Za-z0-9._-]+) \(([^)]+)\)$`)

// parseGemfileLock reads Gemfile.lock: the gems of its GEM sections, direct when its
// DEPENDENCIES section names them.
func parseGemfileLock(data []byte, _ Sibling) ([]Dependency, error) {
	var out []Dependency
	direct := map[string]bool{}
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line != "" && line[0] != ' ' {
			section = line
			continue
		}
		switch section {
		case "GEM":
			if m := gemSpec.FindStringSubmatch(line); m != nil {
				v := m[2]
				// A platform gem: 1.15.4-x86_64-linux.
				if i := strings.IndexByte(v, '-'); i > 0 {
					v = v[:i]
				}
				out = append(out, Dependency{Name: m[1], Version: v})
			}
		case "DEPENDENCIES":
			if f := strings.Fields(line); len(f) > 0 && strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
				direct[strings.TrimSuffix(f[0], "!")] = true
			}
		}
	}
	for i := range out {
		out[i].Direct = direct[out[i].Name]
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("parse Gemfile.lock: %w", err)
	}
	return out, nil
}
