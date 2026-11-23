package parse

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"hash/fnv"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0x19/ahto/src/lake"
)

// Version is ahto's extraction version: bump it when the rows of a blob change. It is in
// parse_status.parser; the seen index does not hold it, so a bump needs the parsing tables
// dropped to parse again (atlas/rfc/0004, Built (Phase 3 for Go)).
const Version = 1

// Parser names the parser and the extraction version, as parse_status.parser holds it.
var Parser = "go/parser " + runtime.Version() + " v" + strconv.Itoa(Version)

// Language is the go-enry name of the one language ahto parses today.
const Language = "Go"

// Result is what parsing one Go file gives: the rows of every parsing table except
// parse_status, with BlobOID empty, and the tree.
type Result struct {
	Status   string // lake.ParseOK or lake.ParseSyntaxError
	Errors   int
	Error    string // the first syntax error
	Nodes    []Node
	Symbols  []lake.SymbolRow
	Imports  []lake.ImportRow
	Refs     []lake.SymbolRefRow
	Calls    []lake.CallRow
	Comments []lake.CommentRow
	Duration time.Duration
}

// Options says what Go extracts.
type Options struct {
	Nodes  bool // the syntax tree
	Tables bool // symbols, imports, symbol_refs, calls and comments
}

// MaxSource is the largest source Go parses, whatever lake.parse.max_bytes says: every
// offset and count of a parsed file fits int32.
const MaxSource = 1 << 30

// Go parses src as Go. A file with syntax errors still gives the rows of what go/parser
// recovered, with Status syntax_error. A source over MaxSource gets skipped_size.
func Go(src []byte, o Options) *Result {
	t0 := time.Now()
	res := &Result{Status: lake.ParseOK}
	if len(src) > MaxSource {
		res.Status = lake.ParseSkippedSize
		return res
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		res.Status = lake.ParseSyntaxError
		var list scanner.ErrorList
		if errors.As(err, &list) && len(list) > 0 {
			res.Errors, res.Error = len(list), list[0].Error()
		} else {
			res.Errors, res.Error = 1, err.Error()
		}
	}
	if f == nil {
		res.Duration = time.Since(t0)
		return res
	}
	tf := fset.File(f.Pos())
	if tf == nil {
		res.Duration = time.Since(t0)
		return res
	}
	x := &extractor{src: src, base: tf.Base(), size: tf.Size(), lines: tf.Lines(), res: res}
	if o.Nodes {
		x.nodes(f)
	}
	if o.Tables {
		x.tables(f)
		if !utf8.Valid(src) {
			res.validUTF8()
		}
	}
	res.Error = strings.ToValidUTF8(res.Error, "\uFFFD")
	res.Duration = time.Since(t0)
	return res
}

// validUTF8 makes the names of a file that is not valid UTF-8 valid, as VARCHAR columns
// need: each run of bad bytes becomes U+FFFD. Go source is UTF-8, so only a file with
// syntax errors has such names; comments and syntax nodes keep their bytes in _raw columns.
func (r *Result) validUTF8() {
	v := func(s *string) {
		if s != nil {
			*s = strings.ToValidUTF8(*s, "\uFFFD")
		}
	}
	for i := range r.Symbols {
		s := &r.Symbols[i]
		v(&s.Name)
		v(s.Container)
		v(s.Signature)
		v(s.Doc)
	}
	for i := range r.Imports {
		s := &r.Imports[i]
		v(&s.Path)
		v(s.Alias)
		v(&s.Name)
	}
	for i := range r.Refs {
		s := &r.Refs[i]
		v(&s.Name)
		v(s.Qualifier)
		v(s.ImportPath)
	}
	for i := range r.Calls {
		s := &r.Calls[i]
		v(&s.Callee)
		v(s.Qualifier)
		v(s.ImportPath)
	}
}

type extractor struct {
	src   []byte
	base  int
	size  int
	lines []int
	res   *Result
}

// i32 narrows a count or an offset within one blob. Go parses at most MaxSource bytes,
// so every count and offset fits int32.
func i32(n int) int32 {
	return int32(n) //nolint:gosec // G115: bounded by the blob size, see above
}

// off is the byte offset of p, clamped to the file: a recovered node may have no position.
func (x *extractor) off(p token.Pos) int32 {
	o := int(p) - x.base
	if !p.IsValid() || o < 0 {
		return 0
	}
	return i32(min(o, x.size))
}

// line is the 1-based line of byte offset o.
func (x *extractor) line(o int32) int32 {
	return i32(sort.Search(len(x.lines), func(i int) bool { return x.lines[i] > int(o) }))
}

func (x *extractor) text(from, to token.Pos) []byte {
	a, b := x.off(from), x.off(to)
	if b < a {
		return nil
	}
	return x.src[a:b]
}

// nodes walks the tree in preorder, as ast.Inspect visits it.
func (x *extractor) nodes(f *ast.File) {
	var stack []int32
	out := make([]Node, 0, len(x.src)/7)
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		nd := Node{Kind: reflect.TypeOf(n).Elem().Name(), Parent: -1, Depth: i32(len(stack)),
			Start: x.off(n.Pos()), End: x.off(n.End())}
		if f, ok := n.(*ast.File); ok {
			// The root spans the blob, not package to the last declaration.
			nd.Start, nd.End = x.off(f.FileStart), x.off(f.FileEnd)
		}
		if nd.End < nd.Start {
			nd.End = nd.Start
		}
		if len(stack) > 0 {
			nd.Parent = stack[len(stack)-1]
		}
		switch v := n.(type) {
		case *ast.Ident:
			nd.Name, nd.HasName = v.Name, true
		case *ast.BasicLit:
			nd.Name, nd.HasName = v.Value, true
		case *ast.BinaryExpr:
			nd.Name, nd.HasName = v.Op.String(), true
		case *ast.UnaryExpr:
			nd.Name, nd.HasName = v.Op.String(), true
		case *ast.AssignStmt:
			nd.Name, nd.HasName = v.Tok.String(), true
		case *ast.IncDecStmt:
			nd.Name, nd.HasName = v.Tok.String(), true
		case *ast.BranchStmt:
			nd.Name, nd.HasName = v.Tok.String(), true
		case *ast.GenDecl:
			nd.Name, nd.HasName = v.Tok.String(), true
		}
		stack = append(stack, i32(len(out)))
		out = append(out, nd)
		return true
	})
	x.res.Nodes = out
}

// tables fills symbols, imports, comments, symbol_refs and calls.
func (x *extractor) tables(f *ast.File) {
	s := &scope{x: x, pkg: map[string]int32{}, imports: map[string]string{}, docs: map[*ast.CommentGroup]int32{}, names: map[int32]int32{}}
	s.declare(f)
	x.comments(f, s.docs)
	for _, d := range f.Decls {
		s.decl(d)
	}
}

// directive matches the comment lines the Go toolchain reads.
var directive = regexp.MustCompile(`^//(go:|line |export |extern |\s*\+build)`)

func (x *extractor) comments(f *ast.File, docs map[*ast.CommentGroup]int32) {
	for _, g := range f.Comments {
		sym, isDoc := docs[g]
		for _, c := range g.List {
			a, b := x.off(c.Pos()), x.off(c.End())
			row := lake.CommentRow{
				Idx: i32(len(x.res.Comments)), Kind: "line", StartByte: a, EndByte: b,
				StartLine: x.line(a), EndLine: x.line(max(a, b-1)),
				Directive: directive.MatchString(c.Text),
			}
			if strings.HasPrefix(c.Text, "/*") {
				row.Kind = "block"
			}
			row.Text, row.TextRaw = lake.Text([]byte(c.Text))
			if isDoc {
				row.SymbolIdx = lake.Ptr(sym)
			}
			x.res.Comments = append(x.res.Comments, row)
		}
	}
}

// collapse writes b with every run of white space as one space and none at the ends.
func collapse(b []byte) []byte {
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

func bodyHash(b []byte) *string {
	if len(b) == 0 {
		return nil
	}
	h := fnv.New64a()
	_, _ = h.Write(collapse(b))
	return lake.Ptr(fmt.Sprintf("%016x", h.Sum64()))
}

func docText(g *ast.CommentGroup) *string {
	if g == nil {
		return nil
	}
	return lake.OptString(strings.TrimRight(g.Text(), "\n"))
}

// importName guesses the name a file uses for an import without an alias: the last path
// element, skipping a /vN suffix, without a gopkg.in .vN suffix or a go- prefix or -go
// suffix. Only the imported package knows its real name.
func importName(path string) string {
	parts := strings.Split(path, "/")
	name := parts[len(parts)-1]
	if len(parts) > 1 && majorVersion.MatchString(name) {
		name = parts[len(parts)-2]
	}
	name = gopkgVersion.ReplaceAllString(name, "")
	name = strings.TrimPrefix(name, "go-")
	name = strings.TrimSuffix(strings.TrimSuffix(name, "-go"), ".go")
	return strings.NewReplacer("-", "_", ".", "_").Replace(name)
}

var (
	majorVersion = regexp.MustCompile(`^v[0-9]+$`)
	gopkgVersion = regexp.MustCompile(`\.v[0-9]+$`)
)

// predeclared is whether name is in Go's universe scope.
func predeclared(name string) bool { return types.Universe.Lookup(name) != nil }
