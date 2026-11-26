//go:build cgo && noir

package parse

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
