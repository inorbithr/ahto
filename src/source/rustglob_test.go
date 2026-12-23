package source

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// TestRustCallersThroughGlobUse: a bare call is the call of a function its module sees
// through a glob use: use super::* (in a tests.rs of a subfolder and in an inline mod
// tests), a crate:: glob, a name its parent module imports, and a module qualified through
// the glob. A local function, a local binding, a macro of the name, a module with no glob
// and the other crate's function of the same name are not.
func TestRustCallersThroughGlobUse(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	for path, src := range map[string]string{
		"Cargo.toml":       "[package]\nname = \"m\"\nversion = \"0.1.0\"\n",
		"src/lib.rs":       "pub mod a;\npub mod b;\npub mod index;\n",
		"src/b/mod.rs":     "pub fn helper() {}\npub fn globbed() {}\n",
		"src/index.rs":     "pub fn start() {}\n",
		"src/a.rs":         "use crate::b::helper;\nuse crate::index;\nuse crate::index as ix;\n\npub fn parent_fn() {}\n\nmod tests;\n",
		"src/a/tests.rs":   "use super::*;\n\n#[test]\nfn subfolder() {\n    parent_fn();\n    helper();\n    index::start();\n}\n\n#[test]\nfn aliased() {\n    ix::start();\n}\n",
		"src/inline.rs":    "#[cfg(test)]\nmod tests {\n    use crate::b::*;\n\n    #[test]\n    fn inline_test() {\n        globbed();\n    }\n}\n",
		"src/outer.rs":     "use crate::b::*;\n\n#[cfg(test)]\nmod tests {\n    use super::*;\n\n    mod deeper {\n        use super::*;\n\n        fn nested() {\n            globbed();\n        }\n    }\n}\n",
		"src/crateglob.rs": "use crate::b::*;\n\nfn crate_glob() {\n    globbed();\n}\n",
		"src/shadow.rs":    "use crate::b::*;\n\nfn helper() {}\n\nfn local_fn() {\n    helper();\n}\n",
		"src/bound.rs": "use crate::b::*;\n\nfn let_bound() {\n    let globbed = || 1;\n    globbed();\n}\n\n" +
			"fn param_bound(helper: fn()) {\n    helper();\n}\n\nfn pattern_bound(v: Option<fn()>) {\n    if let Some(globbed) = v {\n        globbed();\n    }\n}\n",
		"src/mac/mod.rs":           "use crate::b::*;\n\nmacro_rules! globbed {\n    () => {};\n}\n\nfn macro_user() {\n    globbed!();\n    assert!(globbed!());\n}\n",
		"src/noglob.rs":            "fn no_glob() {\n    globbed();\n}\n\nmod other_mod {\n    use crate::b::*;\n}\n\nmod inner {\n    fn not_in_scope() {\n        globbed();\n    }\n}\n",
		"tests/glob.rs":            "use m::b::*;\n\n#[test]\nfn integration() {\n    helper();\n}\n",
		"other/Cargo.toml":         "[package]\nname = \"other\"\nversion = \"0.1.0\"\n",
		"other/src/lib.rs":         "pub mod b;\npub mod user;\n",
		"other/src/b/mod.rs":       "pub fn helper() {}\npub fn globbed() {}\n",
		"other/src/user.rs":        "use crate::b::*;\n\nfn other_crate() {\n    helper();\n}\n",
		"other/tests/elsewhere.rs": "use other::b::*;\n\n#[test]\nfn elsewhere() {\n    globbed();\n}\n",
	} {
		gittest.Commit(t, w, path, src, path)
	}
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)
	duckdbtest.NeedArrow(t)
	for _, c := range []struct {
		name, of  string
		want, not []string
	}{
		{"parent_fn", "src/a.rs", []string{"subfolder"}, nil},
		{"start", "src/index.rs", []string{"subfolder", "aliased"}, nil},
		{
			"helper", "src/b/mod.rs",
			[]string{"subfolder", "integration"},
			[]string{"local_fn", "param_bound", "other_crate"},
		},
		{
			"globbed", "src/b/mod.rs",
			[]string{"inline_test", "nested", "crate_glob"},
			[]string{"let_bound", "pattern_bound", "macro_user", "no_glob", "not_in_scope", "elsewhere"},
		},
	} {
		rows, err := runTool(t, f, "explain_symbol", map[string]string{"name": c.name, "path": c.of})
		if err != nil {
			t.Fatal(err)
		}
		named := func(fn string) bool {
			return slices.ContainsFunc(rows, func(r map[string]string) bool {
				return (r["section"] == "caller" || r["section"] == "test") && r["name"] == fn
			})
		}
		for _, fn := range c.want {
			if !named(fn) {
				t.Errorf("%s: no caller %s in\n%v", c.name, fn, rows)
			}
		}
		for _, fn := range c.not {
			if named(fn) {
				t.Errorf("%s: wrong caller %s in\n%v", c.name, fn, rows)
			}
		}
	}
	for _, tool := range []string{"impact", "relevant_tests"} {
		args := map[string]string{"paths": "src/index.rs"}
		if tool == "relevant_tests" {
			args = map[string]string{"path": "src/index.rs"}
		}
		rows, err := runTool(t, f, tool, args)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(rows, func(r map[string]string) bool { return r["path"] == "src/a/tests.rs" }) {
			t.Errorf("%s: src/a/tests.rs not listed for src/index.rs in\n%v", tool, rows)
		}
		args = map[string]string{"paths": "src/b/mod.rs"}
		if tool == "relevant_tests" {
			args = map[string]string{"path": "src/b/mod.rs"}
		}
		rows, err = runTool(t, f, tool, args)
		if err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]bool{"src/a/tests.rs": true, "src/inline.rs": true, "tests/glob.rs": true, "other/tests/elsewhere.rs": false} {
			if got := slices.ContainsFunc(rows, func(r map[string]string) bool { return r["path"] == path }); got != want {
				t.Errorf("%s: %s listed = %v, want %v in\n%v", tool, path, got, want, rows)
			}
		}
	}
}
