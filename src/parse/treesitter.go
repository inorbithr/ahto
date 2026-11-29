//go:build cgo

package parse

import (
	"fmt"
	"path"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	ts "github.com/tree-sitter/go-tree-sitter"

	"github.com/inorbithr/ahto/src/lake"
)

// treeSitterLanguages are the languages parsed through a tree-sitter grammar, with their
// go-enry names.
var treeSitterLanguages = grammarNames()

// grammar is one tree-sitter language: its node kind and field names by id, a pool of
// parsers, and the rules that turn its tree into rows.
type grammar struct {
	lang   *ts.Language
	kinds  []string
	fields []string
	parser string
	visit  func(t *tsx, n *tsn, c tctx) (tctx, bool)
	pool   chan *ts.Parser
}

var (
	grammarsOnce sync.Once
	grammars     map[string]*grammar
)

func loadGrammars() {
	grammarsOnce.Do(func() {
		grammars = map[string]*grammar{}
		mods := map[string]string{}
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, m := range bi.Deps {
				v := m.Version
				if m.Replace != nil {
					v = m.Replace.Version
				}
				mods[m.Path] = v
			}
		}
		ver := func(mod string) string {
			if v := mods[mod]; v != "" {
				return v
			}
			return "(devel)"
		}
		core := "tree-sitter " + ver("github.com/tree-sitter/go-tree-sitter")
		for _, spec := range grammarSpecs() {
			l := ts.NewLanguage(spec.ptr)
			g := &grammar{lang: l, visit: spec.visit, pool: make(chan *ts.Parser, runtime.GOMAXPROCS(0))}
			g.kinds = make([]string, l.NodeKindCount())
			for i := range g.kinds {
				g.kinds[i] = l.NodeKindForId(uint16(i)) //nolint:gosec // G115: a grammar has fewer than 65536 kinds
			}
			g.fields = make([]string, l.FieldCount()+1)
			for i := 1; i < len(g.fields); i++ {
				g.fields[i] = l.FieldNameForId(uint16(i)) //nolint:gosec // G115: as above
			}
			v := spec.version
			if v == "" {
				v = ver(spec.module)
			}
			g.parser = core + " " + path.Base(spec.module) + " " + v + " v" + fmt.Sprint(Version)
			grammars[spec.name] = g
		}
	})
}

func treeSitterParser(lang string) string {
	loadGrammars()
	if g := grammars[lang]; g != nil {
		return g.parser
	}
	return ""
}

func (g *grammar) get() *ts.Parser {
	select {
	case p := <-g.pool:
		return p
	default:
		p := ts.NewParser()
		if err := p.SetLanguage(g.lang); err != nil {
			p.Close()
			return nil
		}
		return p
	}
}

func (g *grammar) put(p *ts.Parser) {
	select {
	case g.pool <- p:
	default:
		p.Close()
	}
}

// tsn is a node of the tree, copied out of tree-sitter once so the rules run in Go.
type tsn struct {
	kind, field    string
	named, missing bool
	start, end     int32
	parent         *tsn
	kids           []*tsn
}

// f is the first child in field name.
func (n *tsn) f(name string) *tsn {
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if k.field == name {
			return k
		}
	}
	return nil
}

// fs are the children in field name.
func (n *tsn) fs(name string) []*tsn {
	var out []*tsn
	for _, k := range n.kids {
		if k.field == name {
			out = append(out, k)
		}
	}
	return out
}

// kid is the first named child of one of kinds.
func (n *tsn) kid(kinds ...string) *tsn {
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if k.named && slices.Contains(kinds, k.kind) {
			return k
		}
	}
	return nil
}

// has is whether n has a child, named or not, of kind.
func (n *tsn) has(kind string) bool { return n.tok(kind) != nil }

// tok is the first child, named or not, of kind: a keyword such as constructor or "(".
func (n *tsn) tok(kind string) *tsn {
	if n == nil {
		return nil
	}
	for _, k := range n.kids {
		if k.kind == kind {
			return k
		}
	}
	return nil
}

// count is the number of children of kind.
func (n *tsn) count(kind string) int32 {
	var c int32
	if n != nil {
		for _, k := range n.kids {
			if k.kind == kind {
				c++
			}
		}
	}
	return c
}

// namedKids counts the named children that are not comments.
func (n *tsn) namedKids() int32 {
	if n == nil {
		return 0
	}
	var c int32
	for _, k := range n.kids {
		if k.named && !isComment(k) {
			c++
		}
	}
	return c
}

func isComment(n *tsn) bool { return strings.Contains(n.kind, "comment") }

// tctx is where the walk is: the type whose members it is in, the function it is in, and
// the top-level symbol it is in.
type tctx struct {
	container string
	class     bool // in a class, struct or impl body: functions are methods
	iface     bool // in an interface or trait body
	fn        int32
	top       int32
}

type rawCall struct {
	row       int
	callee    string
	qual      string
	hasQual   bool
	container string
}

type rawRef struct {
	row  int
	qual string
}

// tsx turns one tree into rows.
type tsx struct {
	lang     string
	src      []byte
	x        *extractor
	res      *Result
	visit    func(t *tsx, n *tsn, c tctx) (tctx, bool)
	syms     map[string]int32
	methods  map[string]int32
	imports  map[string]string
	comments []*tsn
	declAt   []*tsn // the node each symbol was declared by
	calls    []rawCall
	refs     []rawRef
}

func treeSitter(lang string, src []byte, o Options) *Result {
	t0 := time.Now()
	res := &Result{Status: lake.ParseOK}
	if len(src) > MaxSource {
		res.Status = lake.ParseSkippedSize
		return res
	}
	loadGrammars()
	g := grammars[lang]
	if g == nil {
		return nil
	}
	p := g.get()
	if p == nil {
		return nil
	}
	tree := p.Parse(src, nil)
	g.put(p)
	if tree == nil {
		res.Status, res.Errors, res.Error = lake.ParseSyntaxError, 1, "the parser gave no tree"
		res.Duration = time.Since(t0)
		return res
	}
	root := tree.RootNode()
	hasErr := root.HasError()
	cur := tree.Walk()
	top := copyTree(g, cur, hasErr, int32(len(src))) //nolint:gosec // G115: len(src) <= MaxSource
	cur.Close()
	tree.Close()
	top.start, top.end = 0, i32(len(src))

	x := &extractor{src: src, lines: lineStarts(src), res: res}
	if hasErr {
		res.Status = lake.ParseSyntaxError
		var first *tsn
		var count int
		var each func(n *tsn)
		each = func(n *tsn) {
			if n.kind == "ERROR" || n.missing {
				count++
				if first == nil {
					first = n
				}
			}
			for _, k := range n.kids {
				each(k)
			}
		}
		each(top)
		if count == 0 {
			count = 1
		}
		res.Errors = count
		res.Error = "syntax error"
		if first != nil {
			res.Error = fmt.Sprintf("line %d: syntax error", x.line(first.start))
			if first.missing {
				res.Error = fmt.Sprintf("line %d: missing %s", x.line(first.start), first.kind)
			}
		}
	}
	if o.Nodes {
		tsNodes(x, top)
	}
	if o.Tables {
		t := &tsx{lang: lang, src: src, x: x, res: res, visit: g.visit,
			syms: map[string]int32{}, methods: map[string]int32{}, imports: map[string]string{}}
		t.walk(top, tctx{fn: -1, top: -1})
		t.finish()
		if !utf8.Valid(src) {
			res.validUTF8()
		}
	}
	res.Error = strings.ToValidUTF8(res.Error, "�")
	res.Duration = time.Since(t0)
	return res
}

// copyTree copies the tree under the cursor into tsn nodes. The nodes and their kids
// lists are cut from slabs, each kids list at its exact length: a 3 MB C file has two
// million nodes, and one allocation each, with kids lists grown by append, held 200 MB
// (2026-11-29).
func copyTree(g *grammar, cur *ts.TreeCursor, hasErr bool, size int32) *tsn {
	const slab = 4096
	var nodes []tsn
	var ptrs []*tsn
	kids := func(n int) []*tsn {
		if n > cap(ptrs)-len(ptrs) {
			ptrs = make([]*tsn, 0, max(n, slab))
		}
		s := ptrs[len(ptrs) : len(ptrs) : len(ptrs)+n]
		ptrs = ptrs[:len(ptrs)+n]
		return s
	}
	var count uint
	mk := func(parent *tsn) *tsn {
		n := cur.Node()
		if len(nodes) == cap(nodes) {
			nodes = make([]tsn, 0, slab)
		}
		nodes = append(nodes, tsn{named: n.IsNamed(), parent: parent})
		k := &nodes[len(nodes)-1]
		count = n.ChildCount()
		if id := int(n.KindId()); id < len(g.kinds) {
			k.kind = g.kinds[id]
		} else {
			k.kind = n.Kind()
		}
		if fid := int(cur.FieldId()); fid > 0 && fid < len(g.fields) {
			k.field = g.fields[fid]
		}
		k.start, k.end = min(int32(n.StartByte()), size), min(int32(n.EndByte()), size) //nolint:gosec // G115: offsets within the blob
		if k.end < k.start {
			k.end = k.start
		}
		if hasErr {
			k.missing = n.IsMissing()
		}
		return k
	}
	root := mk(nil)
	var walk func(p *tsn, n uint)
	walk = func(p *tsn, n uint) {
		if n == 0 || !cur.GotoFirstChild() {
			return
		}
		p.kids = kids(int(n)) //nolint:gosec // G115: a node's child count
		for {
			k := mk(p)
			p.kids = append(p.kids, k)
			walk(k, count)
			if !cur.GotoNextSibling() {
				break
			}
		}
		cur.GotoParent()
	}
	walk(root, count)
	return root
}

// lineStarts is the offset of every line's first byte, as token.File.Lines gives them.
func lineStarts(src []byte) []int {
	out := []int{0}
	for i, c := range src {
		if c == '\n' && i+1 < len(src) {
			out = append(out, i+1)
		}
	}
	return out
}

// tsNodes writes the named nodes in preorder. A leaf's name is its text; a node with an
// operator field names the operator.
func tsNodes(x *extractor, root *tsn) {
	out := make([]Node, 0, len(x.src)/8)
	var walk func(n *tsn, parent, depth int32)
	walk = func(n *tsn, parent, depth int32) {
		if !n.named {
			return
		}
		nd := Node{Kind: n.kind, Parent: parent, Depth: depth, Start: n.start, End: n.end}
		if len(n.kids) == 0 {
			nd.Name, nd.HasName = string(x.src[n.start:n.end]), true
		} else if op := n.f("operator"); op != nil && !op.named {
			nd.Name, nd.HasName = op.kind, true
		}
		idx := i32(len(out))
		out = append(out, nd)
		for _, k := range n.kids {
			walk(k, idx, depth+1)
		}
	}
	walk(root, -1, 0)
	x.res.Nodes = out
}

func (t *tsx) text(n *tsn) string {
	if n == nil {
		return ""
	}
	// Some grammars (Circom) put the space before a name inside the name node.
	return strings.TrimSpace(string(t.src[n.start:n.end]))
}

func (t *tsx) walk(n *tsn, c tctx) {
	if isComment(n) {
		t.comments = append(t.comments, n)
		return
	}
	if !n.named && len(n.kids) == 0 {
		return
	}
	c2, recurse := t.visit(t, n, c)
	if !recurse {
		return
	}
	for _, k := range n.kids {
		t.walk(k, c2)
	}
}

// walkKids walks the children of n.
func (t *tsx) walkKids(n *tsn, c tctx) {
	if n == nil {
		return
	}
	for _, k := range n.kids {
		t.walk(k, c)
	}
}

// sym adds a symbol declared by decl with its name at name. The signature runs from sig to
// sigEnd; the body hash covers body.
func (t *tsx) sym(kind string, name *tsn, decl *tsn, container string, exported bool, sig, sigEnd, body *tsn) int32 {
	if name == nil {
		return -1
	}
	nm := t.text(name)
	if nm == "" {
		return -1
	}
	x := t.x
	a, b := decl.start, decl.end
	idx := i32(len(t.res.Symbols))
	row := lake.SymbolRow{
		Idx: idx, Kind: kind, Name: nm, StartByte: a, EndByte: b,
		StartLine: x.line(a), EndLine: x.line(max(a, b-1)), NameStartByte: name.start, Exported: exported,
	}
	if container != "" {
		row.Container = lake.Ptr(container)
	}
	if sig != nil {
		end := sig.end
		if sigEnd != nil && sigEnd.end > end {
			end = sigEnd.end
		}
		row.Signature = lake.OptString(string(collapse(t.src[sig.start:end])))
	}
	if body != nil {
		row.BodyHash = bodyHash(t.src[body.start:body.end])
	}
	t.res.Symbols = append(t.res.Symbols, row)
	t.declAt = append(t.declAt, decl)
	if container != "" {
		if _, ok := t.methods[container+"\x00"+nm]; !ok {
			t.methods[container+"\x00"+nm] = idx
		}
	} else if _, ok := t.syms[nm]; !ok {
		t.syms[nm] = idx
	}
	return idx
}

// enter is the context inside a symbol's declaration.
func enter(c tctx, idx int32, fn bool) tctx {
	if idx < 0 {
		return c
	}
	if c.top < 0 {
		c.top = idx
	}
	if fn {
		c.fn = idx
	}
	return c
}

// imp adds an import binding name to path.
func (t *tsx) imp(n *tsn, path, alias, name string) {
	if path == "" && name == "" {
		return
	}
	a := n.start
	row := lake.ImportRow{Idx: i32(len(t.res.Imports)), Path: path, Name: name, StartByte: a, EndByte: n.end, StartLine: t.x.line(a)}
	if alias != "" {
		row.Alias = lake.Ptr(alias)
	}
	t.res.Imports = append(t.res.Imports, row)
	if name != "" && name != "*" && name != "_" {
		if _, ok := t.imports[name]; !ok {
			t.imports[name] = path
		}
	}
}

// call adds a call of n. callee is the called name, qual the name or path written before
// it, kept only when it is a plain name or path.
func (t *tsx) call(n *tsn, callee, qual string, args int32, c tctx) {
	a := n.start
	row := lake.CallRow{
		Idx: i32(len(t.res.Calls)), Callee: callee, Resolution: "none", Args: args,
		StartByte: a, EndByte: n.end, StartLine: t.x.line(a),
	}
	if c.fn >= 0 {
		row.CallerIdx = lake.Ptr(c.fn)
	}
	rc := rawCall{row: len(t.res.Calls), callee: callee, container: c.container}
	if simpleName(qual) {
		row.Qualifier = lake.Ptr(qual)
		rc.qual, rc.hasQual = qual, true
	}
	t.res.Calls = append(t.res.Calls, row)
	t.calls = append(t.calls, rc)
}

// ref adds a use at n of the type name, with qual the scope it is named through.
func (t *tsx) ref(n *tsn, name, qual string, c tctx) {
	if name == "" {
		return
	}
	a := n.start
	row := lake.SymbolRefRow{
		Idx: i32(len(t.res.Refs)), Kind: "type", Name: name, Resolution: "none",
		StartByte: a, EndByte: n.end, StartLine: t.x.line(a),
	}
	if c.top >= 0 {
		row.SymbolIdx = lake.Ptr(c.top)
	}
	rr := rawRef{row: len(t.res.Refs)}
	if simpleName(qual) {
		row.Qualifier = lake.Ptr(qual)
		rr.qual = qual
	}
	t.res.Refs = append(t.res.Refs, row)
	t.refs = append(t.refs, rr)
}

// simpleName is whether q is a name or a path of names, such as a, a.b, a::b or a\b.
func simpleName(q string) bool {
	if q == "" || len(q) > 256 {
		return false
	}
	for _, r := range q {
		switch {
		case r == '_' || r == '$' || r == '.' || r == ':' || r == '\\':
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r > 127:
		default:
			return false
		}
	}
	return true
}

// firstSegment is the first name of a path such as a.b, a::b, a\b or a->b.
func firstSegment(q string) string {
	q = strings.TrimPrefix(q, "\\")
	if i := strings.IndexAny(q, ".:\\"); i >= 0 {
		return q[:i]
	}
	return q
}

// self are the names a method uses for its own object or type.
var self = map[string]bool{"this": true, "self": true, "Self": true, "static": true, "$this": true, "cls": true, "parent": true, "super": true}

// finish resolves the calls and references now every symbol is known and attaches doc
// comments.
func (t *tsx) finish() {
	for _, rc := range t.calls {
		row := &t.res.Calls[rc.row]
		if !rc.hasQual {
			if idx, ok := t.methods[rc.container+"\x00"+rc.callee]; ok && rc.container != "" {
				row.Resolution, row.TargetSymbolIdx = "same_file", lake.Ptr(idx)
			} else if idx, ok := t.syms[rc.callee]; ok {
				row.Resolution, row.TargetSymbolIdx = "same_file", lake.Ptr(idx)
			} else if p, ok := t.imports[rc.callee]; ok {
				row.Resolution, row.ImportPath = "import", lake.Ptr(p)
			} else if predeclaredIn(t.lang, rc.callee) {
				row.Resolution = "predeclared"
			}
			continue
		}
		switch {
		case self[rc.qual]:
			if idx, ok := t.methods[rc.container+"\x00"+rc.callee]; ok && rc.container != "" {
				row.Resolution, row.TargetSymbolIdx = "same_file", lake.Ptr(idx)
			}
		case t.imports[firstSegment(rc.qual)] != "":
			row.Resolution, row.ImportPath = "import", lake.Ptr(t.imports[firstSegment(rc.qual)])
		default:
			if idx, ok := t.methods[rc.qual+"\x00"+rc.callee]; ok {
				row.Resolution, row.TargetSymbolIdx = "same_file", lake.Ptr(idx)
			}
		}
	}
	for _, rr := range t.refs {
		row := &t.res.Refs[rr.row]
		switch {
		case rr.qual != "" && t.imports[firstSegment(rr.qual)] != "":
			row.Resolution, row.ImportPath = "import", lake.Ptr(t.imports[firstSegment(rr.qual)])
		case rr.qual == "":
			if idx, ok := t.syms[row.Name]; ok {
				row.Resolution, row.TargetSymbolIdx = "same_file", lake.Ptr(idx)
			} else if p, ok := t.imports[row.Name]; ok {
				row.Resolution, row.ImportPath = "import", lake.Ptr(p)
			}
		default:
			// A type declared inside another type of this file, named through it (Outer.Inner).
			if idx, ok := t.methods[rr.qual+"\x00"+row.Name]; ok {
				row.Resolution, row.TargetSymbolIdx = "same_file", lake.Ptr(idx)
			}
		}
	}
	t.docs()
}

// docs writes the comments, and makes the comments right above a symbol, with nothing but
// white space, attributes or annotations between, its doc comment.
func (t *tsx) docs() {
	x := t.x
	sort.SliceStable(t.comments, func(i, j int) bool { return t.comments[i].start < t.comments[j].start })
	owner := make([]int32, len(t.comments))
	for i := range owner {
		owner[i] = -1
	}
	starts := make([]int32, len(t.comments))
	for i, c := range t.comments {
		starts[i] = c.start
	}
	// between is the source from the end of a comment to b; a line comment that holds its
	// own line break (Rust's) gives that break back, so gap sees where the next line starts.
	between := func(c *tsn, b int32) []byte {
		a := c.end
		if a > c.start && t.src[a-1] == '\n' {
			a--
		}
		return t.src[a:b]
	}
	for i := range t.res.Symbols {
		s := &t.res.Symbols[i]
		decl := t.declAt[i]
		// The last comment that ends before the declaration.
		j := sort.Search(len(starts), func(k int) bool { return starts[k] >= decl.start }) - 1
		if j < 0 || owner[j] >= 0 || t.comments[j].end > decl.start || !t.ownLine(t.comments[j]) || !gap(between(t.comments[j], decl.start)) {
			if doc := pyDocstring(t, decl); doc != nil {
				s.Doc = doc
			}
			continue
		}
		first := j
		for first > 0 && owner[first-1] < 0 && t.ownLine(t.comments[first-1]) {
			prev, cur := t.comments[first-1], t.comments[first]
			if x.line(cur.start)-x.line(max(prev.start, prev.end-1)) > 1 || !gap(between(prev, cur.start)) {
				break
			}
			first--
		}
		var parts []string
		for k := first; k <= j; k++ {
			owner[k] = s.Idx
			parts = append(parts, docLines(t.text(t.comments[k]))...)
		}
		s.Doc = lake.OptString(strings.TrimSpace(strings.Join(parts, "\n")))
		s.StartByte = t.comments[first].start
		s.StartLine = x.line(s.StartByte)
	}
	for i, c := range t.comments {
		a, b := c.start, c.end
		txt := t.src[a:b]
		row := lake.CommentRow{
			Idx: i32(i), Kind: "line", StartByte: a, EndByte: b,
			StartLine: x.line(a), EndLine: x.line(max(a, b-1)),
		}
		if len(txt) > 1 && txt[0] == '/' && txt[1] == '*' {
			row.Kind = "block"
		}
		row.Text, row.TextRaw = lake.Text(txt)
		if owner[i] >= 0 {
			row.SymbolIdx = lake.Ptr(owner[i])
		}
		t.res.Comments = append(t.res.Comments, row)
	}
}

// gap is whether b, between a comment and what it documents, holds only white space and at
// most one line break per line of attributes, annotations or decorators.
func gap(b []byte) bool {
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

// ownLine is whether only white space comes before comment c on its line.
func (t *tsx) ownLine(c *tsn) bool {
	for i := int(c.start) - 1; i >= 0; i-- {
		switch t.src[i] {
		case '\n':
			return true
		case ' ', '\t', '\r':
		default:
			return false
		}
	}
	return true
}

// docLines strips the comment markers of one comment.
func docLines(c string) []string {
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

// pyDocstring is the docstring of a Python function or class.
func pyDocstring(t *tsx, decl *tsn) *string {
	if t.lang != "Python" {
		return nil
	}
	d := decl
	if d.kind == "decorated_definition" {
		d = d.f("definition")
	}
	body := d.f("body")
	if body == nil {
		return nil
	}
	first := body.kid("expression_statement")
	if first == nil || first != firstNamed(body) {
		return nil
	}
	s := first.kid("string")
	if s == nil {
		return nil
	}
	if c := s.kid("string_content"); c != nil {
		return lake.OptString(strings.TrimSpace(t.text(c)))
	}
	return nil
}

func firstNamed(n *tsn) *tsn {
	for _, k := range n.kids {
		if k.named && !isComment(k) {
			return k
		}
	}
	return nil
}

// predeclaredIn is whether name is built into lang, so a call of it needs no declaration.
func predeclaredIn(lang, name string) bool {
	return builtins[lang][name]
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

var jsBuiltins = set("parseInt", "parseFloat", "isNaN", "isFinite", "setTimeout", "setInterval",
	"clearTimeout", "clearInterval", "queueMicrotask", "structuredClone", "fetch", "require",
	"encodeURIComponent", "decodeURIComponent", "encodeURI", "decodeURI", "Number", "String",
	"Boolean", "Symbol", "BigInt", "Array", "Object", "Error", "TypeError", "RangeError", "Promise",
	"Map", "Set", "WeakMap", "WeakSet", "Date", "RegExp", "URL", "alert", "atob", "btoa")

// builtins are the names each language calls without declaring them. The lists hold the
// common ones, not every library function.
var builtins = map[string]map[string]bool{
	"Python": set("abs", "all", "any", "ascii", "bin", "bool", "breakpoint", "bytearray", "bytes",
		"callable", "chr", "classmethod", "compile", "complex", "delattr", "dict", "dir", "divmod",
		"enumerate", "eval", "exec", "filter", "float", "format", "frozenset", "getattr", "globals",
		"hasattr", "hash", "help", "hex", "id", "input", "int", "isinstance", "issubclass", "iter",
		"len", "list", "locals", "map", "max", "memoryview", "min", "next", "object", "oct", "open",
		"ord", "pow", "print", "property", "range", "repr", "reversed", "round", "set", "setattr",
		"slice", "sorted", "staticmethod", "str", "sum", "super", "tuple", "type", "vars", "zip",
		"Exception", "ValueError", "TypeError", "KeyError", "IndexError", "RuntimeError",
		"NotImplementedError", "StopIteration", "AttributeError", "OSError", "AssertionError"),
	"Rust": set("println", "print", "eprintln", "eprint", "format", "write", "writeln", "vec",
		"panic", "assert", "assert_eq", "assert_ne", "debug_assert", "debug_assert_eq",
		"debug_assert_ne", "todo", "unimplemented", "unreachable", "matches", "dbg", "include_str",
		"include_bytes", "concat", "stringify", "env", "cfg", "line", "file", "column",
		"format_args", "Some", "None", "Ok", "Err", "Box", "Vec", "String", "drop"),
	"C": set("printf", "fprintf", "sprintf", "snprintf", "malloc", "calloc", "realloc", "free",
		"memcpy", "memmove", "memset", "memcmp", "strlen", "strcmp", "strncmp", "strcpy", "strncpy",
		"strcat", "strchr", "strstr", "exit", "abort", "assert", "puts", "fputs", "fopen", "fclose",
		"fread", "fwrite", "sizeof", "atoi", "atol", "strtol", "qsort"),
	"PHP": set("isset", "unset", "empty", "count", "strlen", "array_map", "array_filter",
		"array_keys", "array_values", "array_merge", "in_array", "implode", "explode", "sprintf",
		"printf", "echo", "print", "var_dump", "json_encode", "json_decode", "is_array",
		"is_string", "is_int", "is_null", "intval", "strval", "trim", "str_replace", "substr",
		"strpos", "preg_match", "preg_replace", "array_key_exists", "die", "exit", "define",
		"defined", "function_exists", "class_exists", "sort", "usort", "compact", "extract"),
	"Java":       set(),
	"JavaScript": jsBuiltins,
	"TypeScript": jsBuiltins,
	"TSX":        jsBuiltins,
	"Solidity": set("require", "assert", "revert", "keccak256", "sha256", "ripemd160", "ecrecover",
		"addmod", "mulmod", "selfdestruct", "blockhash", "blobhash", "gasleft", "payable", "address",
		"type"),
	"Cairo": set("assert", "panic", "panic_with_felt252", "println", "print", "format", "array",
		"write", "writeln", "consteval_int", "get_dep_component", "get_dep_component_mut"),
	"Sway":   set("require", "revert", "log", "msg_sender", "msg_amount", "msg_asset_id", "assert", "assert_eq", "assert_ne", "this_balance", "height", "timestamp"),
	"Noir":   set("assert", "assert_eq", "println", "print", "std"),
	"Circom": set("log", "assert"),
	"FunC": set("get_data", "set_data", "begin_cell", "end_cell", "begin_parse", "end_parse",
		"load_uint", "store_uint", "load_int", "store_int", "load_ref", "store_ref", "load_msg_addr",
		"store_slice", "load_coins", "store_coins", "send_raw_message", "throw", "throw_if",
		"throw_unless", "now", "my_address", "get_balance", "cell_hash", "slice_hash",
		"check_signature", "accept_message", "commit", "dump_stack", "load_bits", "store_dict",
		"load_dict", "slice_bits", "slice_refs", "slice_empty?", "null?", "touch"),
	"Tact": set("require", "sender", "min", "max", "abs", "send", "reply", "emit", "now", "myAddress",
		"myBalance", "context", "ton", "beginCell", "emptyCell", "contractAddress", "dump", "throw",
		"sha256", "checkSignature", "pow", "random", "randomInt", "address", "newAddress",
		"nativeThrowUnless", "nativeReserve", "forward", "notify", "cashback"),
	"Move": set("borrow_global", "borrow_global_mut", "move_to", "move_from", "exists", "freeze",
		"assert", "vector"),
}

func init() { builtins["C++"] = builtins["C"] }
