//go:build cgo && noir

package parse

import (
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// The Noir cases join the tree-sitter tests only with -tags noir (treesitter_noir.go).
func init() {
	tsBroken["Noir"] = "fn main( { let x = ; }\n"
	tsSamples = append(tsSamples, struct{ lang, src string }{
		"Noir", `use dep::std::hash::pedersen_hash;
use crate::utils::{add, Point as P};

global MAX: u32 = 10;

/// A point.
pub struct Point { x: Field, y: Field }

trait Shape {
    fn area(self) -> Field;
}

impl Shape for Point {
    fn area(self) -> Field { helper(self.x) }
}

// helper doubles.
pub fn helper(v: Field) -> Field { v * 2 }

fn main(x: Field, y: pub Field) {
    let h = pedersen_hash([x, y]);
    assert(h != 0);
    std::println(add(x, y));
}
`})
}

// TestNoirExportsOnlyPlainPub: a Noir trait impl item is exported like a Rust one, and
// nothing in a module that is not plain pub is.
func TestNoirExportsOnlyPlainPub(t *testing.T) {
	src := `pub struct Point { x: Field }
impl Point {
    pub fn inherent_pub(self) {}
    fn inherent_private(self) {}
}
trait Shape { fn area(self) -> Field; }
impl Shape for Point {
    fn area(self) -> Field { 0 }
}
mod hidden {
    pub fn in_hidden() {}
}
`
	r := Parse("Noir", []byte(src), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	got := map[string]bool{}
	for _, s := range r.Symbols {
		got[s.Name] = s.Exported
	}
	for name, want := range map[string]bool{"inherent_pub": true, "inherent_private": false, "in_hidden": false} {
		if e, ok := got[name]; !ok || e != want {
			t.Errorf("%s: exported %v (found %v), want %v", name, e, ok, want)
		}
	}
	// two methods are named area: the trait's and the impl's, both exported.
	for _, s := range r.Symbols {
		if s.Name == "area" && !s.Exported {
			t.Errorf("%s %s is not exported", s.Kind, s.Name)
		}
	}
}
