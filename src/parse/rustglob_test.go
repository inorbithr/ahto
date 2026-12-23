package parse_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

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

// TestRustGlobScopeLimit: a scope of more globs than the limit has no list, and one at it has.
func TestRustGlobScopeLimit(t *testing.T) {
	t.Parallel()
	for n, want := range map[int]bool{256: true, 257: false} {
		var src strings.Builder
		for i := range n {
			fmt.Fprintf(&src, "use a%d::*;\n", i)
		}
		src.WriteString("fn f() { g(); }\n")
		r := parse.Parse("Rust", []byte(src.String()), parse.Options{Tables: true})
		if len(r.Calls) != 1 || (r.Calls[0].ImportPath != nil) != want {
			t.Errorf("%d globs: %+v, want a list: %v", n, r.Calls, want)
		}
	}
}

// TestRustGlobsOfManyScopes: the globs of a scope are worked out once, not again for each call or
// each way that leads to it, so four times the source takes about four times as long.
func TestRustGlobsOfManyScopes(t *testing.T) {
	distinct := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "use a%d::*;\n", i)
		}
		return b.String()
	}
	for name, src := range map[string]func(n int) string{
		"nested modules, each with many globs": func(n int) string {
			return strings.Repeat("mod a {\n"+strings.Repeat("use super::*;\n", n/6)+"fn f() { g(); }\n", 6) + strings.Repeat("}", 6)
		},
		"many globs, many calls": func(n int) string {
			return distinct(n) + "fn f() {" + strings.Repeat("g();\n", n) + "}"
		},
		"globs at the limit, many calls": func(n int) string {
			return distinct(256) + "fn f() {" + strings.Repeat("g();\n", n) + "}"
		},
		"functions with globs of their own": func(n int) string {
			return strings.Repeat("fn f() { use b::*; g(); }\n", n)
		},
		"functions nested deep": func(n int) string {
			return "use b::*;\n" + strings.Repeat("fn f() { g();\n", n/4) + strings.Repeat("}", n/4)
		},
	} {
		t.Run(name, func(t *testing.T) {
			// The shortest of three: another process on the machine only ever adds time.
			took := func(n int) time.Duration {
				b, best := []byte(src(n)), time.Duration(0)
				for range 3 {
					t0 := time.Now()
					parse.Parse("Rust", b, parse.Options{Tables: true})
					if d := time.Since(t0); best == 0 || d < best {
						best = d
					}
				}
				return best
			}
			small, large := took(20000), took(80000)
			t.Logf("%s: %s, and %s for four times the source", name, small, large)
			if large > 9*small {
				t.Errorf("four times the source took %.1f times as long (%s, %s)", float64(large)/float64(small), small, large)
			}
		})
	}
}
