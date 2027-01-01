package deps

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/testwait"
)

// got renders dependencies as "name@version" with a "*" for direct ones and a "~" for
// ones replaced by a local folder, sorted.
func got(ds []Dependency) string {
	var out []string
	for _, d := range ds {
		s := d.Name + "@" + d.Version
		if d.Direct {
			s += "*"
		}
		if d.Local {
			s += "~"
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func TestParse(t *testing.T) {
	files := map[string]string{
		"package.json": `{"dependencies":{"lodash":"^4.17.0"},"devDependencies":{"@types/node":"^20"}}`,
		"pyproject.toml": `[project]
dependencies = ["Requests>=2", "urllib3"]
[tool.poetry.dependencies]
Flask = "^2"`,
		"composer.json": `{"require":{"Monolog/monolog":"^2"}}`,
	}
	sib := func(name string) []byte {
		if s, ok := files[name]; ok {
			return []byte(s)
		}
		return nil
	}
	cases := []struct{ path, data, want string }{
		{"go.mod", `module example.com/m

go 1.22

require (
	golang.org/x/net v0.20.0
	github.com/a/b v1.0.0 // indirect
	example.com/local v1.0.0
	example.com/old v1.0.0
	example.com/exact v1.0.0 // indirect
)

replace example.com/local => ../local
replace example.com/old v1.0.0 => example.com/new v1.2.0
replace example.com/exact v1.0.0 => ./exact
`, "example.com/exact@1.0.0~ example.com/local@1.0.0*~ example.com/new@1.2.0* github.com/a/b@1.0.0 golang.org/x/net@0.20.0*"},
		{"web/package-lock.json", `{"lockfileVersion":3,"packages":{
"":{"dependencies":{"lodash":"^4"}},
"node_modules/lodash":{"version":"4.17.20"},
"node_modules/@types/node":{"version":"20.1.0","dev":true},
"node_modules/a/node_modules/lodash":{"version":"3.0.0"},
"node_modules/linked":{"link":true}}}`, "@types/node@20.1.0* lodash@3.0.0 lodash@4.17.20*"},
		{"package-lock.json", `{"lockfileVersion":1,"dependencies":{
"lodash":{"version":"4.17.20","dependencies":{"minimist":{"version":"0.0.8"}}}}}`, "lodash@4.17.20* minimist@0.0.8"},
		{"yarn.lock", `# yarn lockfile v1

"@types/node@^20":
  version "20.1.0"
  resolved "x"

lodash@^4.17.0, lodash@^4.0.0:
  version "4.17.21"
`, "@types/node@20.1.0* lodash@4.17.21*"},
		{"yarn.lock", `__metadata:
  version: 6

"lodash@npm:^4.17.0":
  version: 4.17.21
  resolution: "lodash@npm:4.17.21"

"app@workspace:.":
  version: 0.0.0-use.local
`, "lodash@4.17.21*"},
		{"pnpm-lock.yaml", `lockfileVersion: '9.0'
importers:
  .:
    dependencies:
      lodash:
        specifier: ^4
        version: 4.17.21
      typescript:
        specifier: 7.0.2
        version: 7.0.2
packages:
  lodash@4.17.21:
    resolution: {integrity: x}
  '@babel/core@7.24.0(supports-color@8.1.1)':
    resolution: {integrity: x}
  local@file:../x:
    resolution: {directory: ../x}
  typescript@5.4.5:
    resolution: {integrity: x}
  typescript@7.0.2:
    resolution: {integrity: x}
`, "@babel/core@7.24.0 lodash@4.17.21* typescript@5.4.5 typescript@7.0.2*"},
		{"pnpm-lock.yaml", `lockfileVersion: 5.4
dependencies:
  lodash: 4.17.21
packages:
  /lodash/4.17.21:
    resolution: {integrity: x}
  /@scope/pkg/1.0.0:
    resolution: {integrity: x}
`, "@scope/pkg@1.0.0 lodash@4.17.21*"},
		{"Cargo.lock", `version = 3

[[package]]
name = "app"
version = "0.1.0"
dependencies = ["serde", "libc 0.2.150"]

[[package]]
name = "serde"
version = "1.0.190"
source = "registry+https://github.com/rust-lang/crates.io-index"

[[package]]
name = "libc"
version = "0.2.150"
source = "registry+https://github.com/rust-lang/crates.io-index"

[[package]]
name = "itoa"
version = "1.0.9"
source = "registry+https://github.com/rust-lang/crates.io-index"

[[package]]
name = "fork"
version = "0.1.0"
source = "git+https://example.com/fork#abc"
`, "itoa@1.0.9 libc@0.2.150* serde@1.0.190*"},
		{"poetry.lock", `[[package]]
name = "requests"
version = "2.31.0"

[[package]]
name = "flask"
version = "2.3.0"

[[package]]
name = "idna"
version = "3.4"
`, "flask@2.3.0* idna@3.4 requests@2.31.0*"},
		{"uv.lock", `[[package]]
name = "app"
version = "0.1.0"
source = { virtual = "." }

[[package]]
name = "urllib3"
version = "2.0.0"
source = { registry = "https://pypi.org/simple" }
`, "urllib3@2.0.0*"},
		{"Pipfile.lock", `{"default":{"requests":{"version":"==2.31.0"}},"develop":{"pytest":{"version":"==7.4.0"}}}`,
			"pytest@7.4.0 requests@2.31.0"},
		{"requirements-dev.txt", `# pins
Django==4.2.1
requests[security] == 2.31.0 ; python_version > "3"
flask>=2
PyYAML==6.*
-r base.txt
`, "Django@4.2.1* requests@2.31.0*"},
		{"composer.lock", `{"packages":[{"name":"monolog/monolog","version":"v2.9.1"},{"name":"psr/log","version":"1.1.4"},{"name":"x/y","version":"dev-main"}]}`,
			"monolog/monolog@2.9.1* psr/log@1.1.4"},
		{"Gemfile.lock", `GEM
  remote: https://rubygems.org/
  specs:
    nokogiri (1.15.4-x86_64-linux)
      racc (~> 1.4)
    racc (1.7.1)
    rails (7.1.0)

PLATFORMS
  x86_64-linux

DEPENDENCIES
  nokogiri
  rails (~> 7.1)
`, "nokogiri@1.15.4* racc@1.7.1 rails@7.1.0*"},
	}
	for _, c := range cases {
		t.Run(c.path, func(t *testing.T) {
			ds, err := Parse(c.path, []byte(c.data), sib)
			if err != nil {
				t.Fatal(err)
			}
			if g := got(ds); g != c.want {
				t.Errorf("got  %s\nwant %s", g, c.want)
			}
			for _, d := range ds {
				if d.Path != c.path || d.Ecosystem == "" {
					t.Errorf("%+v: path or ecosystem not set", d)
				}
			}
		})
	}
	if _, err := Parse("package-lock.json", []byte("{"), nil); err == nil {
		t.Error("broken JSON parsed")
	}
	if _, ok := Kind("a/b/Cargo.lock"); !ok {
		t.Error("Cargo.lock not a manifest")
	}
	if _, ok := Kind("README.md"); ok {
		t.Error("README.md is a manifest")
	}
	if !Skip("web/node_modules/x/package-lock.json") || Skip("web/package-lock.json") {
		t.Error("Skip")
	}
}

func TestCompare(t *testing.T) {
	less := []struct{ eco, a, b string }{
		{Go, "0", "0.0.1"},
		{Go, "1.2.3", "1.10.0"},
		{Go, "v0.0.0-20210101000000-abcdefabcdef", "0.1.0"},
		{NPM, "1.0.0-beta.2", "1.0.0"},
		{NPM, "1.0.0-alpha", "1.0.0-alpha.1"},
		{Crates, "0.2.9", "0.2.150"},
		{PyPI, "1.0.dev1", "1.0a1"},
		{PyPI, "1.0a1", "1.0b1"},
		{PyPI, "1.0rc1", "1.0"},
		{PyPI, "1.0", "1.0.post1"},
		{PyPI, "1.0.post1.dev1", "1.0.post1"},
		{PyPI, "1.9", "1.10"},
		{PyPI, "2.0", "1!0.1"},
		{Packagist, "1.0-RC1", "1.0"},
		{RubyGems, "1.0.pre", "1.0"},
		{RubyGems, "1.15.4", "1.15.10"},
		{"Maven", "1.0-alpha-1", "1.0-beta"},
		{"Maven", "1.0", "1.0-sp1"},
		{"Maven", "1.0-sp1", "1.0.1"},
		{"Maven", "2.0.0-rc1", "2.0"},
	}
	for _, c := range less {
		if Compare(c.eco, c.a, c.b) >= 0 || Compare(c.eco, c.b, c.a) <= 0 {
			t.Errorf("%s: want %s < %s", c.eco, c.a, c.b)
		}
	}
	same := []struct{ eco, a, b string }{
		{PyPI, "1.0", "1.0.0"}, {PyPI, "1.0-1", "1.0.post1"}, {"Maven", "1.0", "1.0.0"},
		{Go, "v1.2.3", "1.2.3"}, {PyPI, "1.0RC1", "1.0rc1"},
	}
	for _, c := range same {
		if Compare(c.eco, c.a, c.b) != 0 {
			t.Errorf("%s: want %s = %s", c.eco, c.a, c.b)
		}
	}
}

func TestAffected(t *testing.T) {
	ranges := []Range{{Type: "ECOSYSTEM", Events: []Event{
		{"introduced", "0"}, {"fixed", "1.2.0"}, {"introduced", "2.0.0"}, {"fixed", "2.0.5"},
		{"introduced", "3.0.0"}, {"last_affected", "3.1.0"},
	}}}
	cases := []struct {
		v     string
		want  bool
		fixed string
	}{
		{"1.0.0", true, "1.2.0"}, {"1.2.0", false, ""}, {"1.9.9", false, ""},
		{"2.0.1", true, "2.0.5"}, {"2.0.5", false, ""}, {"3.1.0", true, ""}, {"3.1.1", false, ""},
	}
	for _, c := range cases {
		a, f := Affected(PyPI, c.v, ranges, nil)
		if a != c.want || f != c.fixed {
			t.Errorf("%s: got %v %q, want %v %q", c.v, a, f, c.want, c.fixed)
		}
	}
	if a, _ := Affected(PyPI, "9.9", nil, []string{"9.9.0"}); !a {
		t.Error("explicit version not matched")
	}
	if a, _ := Affected(Go, "1.0.0", []Range{{Type: "GIT", Events: []Event{{"introduced", "0"}}}}, nil); a {
		t.Error("a GIT range was read")
	}
}

func ExampleNormalName() {
	fmt.Println(NormalName(PyPI, "Zope.Interface__x"), NormalName(NPM, "React"), NormalName(Crates, "Block_Buffer"))
	// Output: zope-interface-x React block-buffer
}

// Counts counts a go.mod's requires as the file lists them, those a replace points at a
// local folder too.
func TestCounts(t *testing.T) {
	mod := []byte(`module example.com/m

go 1.23

require (
	example.com/a v1.0.0
	example.com/local v0.2.0
	example.com/b v1.1.0 // indirect
	example.com/gone v0.0.0-00010101000000-000000000000 // indirect
)

require example.com/c v1.2.0

replace example.com/local => ../local

replace example.com/gone => ../../gone
`)
	direct, indirect, err := Counts("go.mod", mod, nil)
	if err != nil || direct != 3 || indirect != 2 {
		t.Errorf("go.mod: %d direct, %d indirect, %v", direct, indirect, err)
	}
	lock := []byte(`{"lockfileVersion":3,"packages":{"":{"dependencies":{"a":"1"}},"node_modules/a":{"version":"1.0.0"},"node_modules/b":{"version":"2.0.0"}}}`)
	pkg := []byte(`{"dependencies":{"a":"1"}}`)
	direct, indirect, err = Counts("package-lock.json", lock, func(string) []byte { return pkg })
	if err != nil || direct != 1 || indirect != 1 {
		t.Errorf("package-lock: %d direct, %d indirect, %v", direct, indirect, err)
	}
}

// Lockfile version 5 writes the peers a package was built with after an underscore.
func TestParsePnpm5Peers(t *testing.T) {
	ds, err := Parse("pnpm-lock.yaml", []byte(`lockfileVersion: 5.4
specifiers: {}
dependencies:
  react-dom: 17.0.2_react@17.0.2
packages:
  /react-dom/17.0.2_react@17.0.2:
    dev: false
  /@babel/plugin-x/7.18.6_@babel+core@7.18.6:
    dev: true
  /string_decoder/1.3.0:
    dev: true
  /left-pad/1.3.0_abcdef0123456789:
    dev: true
  file:playground/dep-a:
    dev: true
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, d := range ds {
		got[d.Name+" "+d.Version] = d.Direct
	}
	want := map[string]bool{"react-dom 17.0.2": true, "@babel/plugin-x 7.18.6": false, "string_decoder 1.3.0": false, "left-pad 1.3.0": false}
	if !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// A file whose tool reads packages from it gives them, or an error: never none and no error.
func TestParseReadsWhatTheToolReads(t *testing.T) {
	utf16le := "\xff\xfe"
	for _, r := range "a==1.0.0\r\n" {
		utf16le += string([]byte{byte(r), 0})
	}
	const lfs = "version https://git-lfs.github.com/spec/v1\noid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393\nsize 12345\n"
	const own = "lockfileVersion: '9.0'\nimporters:\n  .:\n    publishDirectory: dist\n    dependencies:\n      a:\n        specifier: 1.0.0\n        version: 1.0.0\npackages:\n  a@1.0.0: {}\n"
	const theirs = "---\nlockfileVersion: '9.0'\nimporters:\n  .:\n    configDependencies:\n      c:\n        specifier: 7.0.0\n        version: 7.0.0\npackages:\n  c@7.0.0: {}\n---\n"
	for _, c := range []struct{ name, path, data, want string }{
		{"UTF-16", "requirements.txt", utf16le, "a 1.0.0 direct"},
		{"UTF-8 with a mark", "requirements.txt", "\ufeffa==1.0.0\n", "a 1.0.0 direct"},
		{"pnpm", "pnpm-lock.yaml", own, "a 1.0.0 direct"},
		{"pnpm, two documents", "pnpm-lock.yaml", theirs + own, "a 1.0.0 direct, c 7.0.0"},
		{"pnpm 5, another registry", "pnpm-lock.yaml", "lockfileVersion: 5.4\ndependencies:\n  a: r.example.org/a/1.0.0\npackages:\n  r.example.org/a/1.0.0: {}\n  r.example.org/@s/b/1.0.0: {}\n  github.com/o/r/0123abc: {}\n", "@s/b 1.0.0, a 1.0.0 direct, github.com/o/r 0123abc"},
		{"yarn, a Git LFS pointer", "yarn.lock", lfs, "yarn.lock: a Git LFS pointer, not the file"},
		{"requirements, a Git LFS pointer", "requirements.txt", lfs, "requirements.txt: a Git LFS pointer, not the file"},
		{"yarn, a merge conflict", "yarn.lock", "# yarn lockfile v1\n\n<<<<<<< HEAD\na@1:\n  version \"1.0.0\"\n=======\n", "yarn.lock: holds a merge conflict"},
	} {
		ds, err := Parse(c.path, []byte(c.data), nil)
		var got []string
		for _, d := range ds {
			s := d.Name + " " + d.Version
			if d.Direct {
				s += " direct"
			}
			got = append(got, s)
		}
		slices.Sort(got)
		if err != nil {
			got = []string{err.Error()}
		}
		if s := strings.Join(got, ", "); s != c.want {
			t.Errorf("%s: %s, want %s", c.name, s, c.want)
		}
	}
}

// Odd entries give no package, or another one, and never end the program.
func TestParseOddEntries(t *testing.T) {
	for _, c := range []struct{ path, data string }{
		{"pnpm-lock.yaml", "lockfileVersion: 5.4\npackages:\n  a.b//1.0.0: {}\n  a.b//: {}\n  a.b/: {}\n  /: {}\n  '': {}\n"},
		{"Cargo.lock", "[[package]]\nname = \"a\"\nversion = \"1.0.0\"\ndependencies = [\"\", \" \"]\n"},
	} {
		if _, err := Parse(c.path, []byte(c.data), nil); err != nil {
			t.Errorf("%s: %v", c.path, err)
		}
	}
	const lock = "lockfileVersion: 5.4\ndependencies:\n  sd: /string_decoder/1.3.0\n  my_pkg: r.example.org/my_pkg/1.0.0_a@1.0.0\npackages:\n  /string_decoder/1.3.0: {}\n  r.example.org/my_pkg/1.0.0_a@1.0.0: {}\n"
	ds, err := Parse("pnpm-lock.yaml", []byte(lock), nil)
	if err != nil || len(ds) != 2 || !ds[0].Direct || !ds[1].Direct {
		t.Errorf("names with an underscore: %+v, %v", ds, err)
	}
}

// A project file with tables nested deeper than any project has is not read, and says so; the lock file beside it is.
func TestParseDeepTables(t *testing.T) {
	if !testwait.SmallStack(t, 32<<20) {
		return
	}
	const lock = "[[package]]\nname = \"a\"\nversion = \"1.0.0\"\n"
	for _, n := range []int{900, 1100, 400000} {
		key := strings.Repeat("a.", n) + "a"
		for _, deep := range []string{key + " = 1\n", "[" + key + "]\n", "[[" + key + "]]\n"} {
			ds, err := Parse("poetry.lock", []byte(lock), func(name string) []byte {
				if name == "pyproject.toml" {
					return []byte("[project]\ndependencies = [\"a\"]\n" + deep)
				}
				return nil
			})
			if err != nil || len(ds) != 1 || ds[0].Name != "a" || ds[0].Direct != (n < 1000) {
				t.Errorf("%d tables: %+v, %v", n, ds, err)
			}
		}
		if ds, err := parseMise([]byte("[tools]\na." + strings.Repeat("version.", n) + "version = \"1\"\n")); (err == nil) != (n < 1000) || err == nil && (len(ds) != 1 || ds[0].Version != "1") {
			t.Errorf("mise.toml, %d tables: %+v, %v", n, ds, err)
		}
	}
}

// FuzzParse reads files as strangers may write them: go test -run '^$' -fuzz FuzzParse -fuzztime 40s ./src/deps
func FuzzParse(f *testing.F) {
	names := []string{"go.mod", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "Cargo.lock", "poetry.lock", "uv.lock", "Pipfile.lock",
		"requirements.txt", "composer.lock", "Gemfile.lock"}
	for i, s := range []string{
		"module m\nrequire a.b/c v1.0.0\nreplace a.b/c => ../x\n",
		`{"lockfileVersion":3,"packages":{"":{"dependencies":{"a":"1"}},"node_modules/a":{"version":"1.0.0"}},"dependencies":{"a":{"version":"1.0.0","dependencies":{"b":{"version":"1"}}}}}`,
		"\"@s/a@npm:^1\", a@^1:\n  version \"1.0.0\"\n",
		"lockfileVersion: 5.4\ndependencies:\n  a: 1.0.0_b@2\npackages:\n  /a/1.0.0_b@2: {}\n  r.x/a/1: {}\n  a@1(b@2): {}\n",
		"[[package]]\nname = \"a\"\nversion = \"1.0.0\"\nsource = \"registry+x\"\n[[package]]\nname = \"p\"\nversion = \"1.0.0\"\ndependencies = [\"a 1.0\"]\n",
		"[[package]]\nname = \"a\"\nversion = \"1.0.0\"\ncategory = \"dev\"\ngroups = [\"dev\"]\n",
		"[[package]]\nname = \"a\"\nversion = \"1.0.0\"\nsource = { virtual = \".\" }\n",
		`{"default":{"a":{"version":"==1.0.0"}},"develop":{}}`,
		"a[x]==1.0.0 # y\n-r z\nb===2\n",
		`{"packages":[{"name":"v/a","version":"v1.0.0"}],"packages-dev":[]}`,
		"GEM\n  specs:\n    a (1.0.0)\n      b (>= 1)\nDEPENDENCIES\n  a!\n",
	} {
		for _, project := range []string{"", `{"dependencies":{"a":"1"}}`, "[project]\ndependencies = [\"a>=1\"]\n"} {
			f.Add(uint8(i), s, project)
		}
	}
	f.Fuzz(func(_ *testing.T, which uint8, data, project string) {
		name := names[int(which)%len(names)]
		for _, k := range kinds { // not Parse, which turns a panic into an error
			if k.re.MatchString(name) {
				_, _ = k.parse([]byte(data), func(string) []byte {
					if project == "" {
						return nil
					}
					return []byte(project)
				})
			}
		}
	})
}

// A fault of a reader is an error of its file, not the end of the program.
func TestParseFaultIsAnError(t *testing.T) {
	var out bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&out)
	t.Cleanup(func() { log.Logger = old })
	_, err := Parse("yarn.lock", []byte("a@1:\n  version \"1.0.0\"\n"), func(string) []byte { panic("a fault") })
	if err == nil || err.Error() != "yarn.lock: could not be read" {
		t.Errorf("%v", err)
	}
	if l := out.String(); !strings.Contains(l, `"manifest":"yarn.lock","fault":"string"`) || strings.Contains(l, "a fault") {
		t.Errorf("the log: %s", l)
	}
}

// The nested packages of lockfile version 1, one of them with an entry ahto does not read.
func TestParseNpm1Nested(t *testing.T) {
	ds, err := Parse("package-lock.json", []byte(`{"lockfileVersion":1,"dependencies":{"a":{"version":"1.0.0","requires":{"b":"^2"},"dependencies":{"b":{"version":"2.0.0","dependencies":{"c":{"version":"3.0.0"}}}}},"b":{"version":"1.0.0"}}}`),
		func(string) []byte { return []byte(`{"dependencies":{"a":"1","b":"1"}}`) })
	var got []string
	for _, d := range ds {
		got = append(got, fmt.Sprint(d.Name, " ", d.Version, " ", d.Direct))
	}
	slices.Sort(got)
	if want := []string{"a 1.0.0 true", "b 1.0.0 true", "b 2.0.0 false", "c 3.0.0 false"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, %v", got, err)
	}
}

// Version 2 has the tree of version 1 beside packages: an odd entry in it does not lose the file.
// Without packages the tree is what is read, and the same entry is an error of the file.
func TestParseNpm2OddTree(t *testing.T) {
	for _, tree := range []string{`{"a":true}`, `{"a":{"version":1}}`, `{"a":{"version":"1","dependencies":[]}}`, `[]`} {
		ds, err := Parse("package-lock.json", []byte(`{"lockfileVersion":2,"packages":{"node_modules/a":{"version":"1.0.0"}},"dependencies":`+tree+`}`), nil)
		if err != nil || len(ds) != 1 || ds[0].Version != "1.0.0" {
			t.Errorf("%s: %v, %v", tree, ds, err)
		}
		if ds, err := Parse("package-lock.json", []byte(`{"lockfileVersion":1,"dependencies":`+tree+`}`), nil); err == nil {
			t.Errorf("version 1, %s: no error, %v", tree, ds)
		}
	}
	// A tree in two parts is read whole.
	for _, two := range []string{`"Dependencies":{}`, `"Dependencies":{"b":{"version":"2.0.0"}}`, `"x":1,"x":2,"Dependencies":{}`} {
		ds, err := Parse("package-lock.json", []byte(`{"lockfileVersion":1,"dependencies":{"a":{"version":"1.0.0"}},`+two+`}`), nil)
		if err != nil || !slices.ContainsFunc(ds, func(d Dependency) bool { return d.Name == "a" && d.Version == "1.0.0" }) {
			t.Errorf("%s: %v, %v", two, ds, err)
		}
	}
	for _, none := range []string{`{"lockfileVersion":1}`, `{"lockfileVersion":1,"dependencies":null}`, `{"lockfileVersion":1,"dependencies":{}}`} {
		if ds, err := Parse("package-lock.json", []byte(none), nil); err != nil || len(ds) != 0 {
			t.Errorf("%s: %v, %v", none, ds, err)
		}
	}
}

func BenchmarkNpm1(b *testing.B) {
	var s strings.Builder
	s.WriteString(`{"lockfileVersion":1,"dependencies":{"x":{"version":"1"}`)
	for i := range 1500 {
		fmt.Fprintf(&s, `,"p%d":{"version":"1.0.%d","integrity":"sha512-0123456789012345678901234567890123456789","requires":{"q":"^1"},"dependencies":{"q%d":{"version":"1.0.0"}}}`, i, i, i)
	}
	s.WriteString("}}")
	data := []byte(s.String())
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse("package-lock.json", data, nil); err != nil {
			b.Fatal(err)
		}
	}
}
