package parse

import (
	"fmt"
	"hash/fnv"
	"strings"
	"testing"
)

// TestTextHelpersMatchOld checks the helpers that build texts without allocating against
// the plain versions they replaced, on comments, gaps and bodies with every kind of white
// space.
func TestTextHelpersMatchOld(t *testing.T) {
	inputs := []string{
		"", " ", "\n", "\n\n", "a", " a ", "\t a \n b\r\n", "fn x() {\n\treturn 1\n}\n",
		"\n#[derive(Debug)]\n", "\n  @Override\n  ", "\n#![allow(x)]\n\n", "\nlet x = 1;\n",
		"  \n@a\n@b\n", "x\n", "\n\n\n", "\v\f a b ", "é \n ü",
		"/** Doc.\n * more\n */", "/*! inner */", "/* a\n\n b */", "/**/", "/*",
		"/// line", "//! inner", "// plain", ";; lisp", "# hash", "  untouched  ",
	}
	x := &extractor{}
	for _, in := range inputs {
		b := []byte(in)
		var want *string
		if len(b) > 0 {
			h := fnv.New64a()
			_, _ = h.Write(oldCollapse(b))
			want = new(fmt.Sprintf("%016x", h.Sum64()))
		}
		if got := x.bodyHash(b); (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("bodyHash(%q) = %v, want %v", in, got, want)
		}
		if got, want := string(appendCollapse(nil, b)), string(oldCollapse(b)); got != want {
			t.Errorf("collapse(%q) = %q, want %q", in, got, want)
		}
		if got, want := gap(b), oldGap(b); got != want {
			t.Errorf("gap(%q) = %v, want %v", in, got, want)
		}
		got := strings.TrimSpace(string(appendDoc(nil, in)))
		if want := strings.TrimSpace(strings.Join(oldDocLines(in), "\n")); got != want {
			t.Errorf("doc(%q) = %q, want %q", in, got, want)
		}
	}
}

func oldCollapse(b []byte) []byte {
	out := make([]byte, 0, len(b))
	space := false
	for _, c := range b {
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
			space = len(out) > 0
			continue
		}
		if space {
			out = append(out, ' ')
			space = false
		}
		out = append(out, c)
	}
	return out
}

func oldGap(b []byte) bool {
	lines := strings.Split(string(b), "\n")
	if len(lines) > 2 {
		for _, l := range lines[1 : len(lines)-1] {
			l = strings.TrimSpace(l)
			if !strings.HasPrefix(l, "#[") && !strings.HasPrefix(l, "@") && !strings.HasPrefix(l, "#![") {
				return false
			}
		}
	}
	return strings.TrimSpace(lines[0]) == ""
}

func oldDocLines(c string) []string {
	if strings.HasPrefix(c, "/*") {
		c = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(c, "/**"), "/*!"), "/*")
		c = strings.TrimSuffix(c, "*/")
		var out []string
		for _, l := range strings.Split(c, "\n") {
			l = strings.TrimSpace(l)
			l = strings.TrimSpace(strings.TrimPrefix(l, "*"))
			out = append(out, l)
		}
		return out
	}
	for _, p := range []string{"///", "//!", "//", ";;", "#"} {
		if strings.HasPrefix(c, p) {
			c = c[len(p):]
			break
		}
	}
	return []string{strings.TrimSpace(c)}
}

// TestSlab: every pointer keeps its own value across chunks.
func TestSlab(t *testing.T) {
	var s slab[int32]
	var ps []*int32
	for i := range int32(2000) {
		ps = append(ps, s.ptr(i))
	}
	for i, p := range ps {
		if *p != int32(i) { //nolint:gosec // G115: a small test count
			t.Fatalf("slot %d holds %d", i, *p)
		}
	}
}
