package rules

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// goSource is a Go text as its scanner reads it.
type goSource struct {
	// code is every line with the comments blanked.
	code []string
	// comments are the pieces of comment on each line (from 1).
	comments map[int][]string
	// strings are the values of the literals on each line that are written with escapes.
	strings map[int][]string
	// inText are the lines that start inside a string.
	inText map[int]bool
}

func scanGo(ls []string) goSource {
	src := []byte(strings.Join(ls, "\n"))
	code := slices.Clone(src)
	out := goSource{comments: map[int][]string{}, strings: map[int][]string{}, inText: map[int]bool{}}
	file := token.NewFileSet().AddFile("x.go", -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, scanner.ScanComments)
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if (tok == token.STRING || tok == token.CHAR) && strings.IndexByte(lit, '\\') >= 0 {
			if v, err := strconv.Unquote(lit); err == nil {
				line := file.PositionFor(pos, false).Line
				out.strings[line] = append(out.strings[line], v)
			}
		}
		if tok == token.STRING {
			line := file.PositionFor(pos, false).Line
			for i := range strings.Count(lit, "\n") {
				out.inText[line+i+1] = true
			}
		}
		if tok != token.COMMENT {
			continue
		}
		from := file.Offset(pos)
		for i := from; i < min(from+len(lit), len(code)); i++ {
			if code[i] != '\n' {
				code[i] = ' '
			}
		}
		line := file.PositionFor(pos, false).Line
		for i, part := range strings.Split(lit, "\n") {
			out.comments[line+i] = append(out.comments[line+i], part)
		}
	}
	out.code = strings.Split(string(code), "\n")
	return out
}

// isDirective reports a comment that makes the build run or take in something.
func isDirective(comment string) bool {
	t := strings.TrimLeft(comment, "/* \t")
	return strings.HasPrefix(t, "go:embed") || strings.HasPrefix(t, "go:generate") || strings.HasPrefix(t, "go:linkname")
}

// maxDepth is how deep a Go text may nest or chain before it is not parsed. The parser and
// the walk over its tree recurse, and too deep a text ends the module, not only the parse.
const maxDepth = 2000

var errTooDeep = errors.New("exceeded max nesting depth")

// parseGo is parser.ParseFile with a bound on the depth, taken from the tokens first: every
// token that can open a level counts, until the list element or statement ends.
func parseGo(fs *token.FileSet, src []byte, mode parser.Mode) (*ast.File, error) {
	file := token.NewFileSet().AddFile("x.go", -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, 0)
	level := []int{0} // the count of each open bracket
	depth := 0
	for {
		_, tok, _ := s.Scan()
		top := len(level) - 1
		switch {
		case tok == token.EOF:
			return parser.ParseFile(fs, "x.go", src, mode)
		case tok == token.SEMICOLON || tok == token.COMMA:
			depth, level[top] = depth-level[top], 0
		case tok == token.RPAREN || tok == token.RBRACK || tok == token.RBRACE:
			if top > 0 {
				depth, level = depth-level[top], level[:top]
			}
		case tok.IsOperator() || tok.IsKeyword():
			level[top]++
			depth++
			if tok == token.LPAREN || tok == token.LBRACK || tok == token.LBRACE {
				level = append(level, 0)
			}
		}
		if depth > maxDepth {
			return nil, errTooDeep
		}
	}
}

// declaredNames are the names the changed Go files declare at their top, by folder: such a
// name is not the built-in one.
func declaredNames(files []File) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	defer func() { _ = recover() }() // readText meets the same text again and says so
	for _, f := range files {
		if f.Unread || !strings.HasSuffix(strings.ToLower(f.Path), ".go") {
			continue
		}
		file, err := parseGo(token.NewFileSet(), f.New, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		dir := path.Dir(f.Path)
		if out[dir] == nil {
			out[dir] = map[string]bool{}
		}
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					out[dir][d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						out[dir][s.Name.Name] = true
					case *ast.ValueSpec:
						for _, n := range s.Names {
							out[dir][n.Name] = true
						}
					}
				}
			}
		}
	}
	return out
}

// imports are the import paths of a file, each under the name the file uses for it, and
// the line of each path.
func imports(file *ast.File) (names map[string]string, paths map[string]token.Pos) {
	names, paths = map[string]string{}, map[string]token.Pos{}
	for _, im := range file.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		paths[p] = im.Path.Pos()
		name := path.Base(p)
		if im.Name != nil {
			name = im.Name.Name
		}
		names[name] = p
	}
	return names, paths
}

func reaches(p string) bool {
	under := func(of string) bool { return p == of || strings.HasPrefix(p, of+"/") }
	return slices.ContainsFunc(reaching, under) && !slices.ContainsFunc(calm, under)
}

// goSigns reads a Go file's syntax: the imports, and the added lines of init, TestMain and
// package variables that call something, and names with letters outside ASCII.
func goSigns(src, old []byte, declared map[string]bool, added map[int]string, add adder) {
	fs := token.NewFileSet()
	file, err := parseGo(fs, src, parser.SkipObjectResolution)
	if err != nil {
		add(RunsUnasked, Stop, 0) // what it would run cannot be read
		if errors.Is(err, errTooDeep) || strings.Contains(err.Error(), "nesting depth") {
			add(CannotTell, Look, 0)
		}
		return
	}
	line := func(p token.Pos) int { return fs.PositionFor(p, false).Line }
	touched := func(n ast.Node) {
		for l := line(n.Pos()); l <= line(n.End()); l++ {
			if _, ok := added[l]; ok {
				add(RunsUnasked, Stop, l)
				return
			}
		}
	}
	names, paths := imports(file)
	before := map[string]token.Pos{}
	if was, err := parseGo(token.NewFileSet(), old, parser.ImportsOnly); err == nil {
		_, before = imports(was)
	}
	for _, im := range file.Imports { // in the file's order: the first one is the sign's line
		if p, err := strconv.Unquote(im.Path.Value); err == nil && reaches(p) {
			if _, ok := before[p]; !ok {
				add(NewReach, Look, line(im.Path.Pos()))
			}
		}
	}
	// C code is compiled with the file, whatever of it changed.
	if at, ok := paths["C"]; ok && len(added) > 0 {
		add(RunsUnasked, Stop, line(at))
	}
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && (d.Name.Name == "init" || d.Name.Name == "TestMain") {
				touched(d)
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, s := range d.Specs {
				v, ok := s.(*ast.ValueSpec)
				if ok && slices.ContainsFunc(v.Values, func(e ast.Expr) bool { return calls(e, names, declared) }) {
					touched(v)
				}
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && strings.IndexFunc(id.Name, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
			if l := line(id.Pos()); added[l] != "" {
				add(LookAlike, Stop, l)
			}
		}
		return true
	})
}

// calls reports an expression that runs a call when the package starts. A function literal
// runs nothing until it is called.
func calls(e ast.Expr, imported map[string]string, declared map[string]bool) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch c := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			quiet := false
			switch f := c.Fun.(type) {
			case *ast.Ident:
				_, taken := imported[f.Name]
				quiet = !taken && !declared[f.Name] && slices.Contains(quietBuiltins, f.Name)
			case *ast.SelectorExpr:
				if x, ok := f.X.(*ast.Ident); ok {
					want, ok := quietCalls[x.Name+"."+f.Sel.Name]
					quiet = ok && imported[x.Name] == want
				}
			case *ast.ArrayType, *ast.MapType:
				quiet = true // a conversion
			}
			found = found || !quiet
		}
		return !found
	})
	return found
}
