package parse_test

import (
	"testing"

	"github.com/inorbithr/ahto/src/parse"
)

// TestRustGlobScope: each unresolved call carries the glob uses its own scope sees, read as
// from the file's module; a call no glob may answer carries none.
func TestRustGlobScope(t *testing.T) {
	t.Parallel()
	const src = `use crate::top::*;
use sub::*;
mod sub;

fn at_top() { a(); }

fn in_fn() { use super::in_fn_only::*; b(); }

fn other() { c(); x.method(); sub::d(); e::f(); m!(); assert!(g()); }

fn binds(h: fn()) { h(); let i = || 1; i(); for j in v { j(); } match v { Some(k) => k(), _ => {} } }

mod tests {
    use super::*;
    fn t() { l(); }
    mod deeper {
        use super::super::up::*;
        fn u() { n(); }
    }
}

mod bare {
    fn w() { o(); }
}
`
	res := parse.Parse("Rust", []byte(src), parse.Options{Tables: true})
	if res == nil {
		t.Fatal("no parser")
	}
	const top = "crate::top,self::sub"
	want := map[string]string{
		"a": top, "b": top + ",super::in_fn_only", "c": top, "g": top, "f": top,
		"method": "", "d": "", "m": "", "assert": "",
		"h": "", "i": "", "j": "", "k": "",
		"l": "crate::top,self,self::sub", "n": "self::up", "o": "",
	}
	got := map[string]string{}
	for _, c := range res.Calls {
		if _, ok := want[c.Callee]; ok {
			got[c.Callee] = ""
			if c.ImportPath != nil {
				got[c.Callee] = *c.ImportPath
			}
		}
	}
	for name, w := range want {
		if g, ok := got[name]; !ok || g != w {
			t.Errorf("call %s: scope %q (seen %v), want %q", name, g, ok, w)
		}
	}
}
