package deps

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v4"
	"golang.org/x/mod/modfile"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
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

// ships is the packages a package.json names for its users.
func (p packageJSON) ships(out map[string]bool) {
	for _, m := range []map[string]string{p.Dependencies, p.OptionalDependencies, p.PeerDependencies} {
		for n := range m {
			out[n] = true
		}
	}
}

// project is what the project file beside a lockfile names. The project file decides over a
// lockfile's mark for development: what it names as shipped is shipped.
type project struct {
	direct map[string]bool // every package it names; nil when there is no project file
	ships  map[string]bool // those it names outside development
	unread bool            // there is one that cannot be read, so no mark can be checked
}

// dev is whether a package marked for development in the lockfile counts as such.
func (p project) dev(mark bool, name string) bool { return mark && !p.unread && !p.ships[name] }

// npmProject is the package.json beside a lockfile.
func npmProject(sib Sibling) project {
	out := project{ships: map[string]bool{}}
	b := sib("package.json")
	if b == nil {
		return out
	}
	var p packageJSON
	exact, err := lockJSON(b, &p)
	out.unread = !exact
	if err != nil {
		return out
	}
	out.direct = p.names()
	p.ships(out.ships)
	return out
}

// lockJSON reads a JSON lockfile or project file with its keys exactly as written, as its own tool does;
// encoding/json takes "Dev" for "dev". A file that only encoding/json can read (a key twice)
// is read by it, and exact is false: then no mark for development counts.
func lockJSON(data []byte, v any) (exact bool, err error) {
	if jsonv2.Unmarshal(data, v) == nil {
		return true, nil
	}
	reflect.ValueOf(v).Elem().SetZero() // what was read up to the fault is not held beside it
	return false, json.Unmarshal(data, v)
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
			// shipped package needs it too) carries no "dev", so it counts as shipped. Only true
			// is the mark; another value must not lose the file.
			Dev isTrue `json:"dev"`
		} `json:"packages"`
	}
	exact, err := lockJSON(data, &lock)
	if err != nil {
		return nil, err
	}
	pj := npmProject(sib)
	direct := pj.direct
	var out []Dependency
	if len(lock.Packages) > 0 {
		if root, ok := lock.Packages[""]; ok && direct == nil {
			direct = root.names()
		}
		for key, p := range lock.Packages { // the project itself and its workspaces
			if !strings.Contains(key, "node_modules/") {
				p.ships(pj.ships)
			} else if path.Clean(key) != key || strings.HasPrefix(key, "../") || strings.Contains(key, `\`) {
				exact = false // npm writes the plain form; another one names a folder the project's list does not
			}
		}
		for key, p := range lock.Packages {
			i := strings.LastIndex(key, "node_modules/")
			if key == "" || i < 0 || p.Link {
				continue
			}
			folder := key[i+len("node_modules/"):]
			name := cmp.Or(p.Name, folder) // an alias has a folder of another name
			dev := exact && bool(p.Dev)
			if strings.Index(key, "node_modules/") == i { // not one that a package brought for itself
				dev = pj.dev(dev, folder)
			}
			out = append(out, Dependency{Name: name, Version: p.Version, Direct: i == 0 && direct[name], Dev: dev && !pj.unread})
		}
		return out, nil
	}
	// Lockfile version 1: a tree of dependencies, each with its own nested ones.
	// Version 2 has it beside packages for older tools; then it is not read, whatever is in it.
	var old struct {
		Dependencies map[string]npm1Package `json:"dependencies"`
	}
	plain, err := lockJSON(data, &old)
	if err != nil {
		return nil, err
	}
	exact = exact && plain
	var walk func(m map[string]npm1Package, top bool)
	walk = func(m map[string]npm1Package, top bool) {
		for name, d := range m {
			dev := exact && bool(d.Dev) && !pj.unread
			if top {
				dev = pj.dev(dev, name)
			}
			out = append(out, Dependency{Name: name, Version: d.Version, Direct: top && direct[name], Dev: dev})
			walk(d.Dependencies, false)
		}
	}
	walk(old.Dependencies, true)
	return out, nil
}

// isTrue is whether a value in JSON is true. Any other is false and is not kept, whatever it holds.
type isTrue bool

func (t *isTrue) UnmarshalJSON(b []byte) error {
	*t = string(b) == "true"
	return nil
}

// npm1Package is a package of lockfile version 1. It holds its own nested ones, so the whole
// tree is decoded once.
type npm1Package struct {
	Version      string                 `json:"version"`
	Dependencies map[string]npm1Package `json:"dependencies"`
	Dev          isTrue                 `json:"dev"` // only true is the mark
}

// yarnHeader is the first package spec of a yarn.lock entry: a name (scoped or not),
// then '@' and the range.
var yarnHeader = regexp.MustCompile(`^"?((?:@[^@/"]+/)?[^@"]+)@`)

// parseYarnLock reads yarn.lock, both the classic format and the YAML-like one of Yarn 2
// and later. Workspace and link entries are left out.
func parseYarnLock(data []byte, sib Sibling) ([]Dependency, error) {
	direct := npmProject(sib).direct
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

// parsePnpmLock reads pnpm-lock.yaml, lockfile versions 5 to 9. A project with
// configDependencies has two YAML documents in it: theirs, then its own.
func parsePnpmLock(data []byte, _ Sibling) ([]Dependency, error) {
	if err := plainYAML(data); err != nil {
		return nil, err
	}
	var out []Dependency
	steps := 0
	for dec := yaml.NewDecoder(bytes.NewReader(data)); ; {
		var doc yaml.Node
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, err
		}
		var lock pnpmLock
		if err := decodeYAML(&doc, &steps, &lock); err != nil {
			return nil, err
		}
		out = append(out, lock.packages(!references(&doc))...)
	}
}

// pnpmProject is what one project asks for.
type pnpmProject struct {
	Dependencies         map[string]yaml.Node `yaml:"dependencies"`
	DevDependencies      map[string]yaml.Node `yaml:"devDependencies"`
	OptionalDependencies map[string]yaml.Node `yaml:"optionalDependencies"`
}

// pnpmLock is one document of a pnpm-lock.yaml.
type pnpmLock struct {
	Version     string                 `yaml:"lockfileVersion"` // 5.4, '6.0', 5.4-inlineSpecifiers
	Importers   map[string]pnpmProject `yaml:"importers"`
	Packages    map[string]yaml.Node   `yaml:"packages"`
	pnpmProject `yaml:",inline"`       // version 5 and 6 keep a single project's at the top
}

// packages is what the document installs. marks is whether its marks for development count.
func (lock *pnpmLock) packages(marks bool) []Dependency {
	major, _, _ := strings.Cut(lock.Version, ".")
	v5 := major == "5"
	marks = marks && (v5 || major == "6") // version 9 has no mark
	// direct is the version each project names, by package: a package the project names at
	// one version can also sit in the lockfile at another, only through a dependency.
	direct := map[string]map[string]bool{}
	ships := map[[2]string]bool{} // those named outside development, by package and version
	names := func(p pnpmProject) {
		for i, group := range []map[string]yaml.Node{p.DevDependencies, p.Dependencies, p.OptionalDependencies} {
			for n, node := range group {
				v := pnpmVersion(node)
				if name, at, ok := pnpmKey(v, v5); ok { // an alias or another registry: the whole key
					n, v = name, at
				} else {
					v = pnpmBare(v, v5)
				}
				if direct[n] == nil {
					direct[n] = map[string]bool{}
				}
				direct[n][v] = true
				if i > 0 {
					ships[[2]string{n, v}] = true
				}
			}
		}
	}
	names(lock.pnpmProject)
	for _, p := range lock.Importers {
		names(p)
	}
	var out []Dependency
	for key, node := range lock.Packages {
		name, v, ok := pnpmKey(key, v5)
		if !ok || strings.ContainsAny(v, ":/") || strings.Contains(name, ":") { // a link, a file or a tarball URL, not a registry version
			continue
		}
		out = append(out, Dependency{Name: name, Version: v, Direct: direct[name][v] || direct[name][""],
			Dev: marks && pnpmDev(node) && !ships[[2]string{name, v}] && !ships[[2]string{name, ""}]})
	}
	return out
}

// references is whether a YAML file has a value by reference (*name). pnpm writes none, and
// what stands behind one is not looked up here.
func references(n *yaml.Node) bool {
	return n.Kind == yaml.AliasNode || slices.ContainsFunc(n.Content, references)
}

// pnpmKey is the package and version of a key under packages: name@version(peers) in lockfile
// 6 and later, name/version_peers in 5, after a slash up to 6. A scoped name starts with '@'.
// Version 5 writes the host of a registry that is not the default one before the name.
func pnpmKey(key string, v5 bool) (name, version string, ok bool) {
	k := strings.TrimPrefix(key, "/")
	at := -1
	if !v5 {
		k = pnpmBare(k, false)
		at = strings.LastIndexByte(k, '@')
	}
	if at <= 0 {
		at = strings.LastIndexByte(k, '/')
	}
	if at <= 0 {
		return "", "", false
	}
	name = k[:at]
	if host, rest, ok := strings.Cut(name, "/"); v5 && ok && k == key && strings.Contains(host, ".") && rest != "" &&
		(strings.HasPrefix(rest, "@") || !strings.Contains(rest, "/")) { // not github.com/owner/repo, a Git source
		name = rest
	}
	return name, pnpmBare(k[at+1:], v5), true
}

// pnpmBare is a version without the peers it was built with: "1.0.0(react@18.0.0)" in lockfile
// 6 and later, "1.0.0_react@18.0.0" or "1.0.0_<hash>" in 5.
func pnpmBare(v string, v5 bool) string {
	sep := byte('(')
	if v5 {
		sep = '_'
	}
	if i := strings.IndexByte(v, sep); i > 0 {
		return v[:i]
	}
	return v
}

// pnpmDev is the "dev: true" of a package entry.
func pnpmDev(n yaml.Node) bool {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "dev" {
			return n.Content[i+1].Tag == "!!bool" && n.Content[i+1].Value == "true"
		}
	}
	return false
}

// pnpmVersion is what an importer entry resolves to, as written: "version: 1.0.0(react@18.0.0)" in
// lockfile 6 and later, a bare "1.0.0_react@18.0.0" in 5, or a whole key. It is "" when the entry has none.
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
	if err := ReadTOML(data, &lock); err != nil {
		return nil, err
	}
	direct := map[string]bool{}
	for _, p := range lock.Package {
		if p.Source == "" {
			for _, d := range p.Dependencies {
				name, _, _ := strings.Cut(strings.TrimSpace(d), " ")
				direct[name] = true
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

// tomlKeys are the keys pyProject reads.
var tomlKeys = []string{"project", "dependencies", "optional-dependencies", "dependency-groups", "tool", "poetry",
	"dev-dependencies", "group", "packages", "dev-packages"}

// oddCase is whether a table has one of tomlKeys in another case, at any depth: Python's tools
// pass over it, and the TOML reader here takes it for the key itself. So is a table with more
// than 1,000 others around it, which no project has.
func oddCase(v any, depth int) bool {
	if depth > 1000 {
		return true
	}
	t, _ := v.(map[string]any)
	for k, v := range t {
		if l := strings.ToLower(k); l != k && slices.Contains(tomlKeys, l) || oddCase(v, depth+1) {
			return true
		}
	}
	return false
}

// readTOML reads a Python project file; false when it cannot be read as its own tool does.
func readTOML(b []byte, v any) bool {
	var all map[string]any
	return ReadTOML(b, v) == nil && toml.Unmarshal(b, &all) == nil && !oddCase(all, 0)
}

// pyProject is the normalised names pyproject.toml (PEP 621 or Poetry) or Pipfile beside a
// lockfile asks for.
func pyProject(sib Sibling) project {
	out := project{direct: map[string]bool{}, ships: map[string]bool{}}
	add := func(spec string, ships bool) {
		if m := pyName.FindString(strings.TrimSpace(spec)); m != "" {
			n := NormalName(PyPI, m)
			out.direct[n] = true
			if ships {
				out.ships[n] = true
			}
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
		if !readTOML(b, &p) {
			out.unread = true
		} else {
			for _, s := range p.Project.Dependencies {
				add(s, true)
			}
			for _, g := range p.Project.Optional {
				for _, s := range g {
					add(s, true)
				}
			}
			for _, g := range p.Groups {
				for _, s := range g {
					if s, ok := s.(string); ok {
						add(s, false)
					}
				}
			}
			for n := range p.Tool.Poetry.Dependencies {
				add(n, true)
			}
			for n := range p.Tool.Poetry.DevDependencies {
				add(n, false)
			}
			for _, g := range p.Tool.Poetry.Group {
				for n := range g.Dependencies {
					add(n, false)
				}
			}
		}
	}
	if b := sib("Pipfile"); b != nil {
		var p struct {
			Packages    map[string]any `toml:"packages"`
			DevPackages map[string]any `toml:"dev-packages"`
		}
		if !readTOML(b, &p) {
			out.unread = true
		} else {
			for n := range p.Packages {
				add(n, true)
			}
			for n := range p.DevPackages {
				add(n, false)
			}
		}
	}
	return out
}

var pyName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*`)

// parseUvLock reads uv.lock, which has no mark for development.
func parseUvLock(data []byte, sib Sibling) ([]Dependency, error) {
	return pythonLock(data, pyProject(sib), nil)
}

// parsePoetryLock reads poetry.lock.
func parsePoetryLock(data []byte, sib Sibling) ([]Dependency, error) {
	// The marks are read by their exact keys: a struct takes "Groups" for "groups".
	var lock map[string]any
	if err := ReadTOML(data, &lock); err != nil {
		return nil, err
	}
	pkgs, _ := lock["package"].([]any)
	return pythonLock(data, pyProject(sib), pkgs)
}

// poetryDev is Poetry's mark for development: groups from lockfile 2.1, which decide where
// they are written, category before.
func poetryDev(pkg any) bool {
	p, _ := pkg.(map[string]any)
	groups, ok := p["groups"]
	if !ok {
		return p["category"] == "dev"
	}
	gs, _ := groups.([]any)
	for _, g := range gs {
		if g != "dev" {
			return false
		}
	}
	return len(gs) > 0
}

// pythonLock reads poetry.lock and uv.lock: both list [[package]] with a name and a
// version. uv marks the project itself with a virtual or editable source. poetry is the same
// packages with every key, for Poetry's marks.
func pythonLock(data []byte, pj project, poetry []any) ([]Dependency, error) {
	var lock struct {
		Package []struct {
			Name    string         `toml:"name"`
			Version string         `toml:"version"`
			Source  map[string]any `toml:"source"`
		} `toml:"package"`
	}
	if err := ReadTOML(data, &lock); err != nil {
		return nil, err
	}
	var out []Dependency
	for i, p := range lock.Package {
		if _, ok := p.Source["virtual"]; ok {
			continue
		}
		if _, ok := p.Source["editable"]; ok {
			continue
		}
		n := NormalName(PyPI, p.Name)
		out = append(out, Dependency{Name: p.Name, Version: p.Version, Direct: pj.direct[n],
			Dev: len(poetry) == len(lock.Package) && pj.dev(poetryDev(poetry[i]), n)})
	}
	return out, nil
}

// parsePipfileLock reads Pipfile.lock: default and develop, each version written "==x".
func parsePipfileLock(data []byte, sib Sibling) ([]Dependency, error) {
	type pkgs map[string]struct {
		Version string `json:"version"`
	}
	var lock struct {
		Default pkgs `json:"default"`
		Develop pkgs `json:"develop"`
	}
	exact, err := lockJSON(data, &lock)
	if err != nil {
		return nil, err
	}
	pj := pyProject(sib)
	var out []Dependency
	for i, m := range []pkgs{lock.Default, lock.Develop} {
		for n, p := range m {
			// Pipfile.lock holds the whole tree with no mark for the top; all are pinned.
			out = append(out, Dependency{Name: n, Version: strings.TrimPrefix(p.Version, "=="), Direct: false,
				Dev: pj.dev(exact && i == 1, NormalName(PyPI, n))})
		}
	}
	return out, nil
}

// requirement is one "name==version" line; extras and markers allowed.
var requirement = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:\[[^\]]*\])?\s*===?\s*([A-Za-z0-9.!+_-]+)`)

// parseRequirements reads a pip requirements file. Only exact pins (== or ===) are read: a
// range (or a wildcard pin, ==6.*) does not say which version is installed. A byte order mark
// names the encoding, as pip reads it: Windows PowerShell writes UTF-16.
func parseRequirements(data []byte, _ Sibling) ([]Dependency, error) {
	data, _, err := transform.Bytes(unicode.BOMOverride(transform.Nop), data)
	if err != nil {
		return nil, err
	}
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
	exact, err := lockJSON(data, &lock)
	if err != nil {
		return nil, err
	}
	pj := project{direct: map[string]bool{}, ships: map[string]bool{}}
	if b := sib("composer.json"); b != nil {
		var c struct {
			Require    map[string]string `json:"require"`
			RequireDev map[string]string `json:"require-dev"`
		}
		exact, err := lockJSON(b, &c)
		pj.unread = !exact
		if err == nil {
			for n := range c.Require {
				n = strings.ToLower(n)
				pj.direct[n], pj.ships[n] = true, true
			}
			for n := range c.RequireDev {
				pj.direct[strings.ToLower(n)] = true
			}
		}
	}
	var out []Dependency
	shipped := len(lock.Packages)
	for i, p := range append(lock.Packages, lock.PackagesDev...) {
		v := strings.TrimPrefix(p.Version, "v")
		if p.Name == "" || v == "" || strings.HasPrefix(v, "dev-") { // no name or version, or a branch, not a release
			continue
		}
		n := strings.ToLower(p.Name)
		out = append(out, Dependency{Name: p.Name, Version: v, Direct: pj.direct[n], Dev: pj.dev(exact && i >= shipped, n)})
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
