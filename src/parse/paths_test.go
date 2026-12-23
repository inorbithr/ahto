//go:build cgo

package parse

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// Paths are written out for each name under them. What a parse allocates still fits the size of its
// source, however deep modules are nested and however long a path that many names share is.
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
			took := func(n int) uint64 {
				src := []byte(c.src(n))
				var a, b runtime.MemStats
				runtime.ReadMemStats(&a)
				r := Parse(c.lang, src, Options{Tables: true})
				runtime.ReadMemStats(&b)
				longest := 0
				for _, i := range r.Imports {
					longest = max(longest, len(i.Path))
				}
				if longest > maxPath+len("self::")+8 {
					t.Errorf("a path of %d bytes was kept", longest)
				}
				return b.TotalAlloc - a.TotalAlloc
			}
			took(100)
			small, large := took(2000), took(8000)
			t.Logf("%d kB, and %d kB for four times the source", small>>10, large>>10)
			// What is written out is at most 16 times the source and a mebibyte; a tree takes some 300 bytes
			// for each byte of a dense source.
			if limit := uint64(400*len(c.src(8000)) + 8<<20); large > limit {
				t.Errorf("%d kB for a source of %d kB", large>>10, len(c.src(8000))>>10)
			}
			if large > 7*small {
				t.Errorf("four times the source took %.1f times the memory (%d, %d kB)", float64(large)/float64(small), small>>10, large>>10)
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
