package deps

import (
	"fmt"
	"slices"
	"strings"
	"testing"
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

// A fault of a reader is an error of its file, not the end of the program.
func TestParseFaultIsAnError(t *testing.T) {
	_, err := Parse("yarn.lock", []byte("a@1:\n  version \"1.0.0\"\n"), func(string) []byte { panic("a fault") })
	if err == nil || err.Error() != "yarn.lock: could not be read" {
		t.Errorf("%v", err)
	}
}
