//go:build cgo

package parse

import (
	"bytes"
	"fmt"
	"path"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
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
			g.parser = core + " " + path.Base(spec.module) + " " + v + " v" + fmt.Sprint(versionOf(spec.name))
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
	at             int32 // its place among the children of parent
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
	class     bool   // in a class, struct or impl body: functions are methods
	iface     bool   // in an interface or trait body
	hidden    bool   // in a Rust or Cairo module that is not plain pub: nothing inside is exported
	mod       string // the path of the inline Rust or Cairo module (a::b), to match a pub use against
	traitImpl bool   // in an impl of a trait: its items carry no visibility and take the trait's
	pubCases  bool   // in a public Swift enum: its cases are public, its other members are not
	fn        int32
	top       int32
	scope     *tsn // the outermost declaration around that can hold locals (Swift and Dart, for declared)
}

type rawCall struct {
	row       int
	callee    string
	qual      string
	hasQual   bool
	container string
	// mod, fn, path and macro are what a Rust glob use is read by (rustGlobScope): the
	// inline module and function the call is in, whether its qualifier is written with ::,
	// and whether no glob may answer it (a macro invocation).
	mod         string
	fn          int32
	path, macro bool
	// local is whether the qualifier starts with a local value (Swift, see swiftLocal).
	local bool
}

type rawRef struct {
	row  int
	qual string
	mod  string // the inline Rust module it is in
}

// memberKey is a name declared inside a container, such as a method of a type.
type memberKey struct{ container, name string }

// tsx turns one tree into rows.
type tsx struct {
	pathsText int  // bytes of the paths join wrote
	lostUse   bool // imp left out an import since rustAddGlobs last looked
	lang      string
	src       []byte
	str       string // src as a string, to cut texts from
	x         *extractor
	res       *Result
	visit     func(t *tsx, n *tsn, c tctx) (tctx, bool)
	syms      map[string]int32
	methods   map[memberKey]int32
	imports   map[string]string
	comments  []*tsn
	declAt    []*tsn // the node each symbol was declared by
	calls     []rawCall
	refs      []rawRef
	// pubUse and hiddenPub tie a Rust pub use back to an item in a private module
	// (rustReexport).
	pubUse    []lake.ImportRow
	hiddenPub []hiddenItem
	// testMacros are the macro_rules macros of the file that write tests, by name (issue 924).
	testMacros map[string]*testMacro
	// globs are the glob uses of a Rust file, childMods the modules it declares at its top.
	globs     []rustGlob
	childMods map[string]bool
	topUses   []string // the names the uses at the top of a Rust file bring in, but from crate
	// macroTpl are the name templates of the test fns the rule being read writes, in order.
	macroTpl []nameTpl
	hashed   int // the bytes of the bodies hashed so far
	// localNames are the locals and parameters of a declaration (see declared).
	localNames map[*tsn]map[string]bool
	// swiftLocals are the local values of a declaration, each with where it is seen (see swiftLocal).
	swiftLocals map[*tsn]map[string][]span
}

// maxHashed is how many bytes of bodies a source of n bytes may have hashed: 64 levels of
// nesting over the whole of it.
func maxHashed(n int) int { return 64*n + 1<<16 }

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
	in := src // what the grammar reads; every position stays one of src
	if lang == "Swift" {
		var ok bool
		if in, ok = swiftInput(src); !ok {
			res.Status, res.Errors, res.Error = lake.ParseSyntaxError, 1, "a zero byte in the source"
			res.Duration = time.Since(t0)
			return res
		}
	}
	p := g.get()
	if p == nil {
		return nil
	}
	runtime.LockOSThread() // for giveBack
	defer runtime.UnlockOSThread()
	tree := parseSource(p, in, o.MaxNodes, o.clock)
	if tree == nil {
		p.Close()
		giveBack()
		return stopped(o, t0)
	}
	g.put(p)
	hasErr := tree.RootNode().HasError()
	tt := copyTree(g, tree, hasErr, int32(len(src)), o.MaxNodes, o.clock) //nolint:gosec // G115: len(src) <= MaxSource
	if tt == nil {
		return stopped(o, t0)
	}
	defer tt.put()
	top := tt.top
	top.start, top.end = 0, i32(len(src))
	// str is the source as one string: a name or a text is cut from it rather than copied
	// out one by one, which was millions of small allocations for tokio (2026-11-30).
	str := string(src)

	x := &extractor{src: src, lines: lineStarts(src), res: res, clock: o.clock}
	if hasErr {
		var first *tsn
		var count, skipped int
		var each func(n *tsn)
		each = func(n *tsn) {
			x.tick()
			if n.kind == "ERROR" && isExportTypeStar(n) {
				skipped++
			} else if n.kind == "ERROR" || n.missing {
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
		// A tree whose only errors are the `export type *` form is a valid file.
		if first != nil || skipped == 0 {
			res.Status = lake.ParseSyntaxError
			res.Errors = max(count, 1)
			res.Error = "syntax error"
		}
		if first != nil {
			res.Error = fmt.Sprintf("line %d: syntax error", x.line(first.start))
			if first.missing {
				res.Error = fmt.Sprintf("line %d: missing %s", x.line(first.start), first.kind)
			}
		}
	}
	if o.Nodes {
		tsNodes(x, top, str, tt.named)
	}
	if o.Tables {
		t := &tsx{lang: lang, src: src, str: str, x: x, res: res, visit: g.visit,
			syms: map[string]int32{}, methods: map[memberKey]int32{}, imports: map[string]string{}}
		t.walk(top, tctx{fn: -1, top: -1})
		t.finish()
		if !utf8.Valid(src) {
			x.validUTF8()
		}
	}
	res.Error = errorText(res.Error)
	res.Duration = time.Since(t0)
	return res
}

// copyTree copies the tree under root into tsn nodes. tree-sitter writes the whole tree
// into flat records in one cgo call (flatten); reading it node by node through a cursor
// took about ten cgo calls a node, tens of millions for tokio, and was the biggest part
// of a parse's CPU (2026-11-29). The nodes and kids lists are cut from one slice each, a
// kids list at its exact length: one allocation per node, with kids grown by append, held
// 200 MB for a 3 MB C file of two million nodes (2026-11-29). The two slices come from
// tsTrees and go back after the parse: made anew, they were 3.5 GB of the 14 GB a tokio
// parse allocated (2026-11-30). It is nil when stop was set
// or the tree has more than most named nodes (0: any number).
// It closes tree as soon as the records are made, so that the two trees are not held together.
func copyTree(g *grammar, tree *ts.Tree, hasErr bool, size int32, most int, stop *int32) *tsTree {
	recs, buf := flatten(tree.RootNode(), hasErr, stop)
	tree.Close()
	giveBack()
	defer putRecs(buf)
	if recs == nil || most > 0 && moreNamed(recs, most) {
		return nil
	}
	tt := tsTrees.Get().(*tsTree)
	tt.named = 0
	nodes, ptrs := grow(tt.nodes, len(recs)), grow(tt.ptrs, len(recs)-1)
	tt.nodes, tt.ptrs = nodes, ptrs
	for i := range recs {
		r := &recs[i]
		k := &nodes[i]
		// Every field is set, as a reused node holds the last parse's values.
		*k = tsn{kind: g.kind(r.symbol), named: r.named != 0, missing: r.missing != 0}
		if fid := int(r.field); fid > 0 && fid < len(g.fields) {
			k.field = g.fields[fid]
		}
		if k.named {
			tt.named++
		}
		k.start, k.end = min(int32(r.start), size), min(int32(r.end), size) //nolint:gosec // G115: offsets within the blob
		if k.end < k.start {
			k.end = k.start
		}
		if r.kids > 0 {
			k.kids, ptrs = ptrs[:0:r.kids], ptrs[r.kids:]
		}
		if i > 0 {
			p := &nodes[r.parent]
			k.parent, k.at = p, int32(len(p.kids)) //nolint:gosec // G115: at most one node a byte
			p.kids = append(p.kids, k)
		}
	}
	tt.top = &nodes[0]
	return tt
}

// moreNamed is whether more than most of recs are named nodes, the ones that Result.Nodes holds.
func moreNamed(recs []tsRec, most int) bool {
	n := 0
	for i := range recs {
		n += int(recs[i].named)
	}
	return n > most
}

// tsTree is the Go copy of one tree. No Result field points into it, so its slices are
// reused once the parse is done.
type tsTree struct {
	top   *tsn
	nodes []tsn
	ptrs  []*tsn
	named int // named nodes, the most tsNodes writes
}

// tsTrees keeps small trees between parses, like tsRecs: a big one goes back to the GC.
var tsTrees = sync.Pool{New: func() any { return new(tsTree) }}

// tsTreeKeep is the most nodes a kept tree has. A node is 80 bytes and a pool holds up to
// two trees per P, so at 1 << 16 they were about 40 MB more live heap for tokio, whose
// files average 1,400 nodes (2026-11-30).
const tsTreeKeep = 1 << 14

func (tt *tsTree) put() {
	if cap(tt.nodes) <= tsTreeKeep {
		tt.top = nil
		tsTrees.Put(tt)
	}
}

// grow is s at length n, reusing its array when it is big enough.
func grow[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n)
	}
	return s[:n]
}

// kind is the name of node symbol id, as ts.Node.Kind gives it: the grammar's names, and
// tree-sitter's two built-in error symbols past them.
func (g *grammar) kind(id uint16) string {
	switch {
	case int(id) < len(g.kinds):
		return g.kinds[id]
	case id == 0xFFFF:
		return "ERROR"
	case id == 0xFFFE:
		return "_ERROR"
	}
	return ""
}

// lineStarts is the offset of every line's first byte, as token.File.Lines gives them.
func lineStarts(src []byte) []int {
	out := make([]int, 1, bytes.Count(src, newline)+1)
	for i, c := range src {
		if c == '\n' && i+1 < len(src) {
			out = append(out, i+1)
		}
	}
	return out
}

// tsNodes writes the named nodes in preorder. A leaf's name is its text; a node with an
// operator field names the operator. named is the tree's count of named nodes, so out is
// made once: from len(src)/8 it grew by append, 2.1 GB for tokio (2026-11-30).
func tsNodes(x *extractor, root *tsn, str string, named int) {
	out := make([]Node, 0, named)
	var walk func(n *tsn, parent, depth int32)
	walk = func(n *tsn, parent, depth int32) {
		if !n.named {
			return
		}
		x.tick()
		nd := Node{Kind: n.kind, Parent: parent, Depth: depth, Start: n.start, End: n.end}
		if len(n.kids) == 0 {
			nd.Name, nd.HasName = str[n.start:n.end], true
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

// addImport adds r as the next row of imports.
func (t *tsx) addImport(r lake.ImportRow) {
	t.x.row(len(r.Path) + len(r.Name))
	r.Idx = i32(len(t.res.Imports))
	t.res.Imports = append(t.res.Imports, r)
}

func (t *tsx) text(n *tsn) string {
	if n == nil {
		return ""
	}
	t.x.tick()
	// Some grammars (Circom) put the space before a name inside the name node.
	return strings.TrimSpace(t.str[n.start:n.end])
}

func (t *tsx) walk(n *tsn, c tctx) {
	t.x.tick()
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
	if kind == "test" {
		nm = unquote(nm)
	}
	if nm == "" {
		return -1
	}
	x := t.x
	x.row(len(nm))
	a, b := decl.start, decl.end
	idx := i32(len(t.res.Symbols))
	row := lake.SymbolRow{
		Idx: idx, Kind: kind, Name: nm, StartByte: a, EndByte: b,
		StartLine: x.line(a), EndLine: x.line(max(a, b-1)), NameStartByte: name.start, NameLine: x.line(name.start), Exported: exported,
	}
	if container != "" {
		row.Container = x.strp(container)
	}
	if sig != nil {
		end := sig.end
		if sigEnd != nil && sigEnd.end > end {
			end = sigEnd.end
		}
		row.Signature = x.collapsed(t.src[sig.start:end])
	}
	if body != nil {
		// Each level of nesting hashes what is in it again; past maxHashed, deeper than any
		// real code, a symbol has no hash.
		if t.hashed += int(body.end - body.start); t.hashed <= maxHashed(len(t.src)) {
			row.BodyHash = x.bodyHash(t.src[body.start:body.end])
		}
	}
	t.res.Symbols = append(t.res.Symbols, row)
	t.declAt = append(t.declAt, decl)
	if container != "" {
		if _, ok := t.methods[memberKey{container, nm}]; !ok {
			t.methods[memberKey{container, nm}] = idx
		}
	} else if _, ok := t.syms[nm]; !ok && kind != "test" { // a title names no function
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

// A path is written out for each name under it, so the length of one and of all together are limited.
// No real file (of 181,130 of published crates) reaches either limit.
const (
	maxPath      = 4096    // bytes of one module path that is kept
	maxPathsText = 1 << 20 // bytes of all paths written out for a file, besides
	maxPathsOf   = 16      // this many times its size
)

// noPath stands for a path over a limit. What takes a path leaves out one that long.
var noPath = strings.Repeat("?", maxPath+1)

// join is the path b under a, or noPath over a limit.
func (t *tsx) join(a, sep, b string) string {
	switch {
	case a == "":
		return b
	case b == "" || len(a) > maxPath:
		return a
	}
	n := len(a) + len(sep) + len(b)
	if t.pathsText += n; n > maxPath || t.pathsText > maxPathsText+maxPathsOf*len(t.src) {
		return noPath
	}
	return a + sep + b
}

// member is the path of a name that a JavaScript, TypeScript or Solidity file imports from the module p.
func (t *tsx) member(p, name string) string {
	if p == "" {
		return "#" + name
	}
	return t.join(p, "#", name)
}

// imp adds an import binding name to path. A path over maxPath is no import, but that there was one is
// kept in mind: which name a Rust scope binds, or which globs it sees, is then not known (rustGlobScope).
func (t *tsx) imp(n *tsn, path, alias, name string) {
	if len(path) > maxPath {
		t.lostUse = true
		return
	}
	if path == "" && name == "" {
		return
	}
	a := n.start
	row := lake.ImportRow{Path: path, Name: name, StartByte: a, EndByte: n.end, StartLine: t.x.line(a)}
	if alias != "" {
		row.Alias = t.x.strp(alias)
	}
	t.addImport(row)
	if name != "" && name != "*" && name != "_" {
		if _, ok := t.imports[name]; !ok {
			t.imports[name] = path
		}
	}
}

// onValue is the resolution of a method call on a value that has no plain name.
const onValue = "value"

// call adds a call of n. callee is the called name, qual the name or path written before
// it, kept only when it is a plain name or path. Anything else before it (f().x(), a[0].x(),
// "s".x()) makes the call one on a value: the name alone says nothing about what is called, so
// finish leaves it unresolved.
func (t *tsx) call(n *tsn, callee, qual string, args int32, c tctx) {
	a := n.start
	row := lake.CallRow{
		Idx: i32(len(t.res.Calls)), Callee: callee, Resolution: "none", Args: args,
		StartByte: a, EndByte: n.end, StartLine: t.x.line(a),
	}
	if c.fn >= 0 {
		row.CallerIdx = t.x.i32p(c.fn)
	}
	rc := rawCall{row: len(t.res.Calls), callee: callee, container: c.container, mod: c.mod, fn: c.fn}
	if simpleName(qual) {
		row.Qualifier = t.x.strp(qual)
		rc.qual, rc.hasQual = qual, true
	} else if qual != "" {
		row.Resolution = onValue
	}
	t.x.row(len(row.Callee))
	t.res.Calls = append(t.res.Calls, row)
	t.calls = append(t.calls, rc)
}

// capitalised is whether s is written as a type: a capital letter after any underscores.
func capitalised(s string) bool {
	s = strings.TrimLeft(s, "_")
	return s != "" && s[0] >= 'A' && s[0] <= 'Z'
}

// declared is whether name is a local or a parameter of the declaration top, the scope of a tctx:
// nil outside of one. A declaration's names are read once.
func (t *tsx) declared(top *tsn, name string) bool {
	if top == nil {
		return false
	}
	names, ok := t.localNames[top]
	if !ok {
		names = map[string]bool{}
		var read func(*tsn)
		read = func(k *tsn) {
			// Dart gives an untyped parameter, as in (x) => x, no field name.
			bare := k.kind == "identifier" && k.field == "" && k.parent != nil && k.parent.kind == "formal_parameter"
			if bare || (k.field == "name" || k.field == "bound_identifier") && (k.kind == "identifier" || k.kind == "simple_identifier") {
				names[t.text(k)] = true
			}
			for _, kid := range k.kids {
				read(kid)
			}
		}
		read(top)
		if t.localNames == nil {
			t.localNames = map[*tsn]map[string]bool{}
		}
		t.localNames[top] = names
	}
	return names[name]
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
		row.SymbolIdx = t.x.i32p(c.top)
	}
	rr := rawRef{row: len(t.res.Refs), mod: c.mod}
	if simpleName(qual) {
		row.Qualifier = t.x.strp(qual)
		rr.qual = qual
	}
	t.x.row(len(row.Name))
	t.res.Refs = append(t.res.Refs, row)
	t.refs = append(t.refs, rr)
}

// maxReceiver is the longest text before a called name that is read as a path. In a long chain
// each call has the whole chain before it, so a longer text is taken for a value unread.
const maxReceiver = 1024

// receiver is s, or the sign of a value ("().") when s is too long to be a path.
func receiver(s string) string {
	if len(s) > maxReceiver {
		return "()."
	}
	return s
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

// ownNames narrows self for a language where some of those names are plain variables, such
// as parent.
var ownNames = map[string]map[string]bool{"Swift": set("self", "Self"), "Dart": set("this")}

// ownName is whether q is how a method of lang names its own object or type.
func ownName(lang, q string) bool {
	if m := ownNames[lang]; m != nil {
		return m[q]
	}
	return self[q]
}

// finish resolves the calls and references now every symbol is known and attaches doc
// comments.
func (t *tsx) finish() {
	x := t.x
	t.rustReexport()
	t.rustChildUses()
	for _, rc := range t.calls {
		x.tick()
		row := &t.res.Calls[rc.row]
		if row.Resolution == onValue {
			continue
		}
		if !rc.hasQual {
			if idx, ok := t.methods[memberKey{rc.container, rc.callee}]; ok && rc.container != "" {
				row.Resolution, row.TargetSymbolIdx = "same_file", x.i32p(idx)
			} else if idx, ok := t.syms[rc.callee]; ok {
				row.Resolution, row.TargetSymbolIdx = "same_file", x.i32p(idx)
			} else if p, ok := t.imports[rc.callee]; ok {
				row.Resolution, row.ImportPath = "import", x.strp(p)
			} else if predeclaredIn(t.lang, rc.callee) {
				row.Resolution = "predeclared"
			}
			continue
		}
		switch {
		case rc.local:
			row.Resolution = "local"
		case rc.qual == "super" && (t.lang == "Swift" || t.lang == "Dart"):
			// The method of the parent class, not the one of the same name declared here.
		case ownName(t.lang, rc.qual):
			if idx, ok := t.methods[memberKey{rc.container, rc.callee}]; ok && rc.container != "" {
				row.Resolution, row.TargetSymbolIdx = "same_file", x.i32p(idx)
			}
		case t.imports[firstSegment(rc.qual)] != "":
			row.Resolution, row.ImportPath = "import", x.strp(t.imports[firstSegment(rc.qual)])
		default:
			if idx, ok := t.methods[memberKey{rc.qual, rc.callee}]; ok {
				row.Resolution, row.TargetSymbolIdx = "same_file", x.i32p(idx)
			}
		}
	}
	t.rustGlobScope()
	for _, rr := range t.refs {
		x.tick()
		row := &t.res.Refs[rr.row]
		switch {
		case rr.qual != "" && t.imports[firstSegment(rr.qual)] != "":
			row.Resolution, row.ImportPath = "import", x.strp(t.imports[firstSegment(rr.qual)])
		case rr.qual == "":
			if idx, ok := t.syms[row.Name]; ok {
				row.Resolution, row.TargetSymbolIdx = "same_file", x.i32p(idx)
			} else if p, ok := t.imports[row.Name]; ok {
				row.Resolution, row.ImportPath = "import", x.strp(p)
			}
		default:
			// A type declared inside another type of this file, named through it (Outer.Inner).
			if idx, ok := t.methods[memberKey{rr.qual, row.Name}]; ok {
				row.Resolution, row.TargetSymbolIdx = "same_file", x.i32p(idx)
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
	// far is the comment that was last found too far from a declaration, and farAt where
	// that one starts: the comment is too far from every later declaration too.
	far, farAt := -1, int32(0)
	for i := range t.res.Symbols {
		x.tick()
		s := &t.res.Symbols[i]
		decl := t.declAt[i]
		// The last comment that ends before the declaration.
		j := sort.Search(len(starts), func(k int) bool { return starts[k] >= decl.start }) - 1
		if j < 0 || owner[j] >= 0 || t.comments[j].end > decl.start || (j == far && decl.start >= farAt) || !t.ownLine(t.comments[j]) || !gap(between(t.comments[j], decl.start)) {
			if j >= 0 && t.comments[j].end <= decl.start && (j != far || decl.start < farAt) {
				far, farAt = j, decl.start
			}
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
		x.buf = x.buf[:0]
		for k := first; k <= j; k++ {
			owner[k] = s.Idx
			x.buf = appendDoc(x.buf, t.text(t.comments[k]))
		}
		s.Doc = x.optStr(string(bytes.TrimSpace(x.buf)))
		s.StartByte = t.comments[first].start
		s.StartLine = x.line(s.StartByte)
	}
	for i, c := range t.comments {
		a, b := c.start, c.end
		x.row(0)
		txt := t.str[a:b]
		row := lake.CommentRow{
			Idx: i32(i), Kind: "line", StartByte: a, EndByte: b,
			StartLine: x.line(a), EndLine: x.line(max(a, b-1)),
		}
		if len(txt) > 1 && txt[0] == '/' && txt[1] == '*' {
			row.Kind = "block"
		}
		row.Text, row.TextRaw = lake.TextOf(x.strp(txt))
		if owner[i] >= 0 {
			row.SymbolIdx = x.i32p(owner[i])
		}
		t.res.Comments = append(t.res.Comments, row)
	}
}

// gap is whether b, between a comment and what it documents, holds only white space and at
// most one line break per line of attributes, annotations or decorators.
func gap(b []byte) bool {
	// Text on the first line ends it here: that line may be the whole file.
	b = bytes.TrimLeftFunc(b, func(r rune) bool { return r != '\n' && unicode.IsSpace(r) })
	if len(b) > 0 && b[0] != '\n' {
		return false
	}
	_, rest, more := bytes.Cut(b, newline)
	var l []byte
	// Every line but the first and the last.
	for more {
		l, rest, more = bytes.Cut(rest, newline)
		if !more {
			break
		}
		l = bytes.TrimSpace(l)
		if !bytes.HasPrefix(l, []byte("#[")) && !bytes.HasPrefix(l, []byte("@")) && !bytes.HasPrefix(l, []byte("#![")) {
			return false
		}
	}
	return true
}

var newline = []byte("\n")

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

// appendDoc appends the lines of comment c without its markers, each line with a line
// break after it.
func appendDoc(buf []byte, c string) []byte {
	if strings.HasPrefix(c, "/*") {
		c = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(c, "/**"), "/*!"), "/*")
		c = strings.TrimSuffix(c, "*/")
		for {
			l, rest, more := strings.Cut(c, "\n")
			l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "*"))
			buf = append(append(buf, l...), '\n')
			if !more {
				return buf
			}
			c = rest
		}
	}
	for _, p := range []string{"///", "//!", "//", ";;", "#"} {
		if strings.HasPrefix(c, p) {
			c = c[len(p):]
			break
		}
	}
	return append(append(buf, strings.TrimSpace(c)...), '\n')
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
		return t.x.optStr(strings.TrimSpace(t.text(c)))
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
	"Java": set(),
	"Swift": set("print", "debugPrint", "dump", "fatalError", "precondition", "preconditionFailure", "assert",
		"assertionFailure", "min", "max", "abs", "zip", "stride", "swap", "type", "repeatElement", "numericCast",
		"String", "Int", "UInt", "Double", "Float", "Bool", "Array", "Dictionary", "Set", "Optional",
		"expect", "require", "selector", "keyPath", "available", "warning", "error", "Preview", "withAnimation",
		"XCTAssert", "XCTAssertEqual", "XCTAssertNotEqual", "XCTAssertTrue", "XCTAssertFalse", "XCTAssertNil",
		"XCTAssertNotNil", "XCTAssertThrowsError", "XCTAssertNoThrow", "XCTUnwrap", "XCTFail"),
	"Dart": set("print", "identical", "identityHashCode", "String", "int", "double", "bool", "List", "Map",
		"Set", "Future", "Stream", "Duration", "DateTime", "Uri", "RegExp", "Object", "Exception", "StateError",
		"ArgumentError", "test", "group", "setUp", "tearDown", "setUpAll", "tearDownAll", "testWidgets", "expect",
		"expectLater", "fail"),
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

// isExportTypeStar: tree-sitter-typescript v0.23.2, still the latest release on 2026-12-04,
// has no rule for TypeScript 5.0 `export type * from "m"` and `export type * as ns from "m"`
// (upstream issue 348). It parses them as an export_statement with an ERROR node that holds
// only the `type` keyword, followed by `*` or a namespace_export and the from clause. That
// ERROR is not a syntax error of the file.
func isExportTypeStar(n *tsn) bool {
	if n.kind != "ERROR" || len(n.kids) != 1 || n.kids[0].kind != "type" || n.parent == nil || n.parent.kind != "export_statement" {
		return false
	}
	next := n.parent.kids[n.at+1:]
	return len(next) > 0 && (next[0].kind == "*" || next[0].kind == "namespace_export")
}
