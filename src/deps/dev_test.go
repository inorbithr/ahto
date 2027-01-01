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
		if got := devNames(ds); got != c.want {
			t.Errorf("%s: development-only %q, want %q", c.path, got, c.want)
		}
	}
}

// A package its own tool ships is never development-only, whatever stands beside it.
func TestDevMarkIsTheFormatsOwn(t *testing.T) {
	const pj = `{"dependencies":{"a":"1"},"devDependencies":{"b":"1"}}`
	v3 := func(entries string) string { return `{"lockfileVersion":3,"packages":{` + entries + `}}` }
	both := `"node_modules/a":{"version":"1.0.0","dev":true},"node_modules/b":{"version":"1.0.0","dev":true}`
	poetry := func(marks string) string { return "[[package]]\nname = \"a\"\nversion = \"1.0.0\"\n" + marks }
	for _, c := range []struct{ name, path, data, sib, project, want string }{
		{"no project file", "package-lock.json", v3(both), "", "", "a b"},
		{"package.json decides", "package-lock.json", v3(both), "package.json", pj, "b"},
		{"an unreadable package.json", "package-lock.json", v3(both), "package.json", `{"dependencies":[]}`, ""},
		{"a workspace decides", "package-lock.json", v3(`"packages/w":{"dependencies":{"a":"1"}},` + both), "", "", "b"},
		{"an alias", "package-lock.json", v3(`"":{"dependencies":{"x":"npm:a@1"}},"node_modules/x":{"name":"a","version":"1.0.0","dev":true}`), "", "", ""},
		{"another version a tool brought", "package-lock.json", v3(both + `,"node_modules/b/node_modules/a":{"version":"0.9.0","dev":true}`), "package.json", pj, "a b"},
		{"another case", "package-lock.json", v3(`"node_modules/a":{"version":"1.0.0","Dev":true}`), "", "", ""},
		{"a list in another case", "package-lock.json", `{"packages":{"node_modules/a":{"version":"1.0.0"}},"Packages":{"node_modules/a":{"version":"1.0.0","dev":true}}}`, "", "", ""},
		{"a key twice", "package-lock.json", v3(`"node_modules/a":{"version":"1.0.0","dev":true,"dev":false},"node_modules/b":{"version":"1.0.0","dev":true}`), "", "", ""},
		{"another type", "package-lock.json", v3(`"node_modules/a":{"version":"1.0.0","dev":1},"node_modules/b":{"version":"1.0.0","dev":true}`), "", "", "b"},
		{"version 1", "package-lock.json", `{"dependencies":{"a":{"version":"1.0.0","dev":true},"b":{"version":"1.0.0","dev":true},"c":{"version":"1.0.0","Dev":true}}}`, "package.json", pj, "b"},
		{"pnpm 9", "pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  a@1.0.0:\n    dev: true\n", "", "", ""},
		{"pnpm without a version", "pnpm-lock.yaml", "packages:\n  /a@1.0.0:\n    dev: true\n", "", "", ""},
		{"pnpm 5", "pnpm-lock.yaml", "lockfileVersion: 5.4\nspecifiers: {}\ndependencies:\n  a: 1.0.0\npackages:\n  /a/1.0.0:\n    dev: true\n  /b/1.0.0:\n    dev: true\n", "", "", "b"},
		{"pnpm 6, an alias in a workspace", "pnpm-lock.yaml", "lockfileVersion: '6.0'\nimporters:\n  .:\n    dependencies:\n      x:\n        specifier: npm:a@1\n        version: /a@1.0.0\npackages:\n  /a@1.0.0:\n    dev: true\n  /b@1.0.0:\n    dev: true\n", "", "", "b"},
		{"pnpm, a text", "pnpm-lock.yaml", "lockfileVersion: '6.0'\npackages:\n  /a@1.0.0:\n    dev: 'true'\n", "", "", ""},
		{"pnpm 5, with a peer", "pnpm-lock.yaml", "lockfileVersion: 5.4\ndependencies:\n  a: 1.0.0_b@1.0.0\npackages:\n  /a/1.0.0_b@1.0.0:\n    dev: true\n  /b/1.0.0:\n    dev: true\n", "", "", "b"},
		{"pnpm 5, an alias with an underscore and a peer", "pnpm-lock.yaml", "lockfileVersion: 5.4\ndependencies:\n  x: /my_a/1.0.0_b@1.0.0\npackages:\n  /my_a/1.0.0_b@1.0.0:\n    dev: true\n  /b/1.0.0:\n    dev: true\n", "", "", "b"},
		{"pnpm 5, another registry and a peer", "pnpm-lock.yaml", "lockfileVersion: 5.4\ndependencies:\n  my_a: r.example.org/my_a/1.0.0_b@1.0.0\npackages:\n  r.example.org/my_a/1.0.0_b@1.0.0:\n    dev: true\n  /b/1.0.0:\n    dev: true\n", "", "", "b"},
		{"uv has no mark", "uv.lock", poetry("category = \"dev\"\ngroups = [\"dev\"]\n"), "", "", ""},
		{"poetry, groups decide", "poetry.lock", poetry("category = \"dev\"\ngroups = [\"main\"]\n"), "", "", ""},
		{"poetry, another case", "poetry.lock", poetry("Groups = [\"dev\"]\n"), "", "", ""},
		{"poetry, another type", "poetry.lock", poetry("category = \"dev\"\ngroups = 1\n"), "", "", ""},
		{"pyproject.toml decides", "poetry.lock", poetry("groups = [\"dev\"]\n"), "pyproject.toml", "[tool.poetry.dependencies]\nA = \"1\"\n", ""},
		{"a poetry dev group", "poetry.lock", poetry("groups = [\"dev\"]\n"), "pyproject.toml", "[tool.poetry.group.dev.dependencies]\na = \"1\"\n", "a"},
		{"Pipfile decides", "Pipfile.lock", `{"default":{},"develop":{"a":{"version":"==1.0.0"}}}`, "Pipfile", "[packages]\na = \"*\"\n", ""},
		{"package.json, a list again in another case", "package-lock.json", v3(both), "package.json", `{"dependencies":{"a":"1"},"Dependencies":null}`, "b"},
		{"package.json, a list twice", "package-lock.json", v3(both), "package.json", `{"dependencies":{"a":"1"},"dependencies":{}}`, ""},
		{"a folder not in its plain form", "package-lock.json", v3(`"":{"dependencies":{"a":"1"}},"node_modules/b/../a":{"name":"a","version":"1.0.0","dev":true}`), "", "", ""},
		{"pnpm, a value by reference", "pnpm-lock.yaml", "lockfileVersion: '6.0'\nx: &e\n  version: 1.0.0\ndependencies:\n  a:\n    <<: *e\npackages:\n  /a@1.0.0:\n    dev: true\n", "", "", ""},
		{"pyproject.toml, a list again in another case", "poetry.lock", poetry("category = \"dev\"\n"), "pyproject.toml", "[project]\ndependencies = [\"a\"]\nDependencies = []\n", ""},
		{"composer.json, a list again in another case", "composer.lock", `{"packages":[],"packages-dev":[{"name":"v/a","version":"1.0.0"}]}`, "composer.json", `{"require":{"v/a":"1"},"Require":null}`, ""},
		{"composer.json decides", "composer.lock", `{"packages":[],"packages-dev":[{"name":"v/a","version":"1.0.0"},{"name":"v/b","version":"1.0.0"}]}`, "composer.json", `{"require":{"V/A":"1"}}`, "v/b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds, err := Parse(c.path, []byte(c.data), func(n string) []byte {
				if n == c.sib {
					return []byte(c.project)
				}
				return nil
			})
			if err != nil || len(ds) == 0 {
				t.Fatalf("%d dependencies, %v", len(ds), err)
			}
			if got := devNames(ds); got != c.want {
				t.Errorf("development-only %q, want %q", got, c.want)
			}
		})
	}
}

func devNames(ds []Dependency) string {
	var dev []string
	for _, d := range ds {
		if d.Dev {
			dev = append(dev, d.Name)
		}
	}
	slices.Sort(dev)
	return strings.Join(dev, " ")
}

// Only true is npm's mark for development. Any other value is none, does not lose the file and is not kept.
func TestDevMarks(t *testing.T) {
	for mark, dev := range map[string]bool{
		`"dev":true`: true, `"dev": true `: true, `"dev":false`: false, `"dev":null`: false, `"dev":1`: false, `"dev":"true"`: false,
		`"dev":[true]`: false, `"dev":{"a":[1,{"b":true}]}`: false,
		// A key twice: the file is read, and no mark in it counts.
		`"dev":{"a":1,"a":2}`: false, `"dev":true,"dev":{}`: false, `"dev":{},"dev":true`: false,
	} {
		a, b := `{"version":"1.0.0",`+mark+`}`, `{"version":"2.0.0"}`
		for version, src := range map[string]string{
			"1": `{"lockfileVersion":1,"dependencies":{"a":` + a + `,"b":` + b + `}}`,
			"2": `{"lockfileVersion":2,"packages":{"node_modules/a":` + a + `,"node_modules/b":` + b + `},"dependencies":{"a":` + a + `,"b":` + b + `}}`,
			"3": `{"lockfileVersion":3,"packages":{"node_modules/a":` + a + `,"node_modules/b":` + b + `}}`,
		} {
			ds, err := Parse("package-lock.json", []byte(src), nil)
			slices.SortFunc(ds, func(x, y Dependency) int { return strings.Compare(x.Name, y.Name) })
			if err != nil || len(ds) != 2 || ds[0].Version != "1.0.0" || ds[1].Version != "2.0.0" || ds[0].Dev != dev || ds[1].Dev {
				t.Errorf("version %s, %s: %+v, %v, want dev %v", version, mark, ds, err, dev)
			}
		}
	}
	// A package twice near the end: the last one stands, as in npm, and what came before is there.
	ds, err := Parse("package-lock.json", []byte(`{"packages":{"node_modules/a":{"version":"1.0.0"},"node_modules/b":{"version":"1.0.0"},"node_modules/b":{"version":"2.0.0"}}}`), nil)
	slices.SortFunc(ds, func(x, y Dependency) int { return strings.Compare(x.Name, y.Name) })
	if err != nil || len(ds) != 2 || ds[0].Version != "1.0.0" || ds[1].Version != "2.0.0" {
		t.Errorf("a package twice: %+v, %v", ds, err)
	}
}
