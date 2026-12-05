//go:build cgo

package parse

import (
	"path"
	"regexp"
	"strings"
	"unicode"
	"unsafe"

	tsc "github.com/tree-sitter/tree-sitter-c/bindings/go"
	tscpp "github.com/tree-sitter/tree-sitter-cpp/bindings/go"
	tsjava "github.com/tree-sitter/tree-sitter-java/bindings/go"
	tsjs "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	tsphp "github.com/tree-sitter/tree-sitter-php/bindings/go"
	tspy "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tsrust "github.com/tree-sitter/tree-sitter-rust/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"

	tsmove "github.com/aptos-labs/tree-sitter-move-on-aptos/bindings/go"
	tstact "github.com/tact-lang/tree-sitter-tact/bindings/go"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/third_party/treesitter/cairo"
	"github.com/inorbithr/ahto/third_party/treesitter/circom"
	"github.com/inorbithr/ahto/third_party/treesitter/func"
	"github.com/inorbithr/ahto/third_party/treesitter/solidity"
	"github.com/inorbithr/ahto/third_party/treesitter/sway"
)

// grammarSpec is one grammar: the language's go-enry name, the Go module the grammar comes
// from, its version when the grammar is vendored under third_party (the build info has the
// others'), and the rules of the language.
type grammarSpec struct {
	name, module, version string
	ptr                   unsafe.Pointer
	visit                 func(t *tsx, n *tsn, c tctx) (tctx, bool)
}

const tsOrg = "github.com/tree-sitter/"

// grammarSpecs are the grammars of this build: the built-in ones, then the optional ones that
// a build tag adds (optionalGrammars; Noir with -tags noir, see treesitter_noir.go).
func grammarSpecs() []grammarSpec {
	return append([]grammarSpec{
		{"Rust", tsOrg + "tree-sitter-rust", "", tsrust.Language(), rustVisit},
		{"C", tsOrg + "tree-sitter-c", "", tsc.Language(), cVisit},
		{"C++", tsOrg + "tree-sitter-cpp", "", tscpp.Language(), cVisit},
		{"PHP", tsOrg + "tree-sitter-php", "", tsphp.LanguagePHP(), phpVisit},
		{"JavaScript", tsOrg + "tree-sitter-javascript", "", tsjs.Language(), jsVisit},
		{"TypeScript", tsOrg + "tree-sitter-typescript", "", tsts.LanguageTypescript(), jsVisit},
		{"TSX", tsOrg + "tree-sitter-typescript", "", tsts.LanguageTSX(), jsVisit},
		{"Python", tsOrg + "tree-sitter-python", "", tspy.Language(), pyVisit},
		{"Java", tsOrg + "tree-sitter-java", "", tsjava.Language(), javaVisit},
		{"Solidity", tssolidity.Module, tssolidity.Version, tssolidity.Language(), solidityVisit},
		{"Cairo", tscairo.Module, tscairo.Version, tscairo.Language(), cairoVisit},
		{"FunC", tsfunc.Module, tsfunc.Version, tsfunc.Language(), funcVisit},
		{"Circom", tscircom.Module, tscircom.Version, tscircom.Language(), circomVisit},
		{"Tact", "github.com/tact-lang/tree-sitter-tact", "", tstact.Language(), tactVisit},
		{"Move", "github.com/aptos-labs/tree-sitter-move-on-aptos", "", tsmove.Language(), moveVisit},
		{"Sway", tssway.Module, tssway.Version, tssway.Language(), swayVisit},
	}, optionalGrammars...)
}

// grammarNames are the go-enry names of grammarSpecs, in order.
func grammarNames() []string {
	specs := grammarSpecs()
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.name
	}
	return names
}

// member is the context inside a type's body.
func member(c tctx, idx int32, name string, iface bool) tctx {
	c = enter(c, idx, false)
	c.container, c.class, c.iface = name, true, iface
	return c
}

// inFn is the context inside a function: nested functions are not symbols, and the calls
// are the function's.
func inFn(c tctx, idx int32) tctx {
	c = enter(c, idx, true)
	c.class, c.iface = false, false
	return c
}

// memberContainer is the container a symbol of kind gets in c.
func memberContainer(c tctx) string {
	if c.class || c.iface {
		return c.container
	}
	return ""
}

func lastSegment(s string, seps ...string) string {
	for _, sep := range seps {
		if i := strings.LastIndex(s, sep); i >= 0 {
			s = s[i+len(sep):]
		}
	}
	return s
}

func unquote(s string) string { return strings.Trim(s, "'\"`<> \t") }

// baseName is the last element of an import path without its extension.
func baseName(p string) string {
	b := path.Base(strings.ReplaceAll(p, "\\", "/"))
	return strings.TrimSuffix(b, path.Ext(b))
}

func argCount(n *tsn) int32 { return n.namedKids() }

// typeRef adds the reference of a type name leaf n, named through the scope of its
// parent when it is the name part of a qualified type.
func (t *tsx) typeRef(n *tsn, c tctx) {
	if n.field == "name" && n.parent != nil {
		switch n.parent.kind {
		case "scoped_type_identifier", "nested_type_identifier", "qualified_identifier":
			qual := n.parent.f("path")
			if qual == nil {
				qual = n.parent.f("module")
			}
			if qual == nil {
				qual = n.parent.f("scope")
			}
			t.ref(n, t.text(n), t.text(qual), c)
		}
		return
	}
	qual := ""
	if p := n.parent; p != nil && p.kind == "scoped_type_identifier" && n.field == "" {
		// Java writes a.B without fields: the scope is the first named child.
		if first := firstNamed(p); first != nil && first != n {
			qual = t.text(first)
		}
	}
	t.ref(n, t.text(n), qual, c)
}

// ---- Rust ----

func rustVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "function_item", "function_signature_item":
		return t.rustFn(n, n, c), true
	case "impl_item":
		ty := n.f("type")
		name := ty
		for name != nil && (name.kind == "generic_type" || name.kind == "scoped_type_identifier") {
			if name.kind == "generic_type" {
				name = name.f("type")
			} else {
				t.rustImplPath(name)
				name = name.f("name")
			}
		}
		c2 := c
		c2.container, c2.class, c2.iface = t.text(name), true, false
		c2.traitImpl = n.f("trait") != nil
		return c2, true
	case "mod_item":
		t.rustModDecl(n, c)
		return t.rustMod(n, c, false), true
	case "trait_item":
		idx := t.sym("interface", n.f("name"), n, "", t.rustExported(n, c), nil, nil, n.f("body"))
		return member(c, idx, t.text(n.f("name")), true), true
	case "struct_item", "union_item":
		idx := t.sym("struct", n.f("name"), n, "", t.rustExported(n, c), nil, nil, n.f("body"))
		return member(c, idx, t.text(n.f("name")), false), true
	case "enum_item":
		idx := t.sym("type", n.f("name"), n, "", t.rustExported(n, c), nil, nil, n.f("body"))
		return enter(c, idx, false), true
	case "type_item":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("type", n.f("name"), n, memberContainer(c), t.rustExported(n, c), nil, nil, n.f("type"))
		return enter(c, idx, false), true
	case "const_item", "static_item":
		if c.fn >= 0 {
			return c, true
		}
		kind := "constant"
		if n.kind == "static_item" {
			kind = "variable"
		}
		idx := t.sym(kind, n.f("name"), n, memberContainer(c), t.rustExported(n, c), nil, nil, n.f("value"))
		return enter(c, idx, false), true
	case "field_declaration":
		if c.class {
			t.sym("field", n.f("name"), n, c.container, t.rustExported(n, c), nil, nil, n.f("type"))
		}
		return c, true
	case "use_declaration":
		first := len(t.res.Imports)
		t.rustUse(n.f("argument"), "")
		if t.rustPub(n) {
			t.pubUse = append(t.pubUse, t.res.Imports[first:]...)
			if !c.hidden {
				for i := first; i < len(t.res.Imports); i++ {
					t.res.Imports[i].Kind = t.x.strp("pub_use")
				}
			}
		}
		return c, false
	case "extern_crate_declaration":
		name := t.text(n.f("name"))
		alias := t.text(n.f("alias"))
		bind := name
		if alias != "" {
			bind = alias
		}
		t.imp(n, name, alias, bind)
		return c, false
	case "call_expression":
		fn := n.f("function")
		if fn != nil && fn.kind == "generic_function" {
			fn = fn.f("function")
		}
		callee, qual := "", ""
		switch {
		case fn == nil:
		case fn.kind == "identifier":
			callee = t.text(fn)
		case fn.kind == "field_expression":
			callee, qual = t.text(fn.f("field")), t.text(fn.f("value"))
		case fn.kind == "scoped_identifier":
			callee, qual = t.text(fn.f("name")), t.text(fn.f("path"))
		}
		t.call(n, callee, qual, argCount(n.f("arguments")), c)
		return c, true
	case "macro_definition":
		t.rustMacroTests(n, c)
		return c, false
	case "macro_invocation":
		m := n.f("macro")
		if m != nil && m.kind == "identifier" {
			t.rustTestMacroCall(n, t.text(m))
		}
		if m != nil && m.kind == "scoped_identifier" {
			t.call(n, t.text(m.f("name")), t.text(m.f("path")), 0, c)
		} else {
			t.call(n, t.text(m), "", 0, c)
		}
		t.rustTokens(n.kid("token_tree"), c)
		return c, false
	case "type_identifier":
		if n.field != "name" || n.parent.kind == "scoped_type_identifier" {
			t.typeRef(n, c)
		}
		return c, false
	}
	return c, true
}

// rustFn adds the function n, a function_item or function_signature_item whose name,
// parameters and return type are fields of head (n itself in Rust and Sway, its function
// child in Cairo), and is the context inside it.
func (t *tsx) rustFn(n, head *tsn, c tctx) tctx {
	if c.fn >= 0 {
		return c
	}
	kind := "function"
	switch {
	case c.iface && n.kind == "function_signature_item":
		kind = "interface_method"
	case c.class || c.iface:
		kind = "method"
	}
	exported := t.rustExported(n, c)
	idx := t.sym(kind, head.f("name"), n, memberContainer(c), exported, head.f("parameters"), head.f("return_type"), n.f("body"))
	if idx >= 0 && n.kind == "function_item" && t.rustTestAttr(n) {
		t.res.Imports = append(t.res.Imports, lake.ImportRow{Idx: i32(len(t.res.Imports)), Name: t.res.Symbols[idx].Name,
			StartByte: n.start, EndByte: n.end, StartLine: t.x.line(n.start), Kind: t.x.strp("test_fn")})
	}
	return inFn(c, idx)
}

// rustTokens reads the token tree tt of a macro invocation. tree-sitter does not parse a
// macro's arguments: it leaves a flat list of tokens, with each (...), [...] or {...} a
// token_tree of its own. So it is read by shape. A name, optionally written through
// path:: segments (and a ::<T> turbofish), directly followed by a parenthesised token tree
// is a call, with the path as its qualifier; a name before ! and a token tree is a macro
// call; `use` up to its ; is an import (cfg_rt! { pub use a::b; } is how tokio re-exports);
// every token tree inside is read the same way. The calls are those of the function the
// macro is in (c), none at an item. A name after fn, struct, enum or trait declares, not calls.
func (t *tsx) rustTokens(tt *tsn, c tctx) {
	if tt == nil {
		return
	}
	ks := tt.kids
	for i := 0; i < len(ks); i++ {
		k := ks[i]
		switch {
		case k.kind == "token_tree":
			t.rustTokens(k, c)
		case k.kind == "use":
			j := i + 1
			for j < len(ks) && ks[j].kind != ";" {
				j++
			}
			if j > i+1 {
				t.rustUseTokens(&tsn{start: k.start, end: ks[j-1].end}, ks[i+1:j], "")
			}
			i = j
		case rustWord(k):
			i = t.rustTokenCall(ks, i, c)
		}
	}
}

// rustWord is whether the token k is a name, or crate, self, super.
func rustWord(k *tsn) bool {
	switch k.kind {
	case "identifier", "crate", "self", "super":
		return true
	}
	return false
}

// rustTokenCall reads the path of names that starts at ks[i] and adds the call it is the
// callee of, if a token tree follows. It reads the token trees on the way, and gives the
// index of the last token it used.
func (t *tsx) rustTokenCall(ks []*tsn, i int, c tctx) int {
	segs := []string{t.text(ks[i])}
	j := i
	for j+2 < len(ks) && ks[j+1].kind == "::" {
		if ks[j+2].kind == "<" {
			depth, e := 0, j+2
			for ; e < len(ks); e++ {
				switch ks[e].kind {
				case "<":
					depth++
				case ">":
					depth--
				}
				if depth == 0 {
					break
				}
			}
			if e >= len(ks) {
				break
			}
			j = e
			continue
		}
		if !rustWord(ks[j+2]) {
			break
		}
		segs = append(segs, t.text(ks[j+2]))
		j += 2
	}
	if i > 0 {
		switch ks[i-1].kind {
		case "fn", "struct", "enum", "trait", "$", "mod", "type":
			return j
		}
	}
	callee, qual := segs[len(segs)-1], strings.Join(segs[:len(segs)-1], "::")
	if i >= 2 && ks[i-1].kind == "." && rustWord(ks[i-2]) && (i < 3 || (ks[i-3].kind != "." && ks[i-3].kind != "::")) {
		qual = t.text(ks[i-2])
	}
	if j+1 >= len(ks) {
		return j
	}
	nx := ks[j+1]
	switch {
	case nx.kind == "!" && j+2 < len(ks) && ks[j+2].kind == "token_tree":
		t.call(&tsn{start: ks[i].start, end: ks[j+2].end}, callee, qual, 0, c)
		t.rustTokens(ks[j+2], c)
		return j + 2
	case nx.kind == "token_tree" && strings.HasPrefix(t.text(nx), "("):
		t.call(&tsn{start: ks[i].start, end: nx.end}, callee, qual, tokenArgs(nx), c)
		t.rustTokens(nx, c)
		return j + 1
	}
	return j
}

// tokenArgs is how many arguments the parenthesised token tree tt holds: its top level
// tokens split by commas, a trailing comma not counted.
func tokenArgs(tt *tsn) int32 {
	var n int32
	open := false
	for _, k := range tt.kids {
		switch k.kind {
		case "(", ")":
		case ",":
			open = false
		default:
			if !open {
				n++
			}
			open = true
		}
	}
	return n
}

// rustUseTokens adds the imports of one use tree, written as the tokens ks of a macro's
// token tree, under prefix; at gives their position. It is rustUse for tokens.
func (t *tsx) rustUseTokens(at *tsn, ks []*tsn, prefix string) {
	join := func(a, b string) string {
		switch {
		case a == "":
			return b
		case b == "":
			return a
		}
		return a + "::" + b
	}
	path, alias, star := "", "", false
	for i := 0; i < len(ks); i++ {
		k := ks[i]
		switch {
		case k.kind == "*":
			star = true
		case k.kind == "as":
			if i+1 < len(ks) {
				alias = t.text(ks[i+1])
				i++
			}
		case k.kind == "token_tree":
			p := join(prefix, path)
			var group []*tsn
			flush := func() {
				if len(group) > 0 {
					t.rustUseTokens(at, group, p)
				}
				group = nil
			}
			for _, g := range k.kids {
				switch g.kind {
				case "{", "}":
				case ",":
					flush()
				default:
					group = append(group, g)
				}
			}
			flush()
			return
		case rustWord(k):
			path = join(path, t.text(k))
		}
	}
	p := join(prefix, path)
	switch {
	case star:
		t.imp(at, p, "", "*")
	case alias != "":
		t.imp(at, p, alias, alias)
	default:
		name := lastSegment(p, "::")
		if name == "self" {
			p = prefix
			name = lastSegment(prefix, "::")
		}
		t.imp(at, p, "", name)
	}
}

// rustUse adds the imports of one use tree under prefix.
func (t *tsx) rustUse(n *tsn, prefix string) {
	if n == nil {
		return
	}
	join := func(s string) string {
		switch {
		case prefix == "":
			return s
		case s == "":
			return prefix
		}
		return prefix + "::" + s
	}
	switch n.kind {
	case "use_as_clause":
		p := join(t.text(n.f("path")))
		alias := t.text(n.f("alias"))
		t.imp(n, p, alias, alias)
	case "scoped_use_list":
		t.rustUse(n.f("list"), join(t.text(n.f("path"))))
	case "use_list":
		for _, k := range n.kids {
			if k.named && !isComment(k) {
				t.rustUse(k, prefix)
			}
		}
	case "use_wildcard":
		p := prefix
		if k := firstNamed(n); k != nil {
			p = join(t.text(k))
		}
		t.imp(n, p, "", "*")
	default:
		p := join(t.text(n))
		name := lastSegment(p, "::")
		if name == "self" {
			p = prefix
			name = lastSegment(prefix, "::")
		}
		t.imp(n, p, "", name)
	}
}

// ---- C and C++ ----

// cName follows a declarator to the declared name. scope is the class of a qualified
// name, fn the function declarator on the way.
func cName(d *tsn) (name, scope, fn *tsn) {
	for d != nil {
		switch d.kind {
		case "function_declarator":
			if fn == nil {
				fn = d
			}
			d = d.f("declarator")
		case "pointer_declarator", "reference_declarator", "parenthesized_declarator", "array_declarator",
			"init_declarator", "attributed_declarator", "abstract_pointer_declarator":
			next := d.f("declarator")
			if next == nil {
				for _, k := range d.kids {
					if k.named && (strings.HasSuffix(k.kind, "declarator") || strings.HasSuffix(k.kind, "identifier") ||
						k.kind == "destructor_name" || k.kind == "operator_name") {
						next = k
					}
				}
			}
			d = next
		case "qualified_identifier":
			scope = d.f("scope")
			d = d.f("name")
		case "template_function":
			d = d.f("name")
		case "identifier", "field_identifier", "type_identifier", "destructor_name", "operator_name":
			return d, scope, fn
		default:
			return nil, nil, nil
		}
	}
	return nil, nil, nil
}

func (t *tsx) scopeName(s *tsn) string {
	if s == nil {
		return ""
	}
	if s.kind == "template_type" {
		s = s.f("name")
	}
	return lastSegment(t.text(s), "::")
}

func (t *tsx) cStatic(n *tsn) bool {
	for _, k := range n.kids {
		if k.kind == "storage_class_specifier" && t.text(k) == "static" {
			return true
		}
	}
	return false
}

func cVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "function_definition":
		name, scope, fd := cName(n.f("declarator"))
		if name == nil || c.fn >= 0 {
			return c, true
		}
		kind, container := "function", ""
		switch {
		case scope != nil:
			kind, container = "method", t.scopeName(scope)
		case c.class:
			kind, container = "method", c.container
		}
		idx := t.sym(kind, name, n, container, !t.cStatic(n), fd.f("parameters"), fd, n.f("body"))
		c2 := inFn(c, idx)
		if container != "" {
			c2.container = container
		}
		return c2, true
	case "declaration":
		if c.fn >= 0 || c.class {
			return c, true
		}
		for _, d := range n.fs("declarator") {
			name, scope, fd := cName(d)
			if name == nil || scope != nil {
				continue
			}
			if fd != nil {
				t.sym("function", name, n, "", !t.cStatic(n), fd.f("parameters"), fd, nil)
			} else {
				t.sym("variable", name, n, "", !t.cStatic(n), nil, nil, d.f("value"))
			}
		}
		return c, true
	case "field_declaration":
		if !c.class {
			return c, true
		}
		for _, d := range n.fs("declarator") {
			name, _, fd := cName(d)
			if fd != nil && (d.kind == "function_declarator") {
				t.sym("method", name, n, c.container, true, fd.f("parameters"), fd, nil)
			} else {
				t.sym("field", name, n, c.container, true, nil, nil, n.f("type"))
			}
		}
		return c, true
	case "struct_specifier", "union_specifier", "class_specifier", "enum_specifier":
		name, body := n.f("name"), n.f("body")
		if body == nil {
			if name != nil {
				t.ref(name, t.text(name), "", c)
			}
			return c, false
		}
		kind := "struct"
		if n.kind == "class_specifier" || n.kind == "enum_specifier" {
			kind = "type"
		}
		if name == nil {
			if n.parent != nil && n.parent.kind == "type_definition" {
				if tn, _, _ := cName(n.parent.f("declarator")); tn != nil {
					c2 := c
					c2.container, c2.class, c2.iface = t.text(tn), n.kind != "enum_specifier", false
					return c2, true
				}
			}
			return c, true
		}
		idx := t.sym(kind, name, n, memberContainer(c), true, nil, nil, body)
		if n.kind == "enum_specifier" {
			return enter(c, idx, false), true
		}
		return member(c, idx, t.text(name), false), true
	case "type_definition":
		for _, d := range n.fs("declarator") {
			if name, _, _ := cName(d); name != nil {
				t.sym("type", name, n, memberContainer(c), true, nil, nil, n.f("type"))
			}
		}
		t.walk(n.f("type"), c)
		return c, false
	case "alias_declaration":
		t.sym("type", n.f("name"), n, memberContainer(c), true, nil, nil, n.f("type"))
		return c, true
	case "preproc_def":
		t.sym("constant", n.f("name"), n, "", true, nil, nil, n.f("value"))
		return c, false
	case "preproc_function_def":
		t.sym("function", n.f("name"), n, "", true, n.f("parameters"), nil, n.f("value"))
		return c, false
	case "preproc_include":
		p := unquote(t.text(n.f("path")))
		t.imp(n, p, "", baseName(p))
		return c, false
	case "call_expression":
		fn := n.f("function")
		callee, qual := "", ""
		if fn != nil && fn.kind == "template_function" {
			fn = fn.f("name")
		}
		switch {
		case fn == nil:
		case fn.kind == "identifier":
			callee = t.text(fn)
		case fn.kind == "field_expression":
			callee, qual = t.text(fn.f("field")), t.text(fn.f("argument"))
		case fn.kind == "qualified_identifier":
			name, scope, _ := cName(fn)
			callee = t.text(name)
			if scope != nil {
				qual = t.scopeName(scope)
			}
		}
		t.call(n, callee, qual, argCount(n.f("arguments")), c)
		return c, true
	case "type_identifier":
		if n.field != "name" || n.parent.kind == "qualified_identifier" {
			t.typeRef(n, c)
		}
		return c, false
	}
	return c, true
}

// ---- JavaScript, TypeScript and TSX ----

func exportedJS(n *tsn) bool {
	for p := n.parent; p != nil; p = p.parent {
		switch p.kind {
		case "export_statement":
			return true
		case "lexical_declaration", "variable_declaration", "variable_declarator":
			continue
		}
		return false
	}
	return false
}

func (t *tsx) privateMember(n *tsn) bool {
	if name := n.f("name"); name != nil && name.kind == "private_property_identifier" {
		return true
	}
	if name := n.f("property"); name != nil && name.kind == "private_property_identifier" {
		return true
	}
	if m := n.kid("accessibility_modifier"); m != nil && t.text(m) != "public" {
		return true
	}
	return false
}

// jsTestTitle is the string node of the title of a test call, it('title', ...) or
// test('title', ...), also written it.only or test.skip; nil for any other call or a title
// that is a template with a substitution.
func (t *tsx) jsTestTitle(fn, args *tsn) *tsn {
	if fn == nil || args == nil {
		return nil
	}
	name := fn
	if fn.kind == "member_expression" {
		switch t.text(fn.f("property")) {
		case "only", "skip", "concurrent":
			name = fn.f("object")
		default:
			return nil
		}
	}
	if name == nil || name.kind != "identifier" {
		return nil
	}
	if w := t.text(name); w != "it" && w != "test" {
		return nil
	}
	a := args.kid("string", "template_string")
	if a == nil || len(args.kids) == 0 || a != firstNamed(args) || strings.Contains(t.text(a), "${") || strings.ContainsAny(t.text(a), "\n") {
		return nil
	}
	if len(t.text(a)) > 202 {
		return nil
	}
	return a
}

func isFunctionValue(v *tsn) bool {
	if v == nil {
		return false
	}
	switch v.kind {
	case "arrow_function", "function_expression", "function", "generator_function":
		return true
	}
	return false
}

// isRequire is whether n is a CommonJS require() call with arguments.
func (t *tsx) isRequire(n *tsn) bool {
	if n == nil || n.kind != "call_expression" {
		return false
	}
	fn := n.f("function")
	return fn != nil && fn.kind == "identifier" && t.text(fn) == "require" && n.f("arguments") != nil
}

func jsVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "function_declaration", "generator_function_declaration", "function_signature":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("function", n.f("name"), n, "", exportedJS(n), n.f("parameters"), n.f("return_type"), n.f("body"))
		return inFn(c, idx), true
	case "class_declaration", "abstract_class_declaration":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("type", n.f("name"), n, "", exportedJS(n), nil, nil, n.f("body"))
		return member(c, idx, t.text(n.f("name")), false), true
	case "method_definition", "abstract_method_signature":
		if !c.class {
			return c, true
		}
		idx := t.sym("method", n.f("name"), n, c.container, !t.privateMember(n), n.f("parameters"), n.f("return_type"), n.f("body"))
		c2 := inFn(c, idx)
		c2.container = c.container
		return c2, true
	case "interface_declaration":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("interface", n.f("name"), n, "", exportedJS(n), nil, nil, n.f("body"))
		return member(c, idx, t.text(n.f("name")), true), true
	case "method_signature":
		if c.iface {
			t.sym("interface_method", n.f("name"), n, c.container, true, n.f("parameters"), n.f("return_type"), nil)
		}
		return c, true
	case "property_signature":
		if c.iface {
			t.sym("field", n.f("name"), n, c.container, true, nil, nil, n.f("type"))
		}
		return c, true
	case "type_alias_declaration":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("type", n.f("name"), n, "", exportedJS(n), nil, nil, n.f("value"))
		return enter(c, idx, false), true
	case "enum_declaration":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("type", n.f("name"), n, "", exportedJS(n), nil, nil, n.f("body"))
		return enter(c, idx, false), true
	case "public_field_definition", "field_definition":
		if !c.class {
			return c, true
		}
		name := n.f("name")
		if name == nil {
			name = n.f("property")
		}
		v := n.f("value")
		if isFunctionValue(v) {
			idx := t.sym("method", name, n, c.container, !t.privateMember(n), v.f("parameters"), v.f("return_type"), v.f("body"))
			c2 := inFn(c, idx)
			c2.container = c.container
			return c2, true
		}
		t.sym("field", name, n, c.container, !t.privateMember(n), nil, nil, v)
		return c, true
	case "lexical_declaration", "variable_declaration":
		if c.fn >= 0 || c.class {
			return c, true
		}
		konst := n.has("const")
		for _, d := range n.kids {
			if d.kind != "variable_declarator" {
				t.walk(d, c)
				continue
			}
			name, v := d.f("name"), d.f("value")
			if name == nil || name.kind != "identifier" {
				t.walk(d, c)
				continue
			}
			if isFunctionValue(v) {
				idx := t.sym("function", name, n, "", exportedJS(n), v.f("parameters"), v.f("return_type"), v.f("body"))
				t.walkKids(v, inFn(c, idx))
				continue
			}
			if t.isRequire(v) {
				// const fs = require('fs') is an import, written by the call_expression case.
				t.walk(v, c)
				continue
			}
			kind := "variable"
			if konst {
				kind = "constant"
			}
			idx := t.sym(kind, name, n, "", exportedJS(n), nil, nil, v)
			t.walkKids(d, enter(c, idx, false))
		}
		return c, false
	case "import_statement":
		t.jsImport(n)
		return c, false
	case "export_statement":
		if src := n.f("source"); src != nil {
			t.imp(n, unquote(t.text(src)), "", "*")
			return c, false
		}
		return c, true
	case "call_expression":
		fn := n.f("function")
		args := n.f("arguments")
		if t.isRequire(n) {
			if s := args.kid("string"); s != nil {
				p := unquote(t.text(s))
				name := baseName(p)
				if d := n.parent; d != nil && d.kind == "variable_declarator" {
					if nm := d.f("name"); nm != nil && nm.kind == "identifier" {
						name = t.text(nm)
					}
				}
				t.imp(n, p, "", name)
				return c, false
			}
		}
		callee, qual := "", ""
		switch {
		case fn == nil:
		case fn.kind == "identifier":
			callee = t.text(fn)
		case fn.kind == "member_expression":
			callee, qual = t.text(fn.f("property")), t.text(fn.f("object"))
		}
		t.call(n, callee, qual, argCount(args), c)
		if title := t.jsTestTitle(fn, args); title != nil && c.fn < 0 {
			// The calls in the callback are made by the test: its title is their caller.
			return inFn(c, t.sym("test", title, n, "", false, nil, nil, args)), true
		}
		return c, true
	case "new_expression":
		fn := n.f("constructor")
		callee, qual := "", ""
		switch {
		case fn == nil:
		case fn.kind == "identifier":
			callee = t.text(fn)
		case fn.kind == "member_expression":
			callee, qual = t.text(fn.f("property")), t.text(fn.f("object"))
		}
		t.call(n, callee, qual, argCount(n.f("arguments")), c)
		return c, true
	case "type_identifier":
		if n.field != "name" || n.parent.kind == "nested_type_identifier" {
			t.typeRef(n, c)
		}
		return c, false
	}
	return c, true
}

func (t *tsx) jsImport(n *tsn) {
	src := n.f("source")
	if src == nil {
		return
	}
	p := unquote(t.text(src))
	clause := n.kid("import_clause")
	if clause == nil {
		t.imp(n, p, "", baseName(p))
		return
	}
	for _, k := range clause.kids {
		switch k.kind {
		case "identifier":
			t.imp(k, p, "", t.text(k))
		case "namespace_import":
			if id := k.kid("identifier"); id != nil {
				t.imp(k, p, t.text(id), t.text(id))
			}
		case "named_imports":
			for _, s := range k.kids {
				if s.kind != "import_specifier" {
					continue
				}
				name, alias := t.text(s.f("name")), t.text(s.f("alias"))
				bind := name
				if alias != "" {
					bind = alias
				}
				t.imp(s, p+"#"+name, alias, bind)
			}
		}
	}
}

// ---- Python ----

func exportedPy(name string) bool {
	return !strings.HasPrefix(name, "_") || (strings.HasPrefix(name, "__") && strings.HasSuffix(name, "__"))
}

func allCaps(s string) bool {
	has := false
	for _, r := range s {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsUpper(r) {
			has = true
		}
	}
	return has
}

func pyDecl(n *tsn) *tsn {
	if n.parent != nil && n.parent.kind == "decorated_definition" {
		return n.parent
	}
	return n
}

func pyVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "function_definition":
		if c.fn >= 0 {
			return c, true
		}
		kind := "function"
		if c.class {
			kind = "method"
		}
		name := n.f("name")
		idx := t.sym(kind, name, pyDecl(n), memberContainer(c), exportedPy(t.text(name)), n.f("parameters"), n.f("return_type"), n.f("body"))
		c2 := inFn(c, idx)
		c2.container = c.container
		return c2, true
	case "class_definition":
		if c.fn >= 0 {
			return c, true
		}
		name := n.f("name")
		idx := t.sym("type", name, pyDecl(n), memberContainer(c), exportedPy(t.text(name)), nil, nil, n.f("body"))
		return member(c, idx, t.text(name), false), true
	case "assignment":
		left := n.f("left")
		if c.fn >= 0 || n.parent == nil || n.parent.kind != "expression_statement" || left == nil || left.kind != "identifier" {
			return c, true
		}
		name := t.text(left)
		kind := "variable"
		switch {
		case c.class:
			kind = "field"
		case allCaps(name):
			kind = "constant"
		}
		idx := t.sym(kind, left, n.parent, memberContainer(c), exportedPy(name), nil, nil, n.f("right"))
		return enter(c, idx, false), true
	case "import_statement":
		for _, k := range n.fs("name") {
			switch k.kind {
			case "dotted_name":
				p := t.text(k)
				t.imp(k, p, "", strings.SplitN(p, ".", 2)[0])
			case "aliased_import":
				alias := t.text(k.f("alias"))
				t.imp(k, t.text(k.f("name")), alias, alias)
			}
		}
		return c, false
	case "import_from_statement":
		mod := t.text(n.f("module_name"))
		join := func(s string) string {
			if strings.HasSuffix(mod, ".") {
				return mod + s
			}
			return mod + "." + s
		}
		if w := n.kid("wildcard_import"); w != nil {
			t.imp(n, mod, "", "*")
		}
		for _, k := range n.fs("name") {
			switch k.kind {
			case "dotted_name":
				name := t.text(k)
				t.imp(k, join(name), "", lastSegment(name, "."))
			case "aliased_import":
				alias := t.text(k.f("alias"))
				t.imp(k, join(t.text(k.f("name"))), alias, alias)
			}
		}
		return c, false
	case "call":
		fn := n.f("function")
		callee, qual := "", ""
		switch {
		case fn == nil:
		case fn.kind == "identifier":
			callee = t.text(fn)
		case fn.kind == "attribute":
			callee, qual = t.text(fn.f("attribute")), t.text(fn.f("object"))
		}
		t.call(n, callee, qual, argCount(n.f("arguments")), c)
		return c, true
	}
	return c, true
}

// ---- Java ----

func (t *tsx) javaMod(n *tsn, mod string) bool {
	m := n.kid("modifiers")
	return m != nil && m.has(mod)
}

func javaVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "class_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration", "interface_declaration":
		if c.fn >= 0 {
			return c, true
		}
		kind, iface := "type", n.kind == "interface_declaration" || n.kind == "annotation_type_declaration"
		if n.kind == "interface_declaration" {
			kind = "interface"
		}
		name := n.f("name")
		idx := t.sym(kind, name, n, memberContainer(c), t.javaMod(n, "public") || c.iface, nil, nil, n.f("body"))
		return member(c, idx, t.text(name), iface), true
	case "method_declaration", "constructor_declaration", "annotation_type_element_declaration":
		if !c.class || c.fn >= 0 {
			return c, true
		}
		kind := "method"
		if c.iface && n.f("body") == nil && !t.javaMod(n, "default") && !t.javaMod(n, "static") {
			kind = "interface_method"
		}
		idx := t.sym(kind, n.f("name"), n, c.container, t.javaMod(n, "public") || c.iface, n.f("parameters"), nil, n.f("body"))
		c2 := inFn(c, idx)
		c2.container = c.container
		return c2, true
	case "field_declaration", "constant_declaration":
		if !c.class || c.fn >= 0 {
			return c, true
		}
		kind := "field"
		if n.kind == "constant_declaration" || c.iface || (t.javaMod(n, "static") && t.javaMod(n, "final")) {
			kind = "constant"
		}
		for _, d := range n.fs("declarator") {
			t.sym(kind, d.f("name"), n, c.container, t.javaMod(n, "public") || c.iface, nil, nil, d.f("value"))
		}
		return c, true
	case "import_declaration":
		var p string
		for _, k := range n.kids {
			if k.kind == "scoped_identifier" || k.kind == "identifier" {
				p = t.text(k)
			}
		}
		if n.has("asterisk") {
			t.imp(n, p+".*", "", "*")
		} else {
			t.imp(n, p, "", lastSegment(p, "."))
		}
		return c, false
	case "package_declaration":
		return c, false
	case "method_invocation":
		t.call(n, t.text(n.f("name")), t.text(n.f("object")), argCount(n.f("arguments")), c)
		return c, true
	case "object_creation_expression":
		ty := n.f("type")
		for ty != nil && ty.kind != "type_identifier" {
			switch ty.kind {
			case "generic_type":
				ty = ty.kid("type_identifier", "scoped_type_identifier")
			case "scoped_type_identifier":
				var last *tsn
				for _, k := range ty.kids {
					if k.kind == "type_identifier" {
						last = k
					}
				}
				ty = last
			default:
				ty = nil
			}
		}
		t.call(n, t.text(ty), "", argCount(n.f("arguments")), c)
		return c, true
	case "type_identifier":
		if n.field != "name" {
			t.typeRef(n, c)
		}
		return c, false
	}
	return c, true
}

// ---- PHP ----

// rustPub says whether a Rust, Cairo, Sway or Noir item is public outside its crate: its
// visibility_modifier is exactly pub. pub(crate), pub(super), pub(self) and pub(in path)
// are visible only inside the crate, so they are not exported.
func (t *tsx) rustPub(n *tsn) bool {
	k := n.kid("visibility_modifier")
	return k != nil && strings.TrimSpace(t.text(k)) == "pub"
}

// rustExported says whether the item n, in the context c, is part of the crate's public
// surface: nothing in a module that is not plain pub is, and otherwise the item is when it
// is plain pub, a member of a trait, or in an impl of a trait (those carry no visibility
// of their own and are public when the trait and the type are).
func (t *tsx) rustExported(n *tsn, c tctx) bool {
	if c.mod != "" && (t.rustPub(n) || c.iface || c.traitImpl) {
		t.rustModItem(n, c)
	}
	if c.hidden {
		// A pub item of a private module is still exported when a pub use re-exports it;
		// rustReexport decides once the whole file is read.
		if t.rustPub(n) || c.iface || c.traitImpl {
			t.hiddenPub = append(t.hiddenPub, hiddenItem{start: n.start, mod: c.mod, container: c.container, name: t.text(n.f("name"))})
		}
		return false
	}
	return t.rustPub(n) || c.iface || c.traitImpl
}

// hiddenItem is an item that would be exported but for the private module it is in.
type hiddenItem struct {
	start     int32
	mod       string // the inline module path it is in
	container string // the type it is a member of, else empty
	name      string
}

// rustReexport marks the items of a private inline module that a plain pub use of the same
// file re-exports: pub use imp::Foo, pub use imp::{A, B} and pub use imp::* name the module
// by its whole path in the file (self:: and crate:: lead nothing) and the item. A use of
// other::imp::Foo does not name this imp. A member (a method or field) follows its type.
// pub(crate) use does not count. A pub use in another file, of a module in another file,
// is read when the tables are joined (rustHiddenSQL in src/query/rustmod.go).
func (t *tsx) rustReexport() {
	if len(t.hiddenPub) == 0 || len(t.pubUse) == 0 {
		return
	}
	type key struct{ mod, name string }
	names, globs := map[key]bool{}, map[string]bool{}
	for _, u := range t.pubUse {
		if u.Name == "*" {
			globs[rustLocalMod(u.Path)] = true
			continue
		}
		i := strings.LastIndex(u.Path, "::")
		if i < 0 {
			continue
		}
		names[key{rustLocalMod(u.Path[:i]), u.Path[i+2:]}] = true
	}
	types := map[key]bool{}
	mark := func(h hiddenItem) {
		for i := range t.res.Symbols {
			if s := &t.res.Symbols[i]; s.StartByte == h.start && s.Name == h.name {
				s.Exported = true
			}
		}
	}
	for _, h := range t.hiddenPub {
		if h.container == "" && (names[key{h.mod, h.name}] || globs[h.mod]) {
			types[key{h.mod, h.name}] = true
			mark(h)
		}
	}
	for _, h := range t.hiddenPub {
		if h.container != "" && types[key{h.mod, h.container}] {
			mark(h)
		}
	}
}

// rustLocalMod is a module path of a use as the path of an inline module of its own file:
// a leading self:: or crate:: is dropped.
func rustLocalMod(p string) string {
	for {
		switch {
		case strings.HasPrefix(p, "self::"):
			p = p[len("self::"):]
		case strings.HasPrefix(p, "crate::"):
			p = p[len("crate::"):]
		case p == "self" || p == "crate":
			return ""
		default:
			return p
		}
	}
}

// rustModDecl records an out-of-line module, mod x;, as an import row of kind mod (private)
// or pub_mod, so the joined tables can follow it to its file and learn whether a private
// module hides that file. The path is self::x at the top of a file and self::a::x inside
// the inline module a (its file is under a's directory); a module in a module that is not
// plain pub counts as private. #[path = "f.rs"] puts the attribute's value in the path
// instead, which the join reads from the declaring file's directory.
func (t *tsx) rustModDecl(n *tsn, c tctx) {
	if n.f("body") != nil || c.fn >= 0 {
		return
	}
	name := t.text(n.f("name"))
	if name == "" {
		return
	}
	kind := "mod"
	if t.rustPub(n) && !c.hidden {
		kind = "pub_mod"
	}
	path := "self::" + name
	if c.mod != "" {
		path = "self::" + c.mod + "::" + name
	}
	if p := t.rustPathAttr(n); p != "" {
		path = p
	}
	a := n.start
	t.res.Imports = append(t.res.Imports, lake.ImportRow{Idx: i32(len(t.res.Imports)), Path: path, Name: name,
		StartByte: a, EndByte: n.end, StartLine: t.x.line(a), Kind: t.x.strp(kind)})
}

var rustTestAttrRe = regexp.MustCompile(`^#\[\s*(?:[A-Za-z_][A-Za-z0-9_]*::)*(?:test|rstest|test_case)\b`)

// rustTestAttr is whether the function n has a #[test] attribute (also #[tokio::test],
// #[rstest]), written just before it: an import row of kind test_fn then marks its file as
// one that holds tests, so relevant_tests finds a test in a src file (mod tests).
func (t *tsx) rustTestAttr(n *tsn) bool {
	if n.parent == nil {
		return false
	}
	k := n.parent.kids
	i := 0
	for i < len(k) && k[i] != n {
		i++
	}
	for i--; i >= 0 && (k[i].kind == "attribute_item" || strings.HasSuffix(k[i].kind, "comment")); i-- {
		if rustTestAttrRe.MatchString(strings.TrimSpace(t.text(k[i]))) {
			return true
		}
	}
	return false
}

// rustMacroTests reads the macro_rules definition n for tests it writes: a rule whose body
// has #[test] (or #[tokio::test], #[rstest], #[test_case]) before a fn is a test macro (byteorder
// writes its quickcheck tests so). Each such fn gets an import row of kind test_macro, named as
// written ($name for a metavariable), and the body is read like any macro's tokens so its
// calls are call rows. A macro with no test attribute is left alone, as before. relevant_tests
// then counts every call in that file as a test call (issue 919).
func (t *tsx) rustMacroTests(n *tsn, c tctx) {
	for _, r := range n.kids {
		if r.kind != "macro_rule" {
			continue
		}
		before := len(t.res.Imports)
		var tts []*tsn
		for _, tt := range r.kids {
			if tt.kind == "token_tree" {
				tts = append(tts, tt)
			}
		}
		found := false
		for _, tt := range tts {
			if t.macroTestFns(tt) {
				t.rustTokens(tt, c)
				found = true
			}
		}
		if found {
			// The matcher is the rule's left side (a token_tree_pattern), not a token_tree.
			t.rustTestMacroDef(n, r.f("left"), before)
		}
	}
}

// testMacro is a macro_rules macro that writes tests (issue 924): the names of its test
// functions as the macro invocation says them, one per fn. A fixed name is written in the macro
// (fn adds_up), a metavariable ($name) is the invocation's argument at the same place in the
// matcher (arg, from 0, counting the top-level comma-separated fragments), and "" is a name
// that is not known (a repetition, a name pasted from parts, or an arm with another shape).
type testMacro struct {
	fixed []string // the fixed names
	arg   []int    // the argument index of each metavariable name, -1 when unknown
	nargs int      // the fragments of the matcher
}

// rustTestMacroDef records the macro definition n (matcher tt) that writes tests: a
// test_macro_def row (name the macro, the bytes of the whole definition, so a call row inside
// it is told from its start_byte) and the testMacro that invocations of it are read by. The
// test_macro rows added since from are its test functions.
func (t *tsx) rustTestMacroDef(n, matcher *tsn, from int) {
	name := t.text(n.f("name"))
	if name == "" {
		return
	}
	t.res.Imports = append(t.res.Imports, lake.ImportRow{Idx: i32(len(t.res.Imports)), Name: name,
		StartByte: n.start, EndByte: n.end, StartLine: t.x.line(n.start), Kind: t.x.strp("test_macro_def")})
	frags := t.fragments(matcher)
	m := &testMacro{nargs: len(frags)}
	for _, i := range t.res.Imports[from:] {
		if i.Kind == nil || *i.Kind != "test_macro" {
			continue
		}
		if !strings.HasPrefix(i.Name, "$") {
			m.fixed = append(m.fixed, i.Name)
			continue
		}
		at := -1
		re := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(i.Name) + `\s*:`)
		for j, f := range frags {
			if re.MatchString(f) {
				at = j
				break
			}
		}
		m.arg = append(m.arg, at)
	}
	if t.testMacros == nil {
		t.testMacros = map[string]*testMacro{}
	}
	t.testMacros[name] = m
}

// fragments is the source text of the top-level comma-separated parts of the token tree tt,
// without its brackets; an empty tree has none.
func (t *tsx) fragments(tt *tsn) []string {
	var out []string
	if tt == nil {
		return nil
	}
	var first, last *tsn
	flush := func() {
		if first != nil {
			out = append(out, t.str[first.start:last.end])
		}
		first, last = nil, nil
	}
	for i, k := range tt.kids {
		if i == 0 || i == len(tt.kids)-1 { // the brackets
			continue
		}
		if k.kind == "," {
			flush()
			continue
		}
		if first == nil {
			first = k
		}
		last = k
	}
	flush()
	return out
}

// rustTestMacroCall adds the test_macro_call rows of the invocation n of a macro that writes
// tests, if it is one defined above in this file: one per test function, named by the
// argument (the macro's name in path, the invocation's bytes and line), so relevant_tests
// links a call inside the invocation or the macro's body to the test it generates.
func (t *tsx) rustTestMacroCall(n *tsn, name string) {
	m := t.testMacros[name]
	if m == nil {
		return
	}
	var args []string
	if tt := n.kid("token_tree"); tt != nil {
		args = t.fragments(tt)
	}
	add := func(test string) {
		t.res.Imports = append(t.res.Imports, lake.ImportRow{Idx: i32(len(t.res.Imports)), Path: name, Name: test,
			StartByte: n.start, EndByte: n.end, StartLine: t.x.line(n.start), Kind: t.x.strp("test_macro_call")})
	}
	for _, f := range m.fixed {
		add(f)
	}
	for _, a := range m.arg {
		test := ""
		// An arm of another shape has another number of fragments: the name is not known.
		if a >= 0 && len(args) == m.nargs && a < len(args) && rustIdentRe.MatchString(args[a]) {
			test = args[a]
		}
		add(test)
	}
}

var rustIdentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// macroTestFns adds a test_macro row for each fn after a test attribute in the token tree tt
// (and the token trees inside it), and says whether it found one.
func (t *tsx) macroTestFns(tt *tsn) bool {
	found := false
	ks := tt.kids
	for i, k := range ks {
		switch {
		case k.kind == "token_tree":
			if t.macroTestFns(k) {
				found = true
			}
		case k.kind == "#" && i+1 < len(ks) && ks[i+1].kind == "token_tree" && rustTestAttrRe.MatchString("#"+t.text(ks[i+1])):
			j := i + 2
			for j < len(ks) && ks[j].kind == "#" && j+1 < len(ks) && ks[j+1].kind == "token_tree" { // more attributes
				j += 2
			}
			if j >= len(ks) || ks[j].kind != "fn" {
				continue
			}
			name := ""
			for e := j + 1; e < len(ks) && e <= j+2 && ks[e].kind != "token_tree"; e++ {
				name += t.text(ks[e])
				if rustWord(ks[e]) {
					break
				}
			}
			t.res.Imports = append(t.res.Imports, lake.ImportRow{Idx: i32(len(t.res.Imports)), Name: name,
				StartByte: k.start, EndByte: ks[j].end, StartLine: t.x.line(k.start), Kind: t.x.strp("test_macro")})
			found = true
		}
	}
	return found
}

var rustPathAttrRe = regexp.MustCompile(`^#\[\s*path\s*=\s*"([^"]*)"\s*\]$`)

// rustPathAttr is the value of a #[path = "..."] attribute written just before the item n,
// else empty.
func (t *tsx) rustPathAttr(n *tsn) string {
	if n.parent == nil {
		return ""
	}
	k := n.parent.kids
	i := 0
	for i < len(k) && k[i] != n {
		i++
	}
	for i--; i >= 0 && (k[i].kind == "attribute_item" || strings.HasSuffix(k[i].kind, "comment")); i-- {
		if m := rustPathAttrRe.FindStringSubmatch(strings.TrimSpace(t.text(k[i]))); m != nil {
			return m[1]
		}
	}
	return ""
}

// rustModItem records that the item n, which is or would be exported, is in the inline
// module c.mod: an import row of kind mod_item (path the module, name the item or the type
// it is a member of), so a pub use in another file that names the module can export it.
func (t *tsx) rustModItem(n *tsn, c tctx) {
	name := c.container
	if name == "" {
		name = t.text(n.f("name"))
	}
	t.res.Imports = append(t.res.Imports, lake.ImportRow{Idx: i32(len(t.res.Imports)), Path: c.mod, Name: strings.TrimPrefix(name, "*"),
		StartByte: n.start, EndByte: n.end, StartLine: t.x.line(n.start), Kind: t.x.strp("mod_item")})
}

// rustImplPath records the module path of an impl written with a path (impl Tr for
// crate::a::S): an import row of kind impl_path (path the module, name the type), so the
// type is found in that module and not by its name alone.
func (t *tsx) rustImplPath(n *tsn) {
	p, name := n.f("path"), n.f("name")
	if p == nil || name == nil {
		return
	}
	t.res.Imports = append(t.res.Imports, lake.ImportRow{Idx: i32(len(t.res.Imports)), Path: t.text(p), Name: t.text(name),
		StartByte: n.start, EndByte: n.end, StartLine: t.x.line(n.start), Kind: t.x.strp("impl_path")})
}

// rustMod is the context inside the module n, which is also a symbol when asSym (Cairo
// lists modules, Rust does not). A module that is not plain pub, or sits in one, hides
// everything in it.
func (t *tsx) rustMod(n *tsn, c tctx, asSym bool) tctx {
	if c.fn >= 0 {
		return c
	}
	if asSym {
		idx := t.sym("type", n.f("name"), n, "", t.rustExported(n, c), nil, nil, n.f("body"))
		c = enter(c, idx, false)
	}
	c.hidden = c.hidden || !t.rustPub(n)
	if c.mod != "" {
		c.mod += "::"
	}
	c.mod += t.text(n.f("name"))
	return c
}

func (t *tsx) phpPrivate(n *tsn) bool {
	for _, k := range n.kids {
		if k.kind == "visibility_modifier" {
			v := strings.ToLower(t.text(k))
			if v == "private" || v == "protected" {
				return true
			}
		}
	}
	return false
}

// phpName splits a name or a qualified name into its last segment and the namespace
// before it.
func (t *tsx) phpName(n *tsn) (name, ns string) {
	s := strings.TrimPrefix(t.text(n), "\\")
	if i := strings.LastIndex(s, "\\"); i >= 0 {
		return s[i+1:], s[:i]
	}
	return s, ""
}

func phpVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "function_definition":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("function", n.f("name"), n, "", true, n.f("parameters"), n.f("return_type"), n.f("body"))
		return inFn(c, idx), true
	case "class_declaration", "trait_declaration", "enum_declaration", "interface_declaration":
		if c.fn >= 0 {
			return c, true
		}
		kind := "type"
		if n.kind == "interface_declaration" {
			kind = "interface"
		}
		name := n.f("name")
		idx := t.sym(kind, name, n, "", true, nil, nil, n.f("body"))
		return member(c, idx, t.text(name), n.kind == "interface_declaration"), true
	case "method_declaration":
		if !c.class {
			return c, true
		}
		kind := "method"
		if c.iface && n.f("body") == nil {
			kind = "interface_method"
		}
		idx := t.sym(kind, n.f("name"), n, c.container, !t.phpPrivate(n), n.f("parameters"), n.f("return_type"), n.f("body"))
		c2 := inFn(c, idx)
		c2.container = c.container
		return c2, true
	case "property_declaration":
		if !c.class {
			return c, true
		}
		for _, el := range n.kids {
			if el.kind != "property_element" {
				continue
			}
			v := el.f("name")
			if v == nil {
				v = el.kid("variable_name")
			}
			t.sym("field", v.kid("name"), n, c.container, !t.phpPrivate(n), nil, nil, el.f("default_value"))
		}
		return c, true
	case "const_declaration":
		if c.fn >= 0 {
			return c, true
		}
		for _, el := range n.kids {
			if el.kind == "const_element" {
				t.sym("constant", el.kid("name"), n, memberContainer(c), !t.phpPrivate(n), nil, nil, el)
			}
		}
		return c, true
	case "namespace_use_declaration":
		prefix := ""
		if g := n.kid("namespace_use_group"); g != nil {
			if ns := n.kid("namespace_name"); ns != nil {
				prefix = strings.TrimPrefix(t.text(ns), "\\") + "\\"
			}
		}
		var each func(k *tsn)
		each = func(k *tsn) {
			switch k.kind {
			case "namespace_use_clause":
				target := k.kid("qualified_name", "name")
				if target == nil {
					return
				}
				p := prefix + strings.TrimPrefix(t.text(target), "\\")
				alias := t.text(k.f("alias"))
				bind := alias
				if bind == "" {
					bind = lastSegment(p, "\\")
				}
				t.imp(k, p, alias, bind)
			case "namespace_use_group":
				for _, g := range k.kids {
					each(g)
				}
			}
		}
		for _, k := range n.kids {
			each(k)
		}
		return c, false
	case "include_expression", "include_once_expression", "require_expression", "require_once_expression":
		if s := n.kid("string", "encapsed_string"); s != nil {
			p := unquote(t.text(s))
			t.imp(n, p, "", baseName(p))
			return c, false
		}
		return c, true
	case "function_call_expression":
		fn := n.f("function")
		callee, qual := "", ""
		if fn != nil && (fn.kind == "name" || fn.kind == "qualified_name") {
			callee, qual = t.phpName(fn)
		}
		t.call(n, callee, qual, argCount(n.f("arguments")), c)
		return c, true
	case "member_call_expression", "nullsafe_member_call_expression":
		t.call(n, t.text(n.f("name")), t.text(n.f("object")), argCount(n.f("arguments")), c)
		return c, true
	case "scoped_call_expression":
		t.call(n, t.text(n.f("name")), t.text(n.f("scope")), argCount(n.f("arguments")), c)
		return c, true
	case "object_creation_expression":
		callee := ""
		if k := n.kid("name", "qualified_name"); k != nil {
			callee, _ = t.phpName(k)
		}
		t.call(n, callee, "", argCount(n.kid("arguments")), c)
		return c, true
	case "named_type":
		if k := n.kid("name", "qualified_name"); k != nil {
			name, ns := t.phpName(k)
			t.ref(n, name, ns, c)
		}
		return c, false
	}
	return c, true
}
