//go:build cgo

package parse

import (
	"fmt"
	"strings"
	"testing"
	"unsafe"

	"github.com/inorbithr/ahto/src/lake"
)

// Paths are written out for each name under them. Together they still fit the size of the source,
// however deep modules are nested and however long a path that many names share is.
func TestLongPaths(t *testing.T) {
	names := func(sep string, n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "n%d%s", i, sep)
		}
		return b.String()
	}
	// long is a path of n names.
	long := func(sep string, n int) string { return strings.Repeat("abc"+sep, n-1) + "abc" }
	nested := func(open, end string) func(int) string {
		return func(n int) string { return strings.Repeat(open, n) + strings.Repeat(end, n) }
	}
	for _, c := range []struct {
		lang, name string
		src        func(n int) string
	}{
		{"Rust", "nested modules", nested("pub mod a { pub fn f() {}\n", "}")},
		{"Rust", "modules in nested modules", nested("pub mod a { mod b;\n", "}")},
		{"Rust", "items in a module with a long name", func(n int) string {
			return "pub mod " + strings.Repeat("a", 4*n) + " {" + strings.Repeat("pub fn f() {}\n", n) + "}"
		}},
		{"Rust", "nested use lists", func(n int) string { return "use " + strings.Repeat("a::{b, ", n) + "c" + strings.Repeat("}", n) + ";" }},
		{"Rust", "names under a long path", func(n int) string { return "use " + long("::", n) + "::{" + names(",", n) + "};" }},
		{"Cairo", "nested modules", nested("pub mod a { pub fn f() {}\n", "}")},
		{"Python", "names under a long path", func(n int) string { return "from " + long(".", n) + " import (" + names(",", n) + ")\n" }},
		{"PHP", "names under a long path", func(n int) string { return "<?php\nuse " + long(`\`, n) + `\{` + names(",", n) + "};" }},
		{"Rust", "names under a path at the limit", func(n int) string { return "use " + long("::", 800) + "::{" + names(",", n) + "};" }},
		{"Rust", "modules nested to the limit, again and again", func(n int) string {
			return strings.Repeat(strings.Repeat("pub mod a { pub fn f() {}\n", 1000)+strings.Repeat("}", 1000), n/1000)
		}},
		{"Python", "names under a path at the limit", func(n int) string { return "from " + long(".", 1000) + " import (" + names(",", n) + ")\n" }},
		{"JavaScript", "names of a module with a long path", func(n int) string { return "import {" + names(",", n) + "} from \"" + long("/", 1000) + "\";\n" }},
		{"TypeScript", "names of a module with a long path", func(n int) string { return "import {" + names(",", n) + "} from \"" + long("/", 1000) + "\";\n" }},
		{"Solidity", "names of a module with a long path", func(n int) string { return "import {" + names(",", n) + "} from \"" + long("/", 1000) + "\";\n" }},
		{"Noir", "names under a long path", func(n int) string { return "use " + long("::", n) + "::{" + names(",", n) + "};" }},
		{"Move", "names under a long path", func(n int) string {
			return "module 0x1::m { use 0x1::" + strings.Repeat("abcd", n) + "::{" + names(",", n) + "}; }"
		}},
	} {
		t.Run(c.lang+", "+c.name, func(t *testing.T) {
			if treeSitterParser(c.lang) == "" {
				t.Skip("no parser of", c.lang, "in this build")
			}
			for _, n := range []int{2000, 8000} {
				src, longest, text := c.src(n), 0, 0
				written := map[*byte]bool{} // names of one module share its path
				for _, i := range Parse(c.lang, []byte(src), Options{Tables: true}).Imports {
					longest = max(longest, len(i.Path))
					if p := unsafe.StringData(i.Path); !written[p] {
						written[p], text = true, text+len(i.Path)
					}
				}
				if longest > maxPath+len("self::")+8 {
					t.Errorf("a path of %d bytes was kept", longest)
				}
				// Once the size of the source for the paths that are a piece of it.
				if limit := maxPathsText + (maxPathsOf+1)*len(src); text > limit {
					t.Errorf("paths of %d bytes for a source of %d, want at most %d", text, len(src), limit)
				}
			}
		})
	}
}

// A path at the limit is kept whole, and one over it is left out with the names under it only.
func TestPathAtTheLimit(t *testing.T) {
	at := strings.Repeat("a", maxPath-len("::b"))
	r := Parse("Rust", []byte("use "+at+"::b;\nuse "+at+"a::c;\nuse d::e;\nfn f() { b(); e(); }\n"), Options{Tables: true})
	var got []string
	for _, i := range r.Imports {
		got = append(got, i.Name)
	}
	if r.Status != lake.ParseOK || strings.Join(got, " ") != "b e" {
		t.Errorf("status %s, imports %v, want b and e", r.Status, got)
	}
}
