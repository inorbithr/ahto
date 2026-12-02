// Package rewrite places probe sites in Go source, the build step of the Go probe SDK
// (sdk/go/probe, study 0030). It puts a guard in front of every statement of every
// function body:
//
//	if _ahtoS1a2b3c4d[3].On() { _ahtoS1a2b3c4d[3].Hit(ctx) }; total += n
//
// The guard sits on the same line as its statement, so no line of the file moves and the
// compiler, the debugger and the code browser all see the lines the author wrote. A
// block of declarations at the end of the file makes the sites with probe.SiteAt, which
// the service's agent adopts when it starts. A site whose probe is not set costs two
// atomic loads and builds nothing. The rewriter captures no values yet: a hit carries the
// file, the line and the call stack, and, in a function with a context.Context parameter,
// the trace id.
//
// File rewrites one file and returns the sites it placed: the site table of that file.
// Nothing here runs the compiler; the wrapper that calls File from a build is a later
// step (study 0030, step 6).
package rewrite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// SDKPath is the import path of the probe SDK the sites call.
const SDKPath = "github.com/inorbithr/ahto/sdk/go/probe"

// Site is one probe site the rewriter placed.
type Site struct {
	File string `json:"file"`
	Line int    `json:"line"`
	// Func is the enclosing function, "(*T).Method" or "Name"; "" for a literal in a
	// package level variable.
	Func string `json:"func,omitempty"`
}

// ErrSkipped is returned, wrapped, for a file the rewriter leaves alone; the text says why.
var ErrSkipped = errors.New("rewrite: file skipped")

type edit struct {
	off  int
	line int
	ctx  string
}

// File puts a site in front of each statement of src, which is the file named filename,
// and returns the new source and the sites in line order. It returns ErrSkipped for a
// test file, generated code, a cgo file and a file with no statements.
func File(filename string, src []byte) ([]byte, []Site, error) {
	if strings.HasSuffix(filename, "_test.go") {
		return nil, nil, fmt.Errorf("%w: test file", ErrSkipped)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}
	if ast.IsGenerated(f) {
		return nil, nil, fmt.Errorf("%w: generated code", ErrSkipped)
	}
	for _, im := range f.Imports {
		if im.Path.Value == `"C"` {
			return nil, nil, fmt.Errorf("%w: cgo file", ErrSkipped)
		}
	}
	w := &walker{fset: fset, src: src, ctxPkg: contextName(f), lines: map[int]bool{}}
	w.v = "_ahtoS" + hash(filename)
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Body != nil && !hasDirective(d.Doc) {
				w.block(d.Body.List, w.ctxParam(d.Type), funcName(d))
			}
		case *ast.GenDecl:
			ast.Inspect(d, func(n ast.Node) bool {
				if fl, ok := n.(*ast.FuncLit); ok {
					w.lit(fl, "")
					return false
				}
				return true
			})
		}
	}
	if len(w.sites) == 0 {
		return nil, nil, fmt.Errorf("%w: no statements", ErrSkipped)
	}
	sort.Slice(w.sites, func(i, j int) bool { return w.sites[i].Line < w.sites[j].Line })
	// Edits are applied from the end of the file, so earlier offsets stay true.
	idx := map[int]int{}
	for i, st := range w.sites {
		idx[st.Line] = i
	}
	sort.SliceStable(w.edits, func(i, j int) bool { return w.edits[i].off > w.edits[j].off })
	out := slices.Clone(src)
	for _, e := range w.edits {
		out = slices.Insert(out, e.off, []byte(w.guard(idx[e.line], e.ctx))...)
	}
	// The imports go on the line of the package clause, so no line moves.
	pkgEnd := fset.Position(f.Name.End()).Offset
	out = slices.Insert(out, pkgEnd, []byte(fmt.Sprintf("; import _ahtoprobe %q; import _ahtocontext \"context\"", SDKPath))...)
	if !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	var tail bytes.Buffer
	fmt.Fprintf(&tail, "\nvar %s = [...]*_ahtoprobe.Site{\n", w.v)
	for _, s := range w.sites {
		fmt.Fprintf(&tail, "\t_ahtoprobe.SiteAt(%s, %d),\n", strconv.Quote(filename), s.Line)
	}
	tail.WriteString("}\n")
	out = append(out, tail.Bytes()...)
	return out, w.sites, nil
}

type walker struct {
	fset   *token.FileSet
	src    []byte
	v      string
	ctxPkg string // the name "context" is imported as, "" when it is not
	lines  map[int]bool
	sites  []Site
	edits  []edit
}

func (w *walker) lit(fl *ast.FuncLit, fn string) {
	if fl.Body != nil {
		w.block(fl.Body.List, w.ctxParam(fl.Type), fn)
	}
}

func (w *walker) block(list []ast.Stmt, ctx, fn string) {
	for _, st := range list {
		w.stmt(st, ctx, fn)
	}
}

// stmt guards st and walks into the statements and function literals it holds.
func (w *walker) stmt(st ast.Stmt, ctx, fn string) {
	switch s := st.(type) {
	case nil, *ast.EmptyStmt:
		return
	case *ast.CaseClause:
		for _, e := range s.List {
			w.lits(e, fn)
		}
		w.block(s.Body, ctx, fn)
		return
	case *ast.CommClause:
		if s.Comm != nil {
			w.inside(s.Comm, ctx, fn)
		}
		w.block(s.Body, ctx, fn)
		return
	}
	// The guard goes before a label, never between a label and its statement, which a
	// break, continue or goto names.
	pos := w.fset.Position(st.Pos())
	if !w.lines[pos.Line] {
		w.lines[pos.Line] = true
		w.sites = append(w.sites, Site{File: pos.Filename, Line: pos.Line, Func: fn})
		w.edits = append(w.edits, edit{off: pos.Offset, line: pos.Line, ctx: ctx})
	}
	for {
		l, ok := st.(*ast.LabeledStmt)
		if !ok {
			break
		}
		st = l.Stmt
	}
	w.inside(st, ctx, fn)
}

// inside walks the blocks and function literals within st.
func (w *walker) inside(st ast.Stmt, ctx, fn string) {
	ast.Inspect(st, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			w.lit(n, fn)
			return false
		case *ast.BlockStmt:
			w.block(n.List, ctx, fn)
			return false
		}
		return true
	})
}

// lits walks the function literals in e.
func (w *walker) lits(e ast.Expr, fn string) {
	ast.Inspect(e, func(n ast.Node) bool {
		if fl, ok := n.(*ast.FuncLit); ok {
			w.lit(fl, fn)
			return false
		}
		return true
	})
}

// guard is the text put before a statement: the guard of site number i.
func (w *walker) guard(i int, ctx string) string {
	if ctx == "" {
		ctx = "_ahtocontext.Background()"
	}
	return fmt.Sprintf("if %s[%d].On() { %s[%d].Hit(%s) }; ", w.v, i, w.v, i, ctx)
}

// ctxParam is the name of the first context.Context parameter of ft, "" when none.
func (w *walker) ctxParam(ft *ast.FuncType) string {
	if ft == nil || ft.Params == nil || w.ctxPkg == "" || w.ctxPkg == "_" || w.ctxPkg == "." {
		return ""
	}
	for _, p := range ft.Params.List {
		sel, ok := p.Type.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Context" {
			continue
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == w.ctxPkg {
			for _, n := range p.Names {
				if n.Name != "_" {
					return n.Name
				}
			}
		}
	}
	return ""
}

func contextName(f *ast.File) string {
	for _, im := range f.Imports {
		if im.Path.Value != `"context"` {
			continue
		}
		if im.Name != nil {
			return im.Name.Name
		}
		return "context"
	}
	return ""
}

func funcName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return d.Name.Name
	}
	t := d.Recv.List[0].Type
	star := ""
	if s, ok := t.(*ast.StarExpr); ok {
		t, star = s.X, "*"
	}
	switch x := t.(type) {
	case *ast.IndexExpr:
		t = x.X
	case *ast.IndexListExpr:
		t = x.X
	}
	if id, ok := t.(*ast.Ident); ok {
		if star != "" {
			return "(*" + id.Name + ")." + d.Name.Name
		}
		return id.Name + "." + d.Name.Name
	}
	return d.Name.Name
}

// hasDirective says whether a doc comment holds a //go: directive (nosplit, noescape,
// linkname and the like), which a guard in the body could break.
func hasDirective(g *ast.CommentGroup) bool {
	if g == nil {
		return false
	}
	for _, c := range g.List {
		if strings.HasPrefix(c.Text, "//go:") {
			return true
		}
	}
	return false
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:4])
}
