//go:build cgo

package parse

import "strings"

// dartVisit holds the rules of Dart, and this file is the only one that knows a node name of
// the grammar (RFC 0070). A call is resolved by name only: ahto has no types, as in the other
// languages. A name that starts with an underscore is private to its library.
func dartVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	if c.scope == nil && dartScopes[n.kind] {
		c.scope = n
	}
	switch n.kind {
	case "class_declaration", "mixin_declaration", "enum_declaration", "extension_type_declaration", "extension_declaration":
		return t.dartType(n, c)
	case "type_alias":
		name := n.kid("type_identifier")
		idx := t.sym("type", name, n, "", t.dartPublic(name, c), nil, nil, nil)
		c = enter(c, idx, false)
		for _, k := range n.kids {
			if k != name {
				t.walk(k, c)
			}
		}
		return c, false
	case "function_declaration", "external_function_declaration", "getter_declaration", "setter_declaration":
		sig := n.f("signature")
		if c.fn >= 0 || sig == nil {
			return c, true
		}
		return t.dartFunc(n, sig, n.f("body"), c), true
	case "member_declaration":
		return t.dartMember(n, c)
	case "enum_entry":
		t.sym("constant", n.f("name"), n, c.container, t.dartPublic(n.f("name"), c), nil, nil, nil)
		return c, true
	case "top_level_variable_declaration":
		return t.dartVars(n, n, c)
	case "import_or_export", "part_directive", "part_of_directive":
		t.dartImport(n)
		return c, false
	case "call_expression":
		return t.dartCall(n, c), true
	case "const_object_expression", "new_expression", "constructor_invocation":
		return c, t.dartConstruct(n, c)
	case "cascade_call_expression":
		if p := n.parent; p != nil && p.parent != nil {
			if to := firstNamed(p.parent); to != nil && to != p {
				prop := n.f("property")
				t.call(n, t.text(prop), dartQual(t.text(to)), dartArgs(n), c)
			}
		}
		return c, true
	case "member_expression", "null_aware_member_expression":
		t.dartReceiver(n, c)
		t.dartValue(n, c)
		return c, true
	case "assignable_expression": // Kind.on = true
		t.dartReceiver(n, c)
		return c, true
	case "identifier":
		t.dartValue(n, c)
		return c, true
	case "constant_pattern": // case Kind.value, and case Kind for the type itself
		if k := firstNamed(n); k != nil && k.kind == "identifier" {
			t.dartName(k, c)
		}
		return c, true
	case "type_identifier":
		t.dartTypeRef(n, c)
		return c, false
	case "type_parameter":
		// The parameter's own name is no use of a type; its bound is.
		for i, k := range n.kids {
			if i > 0 {
				t.walk(k, c)
			}
		}
		return c, false
	}
	return c, true
}

// dartPublic is whether the declaration named name can be used from another library. Its
// own name says so, also in a private class, except in an extension that no other library
// can name (c.hidden).
func (t *tsx) dartPublic(name *tsn, c tctx) bool {
	return !c.hidden && !strings.HasPrefix(t.text(name), "_")
}

// dartType is a class, mixin, enum, extension type or extension. An extension adds members
// to the type it is on, so they belong to that type; a named one is a symbol too.
func (t *tsx) dartType(n *tsn, c tctx) (tctx, bool) {
	name, body := n.f("name"), n.f("body")
	if mix := n.kid("mixin_application_class"); mix != nil {
		name = mix.kid("identifier")
	}
	if name != nil && name.kind == "extension_type_name" {
		name = name.kid("identifier")
	}
	idx := t.sym("type", name, n, "", t.dartPublic(name, c), nil, nil, body)
	if n.kind == "extension_declaration" {
		on := n.f("class")
		var over string
		if on != nil {
			for _, k := range on.kids {
				if k.kind == "type_identifier" {
					over = t.text(k)
				}
			}
		}
		hidden := name == nil || !t.dartPublic(name, c)
		c = enter(c, idx, false)
		c.container, c.class, c.hidden = over, true, hidden
		return c, true
	}
	c = member(c, idx, t.text(name), false)
	if r := n.f("representation"); r != nil {
		f := r.f("name")
		t.sym("field", f, r, c.container, t.dartPublic(f, c), nil, nil, nil)
	}
	return c, true
}

// dartMember is one member of a class body: a method with its body, or a declaration
// without one (fields, constructors, abstract and external members).
func (t *tsx) dartMember(n *tsn, c tctx) (tctx, bool) {
	if m := n.kid("method_declaration"); m != nil {
		sig := m.f("signature")
		if sig != nil && sig.kind == "method_signature" {
			sig = firstNamed(sig)
		}
		if sig == nil {
			return c, true
		}
		return t.dartFunc(n, sig, m.f("body"), c), true
	}
	d := n.kid("declaration")
	if d == nil {
		return c, true
	}
	for _, k := range d.kids {
		if strings.HasSuffix(k.kind, "_signature") {
			return t.dartFunc(n, k, nil, c), true
		}
	}
	return t.dartVars(n, d, c)
}

// dartFunc is a function, or a method, getter, setter, operator or constructor declared by
// decl with the signature sig. It returns the context of the body.
func (t *tsx) dartFunc(decl, sig, body *tsn, c tctx) tctx {
	name := sig.f("name")
	// A constructor has the class name and, when it is a named one, its own.
	if all := sig.fs("name"); len(all) > 0 {
		name = all[len(all)-1]
	}
	params := sig.f("parameters")
	if params == nil {
		params = sig.kid("formal_parameter_list", "formal_parameters")
	}
	if op := sig.tok("operator"); op != nil && sig.kind == "operator_signature" && params != nil {
		name = &tsn{start: op.end, end: params.start}
	}
	kind, container := "function", ""
	if c.class {
		kind, container = "method", c.container
	}
	idx := t.sym(kind, name, decl, container, t.dartPublic(name, c), params, sig, body)
	c2 := inFn(c, idx)
	c2.container = c.container
	return c2
}

// dartVars is the fields of a class or the variables of a file, listed in d and declared by
// decl. Those with a constant value that the type shares are constants.
func (t *tsx) dartVars(decl, d *tsn, c tctx) (tctx, bool) {
	list := d.kid("static_final_declaration_list", "initialized_identifier_list", "identifier_list")
	if list == nil {
		return c, true
	}
	container, kind := "", "variable"
	if c.class {
		container, kind = c.container, "field"
	}
	if list.kind == "static_final_declaration_list" && (!c.class || dartStatic(t.str[d.start:list.start])) {
		kind = "constant"
	}
	at := c
	for _, v := range list.kids {
		name, value := v.f("name"), v.f("value")
		if v.kind == "identifier" {
			name = v
		}
		if name == nil {
			continue
		}
		idx := t.sym(kind, name, decl, container, t.dartPublic(name, c), nil, nil, value)
		at = enter(c, idx, false)
		t.walkKids(v, at)
	}
	for _, k := range decl.kids {
		if k != d && k != list { // list's children are walked, and d can be decl
			t.walk(k, at)
		}
	}
	if d != decl {
		for _, k := range d.kids {
			if k != list {
				t.walk(k, at)
			}
		}
	}
	return c, false
}

func dartStatic(before string) bool {
	for _, w := range strings.Fields(before) {
		if w == "static" {
			return true
		}
	}
	return false
}

// dartImport is an import, export, part or part of. An import with show gives a row for
// each name it shows, any other one row for all names ("*"). Export and part rows have
// their own kind: they bind no name in this file.
func (t *tsx) dartImport(n *tsn) {
	d, kind := n, ""
	switch n.kind {
	case "part_directive":
		kind = "part"
	case "part_of_directive":
		kind = "part_of"
	default:
		if e := n.kid("library_export"); e != nil {
			d, kind = e, "export"
		} else if i := n.kid("library_import"); i != nil {
			if d = i.kid("import_specification"); d == nil {
				return
			}
		}
	}
	var paths []string
	var uris func(k *tsn)
	uris = func(k *tsn) {
		switch k.kind {
		case "uri":
			paths = append(paths, unquote(t.text(k)))
		case "configurable_uri", "configuration_uri":
			for _, s := range k.kids {
				uris(s)
			}
		}
	}
	var shown []string
	for _, k := range d.kids {
		uris(k)
		if k.kind == "combinator" && k.tok("show") != nil {
			for _, id := range k.kids {
				if id.kind == "identifier" {
					shown = append(shown, t.text(id))
				}
			}
		}
	}
	if len(paths) == 0 && kind == "part_of" { // part of my.library;
		if id := n.kid("dotted_identifier_list"); id != nil {
			paths = append(paths, t.text(id))
		}
	}
	alias := t.text(d.f("alias"))
	if len(shown) == 0 || kind != "" {
		shown = []string{"*"}
	}
	for _, p := range paths {
		for _, name := range shown {
			before := len(t.res.Imports)
			t.imp(n, p, alias, "*")
			if len(t.res.Imports) == before {
				continue
			}
			row := &t.res.Imports[before]
			t.x.keep(len(name)) // one text for all the paths, but read for each row
			row.Name = name
			switch {
			case kind != "":
				row.Kind = t.x.strp(kind)
			case alias != "":
				if t.imports[alias] == "" {
					t.imports[alias] = p
				}
			case name != "*":
				if _, ok := t.imports[name]; !ok {
					t.imports[name] = p
				}
			}
		}
	}
}

// dartQual is what stands before a called name, as one plain path: "a?.b!." is a.b.
func dartQual(s string) string {
	s = strings.Join(strings.Fields(receiver(s)), "")
	s = strings.ReplaceAll(strings.ReplaceAll(s, "?.", "."), "!.", ".")
	return strings.TrimRight(s, "?!.")
}

// dartArgs counts the arguments of a call.
func dartArgs(n *tsn) int32 {
	a := n.f("arguments")
	if a == nil {
		a = n.kid("arguments")
	}
	return a.namedKids()
}

// dartCall records a call and, when it declares a test, the test: the context it returns is
// then the test's.
func (t *tsx) dartCall(n *tsn, c tctx) tctx {
	fn := n.f("function")
	if fn != nil && fn.kind == "instantiation_expression" {
		fn = fn.f("function")
	}
	if fn == nil {
		return c
	}
	var callee, qual string
	switch fn.kind {
	case "identifier":
		callee = t.text(fn)
	case "member_expression", "null_aware_member_expression":
		prop := fn.f("property")
		if prop == nil {
			return c
		}
		callee = t.text(prop)
		if qual = dartQual(t.str[fn.start:prop.start]); qual == "" {
			qual = "()."
		}
	case "static_member_shorthand": // .named(1)
		callee, qual = t.text(fn.kid("identifier")), "()."
	default: // f()(), a[0](): nothing is named
		return c
	}
	t.call(n, callee, qual, dartArgs(n), c)
	if (callee == "test" || callee == "testWidgets") && (qual == "" || t.imports[qual] != "") {
		if title := t.dartTitle(n); title != nil {
			return inFn(c, t.sym("test", title, n, "", false, nil, nil, n.f("arguments")))
		}
	}
	return c
}

// dartTitle is the title of the test the call n declares: its first argument, a string of
// one line with nothing put into it, followed by the test itself. Of adjacent strings it is
// the first.
func (t *tsx) dartTitle(n *tsn) *tsn {
	a := n.f("arguments")
	if a == nil || a.namedKids() < 2 {
		return nil
	}
	var s *tsn
	for _, k := range a.kids {
		if k.named && !isComment(k) && k.kind != "named_argument" {
			s = k
			break
		}
	}
	if s == nil || s.kind != "string_literal" {
		return nil
	}
	if s = firstNamed(s); s == nil || s.end-s.start > 202 || s.kid("template_substitution") != nil {
		return nil
	}
	text := t.str[s.start:s.end]
	if strings.ContainsRune(text, '\n') {
		return nil
	}
	if strings.HasPrefix(text, "r") { // a raw string
		return &tsn{start: s.start + 1, end: s.end}
	}
	return s
}

// dartConstruct is a constructor call written with const or new, or with type arguments. It
// reports whether the walk goes into its children; when it does not, it has walked them.
func (t *tsx) dartConstruct(n *tsn, c tctx) bool {
	ty := n.f("type")
	if ty == nil {
		return true
	}
	var ids []*tsn
	if ty.kind == "type_identifier" {
		ids = []*tsn{ty}
	} else {
		for _, k := range ty.kids {
			if k.kind == "type_identifier" {
				ids = append(ids, k)
			}
		}
	}
	if len(ids) == 0 {
		return true
	}
	last := ids[len(ids)-1]
	callee, qual := t.text(last), dartQual(t.str[ty.start:last.start])
	named := n.f("constructor")
	if named != nil {
		callee, qual = t.text(named), t.text(last)
	}
	t.call(n, callee, qual, dartArgs(n), c)
	// The type that is used: in p.Type it is Type, in Type.named it is Type.
	use, prefix := last, ""
	if len(ids) > 1 {
		if first := t.text(ids[0]); t.imports[first] != "" {
			prefix = first
		} else {
			use = ids[0]
		}
	}
	t.ref(use, t.text(use), prefix, c)
	for _, k := range n.kids {
		if k != ty {
			t.walk(k, c)
		} else {
			for _, a := range k.kids {
				if a.kind != "type_identifier" {
					t.walk(a, c)
				}
			}
		}
	}
	return false
}

// dartScopes are the declarations whose locals and parameters a name can be.
var dartScopes = set("function_declaration", "member_declaration", "local_function_declaration")

// dartReceiver records the type that a member is read from: Kind.value, Store.open() and
// Log.instance name it as a plain identifier, so only its capital letter tells. In p.Type.member
// the prefix p is an import's.
func (t *tsx) dartReceiver(n *tsn, c tctx) {
	obj := n.f("object")
	if obj == nil || obj.kind != "identifier" {
		return
	}
	if capitalised(t.text(obj)) {
		t.dartName(obj, c)
		return
	}
	p, prop := n.parent, n.f("property")
	if p != nil && p.f("object") == n && prop != nil && t.imports[t.text(obj)] != "" && capitalised(t.text(prop)) {
		t.ref(prop, t.text(prop), t.text(obj), c)
	}
}

// dartName records the plain name n as a use of a type: its capital letter tells, unless the
// function has a parameter or a local of the name.
func (t *tsx) dartName(n *tsn, c tctx) {
	if name := t.text(n); capitalised(name) && !t.declared(c.scope, name) {
		t.ref(n, name, "", c)
	}
}

// dartValues are the nodes whose plain children are values; elsewhere a value has a field.
var dartValues = set("arguments", "named_argument", "list_literal", "set_or_map_literal", "equality_expression", "return_statement", "function_body", "parenthesized_expression")

// dartValue records a type that is a value itself: MyScreen of find.byType(MyScreen), and of
// p.MyScreen behind an import's prefix.
func (t *tsx) dartValue(n *tsn, c tctx) {
	p := n.parent
	if p == nil {
		return
	}
	switch n.field {
	case "value", "key", "right", "consequence", "alternative":
	case "":
		if !dartValues[p.kind] {
			return
		}
	default:
		return
	}
	if n.kind == "identifier" {
		t.dartName(n, c)
		return
	}
	obj, prop := n.f("object"), n.f("property")
	if obj != nil && prop != nil && obj.kind == "identifier" && t.imports[t.text(obj)] != "" && capitalised(t.text(prop)) {
		t.ref(prop, t.text(prop), t.text(obj), c)
	}
}

// dartTypeRef records a use of a type. In p.Type the prefix p is not one.
func (t *tsx) dartTypeRef(n *tsn, c tctx) {
	var qual string
	if p := n.parent; p != nil {
		var first *tsn
		after := false
		for _, k := range p.kids {
			t.x.tick()
			switch {
			case k == n:
				after = true
			case k.kind != "type_identifier":
			case after:
				return
			case first == nil:
				first = k
			}
		}
		if first != nil {
			qual = dartQual(t.str[first.start:n.start])
		}
	}
	t.ref(n, t.text(n), qual, c)
}
