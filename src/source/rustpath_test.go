package source

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// TestRustCallersThroughRelativePaths: a call or a reference of a path from self or super, one or
// more modules up and out of an inline module, through a module the file declares, or through a
// use of such a path, is the call of the definition that path names, and never of one with the
// same name in a sibling module.
func TestRustCallersThroughRelativePaths(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	for path, src := range map[string]string{
		"Cargo.toml": "[package]\nname = \"m\"\nversion = \"0.1.0\"\n",
		"src/lib.rs": "pub mod gate;\npub mod twin;\npub mod near;\npub mod deep;\npub mod user;\npub mod front;\npub mod both;\npub mod supervisor;\npub mod super_a;\npub mod front2;\nmod calls;\n#[path = \"odd/place.rs\"]\npub mod moved;\n" +
			"use twin::open;\n\nfn child_use() {\n    open();\n}\n\nfn from_root() {\n    gate::open();\n}\n\nfn root_twin() {\n    twin::open();\n}\n",
		"src/main.rs":       "fn main() {\n    m::gate::open();\n}\n",
		"src/gate.rs":       "pub struct Key;\n\npub fn open() {}\n\nfn by_self() {\n    self::open();\n}\n\nmod tests {\n    fn child() {\n        super::open();\n    }\n\n    mod inner {\n        fn grandchild() {\n            super::super::open();\n        }\n    }\n}\n",
		"src/supervisor.rs": "pub fn watch() {}\n",
		"src/super_a.rs":    "pub fn see() {}\n",
		"src/front2.rs":     "pub use super::supervisor::watch;\n",
		"src/calls.rs":      "fn not_two_up() {\n    super::supervisor::watch();\n}\n\nfn through_pub_use() {\n    crate::front2::watch();\n}\n\nfn longer_name() {\n    super::super_a::see();\n}\n",
		"src/both.rs":       "pub fn open() {}\n\n#[path = \"both_tests.rs\"]\nmod tests;\n\nfn down_into_mounted() {\n    tests::helper();\n}\n",
		"src/both_tests.rs": "pub fn helper() {}\n\nfn up_from_mounted() {\n    super::open();\n}\n",
		"src/twin.rs":       "pub struct Key;\n\npub fn open() {}\n\nmod tests {\n    fn twin_child() {\n        super::open();\n    }\n}\n",
		"src/near.rs": "fn sibling() {\n    super::gate::open();\n}\n\nfn sibling_twin() {\n    super::twin::open();\n}\n\nfn holds(k: super::gate::Key) {}\n\nfn holds_twin(k: super::twin::Key) {}\n\n" +
			"mod tests {\n    use super::super::gate as g;\n\n    fn past_inline() {\n        super::super::gate::open();\n    }\n\n    fn past_inline_twin() {\n        super::super::twin::open();\n    }\n\n    fn inline_alias() {\n        g::open();\n    }\n\n    fn too_short() {\n        super::gate::open();\n    }\n}\n",
		"src/deep/mod.rs":     "pub mod low;\n\nfn from_mod() {\n    super::gate::open();\n}\n",
		"src/deep/low.rs":     "fn two_up() {\n    super::super::gate::open();\n}\n\nfn in_macro() {\n    assert!(super::super::gate::open());\n}\n\nfn not_up_enough() {\n    super::gate::open();\n}\n",
		"src/user.rs":         "use super::gate as gw;\nuse super::twin as tw;\nuse crate::twin::{self as braced};\nuse super::twin::open as twin_open;\nuse super::twin::Key as TwinKey;\n\nfn by_alias() {\n    gw::open();\n}\n\nfn by_alias_twin() {\n    tw::open();\n}\n\nfn braced_twin() {\n    braced::open();\n}\n\nfn renamed_twin() {\n    twin_open();\n}\n\nfn holds_renamed(k: TwinKey) {}\n",
		"src/front.rs":        "pub use super::gate::open;\n",
		"src/through.rs":      "fn through_front() {\n    super::front::open();\n}\n",
		"src/odd/place.rs":    "fn in_moved() {\n    crate::gate::open();\n}\n",
		"tests/it.rs":         "#[test]\nfn outside() {\n    m::gate::open();\n}\n",
		"other/Cargo.toml":    "[package]\nname = \"other\"\nversion = \"0.1.0\"\n",
		"other/src/lib.rs":    "pub mod gate;\npub mod near;\n",
		"other/src/gate.rs":   "pub fn open() {}\n",
		"other/src/near.rs":   "fn other_crate() {\n    super::gate::open();\n}\n",
		"other/tests/both.rs": "#[test]\nfn other_outside() {\n    other::gate::open();\n}\n",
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
		name, of string
		want     []string
	}{
		{"open", "src/gate.rs", []string{
			"by_alias", "by_self", "child", "from_mod", "from_root", "grandchild", "in_macro", "in_moved",
			"inline_alias", "main", "outside", "past_inline", "sibling", "through_front", "two_up",
		}},
		{"open", "src/both.rs", []string{"up_from_mounted"}},
		{"watch", "src/supervisor.rs", []string{"not_two_up", "through_pub_use"}},
		{"see", "src/super_a.rs", []string{"longer_name"}},
		{"helper", "src/both_tests.rs", []string{"down_into_mounted"}},
		{"open", "src/twin.rs", []string{"braced_twin", "by_alias_twin", "child_use", "past_inline_twin", "renamed_twin", "root_twin", "sibling_twin", "twin_child"}},
		{"open", "other/src/gate.rs", []string{"other_crate", "other_outside"}},
		{"Key", "src/gate.rs", []string{"holds"}},
		{"Key", "src/twin.rs", []string{"holds_renamed", "holds_twin"}},
	} {
		rows, err := runTool(t, f, "explain_symbol", map[string]string{"name": c.name, "path": c.of})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range rows {
			if slices.Contains([]string{"caller", "test", "reference"}, r["section"]) && !slices.Contains(got, r["name"]) {
				got = append(got, r["name"])
			}
		}
		if slices.Sort(got); !slices.Equal(got, c.want) {
			t.Errorf("%s of %s is called by\n%v, want\n%v", c.name, c.of, got, c.want)
		}
	}
}
