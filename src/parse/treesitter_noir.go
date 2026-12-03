//go:build cgo && noir

package parse

import (
	"strings"

	"github.com/inorbithr/ahto/third_party/treesitter/noir"
)

// Noir is parsed only in a build with -tags noir. Its grammar, hhamud/tree-sitter-noir, is
// GPL-3.0, and ahto is Apache-2.0: a binary with it linked in would be a GPL-3.0 work, so
// no release build (scripts/build.sh, scripts/deploy.sh) sets the tag
// (atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md).
var optionalGrammars = []grammarSpec{
	{"Noir", tsnoir.Module, tsnoir.Version, tsnoir.Language(), noirVisit},
}

var noirPrimitive = set("Field", "bool", "str", "u1", "u8", "u16", "u32", "u64", "u128",
	"i8", "i16", "i32", "i64", "i128", "Self")

func noirVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	exported := t.rustExported(n, c)
	switch n.kind {
	case "import":
		t.noirImport(n)
		return c, false
	case "global":
		if b := n.kid("binary_expression"); b != nil {
			if left := b.f("left"); left != nil {
				t.sym("constant", left.f("var"), n, "", exported, nil, nil, b.f("right"))
			}
		}
		return c, true
	case "struct_definition":
		name := n.f("name")
		idx := t.sym("struct", name, n, "", exported, nil, nil, nil)
		for _, v := range n.fs("var") {
			t.sym("field", v, v, t.text(name), exported, nil, nil, nil)
		}
		return member(c, idx, t.text(name), false), true
	case "trait_definition":
		name := n.kid("identifier")
		idx := t.sym("interface", name, n, "", exported, nil, nil, nil)
		return member(c, idx, t.text(name), true), true
	case "module":
		return t.rustMod(n, c, false), true
	case "trait_function_signature":
		t.sym("interface_method", n.kid("identifier"), n, c.container, !c.hidden, n.kid("parameter"), n.kid("return_type"), nil)
		return c, true
	case "impl_block":
		var last *tsn
		idents := 0
		for _, k := range n.kids {
			if k.kind == "identifier" {
				t.ref(k, t.text(k), "", c)
				last = k
				idents++
			}
		}
		c.container, c.class, c.iface = t.text(last), true, false
		c.traitImpl = idents > 1 // impl Trait for Type names two
		return c, true
	case "function_definition":
		if c.fn >= 0 {
			return c, true
		}
		kind := "function"
		if c.class {
			kind = "method"
		}
		idx := t.sym(kind, n.kid("identifier"), n, memberContainer(c), exported, n.kid("parameter"), n.kid("return_type"), n.kid("body"))
		return inFn(c, idx), true
	case "function_call":
		qual := ""
		if p := n.parent; p != nil && p.kind == "function_import" {
			qual = t.noirPath(p)
		}
		t.call(n, t.nameOf(n, "identifier"), qual, n.kid("parameter").namedKids(), c)
		return c, true
	case "assert":
		t.call(n, "assert", "", n.namedKids(), c)
		return c, true
	case "single_type":
		if s := t.text(n); simpleName(s) && !noirPrimitive[s] {
			t.ref(n, s, "", c)
		}
		return c, false
	}
	return c, true
}

// noirPath is the path its import_identifier children spell, joined by ::.
func (t *tsx) noirPath(n *tsn) string {
	var parts []string
	for _, k := range n.kids {
		if k.kind == "import_identifier" {
			if id := firstNamed(k); id != nil {
				parts = append(parts, t.text(id))
			}
		}
	}
	return strings.Join(parts, "::")
}

func (t *tsx) noirImport(n *tsn) {
	p := t.noirPath(n)
	join := func(s string) string {
		if p == "" {
			return s
		}
		return p + "::" + s
	}
	if id := n.kid("identifier"); id != nil {
		t.imp(n, join(t.text(id)), "", t.text(id))
		return
	}
	body := n.kid("import_body")
	if body == nil {
		t.imp(n, p, "", lastSegment(p, "::"))
		return
	}
	for _, k := range body.kids {
		switch k.kind {
		case "identifier":
			t.imp(k, join(t.text(k)), "", t.text(k))
		case "as_identifier":
			name, alias := t.nameOf(k, "identifier"), t.text(k.f("type"))
			t.imp(k, join(name), alias, alias)
		}
	}
}
