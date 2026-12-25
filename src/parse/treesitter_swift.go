//go:build cgo

package parse

import (
	"bytes"
	"cmp"
	"slices"
	"sort"
	"strings"

	"github.com/inorbithr/ahto/src/lake"
)

// swiftInput is src as the Swift grammar takes it: ending in a newline, and with no zero
// byte (ok is false then, and the file is not parsed; RFC 0069). Every Swift parse goes
// through treeSitter, which asks this first. A source that already ends in a newline and calls
// none of swiftWords is not copied, and every byte and line position of src stays what it was.
func swiftInput(src []byte) (in []byte, ok bool) {
	if bytes.IndexByte(src, 0) >= 0 {
		return nil, false
	}
	in = src
	if len(src) == 0 || src[len(src)-1] != '\n' {
		in = append(src[:len(src):len(src)], '\n')
	}
	for _, word := range swiftWords {
		for i := 0; ; i++ {
			n := bytes.Index(in[i:], word)
			if n < 0 {
				break
			}
			i += n
			if bytes.HasPrefix(in[i:], swiftOpenSet) || i > 0 && swiftNameByte(in[i-1]) {
				continue
			}
			if len(src) > 0 && &in[0] == &src[0] {
				in = bytes.Clone(src)
			}
			in[i] = '_'
		}
	}
	return in, true
}

// swiftWords are the names of functions that are also a keyword elsewhere. The grammar reads
// a call such as open(url) at the start of a statement as the modifier, and can lose the class
// around it (2026-12-24), so it gets another name there. The names ahto keeps are cut from src.
var swiftWords = [][]byte{[]byte("open("), []byte("async(")}

// swiftOpenSet is the one place where open before a parenthesis is the modifier.
var swiftOpenSet = []byte("open(set)")

// swiftNameByte is whether b can be part of a name.
func swiftNameByte(b byte) bool {
	return b == '_' || b >= 0x80 || '0' <= b && b <= '9' || 'a' <= b|0x20 && b|0x20 <= 'z'
}

// swiftVisit holds the rules of Swift. A call is resolved by name only: ahto has no types,
// so overloads and protocol dispatch resolve to the first declaration of the name, as in
// the other languages. tctx.traitImpl says here that a member with no visibility modifier
// is public: in a public protocol or a public extension. Of a public enum only the cases are.
func swiftVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	if c.scope == nil && swiftScopes[n.kind] {
		c.scope = n
	}
	switch n.kind {
	case "class_declaration":
		return t.swiftType(n, c)
	case "protocol_declaration":
		if c.fn >= 0 {
			return c, true
		}
		name := n.f("name")
		exported := t.swiftPublic(n, false)
		idx := t.sym("interface", name, n, memberContainer(c), exported, nil, nil, n.f("body"))
		c = member(c, idx, t.text(name), true)
		c.traitImpl = exported
		return c, true
	case "function_declaration", "protocol_function_declaration", "init_declaration", "deinit_declaration", "subscript_declaration":
		return t.swiftFunc(n, c), true
	case "property_declaration", "protocol_property_declaration":
		return t.swiftProperty(n, c)
	case "enum_entry":
		if c.fn < 0 {
			for _, name := range n.fs("name") {
				t.sym("constant", name, n, memberContainer(c), c.pubCases, nil, nil, nil)
			}
		}
		return c, true
	case "typealias_declaration", "associatedtype_declaration":
		if swiftLocal(n, c) {
			return c, true
		}
		name := n.f("name")
		idx := t.sym("type", name, n, memberContainer(c), t.swiftPublic(n, c.traitImpl), nil, nil, nil)
		return enter(c, idx, false), true
	case "import_declaration":
		if id := n.kid("identifier"); id != nil {
			p := t.text(id)
			t.imp(n, p, "", lastSegment(p, "."))
		}
		return c, false
	case "call_expression":
		t.swiftCall(n, c)
		return c, true
	case "navigation_expression":
		// Kind.value, Store.shared.x() and Store.open() use the type they start with.
		if to := n.f("target"); to != nil && to.kind == "simple_identifier" {
			if name := t.text(to); capitalised(name) && name != "Self" && !t.declared(c.scope, name) {
				t.ref(to, name, "", c)
			}
		}
		return c, true
	case "constructor_expression":
		ty := n.f("constructed_type")
		if ty != nil && ty.kind == "user_type" {
			name, qual := t.swiftTypeName(ty)
			var args int32
			if s := n.kid("constructor_suffix"); s != nil {
				args = swiftArgs(s)
			}
			t.call(n, name, qual, args, c)
		}
		return c, true
	case "macro_invocation":
		if id := n.kid("simple_identifier"); id != nil {
			var args int32
			if s := n.kid("call_suffix"); s != nil {
				args = swiftArgs(s)
			}
			t.call(n, t.text(id), "", args, c)
		}
		return c, true
	case "type_identifier":
		// The name a declaration gives is not a use of it.
		if n.field != "name" {
			var qual string
			if p := n.parent; p != nil && p.kind == "user_type" {
				if a := int(p.start); a < int(n.start) {
					qual = strings.TrimSuffix(strings.TrimSpace(t.str[a:n.start]), ".")
				}
			}
			t.ref(n, t.text(n), qual, c)
		}
		return c, false
	case "type_parameter":
		// The parameter's own name is no use of a type; its constraints are.
		for i, k := range n.kids {
			if i > 0 {
				t.walk(k, c)
			}
		}
		return c, false
	}
	return c, true
}

// swiftLocal is whether the declaration n is inside a function or a closure, such as the one
// that makes a property's value: a local, which is no symbol.
func swiftLocal(n *tsn, c tctx) bool {
	return c.fn >= 0 || n.parent != nil && n.parent.kind == "statements"
}

// swiftType is a class, struct, enum, actor or extension. An extension declares no symbol:
// its members belong to the extended type.
func (t *tsx) swiftType(n *tsn, c tctx) (tctx, bool) {
	if swiftLocal(n, c) {
		return c, true
	}
	name := n.f("name")
	if name == nil {
		return c, true
	}
	what := ""
	if k := n.f("declaration_kind"); k != nil {
		what = t.text(k)
	}
	if what == "extension" {
		var over string
		if name.kind == "user_type" {
			t.walk(name, c)
			over, _ = t.swiftTypeName(name)
		} else {
			over = t.text(name)
		}
		c.container, c.class, c.iface, c.traitImpl = over, true, false, t.swiftPublic(n, false)
		for _, k := range n.kids {
			if k != name {
				t.walk(k, c)
			}
		}
		return c, false
	}
	kind := "type"
	if what == "struct" {
		kind = "struct"
	}
	exported := t.swiftPublic(n, c.traitImpl && c.container != "")
	idx := t.sym(kind, name, n, memberContainer(c), exported, nil, nil, n.f("body"))
	c = member(c, idx, t.text(name), false)
	c.traitImpl, c.pubCases = false, what == "enum" && exported
	return c, true
}

// swiftFunc is a function, method, initialiser, deinitialiser or subscript. A nested one is
// no symbol, and its calls are the outer function's.
func (t *tsx) swiftFunc(n *tsn, c tctx) tctx {
	if swiftLocal(n, c) {
		return c
	}
	var name *tsn
	switch n.kind {
	case "deinit_declaration":
		name = n.tok("deinit")
	case "subscript_declaration":
		name = n.tok("subscript")
	case "init_declaration":
		name = n.tok("init")
	default:
		name = n.f("name")
	}
	kind, container := "function", ""
	switch {
	case c.iface:
		kind, container = "interface_method", c.container
	case c.class:
		kind, container = "method", c.container
	}
	body := n.f("body")
	if n.kind == "subscript_declaration" {
		body = n.kid("computed_property")
	}
	// The signature runs from the parameter list to what comes before the body.
	sig := n.tok("(")
	var sigEnd *tsn
	if sig != nil {
		for _, k := range n.kids {
			if k != body && !isComment(k) {
				sigEnd = k
			}
		}
	}
	idx := t.sym(kind, name, n, container, t.swiftPublic(n, c.traitImpl), sig, sigEnd, body)
	if idx >= 0 && name != nil && !c.iface && t.swiftTest(n, t.text(name), c) {
		a := n.start
		t.res.Imports = append(t.res.Imports, lake.ImportRow{Idx: i32(len(t.res.Imports)), Name: t.text(name),
			StartByte: a, EndByte: n.end, StartLine: t.x.line(a), Kind: t.x.strp("test_fn")})
	}
	c2 := inFn(c, idx)
	c2.container = c.container
	return c2
}

// swiftTest is whether the function n is a test: it has the @Test attribute of Swift
// Testing, or it is an XCTest method (a method named test..., with no parameter, in a file
// that imports XCTest).
func (t *tsx) swiftTest(n *tsn, name string, c tctx) bool {
	if m := n.kid("modifiers"); m != nil {
		for _, k := range m.kids {
			if k.kind != "attribute" {
				continue
			}
			if ty := k.kid("user_type"); ty != nil && t.text(ty) == "Test" {
				return true
			}
		}
	}
	return c.class && strings.HasPrefix(name, "test") && n.kid("parameter") == nil && t.imports["XCTest"] != ""
}

// swiftProperty is a stored or computed property, or a variable or constant of the file. The
// ones inside a function are no symbols. The calls of a computed property are its own.
func (t *tsx) swiftProperty(n *tsn, c tctx) (tctx, bool) {
	if swiftLocal(n, c) {
		return c, true
	}
	let := false
	if b := n.kid("value_binding_pattern"); b != nil {
		let = strings.HasPrefix(t.text(b), "let")
	}
	static := false
	if m := n.kid("modifiers"); m != nil {
		for _, k := range m.kids {
			if k.kind == "property_modifier" {
				static = true
			}
		}
	}
	kind := "variable"
	switch {
	case c.class || c.iface:
		kind = "field"
		if static && let {
			kind = "constant"
		}
	case let:
		kind = "constant"
	}
	computed := n.f("computed_value")
	exported := t.swiftPublic(n, c.traitImpl)
	first := int32(-1)
	var names func(p *tsn)
	names = func(p *tsn) {
		if p.kind == "simple_identifier" {
			body := computed
			if body == nil {
				body = n.f("value")
			}
			idx := t.sym(kind, p, n, memberContainer(c), exported, nil, nil, body)
			if first < 0 {
				first = idx
			}
			return
		}
		for _, k := range p.kids {
			if k.kind != "user_type" && k.kind != "type_annotation" {
				names(k)
			}
		}
	}
	for _, p := range n.fs("name") {
		names(p)
	}
	if first < 0 {
		return c, true
	}
	if computed != nil {
		c2 := inFn(c, first)
		c2.container = c.container
		return c2, true
	}
	c2 := enter(c, first, false)
	return c2, true
}

// swiftPublic is whether the declaration n is visible outside its module: its modifier is
// public or open. With no modifier it is def. package, internal (the default), fileprivate
// and private are not; a modifier of the setter alone, such as private(set), says nothing.
func (t *tsx) swiftPublic(n *tsn, def bool) bool {
	m := n.kid("modifiers")
	if m == nil {
		return def
	}
	for _, k := range m.kids {
		if k.kind != "visibility_modifier" {
			continue
		}
		switch v := t.text(k); {
		case strings.HasSuffix(v, ")"):
		case v == "public" || v == "open":
			return true
		default:
			return false
		}
	}
	return def
}

// swiftTypeName is the last name of the user_type n, and the path written before it.
func (t *tsx) swiftTypeName(n *tsn) (name, qual string) {
	var last *tsn
	for _, k := range n.kids {
		if k.kind == "type_identifier" {
			last = k
		}
	}
	if last == nil {
		return "", ""
	}
	return t.text(last), strings.TrimSuffix(strings.TrimSpace(t.str[n.start:last.start]), ".")
}

// swiftCallee is what a call really calls. The pinned grammar reads a + T.f() as a call of
// a + T.f and !T.f() as a call of !T.f, so the last operand is the callee. A leading dot is an
// implicit member, .leaf(), and stays.
func swiftCallee(t *tsx, f *tsn) *tsn {
	for f != nil {
		var next *tsn
		switch f.kind {
		case "additive_expression", "multiplicative_expression", "comparison_expression",
			"equality_expression", "conjunction_expression", "disjunction_expression",
			"infix_expression", "bitwise_operation":
			next = f.f("rhs")
		case "nil_coalescing_expression":
			next = f.f("if_nil")
		case "range_expression":
			next = f.f("end")
		case "prefix_expression":
			if t.src[f.start] != '.' {
				next = f.f("target")
			}
		}
		if next == nil {
			break
		}
		f = next
	}
	return f
}

// swiftCall records f(x), a.b(x), A.B(x) and a trailing closure call. The grammar reads a
// subscript, a[i], as a call with its arguments in brackets: that is none.
func (t *tsx) swiftCall(n *tsn, c tctx) {
	s := n.kid("call_suffix")
	if s == nil {
		return
	}
	if a := s.kid("value_arguments"); a != nil && int(a.start) < len(t.src) && t.src[a.start] == '[' {
		return
	}
	f := swiftCallee(t, firstNamed(n))
	if f == nil || f == s {
		return
	}
	switch f.kind {
	case "simple_identifier":
		t.call(n, t.text(f), "", swiftArgs(s), c)
	case "navigation_expression":
		suf := f.f("suffix")
		if suf == nil {
			return
		}
		id := suf.kid("simple_identifier")
		if id == nil {
			return
		}
		qual := t.swiftReceiver(f.f("target"))
		t.call(n, t.text(id), qual, swiftArgs(s), c)
		if simpleName(qual) {
			ty, local := t.swiftLocal(c.scope, firstSegment(qual), n.start)
			t.calls[len(t.calls)-1].local = local
			if ty != "" && firstSegment(qual) == qual {
				t.res.Calls[len(t.res.Calls)-1].ReceiverType = t.x.strp(ty)
			}
		}
	case "prefix_expression":
		// An implicit member, .leaf(value: 1): the type is not written.
		if id := f.kid("simple_identifier"); id != nil && t.src[f.start] == '.' {
			t.call(n, t.text(id), "().", swiftArgs(s), c) // a member of a type that is not written
		}
	}
}

// swiftScopes are the declarations whose locals and parameters a name can be.
var swiftScopes = set("function_declaration", "init_declaration", "subscript_declaration", "property_declaration")

// span is a range of bytes, its end not in it, where a local value of type ty is seen.
type span struct {
	from, to int32
	ty       string
}

// swiftLocal is whether at the byte at a local value of the declaration top has the name, so
// that it is no property and no parameter of top, and the value's type as swiftValue has it.
// top's locals are read once.
func (t *tsx) swiftLocal(top *tsn, name string, at int32) (string, bool) {
	if top == nil {
		return "", false
	}
	locals, ok := t.swiftLocals[top]
	if !ok {
		locals = map[string][]span{}
		t.swiftBinds(top, top, 0, locals)
		for name, s := range locals {
			locals[name] = innermost(s)
		}
		if t.swiftLocals == nil {
			t.swiftLocals = map[*tsn]map[string][]span{}
		}
		t.swiftLocals[top] = locals
	}
	s := locals[name]
	i := sort.Search(len(s), func(i int) bool { return s[i].to > at })
	if i == len(s) || s[i].from > at {
		return "", false
	}
	if s[i].ty == swiftProp {
		// The property again, unless a parameter of top hides it: callers read that one's type.
		return "", slices.ContainsFunc(top.kids, func(k *tsn) bool { return k.kind == "parameter" && t.swiftParamName(k) == name })
	}
	// make() of a local closure or function is not the make that others declare.
	if f, call := strings.CutSuffix(s[i].ty, "()"); call && locals[f] != nil {
		return "", true
	}
	return s[i].ty, true
}

// innermost is s as spans that do not overlap, in order: where blocks of s lie in each other,
// the value of the inner one. So a name declared often is found as fast as one declared once.
func innermost(s []span) []span {
	slices.SortStableFunc(s, func(a, b span) int { return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(b.to, a.to)) })
	var out, open []span
	var at int32
	// upTo closes what the innermost open span shows from at to end.
	upTo := func(end int32) {
		if x := open[len(open)-1]; at < end {
			if n := len(out) - 1; n >= 0 && out[n].to == at && out[n].ty == x.ty {
				out[n].to = end
			} else {
				out = append(out, span{at, end, x.ty})
			}
		}
		at = end
	}
	for _, x := range s {
		for len(open) > 0 && open[len(open)-1].to <= x.from {
			upTo(open[len(open)-1].to)
			open = open[:len(open)-1]
		}
		if len(open) > 0 {
			upTo(x.from)
			x.to = min(x.to, open[len(open)-1].to)
		}
		at = x.from
		open = append(open, x)
	}
	for ; len(open) > 0; open = open[:len(open)-1] {
		upTo(open[len(open)-1].to)
	}
	return out
}

// swiftWritten is the type written as a child of n (an annotation, a parameter, a cast), when it
// is one plain name, optional or not; a list, a tuple, a generic or a nested type gives "".
func (t *tsx) swiftWritten(n *tsn) string {
	for _, k := range n.kids {
		if k.kind == "optional_type" {
			return t.swiftWritten(k)
		}
		if k.kind == "user_type" && len(k.kids) == 1 {
			return t.text(k.kids[0])
		}
	}
	return ""
}

// swiftValue is the type of the value n as far as n itself says it: T for T(...) and x as? T,
// make() for a call of make or self.make, whose type its declaration has, else "".
func (t *tsx) swiftValue(n *tsn) string {
	switch n.kind {
	case "as_expression":
		return t.swiftWritten(n)
	case "try_expression", "await_expression":
		if e := n.f("expr"); e != nil {
			return t.swiftValue(e)
		}
	case "nil_coalescing_expression":
		if v := n.f("value"); v != nil {
			return t.swiftValue(v)
		}
	case "call_expression":
		f := n.kids[0]
		if name, own := strings.CutPrefix(t.text(f), "self."); f.kind == "simple_identifier" || own && simpleName(name) && firstSegment(name) == name {
			if capitalised(name) {
				return name
			}
			return name + "()"
		}
	}
	return ""
}

// swiftProp is the type of a local value that is the property of its own name (own = self.own).
const swiftProp = "self."

// swiftSame is whether the value n is what the name already means where n stands: own, or own
// before ??. For self.own and self?.own it is the property, whatever else has the name there.
func (t *tsx) swiftSame(n *tsn, name string) (same, prop bool) {
	if n.kind == "nil_coalescing_expression" && n.f("value") != nil {
		n = n.f("value")
	}
	s := t.text(n)
	return s == name, s == "self."+name || s == "self?."+name
}

// swiftParamName is the name a parameter has in its function, own of (own: T) and of
// (to own: T): the last one before the type.
func (t *tsx) swiftParamName(p *tsn) string {
	var name string
	for _, k := range p.kids {
		if k.kind == "simple_identifier" {
			name = t.text(k)
		}
	}
	return name
}

// swiftLets is whether a pattern binds a name: one with no let and no var compares.
func swiftLets(pattern string) bool {
	return strings.Contains(pattern, "let ") || strings.Contains(pattern, "var ")
}

// swiftBinds adds to locals the names that n and what it holds declare inside top, each with
// the bytes where it is seen and its type; end is where the block around n ends. A name bound to
// the value of its own name (if let own, guard let own = own) is left out: it is still that value.
func (t *tsx) swiftBinds(top, n *tsn, end int32, locals map[string][]span) {
	put := func(name string, from, to int32, ty string) {
		if name != "" && from < to {
			locals[name] = append(locals[name], span{from, to, ty})
		}
	}
	add := func(name *tsn, from, to int32, ty string) {
		if name != nil {
			put(t.text(name), from, to, ty)
		}
	}
	// names adds every name that the pattern k binds, ty the type of the whole. In a tuple,
	// let (a, b), each name is a pattern of its own and has no type here.
	var names func(k *tsn, from, to int32, ty string)
	names = func(k *tsn, from, to int32, ty string) {
		if k.field == "bound_identifier" {
			add(k, from, to, ty)
			return
		}
		if k.kind == "pattern" && len(k.kids) == 1 && k.kids[0].kind == "simple_identifier" {
			add(k.kids[0], from, to, ty)
			return
		}
		if len(k.kids) > 1 {
			ty = ""
		}
		for _, kid := range k.kids {
			names(kid, from, to, ty)
		}
	}
	// bound adds the names of n's children that stand before "= value", seen from the value's
	// end (after 0) or from after on. Its patterns after a case have no type.
	bound := func(after, to int32) {
		past := 0 // the children a case has read
		for i, k := range n.kids {
			if i < past {
				continue
			}
			if k.kind == "case" {
				eq := slices.IndexFunc(n.kids[i:], func(x *tsn) bool { return x.kind == "=" })
				if eq < 0 || i+eq+1 >= len(n.kids) {
					return
				}
				past = i + eq + 1
				from := max(after, n.kids[past].end)
				all := false // case let .leaf(own): the let is for every name
				for _, x := range n.kids[i:past] {
					all = all || x.kind == "value_binding_pattern"
					if all || swiftLets(t.text(x)) {
						names(x, from, to, "")
					}
				}
				continue
			}
			if k.kind != "pattern" && k.field != "bound_identifier" {
				continue
			}
			var value, written *tsn
			for j := i + 1; j < len(n.kids) && value == nil; j++ {
				if x := n.kids[j]; x.kind == "=" && j+1 < len(n.kids) {
					value = n.kids[j+1]
				} else if x.kind == "type_annotation" {
					written = x
				} else {
					break
				}
			}
			var ty string
			if written != nil {
				ty = t.swiftWritten(written)
			} else if value != nil {
				ty = t.swiftValue(value)
			}
			var same bool
			if value != nil && written == nil {
				var prop bool
				if same, prop = t.swiftSame(value, t.text(k)); prop {
					ty = swiftProp
				}
			}
			switch {
			case same || value == nil && n.kind != "property_declaration":
				// if let own: the same value.
			case value != nil && after == 0:
				names(k, value.end, to, ty)
			default:
				names(k, max(after, k.end), to, ty)
			}
		}
	}
	switch n.kind {
	case "statements":
		end = n.end
	case "property_declaration":
		if n != top && n.parent != nil && n.parent.kind == "statements" {
			bound(n.end, end)
		}
	case "if_statement", "while_statement":
		// The first block's end: an empty one has no statements, and those of the else are next.
		to := n.end
		if k := n.tok("}"); k != nil {
			to = k.start
		}
		bound(0, to)
	case "guard_statement":
		// Seen in the conditions after it and after the guard, not in the guard's else.
		if k := n.tok("else"); k != nil {
			bound(0, k.start)
		}
		bound(n.end, end)
	case "for_statement":
		from := n.start
		if in := n.f("collection"); in != nil {
			from = in.end
		}
		if item := n.f("item"); item != nil {
			names(item, from, n.end, "")
		}
	case "catch_block":
		if k := n.f("error"); k != nil {
			names(k, n.start, n.end, "")
		} else {
			locals["error"] = append(locals["error"], span{n.start, n.end, ""})
		}
	case "switch_entry":
		for _, k := range n.kids {
			// case own: compares with own and binds nothing.
			if k.kind == "switch_pattern" && swiftLets(t.text(k)) {
				names(k, n.start, n.end, "")
			}
		}
	case "lambda_literal":
		if ty := n.f("type"); ty != nil {
			if ps := ty.kid("lambda_function_type_parameters"); ps != nil {
				for _, k := range ps.kids {
					if k.kind == "lambda_parameter" {
						add(k.kid("simple_identifier"), n.start, n.end, t.swiftWritten(k))
					}
				}
			}
		}
		if l := n.f("captures"); l != nil {
			for _, k := range l.kids {
				if name, value := k.f("name"), k.f("value"); value != nil && name != nil {
					if same, prop := t.swiftSame(value, t.text(name)); prop {
						add(name, l.end, n.end, swiftProp)
					} else if !same {
						add(name, l.end, n.end, t.swiftValue(value))
					}
				}
			}
		}
	case "function_declaration", "init_declaration", "subscript_declaration":
		if n == top {
			break
		}
		// A nested function is seen in all of its block, also before it stands there.
		if name := n.f("name"); name != nil && n.parent != nil {
			add(name, n.parent.start, n.parent.end, "")
		}
		for _, k := range n.kids {
			if k.kind != "parameter" {
				continue
			}
			put(t.swiftParamName(k), n.start, n.end, t.swiftWritten(k))
		}
	}
	for _, k := range n.kids {
		t.swiftBinds(top, k, end, locals)
	}
}

// swiftReceiver is the text before the dot of a method call. It is never empty, so that a
// call with a receiver is never taken for a call of a name. a?.b and a!.b read as a.b.
func (t *tsx) swiftReceiver(target *tsn) string {
	if target == nil {
		return "()."
	}
	s := strings.TrimRight(receiver(t.text(target)), "?!")
	return strings.ReplaceAll(strings.ReplaceAll(s, "?.", "."), "!.", ".")
}

// swiftArgs counts the arguments of a call suffix, trailing closures among them.
func swiftArgs(s *tsn) int32 {
	var out int32
	for _, k := range s.kids {
		switch k.kind {
		case "value_arguments":
			for _, a := range k.kids {
				if a.kind == "value_argument" {
					out++
				}
			}
		case "lambda_literal":
			out++
		}
	}
	return out
}
