package deps

import (
	"slices"
	"strings"
	"testing"
)

// Only the project's own mark makes a package development-only, per format (RFC 0009).
func TestParseDevMarks(t *testing.T) {
	cases := []struct{ path, data, want string }{
		// Version 3 (and 2): devOptional is needed by a shipped optional package too.
		{"package-lock.json", `{"lockfileVersion":3,"packages":{"":{"devDependencies":{"a":"1"}},
"node_modules/a":{"version":"1.0.0","dev":true},
"node_modules/b":{"version":"1.0.0","devOptional":true},
"node_modules/c":{"version":"1.0.0","optional":true},
"node_modules/d":{"version":"1.0.0","dev":true},
"node_modules/c/node_modules/d":{"version":"1.0.0"}}}`, "a"},
		{"npm-shrinkwrap.json", `{"lockfileVersion":1,"dependencies":{
"a":{"version":"1.0.0","dev":true,"dependencies":{"b":{"version":"1.0.0","dev":true}}},
"c":{"version":"1.0.0","devOptional":true}}}`, "a b"},
		{"pnpm-lock.yaml", "lockfileVersion: '6.0'\npackages:\n  /a@1.0.0:\n    dev: true\n  /b@1.0.0:\n    dev: false\n", "a"},
		{"pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  a@1.0.0: {}\n", ""},
		{"composer.lock", `{"packages":[{"name":"v/a","version":"1.0.0"}],"packages-dev":[{"name":"v/b","version":"1.0.0"}]}`, "v/b"},
		{"Pipfile.lock", `{"default":{"a":{"version":"==1.0.0"},"c":{"version":"==1.0.0"}},"develop":{"b":{"version":"==1.0.0"},"c":{"version":"==1.0.0"}}}`, "b"},
		// Poetry: category up to 1.x, groups from 2.1. Only the group named dev says it.
		{"poetry.lock", `[[package]]
name = "a"
version = "1.0.0"
category = "dev"
[[package]]
name = "b"
version = "1.0.0"
groups = ["dev"]
[[package]]
name = "c"
version = "1.0.0"
groups = ["main", "dev"]
[[package]]
name = "d"
version = "1.0.0"
groups = ["test"]
[[package]]
name = "e"
version = "1.0.0"
category = "main"
`, "a b"},
		// Formats with no mark: everything counts as shipped.
		{"uv.lock", "[[package]]\nname = \"a\"\nversion = \"1.0.0\"\n", ""},
		{"yarn.lock", "a@^1:\n  version \"1.0.0\"\n", ""},
		{"Cargo.lock", "[[package]]\nname = \"a\"\nversion = \"1.0.0\"\nsource = \"registry+x\"\n", ""},
		{"go.mod", "module m\nrequire example.com/a v1.0.0\n", ""},
		{"Gemfile.lock", "GEM\n  specs:\n    a (1.0.0)\n", ""},
		{"requirements-dev.txt", "a==1.0.0\n", ""}, // a name is not a mark
	}
	for _, c := range cases {
		ds, err := Parse(c.path, []byte(c.data), nil)
		if err != nil || len(ds) == 0 {
			t.Errorf("%s: %d dependencies, %v", c.path, len(ds), err)
			continue
		}
		var dev []string
		for _, d := range ds {
			if d.Dev {
				dev = append(dev, d.Name)
			}
		}
		slices.Sort(dev)
		if got := strings.Join(dev, " "); got != c.want {
			t.Errorf("%s: development-only %q, want %q", c.path, got, c.want)
		}
	}
}
