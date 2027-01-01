package parse

import (
	"go/ast"
	"go/token"
	"strconv"
	"unicode"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/lake"
)

// scope is the scope pass that go/parser's object resolution would do, kept to what the
// tables need: which names are local (parameters, variables and types declared in a
// function, type parameters), which are package-level symbols of this file, and which are
// import names. Names declared in another file of the package resolve to none.
type scope struct {
	x       *extractor
	pkg     map[string]int32  // package-level name: its symbol idx
	imports map[string]string // import name: path
	docs    map[*ast.CommentGroup]int32
	names   map[int32]int32 // name_start_byte of a symbol: its idx
	locals  []map[string]bool
	inType  bool   // visiting a type expression
	symbol  *int32 // the package-level symbol being visited
	caller  *int32 // the function or method being visited
}

// declare writes the symbols and imports of f and fills pkg, imports and docs.
func (s *scope) declare(f *ast.File) {
	x := s.x
	add := func(kind, name string, container *string, from ast.Node, nameAt token.Pos, doc *ast.CommentGroup, hash *string) int32 {
		text := docText(doc)
		x.row(len(name))
		if text != nil {
			x.keep(len(*text))
		}
		if container != nil {
			x.keep(len(*container)) // one text for all the fields of a type, but read for each row
		}
		start := from.Pos()
		if doc != nil && doc.Pos() < start {
			start = doc.Pos()
		}
		a, b := x.off(start), x.off(from.End())
		r, _ := utf8.DecodeRuneInString(name)
		idx := i32(len(x.res.Symbols))
		x.res.Symbols = append(x.res.Symbols, lake.SymbolRow{
			Idx: idx, Kind: kind, Name: name, Container: container,
			StartByte: a, EndByte: b, StartLine: x.line(a), EndLine: x.line(max(a, b-1)),
			NameStartByte: x.off(nameAt), NameLine: x.line(x.off(nameAt)), Exported: unicode.IsUpper(r),
			BodyHash: hash, Doc: text,
		})
		if doc != nil {
			s.docs[doc] = idx
		}
		if _, ok := s.names[x.res.Symbols[idx].NameStartByte]; !ok {
			s.names[x.res.Symbols[idx].NameStartByte] = idx
		}
		return idx
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			kind, container := "function", (*string)(nil)
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind, container = "method", lake.OptString(recvName(d.Recv.List[0].Type))
			}
			var body []byte
			if d.Body != nil {
				body = x.text(d.Body.Pos(), d.Body.End())
			}
			idx := add(kind, d.Name.Name, container, d, d.Name.Pos(), d.Doc, x.bodyHash(body))
			from := d.Type.Params.Pos()
			if d.Type.TypeParams != nil {
				from = d.Type.TypeParams.Pos()
			}
			x.res.Symbols[idx].Signature = x.collapsed(x.text(from, d.Type.End()))
			if kind == "function" && d.Name.Name != "_" && d.Name.Name != "init" {
				s.pkg[d.Name.Name] = idx
			}
		case *ast.GenDecl:
			single := !d.Lparen.IsValid()
			for _, spec := range d.Specs {
				var from ast.Node = spec
				if single {
					from = d
				}
				switch sp := spec.(type) {
				case *ast.ImportSpec:
					s.importSpec(sp)
				case *ast.TypeSpec:
					doc := sp.Doc
					if doc == nil && single {
						doc = d.Doc
					}
					kind := "type"
					switch sp.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					idx := add(kind, sp.Name.Name, nil, from, sp.Name.Pos(), doc, x.bodyHash(x.text(sp.Type.Pos(), sp.Type.End())))
					if sp.Name.Name != "_" {
						s.pkg[sp.Name.Name] = idx
					}
					s.members(sp, add)
				case *ast.ValueSpec:
					doc := sp.Doc
					if doc == nil && single {
						doc = d.Doc
					}
					kind := "variable"
					if d.Tok == token.CONST {
						kind = "constant"
					}
					var body []byte
					if len(sp.Values) > 0 {
						body = x.text(sp.Values[0].Pos(), sp.Values[len(sp.Values)-1].End())
					}
					hash := x.bodyHash(body)
					for i, n := range sp.Names {
						if i > 0 {
							doc = nil // one doc comment, on the first name
						}
						idx := add(kind, n.Name, nil, from, n.Pos(), doc, hash)
						if n.Name != "_" {
							s.pkg[n.Name] = idx
						}
					}
				}
			}
		}
	}
}

// members adds the fields of a struct type and the methods of an interface type.
func (s *scope) members(sp *ast.TypeSpec, add func(string, string, *string, ast.Node, token.Pos, *ast.CommentGroup, *string) int32) {
	container := &sp.Name.Name
	var list *ast.FieldList
	kind := "field"
	switch t := sp.Type.(type) {
	case *ast.StructType:
		list = t.Fields
	case *ast.InterfaceType:
		list, kind = t.Methods, "interface_method"
	}
	if list == nil {
		return
	}
	for _, fld := range list.List {
		hash := s.x.bodyHash(s.x.text(fld.Type.Pos(), fld.Type.End()))
		if len(fld.Names) == 0 {
			if kind == "field" { // an embedded field is named by its type
				if n := recvName(fld.Type); n != "" {
					add(kind, n, container, fld, fld.Type.Pos(), fld.Doc, hash)
				}
			}
			continue
		}
		k := kind
		if _, ok := fld.Type.(*ast.FuncType); !ok && kind == "interface_method" {
			k = "field" // cannot happen in valid Go
		}
		for i, n := range fld.Names {
			doc := fld.Doc
			if i > 0 {
				doc = nil
			}
			add(k, n.Name, container, fld, n.Pos(), doc, hash)
		}
	}
}

func (s *scope) importSpec(sp *ast.ImportSpec) {
	x := s.x
	// The path unquoted; as written when that fails or gives bytes that are not UTF-8.
	path, err := strconv.Unquote(sp.Path.Value)
	if err != nil || !utf8.ValidString(path) {
		path = sp.Path.Value
	}
	row := lake.ImportRow{Idx: i32(len(x.res.Imports)), Path: path, Name: importName(path)}
	if sp.Name != nil {
		row.Alias, row.Name = s.x.strp(sp.Name.Name), sp.Name.Name
	}
	from := sp.Pos()
	if sp.Doc != nil {
		from = sp.Doc.Pos()
	}
	row.StartByte, row.EndByte = x.off(from), x.off(sp.End())
	row.StartLine = x.line(row.StartByte)
	x.row(len(row.Path))
	x.res.Imports = append(x.res.Imports, row)
	if row.Name != "_" && row.Name != "." {
		s.imports[row.Name] = path
	}
}

// recvName is the base type name of a receiver or embedded field: T of *T, T[K] or pkg.T.
func recvName(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.ParenExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.SelectorExpr:
			return t.Sel.Name
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// The scope stack.

func (s *scope) push() { s.locals = append(s.locals, map[string]bool{}) }
func (s *scope) pop()  { s.locals = s.locals[:len(s.locals)-1] }
func (s *scope) define(id *ast.Ident) {
	if id != nil && id.Name != "_" && len(s.locals) > 0 {
		s.locals[len(s.locals)-1][id.Name] = true
	}
}

func (s *scope) local(name string) bool {
	for i := len(s.locals) - 1; i >= 0; i-- {
		s.x.tick()
		if s.locals[i][name] {
			return true
		}
	}
	return false
}

// The walk.

func (s *scope) decl(d ast.Decl) {
	switch d := d.(type) {
	case *ast.FuncDecl:
		idx := s.symbolOf(d.Name)
		s.symbol, s.caller = idx, idx
		s.push()
		if d.Recv != nil {
			for _, f := range d.Recv.List {
				s.recvTypeParams(f.Type)
			}
		}
		s.funcType(d.Recv, d.Type)
		if d.Body != nil {
			s.stmts(d.Body.List)
		}
		s.pop()
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch sp := spec.(type) {
			case *ast.TypeSpec:
				s.symbol = s.symbolOf(sp.Name)
				s.push()
				s.typeParams(sp.TypeParams)
				s.typ(sp.Type)
				s.pop()
			case *ast.ValueSpec:
				if len(sp.Names) > 0 {
					s.symbol = s.symbolOf(sp.Names[0])
				}
				s.typ(sp.Type)
				s.exprs(sp.Values)
			}
		}
	}
	s.symbol, s.caller = nil, nil
}

// symbolOf finds the symbol declare added for a declared name, by its position.
func (s *scope) symbolOf(id *ast.Ident) *int32 {
	if idx, ok := s.names[s.x.off(id.Pos())]; ok {
		return s.x.i32p(idx)
	}
	return nil
}

// recvTypeParams defines the type parameters a receiver names, as in func (l *List[T]).
func (s *scope) recvTypeParams(e ast.Expr) {
	if st, ok := e.(*ast.StarExpr); ok {
		e = st.X
	}
	switch t := e.(type) {
	case *ast.IndexExpr:
		if id, ok := t.Index.(*ast.Ident); ok {
			s.define(id)
		}
	case *ast.IndexListExpr:
		for _, ix := range t.Indices {
			if id, ok := ix.(*ast.Ident); ok {
				s.define(id)
			}
		}
	}
}

func (s *scope) typeParams(l *ast.FieldList) {
	if l == nil {
		return
	}
	for _, f := range l.List {
		for _, n := range f.Names {
			s.define(n)
		}
	}
	for _, f := range l.List {
		s.typ(f.Type)
	}
}

// funcType visits the types of a signature and defines its names in the current scope.
func (s *scope) funcType(recv *ast.FieldList, t *ast.FuncType) {
	s.typeParams(t.TypeParams)
	for _, l := range []*ast.FieldList{recv, t.Params, t.Results} {
		if l == nil {
			continue
		}
		for _, f := range l.List {
			if l == recv {
				s.typ(recvBase(f.Type))
			} else {
				s.typ(f.Type)
			}
		}
	}
	for _, l := range []*ast.FieldList{recv, t.Params, t.Results} {
		if l == nil {
			continue
		}
		for _, f := range l.List {
			for _, n := range f.Names {
				s.define(n)
			}
		}
	}
}

// recvBase drops the type arguments of a receiver type: they are parameters, not uses.
func recvBase(e ast.Expr) ast.Expr {
	star := false
	if st, ok := e.(*ast.StarExpr); ok {
		e, star = st.X, true
	}
	switch t := e.(type) {
	case *ast.IndexExpr:
		e = t.X
	case *ast.IndexListExpr:
		e = t.X
	}
	if star {
		return &ast.StarExpr{X: e}
	}
	return e
}

func (s *scope) typ(e ast.Expr) {
	if e == nil {
		return
	}
	was := s.inType
	s.inType = true
	s.expr(e)
	s.inType = was
}

func (s *scope) value(e ast.Expr) {
	if e == nil {
		return
	}
	was := s.inType
	s.inType = false
	s.expr(e)
	s.inType = was
}

func (s *scope) exprs(l []ast.Expr) {
	for _, e := range l {
		s.value(e)
	}
}

func (s *scope) fields(l *ast.FieldList) {
	if l == nil {
		return
	}
	for _, f := range l.List {
		s.typ(f.Type) // names are declarations, tags are literals
	}
}

func (s *scope) expr(e ast.Expr) {
	x := s.x
	x.tick()
	switch e := e.(type) {
	case nil:
	case *ast.Ident:
		s.ident(e, nil, "")
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok && !s.local(id.Name) {
			if path, ok := s.imports[id.Name]; ok {
				s.ref(e.Sel.Name, id, e.End(), &id.Name, path)
				return
			}
		}
		s.expr(e.X) // the selected name needs a type checker
	case *ast.CallExpr:
		s.call(e)
	case *ast.CompositeLit:
		s.typ(e.Type)
		keyed := false
		switch t := e.Type.(type) {
		case *ast.MapType:
			keyed = true
		case *ast.ArrayType:
			keyed = t != nil
		}
		for _, el := range e.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if _, isName := kv.Key.(*ast.Ident); !isName || keyed {
					s.value(kv.Key) // an Ident key of a struct literal is a field name
				}
				s.value(kv.Value)
				continue
			}
			s.value(el)
		}
	case *ast.FuncLit:
		s.push()
		s.funcType(nil, e.Type)
		if e.Body != nil {
			s.stmts(e.Body.List)
		}
		s.pop()
	case *ast.TypeAssertExpr:
		s.value(e.X)
		s.typ(e.Type)
	case *ast.ArrayType:
		s.value(e.Len)
		s.typ(e.Elt)
	case *ast.MapType:
		s.typ(e.Key)
		s.typ(e.Value)
	case *ast.ChanType:
		s.typ(e.Value)
	case *ast.FuncType:
		s.push()
		s.funcType(nil, e)
		s.pop()
	case *ast.StructType:
		s.fields(e.Fields)
	case *ast.InterfaceType:
		s.fields(e.Methods)
	case *ast.Ellipsis:
		s.typ(e.Elt)
	case *ast.IndexExpr:
		s.expr(e.X)
		s.expr(e.Index)
	case *ast.IndexListExpr:
		s.expr(e.X)
		for _, ix := range e.Indices {
			s.expr(ix)
		}
	case *ast.KeyValueExpr:
		s.expr(e.Key)
		s.expr(e.Value)
	case *ast.ParenExpr:
		s.expr(e.X)
	case *ast.StarExpr:
		s.expr(e.X)
	case *ast.UnaryExpr:
		s.expr(e.X)
	case *ast.BinaryExpr:
		s.expr(e.X)
		s.expr(e.Y)
	case *ast.SliceExpr:
		s.value(e.X)
		s.value(e.Low)
		s.value(e.High)
		s.value(e.Max)
	case *ast.BasicLit, *ast.BadExpr:
	default:
		_ = x
	}
}

// ident records a use of a name that is not local or predeclared.
func (s *scope) ident(id *ast.Ident, qualifier *string, path string) {
	if id.Name == "_" || s.local(id.Name) {
		return
	}
	if _, ok := s.pkg[id.Name]; !ok && predeclared(id.Name) {
		return
	}
	s.ref(id.Name, id, id.End(), qualifier, path)
}

func (s *scope) ref(name string, at ast.Node, end token.Pos, qualifier *string, path string) {
	x := s.x
	a := x.off(at.Pos())
	r := lake.SymbolRefRow{
		Idx: i32(len(x.res.Refs)), Kind: "value", Name: name, Qualifier: qualifier,
		StartByte: a, EndByte: x.off(end), StartLine: x.line(a), Resolution: "none", SymbolIdx: s.symbol,
	}
	if s.inType {
		r.Kind = "type"
	}
	switch {
	case path != "":
		r.Resolution, r.ImportPath = "import", s.x.strp(path)
	default:
		if idx, ok := s.pkg[name]; ok {
			r.Resolution, r.TargetSymbolIdx = "same_file", s.x.i32p(idx)
		}
	}
	x.row(len(r.Name))
	x.res.Refs = append(x.res.Refs, r)
}

func (s *scope) call(e *ast.CallExpr) {
	x := s.x
	a := x.off(e.Pos())
	c := lake.CallRow{
		Idx: i32(len(x.res.Calls)), Resolution: "none", CallerIdx: s.caller, Args: i32(len(e.Args)),
		StartByte: a, EndByte: x.off(e.End()), StartLine: x.line(a),
	}
	x.row(len(c.Callee))
	x.res.Calls = append(x.res.Calls, c)
	row := &x.res.Calls[len(x.res.Calls)-1]

	fun := e.Fun
	for {
		p, ok := fun.(*ast.ParenExpr)
		if !ok {
			break
		}
		fun = p.X
	}
	// Type arguments of a generic call are types.
	switch t := fun.(type) {
	case *ast.IndexExpr:
		if isName(t.X) {
			s.typ(t.Index)
			fun = t.X
		}
	case *ast.IndexListExpr:
		if isName(t.X) {
			for _, ix := range t.Indices {
				s.typ(ix)
			}
			fun = t.X
		}
	}
	typeArg := false
	switch f := fun.(type) {
	case *ast.Ident:
		row.Callee = f.Name
		switch idx, inPkg := s.pkg[f.Name]; {
		case s.local(f.Name):
			row.Resolution = "local"
		case inPkg:
			row.Resolution, row.TargetSymbolIdx = "same_file", s.x.i32p(idx)
		case predeclared(f.Name):
			row.Resolution = "predeclared"
			typeArg = f.Name == "new" || f.Name == "make"
		}
	case *ast.SelectorExpr:
		row.Callee = f.Sel.Name
		if id, ok := f.X.(*ast.Ident); ok {
			row.Qualifier = s.x.strp(id.Name)
			path, isImport := s.imports[id.Name]
			switch {
			case s.local(id.Name):
				row.Resolution = "local"
			case isImport:
				row.Resolution, row.ImportPath = "import", s.x.strp(path)
			}
			if !isImport {
				s.value(id)
			}
		} else {
			// A chain of names (s.rt of s.rt.Run()) is kept as written, as the tree-sitter
			// languages keep theirs, so a method call through a field still has a qualifier.
			if q, root := chain(f.X); q != "" {
				row.Qualifier = s.x.strp(q)
				if s.local(root) {
					row.Resolution = "local"
				}
			} else {
				row.Resolution = onValue
			}
			s.value(f.X)
		}
	case *ast.ArrayType, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.InterfaceType, *ast.StructType, *ast.StarExpr:
		s.typ(f) // a conversion
	default:
		s.value(f)
	}
	for i, arg := range e.Args {
		if i == 0 && typeArg {
			s.typ(arg)
			continue
		}
		s.value(arg)
	}
}

// chain is the dotted text of a chain of names such as a.b.c and its first name, else
// empty: at most 256 bytes, as the tree-sitter languages keep.
func chain(e ast.Expr) (q, root string) {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name, e.Name
	case *ast.SelectorExpr:
		q, root := chain(e.X)
		if q == "" || len(q)+1+len(e.Sel.Name) > 256 {
			return "", ""
		}
		return q + "." + e.Sel.Name, root
	}
	return "", ""
}

func isName(e ast.Expr) bool {
	switch e.(type) {
	case *ast.Ident, *ast.SelectorExpr:
		return true
	}
	return false
}

func (s *scope) stmts(l []ast.Stmt) {
	for _, st := range l {
		s.stmt(st)
	}
}

func (s *scope) stmt(st ast.Stmt) {
	s.x.tick()
	switch st := st.(type) {
	case nil:
	case *ast.BlockStmt:
		s.push()
		s.stmts(st.List)
		s.pop()
	case *ast.ExprStmt:
		s.value(st.X)
	case *ast.AssignStmt:
		s.exprs(st.Rhs)
		if st.Tok == token.DEFINE {
			for _, l := range st.Lhs {
				if id, ok := l.(*ast.Ident); ok {
					s.define(id)
				}
			}
			return
		}
		s.exprs(st.Lhs)
	case *ast.DeclStmt:
		g, ok := st.Decl.(*ast.GenDecl)
		if !ok {
			return
		}
		for _, spec := range g.Specs {
			switch sp := spec.(type) {
			case *ast.ValueSpec:
				s.typ(sp.Type)
				s.exprs(sp.Values)
				for _, n := range sp.Names {
					s.define(n)
				}
			case *ast.TypeSpec:
				s.define(sp.Name)
				s.push()
				s.typeParams(sp.TypeParams)
				s.typ(sp.Type)
				s.pop()
			}
		}
	case *ast.RangeStmt:
		s.value(st.X)
		s.push()
		if st.Tok == token.DEFINE {
			for _, e := range []ast.Expr{st.Key, st.Value} {
				if id, ok := e.(*ast.Ident); ok {
					s.define(id)
				}
			}
		} else {
			s.value(st.Key)
			s.value(st.Value)
		}
		s.block(st.Body)
		s.pop()
	case *ast.IfStmt:
		s.push()
		s.stmt(st.Init)
		s.value(st.Cond)
		s.block(st.Body)
		s.stmt(st.Else)
		s.pop()
	case *ast.ForStmt:
		s.push()
		s.stmt(st.Init)
		s.value(st.Cond)
		s.stmt(st.Post)
		s.block(st.Body)
		s.pop()
	case *ast.SwitchStmt:
		s.push()
		s.stmt(st.Init)
		s.value(st.Tag)
		if st.Body != nil {
			for _, c := range st.Body.List {
				if cc, ok := c.(*ast.CaseClause); ok {
					s.push()
					s.exprs(cc.List)
					s.stmts(cc.Body)
					s.pop()
				}
			}
		}
		s.pop()
	case *ast.TypeSwitchStmt:
		s.push()
		s.stmt(st.Init)
		var bound *ast.Ident
		switch a := st.Assign.(type) {
		case *ast.AssignStmt:
			if len(a.Lhs) == 1 {
				bound, _ = a.Lhs[0].(*ast.Ident)
			}
			s.exprs(a.Rhs)
		case *ast.ExprStmt:
			s.value(a.X)
		}
		if st.Body != nil {
			for _, c := range st.Body.List {
				if cc, ok := c.(*ast.CaseClause); ok {
					s.push()
					for _, t := range cc.List {
						s.typ(t)
					}
					s.define(bound)
					s.stmts(cc.Body)
					s.pop()
				}
			}
		}
		s.pop()
	case *ast.SelectStmt:
		if st.Body != nil {
			for _, c := range st.Body.List {
				if cc, ok := c.(*ast.CommClause); ok {
					s.push()
					s.stmt(cc.Comm)
					s.stmts(cc.Body)
					s.pop()
				}
			}
		}
	case *ast.LabeledStmt:
		s.stmt(st.Stmt)
	case *ast.GoStmt:
		s.value(st.Call)
	case *ast.DeferStmt:
		s.value(st.Call)
	case *ast.ReturnStmt:
		s.exprs(st.Results)
	case *ast.SendStmt:
		s.value(st.Chan)
		s.value(st.Value)
	case *ast.IncDecStmt:
		s.value(st.X)
	case *ast.BranchStmt, *ast.EmptyStmt, *ast.BadStmt:
	}
}

func (s *scope) block(b *ast.BlockStmt) {
	if b != nil {
		s.stmts(b.List)
	}
}
