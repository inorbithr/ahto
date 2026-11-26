//go:build cgo

package parse

import "strings"

// The blockchain languages: Solidity, Cairo, Sway, Noir, Circom, FunC, Tact and Move. Cairo
// and Sway are Rust-shaped and reuse the Rust visitor for everything they share with it.

// unwrap is the expression inside the wrapper nodes some grammars put around every
// expression (Solidity's expression).
func unwrap(n *tsn) *tsn {
	for n != nil && n.kind == "expression" {
		n = firstNamed(n)
	}
	return n
}

// lastBefore is the last child of n before body that is not a comment or a ";", the end of a
// signature that runs through modifiers and return types.
func lastBefore(n, body *tsn) *tsn {
	var last *tsn
	for _, k := range n.kids {
		if k == body {
			break
		}
		if !isComment(k) && k.kind != ";" {
			last = k
		}
	}
	return last
}

// nameOf is the text of the first named child of kind, "" when there is none.
func (t *tsx) nameOf(n *tsn, kinds ...string) string { return t.text(n.kid(kinds...)) }

// ---- Solidity ----

func solidityVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "contract_declaration", "library_declaration", "interface_declaration":
		kind, iface := "type", n.kind == "interface_declaration"
		if iface {
			kind = "interface"
		}
		idx := t.sym(kind, n.f("name"), n, "", true, nil, nil, n.f("body"))
		return member(c, idx, t.text(n.f("name")), iface), true
	case "function_definition", "modifier_definition", "constructor_definition", "fallback_receive_definition":
		if c.fn >= 0 {
			return c, true
		}
		name := n.f("name")
		for _, kw := range []string{"constructor", "fallback", "receive"} {
			if name == nil {
				name = n.tok(kw)
			}
		}
		body := n.f("body")
		kind := "function"
		switch {
		case c.iface && body == nil:
			kind = "interface_method"
		case c.class:
			kind = "method"
		}
		vis := t.text(n.kid("visibility"))
		exported := vis != "private" && vis != "internal"
		idx := t.sym(kind, name, n, memberContainer(c), exported, n.tok("("), lastBefore(n, body), body)
		return inFn(c, idx), true
	case "state_variable_declaration", "constant_variable_declaration":
		if c.fn >= 0 {
			return c, true
		}
		kind := "field"
		if n.has("constant") || n.kind == "constant_variable_declaration" || !c.class {
			kind = "constant"
		}
		exported := t.text(n.kid("visibility")) == "public"
		idx := t.sym(kind, n.f("name"), n, memberContainer(c), exported, nil, nil, n.f("value"))
		return enter(c, idx, false), true
	case "event_definition", "error_declaration", "user_defined_type_definition":
		idx := t.sym("type", n.f("name"), n, memberContainer(c), true, nil, nil, nil)
		return enter(c, idx, false), true
	case "struct_declaration":
		idx := t.sym("struct", n.f("name"), n, memberContainer(c), true, nil, nil, n.f("body"))
		return member(c, idx, t.text(n.f("name")), false), true
	case "struct_member":
		if c.class {
			t.sym("field", n.f("name"), n, c.container, true, nil, nil, n.f("type"))
		}
		return c, true
	case "enum_declaration":
		t.sym("type", n.f("name"), n, memberContainer(c), true, nil, nil, n.f("body"))
		return c, false
	case "user_defined_type":
		var ids []string
		for _, k := range n.kids {
			if k.kind == "identifier" {
				ids = append(ids, t.text(k))
			}
		}
		if len(ids) > 0 {
			t.ref(n, ids[len(ids)-1], strings.Join(ids[:len(ids)-1], "."), c)
		}
		return c, false
	case "import_directive":
		t.solidityImport(n)
		return c, false
	case "pragma_directive":
		return c, false
	case "call_expression":
		callee, qual := t.solidityCallee(n.f("function"))
		if callee != "" {
			t.call(n, callee, qual, n.count("call_argument"), c)
		}
		return c, true
	case "emit_statement":
		callee, qual := t.solidityCallee(n.f("name"))
		t.call(n, callee, qual, n.count("call_argument"), c)
		return c, true
	case "revert_statement":
		callee, qual := t.solidityCallee(n.f("error"))
		if callee == "" {
			callee = "revert"
		}
		t.call(n, callee, qual, n.kid("revert_arguments").count("call_argument"), c)
		return c, true
	case "modifier_invocation":
		t.call(n, t.nameOf(n, "identifier"), "", n.count("call_argument"), c)
		return c, true
	}
	return c, true
}

// solidityCallee is the called name and its qualifier in the function part of a call.
func (t *tsx) solidityCallee(fn *tsn) (callee, qual string) {
	fn = unwrap(fn)
	switch {
	case fn == nil:
	case fn.kind == "identifier":
		return t.text(fn), ""
	case fn.kind == "member_expression":
		return t.text(fn.f("property")), t.text(unwrap(fn.f("object")))
	}
	return "", ""
}

// solidityImport adds the bindings of one import directive: named symbols, a module alias,
// or every global name of the file.
func (t *tsx) solidityImport(n *tsn) {
	src := unquote(t.text(n.f("source")))
	type named struct{ at, name, alias *tsn }
	var names []named
	var alias *tsn
	for _, k := range n.kids {
		switch k.field {
		case "import_name":
			names = append(names, named{at: k, name: k})
		case "alias":
			if len(names) > 0 && names[len(names)-1].alias == nil {
				names[len(names)-1].alias = k
			} else {
				alias = k
			}
		}
	}
	switch {
	case len(names) > 0:
		for _, nm := range names {
			name, a := t.text(nm.name), t.text(nm.alias)
			bind := name
			if a != "" {
				bind = a
			}
			t.imp(nm.at, src+"#"+name, a, bind)
		}
	case alias != nil:
		t.imp(n, src, t.text(alias), t.text(alias))
	default:
		t.imp(n, src, "", "*")
	}
}

// ---- Cairo ----

func cairoVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "function_item", "function_signature_item":
		head := n.kid("function")
		if head == nil {
			head = n
		}
		return t.rustFn(n, head, c), true
	case "impl_item":
		// impl PointShape of Shape<Point>: the impl has its own name, the trait is a reference.
		name := n.kid("identifier")
		if name == nil {
			return rustVisit(t, n, c)
		}
		idx := t.sym("type", name, n, "", n.kid("visibility_modifier") != nil, nil, nil, n.f("body"))
		return member(c, idx, t.text(name), false), true
	case "mod_item":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("type", n.f("name"), n, "", n.kid("visibility_modifier") != nil, nil, nil, n.f("body"))
		return enter(c, idx, false), true
	case "type_identifier":
		if n.kid("primitive_type") != nil {
			return c, false
		}
	case "attribute_item":
		return c, false
	}
	return rustVisit(t, n, c)
}

// ---- Sway ----

func swayVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "abi_item":
		idx := t.sym("interface", n.f("name"), n, "", true, nil, nil, n.f("body"))
		return member(c, idx, t.text(n.f("name")), true), true
	case "storage_item":
		c.container, c.class, c.iface = "storage", true, false
		return c, true
	case "program_type", "attribute_item":
		return c, false
	}
	return rustVisit(t, n, c)
}

// ---- Noir ----

var noirPrimitive = set("Field", "bool", "str", "u1", "u8", "u16", "u32", "u64", "u128",
	"i8", "i16", "i32", "i64", "i128", "Self")

func noirVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	exported := n.kid("visibility_modifier") != nil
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
	case "trait_function_signature":
		t.sym("interface_method", n.kid("identifier"), n, c.container, true, n.kid("parameter"), n.kid("return_type"), nil)
		return c, true
	case "impl_block":
		var last *tsn
		for _, k := range n.kids {
			if k.kind == "identifier" {
				t.ref(k, t.text(k), "", c)
				last = k
			}
		}
		c.container, c.class, c.iface = t.text(last), true, false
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

// ---- Circom ----

func circomVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "include_directive":
		t.imp(n, unquote(t.text(n.f("source"))), "", "*")
		return c, false
	case "pragma_directive":
		return c, false
	case "template_definition":
		name := n.f("name")
		idx := t.sym("type", name, n, "", true, n.kid("parameter_list"), nil, n.f("body"))
		c = enter(c, idx, true)
		c.container, c.class, c.iface = t.text(name), true, false
		return c, true
	case "signal_declaration_statement":
		if c.class {
			vis := t.nameOf(n, "signal_visibility")
			t.sym("field", n.f("name"), n, c.container, vis == "input" || vis == "output", nil, nil, nil)
		}
		return c, true
	case "function_definition":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("function", n.f("name"), n, "", true, n.kid("parameter_list"), nil, n.f("body"))
		return inFn(c, idx), true
	case "call_expression":
		t.call(n, t.nameOf(n, "identifier"), "", n.kid("argument_list").namedKids(), c)
		return c, true
	}
	return c, true
}

// ---- FunC ----

func funcVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "include_directive":
		p := unquote(t.nameOf(n, "include_path"))
		t.imp(n, p, "", baseName(p))
		return c, false
	case "const_var_declarations", "global_var_declarations":
		kind := "constant"
		if n.kind == "global_var_declarations" {
			kind = "variable"
		}
		for _, name := range n.fs("name") {
			t.sym(kind, name, n, "", true, nil, nil, nil)
		}
		return c, false
	case "function_definition":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("function", n.f("name"), n, "", true, n.f("arguments"), n.f("specifiers"), n.f("body"))
		return inFn(c, idx), true
	case "function_application":
		fn := n.f("function")
		if fn != nil && fn.kind == "identifier" {
			t.call(n, t.text(fn), "", funcArgs(n.f("arguments")), c)
		}
		return c, true
	case "method_call":
		t.call(n, t.text(n.f("method_name")), "", funcArgs(n.f("arguments")), c)
		return c, true
	}
	return c, true
}

// funcArgs is the argument count of a FunC call: () is none, a tensor is its parts, anything
// else is one.
func funcArgs(a *tsn) int32 {
	switch {
	case a == nil || a.kind == "unit_literal":
		return 0
	case a.kind == "tensor_expression":
		return a.namedKids()
	}
	return 1
}

// ---- Tact ----

var tactPrimitive = set("Int", "Bool", "Address", "Cell", "Slice", "String", "Builder",
	"StringBuilder", "StateInit", "Context")

func tactVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "import":
		t.imp(n, unquote(t.text(n.f("name"))), "", "*")
		return c, false
	case "global_constant", "constant":
		if c.fn >= 0 {
			return c, true
		}
		t.sym("constant", n.f("name"), n, memberContainer(c), true, nil, nil, n.f("value"))
		return c, true
	case "message", "struct":
		idx := t.sym("struct", n.f("name"), n, "", true, nil, nil, n.f("body"))
		return member(c, idx, t.text(n.f("name")), false), true
	case "contract", "trait":
		kind, iface := "type", n.kind == "trait"
		if iface {
			kind = "interface"
		}
		idx := t.sym(kind, n.f("name"), n, "", true, nil, nil, n.f("body"))
		for _, k := range n.f("traits").kidsOf("identifier") {
			t.ref(k, t.text(k), "", c)
		}
		return member(c, idx, t.text(n.f("name")), iface), true
	case "field", "storage_variable":
		if c.class {
			t.sym("field", n.f("name"), n, c.container, true, nil, nil, n.f("type"))
		}
		return c, true
	case "init_function", "receive_function", "external_function", "bounced_function":
		if c.fn >= 0 {
			return c, true
		}
		kw := strings.TrimSuffix(n.kind, "_function")
		sig, sigEnd := n.f("parameters"), (*tsn)(nil)
		if sig == nil {
			sig, sigEnd = n.tok("("), n.tok(")")
		}
		idx := t.sym("method", n.tok(kw), n, memberContainer(c), true, sig, sigEnd, n.f("body"))
		return inFn(c, idx), true
	case "storage_function", "global_function", "native_function", "asm_function":
		if c.fn >= 0 {
			return c, true
		}
		body := n.f("body")
		kind := "function"
		switch {
		case c.iface && body == nil:
			kind = "interface_method"
		case c.class:
			kind = "method"
		}
		idx := t.sym(kind, n.f("name"), n, memberContainer(c), true, n.f("parameters"), n.f("result"), body)
		return inFn(c, idx), true
	case "static_call_expression":
		t.call(n, t.text(n.f("name")), "", n.f("arguments").namedKids(), c)
		return c, true
	case "method_call_expression":
		t.call(n, t.text(n.f("name")), t.text(n.f("object")), n.f("arguments").namedKids(), c)
		return c, true
	case "type_identifier":
		if n.field != "name" && !tactPrimitive[t.text(n)] {
			t.typeRef(n, c)
		}
		return c, false
	}
	return c, true
}

// kidsOf are the named children of kind.
func (n *tsn) kidsOf(kind string) []*tsn {
	var out []*tsn
	if n != nil {
		for _, k := range n.kids {
			if k.named && k.kind == kind {
				out = append(out, k)
			}
		}
	}
	return out
}

// ---- Move ----

func moveVisit(t *tsx, n *tsn, c tctx) (tctx, bool) {
	switch n.kind {
	case "module_declaration":
		idx := t.sym("type", n.f("name").f("module"), n, "", true, nil, nil, n.f("body"))
		return enter(c, idx, false), true
	case "use_declaration":
		t.moveUse(n)
		return c, false
	case "constant_declaration":
		t.sym("constant", n.f("name"), n, "", false, nil, nil, n.f("value"))
		return c, true
	case "struct_declaration", "enum_declaration":
		kind := "struct"
		if n.kind == "enum_declaration" {
			kind = "type"
		}
		idx := t.sym(kind, n.f("name"), n, "", t.movePublic(n), nil, nil, nil)
		return member(c, idx, t.text(n.f("name")), false), true
	case "field_declaration":
		if c.class {
			t.sym("field", n.f("name"), n, c.container, false, nil, nil, n.f("type"))
		}
		return c, true
	case "function_declaration":
		if c.fn >= 0 {
			return c, true
		}
		idx := t.sym("function", n.f("name"), n, "", t.movePublic(n), n.f("parameters"), n.f("return_type"), n.f("body"))
		return inFn(c, idx), true
	case "call_expression":
		callee, qual := t.moveChain(n.f("function"))
		if callee != "" {
			t.call(n, callee, qual, n.f("arguments").namedKids(), c)
		}
		return c, true
	case "macro_call_expression":
		t.call(n, strings.TrimSuffix(t.text(n.f("macro")), "!"), "", n.f("arguments").namedKids(), c)
		return c, true
	case "name_access_chain":
		if p := n.parent; p != nil {
			switch p.kind {
			case "apply_type", "pack_expression", "acquires_clause":
				if name, qual := t.moveChain(n); name != "" {
					t.ref(n, name, qual, c)
				}
				return c, false
			}
		}
	}
	return c, true
}

// moveChain is the last name of a::b::c and the path before it.
func (t *tsx) moveChain(n *tsn) (name, qual string) {
	if n == nil || n.kind != "name_access_chain" {
		return "", ""
	}
	var ids []string
	for _, k := range n.kidsOf("identifier") {
		ids = append(ids, t.text(k))
	}
	if len(ids) == 0 {
		return "", ""
	}
	return ids[len(ids)-1], strings.Join(ids[:len(ids)-1], "::")
}

// movePublic is whether a declaration is public or entry: the words before its name.
func (t *tsx) movePublic(n *tsn) bool {
	name := n.f("name")
	if name == nil {
		return false
	}
	head := string(t.src[n.start:name.start])
	return strings.Contains(head, "public") || strings.Contains(head, "entry")
}

func (t *tsx) moveUse(n *tsn) {
	for _, u := range n.kids {
		mi := u.kid("module_identity")
		if mi == nil {
			continue
		}
		path, module := t.text(mi), t.text(mi.f("module"))
		switch u.kind {
		case "use_module":
			alias := t.text(u.kid("use_alias").f("alias"))
			bind := module
			if alias != "" {
				bind = alias
			}
			t.imp(u, path, alias, bind)
		case "use_module_members":
			for _, m := range u.kidsOf("use_member") {
				member := t.text(m.f("member"))
				alias := t.text(m.kid("use_alias").f("alias"))
				p, bind := path+"::"+member, member
				if member == "Self" {
					p, bind = path, module
				}
				if alias != "" {
					bind = alias
				}
				t.imp(m, p, alias, bind)
			}
		}
	}
}
