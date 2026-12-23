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

// A scope that takes in one over the limit has no list either: its own globs alone would be half
// of what it sees. The lists of a file have a limit together too.
func TestRustGlobsOverTheLimit(t *testing.T) {
	t.Parallel()
	var many strings.Builder
	for i := range 257 {
		fmt.Fprintf(&many, "use a%d::*;\n", i)
	}
	long := "use " + strings.Repeat("p", 4000)
	deep := func(names int, in string) string { // in, below modules whose path is that many names long
		return strings.Repeat("mod "+strings.Repeat("m", 40)+" {\n", names) + in + strings.Repeat("}", names) + "\n"
	}
	for name, src := range map[string]string{
		"a function":                         many.String() + "fn f() { use b::*; g(); }\n",
		"an inner module":                    many.String() + "mod m { use super::*; use b::*; fn f() { g(); } }\n",
		"a module two below":                 many.String() + "mod m { use super::*; mod n { use super::*; fn f() { g(); } } }\n",
		"by the bytes":                       long + "0::*;\n" + long + "1::*;\n" + long + "2::*;\nfn f() { use b::*; g(); }\n",
		"a glob of a path that is not kept":  "use " + strings.Repeat("p", 4097) + "::*;\nfn f() { use b::*; g(); }\n",
		"a glob in a list under such a path": "use " + strings.Repeat("p", 4097) + "::{a, b::*};\nfn f() { use b::*; g(); }\n",
		"a named use of such a path":         "use " + strings.Repeat("p", 4097) + "::g;\nuse b::*;\nfn f() { g(); }\n",
		"a module whose path is not kept":    deep(100, "use b::*; fn f() { g(); }"),
		"another module of such a path":      deep(100, "use b::*;") + deep(101, "fn f() { g(); }"),
	} {
		r := parse.Parse("Rust", []byte(src), parse.Options{Tables: true})
		if len(r.Calls) != 1 || r.Calls[0].ImportPath != nil {
			t.Errorf("%s below a scope over the limit: %+v, want one call with no list", name, r.Calls)
		}
	}
	src := long + "::*;\n" + strings.Repeat("fn f() { use b::*; g(); }\n", 10000)
	text := 0
	for _, c := range parse.Parse("Rust", []byte(src), parse.Options{Tables: true}).Calls {
		if c.ImportPath != nil {
			text += len(*c.ImportPath)
		}
	}
	if text == 0 || text > 1<<20 {
		t.Errorf("%d bytes of lists for a source of %d, want some and at most 1 MiB", text, len(src))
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
