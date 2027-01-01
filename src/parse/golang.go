package parse

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/lake"
)

// Version is ahto's extraction version: bump it when the rows of a blob change. It is in
// parse_status.parser; the next Run parses every blob an older version parsed again and
// drops its old rows (atlas/rfc/0004, Built (Phase 3 for Go)).
const Version = 2

// TreeSitterVersion is Version for the tree-sitter languages: their rows change on their
// own, so bumping it parses only their blobs again. 3 adds symbols.name_line (the line of
// the name, after any attributes, annotations or decorators). 4 reads the calls and the
// use declarations inside a Rust macro invocation's token tree. 5 exports a Rust, Cairo or
// Noir item only when it is plain pub, not pub(crate), pub(super) or pub(in path). 6 also
// exports the items of an impl of a trait, and none inside a module that is not plain pub.
const TreeSitterVersion = 6

// RustVersion is TreeSitterVersion plus the rows only Rust changed since: 7 adds imports.kind
// (pub_use, mod, pub_mod), 8 mod_item rows and mod x; inside an inline module and #[path],
// 9 impl_path rows (impl Tr for a::S), so those changes parse Rust blobs again and no other
// language's (issue 614).
//
// 10 adds test_fn rows, the #[test] functions (issue 674), so Rust blobs parse again. 11 adds
// test_macro rows and reads the calls of a macro_rules body that writes a #[test] (issue 919).
// 12 adds test_macro_def and test_macro_call rows, the macros that write tests and each of
// their invocations with the test name it gives (issue 924). 13 reads the names of tests a macro writes in a $(...),* repetition or by
// paste ([<test_ $name>]) and the calls inside a repetition (issue 927). 14 names no test for a chunk a separator cut inside a closure or a
// generic list. 15 adds test_macro_tpl and test_macro_use rows, so an invocation in another file than the
// macro's definition can be given the test names (issue 932). 16 records a method call on a value
// (x.iter().find()) as value, not as a call of the function find of the file. 17 writes on an
// unresolved call the glob uses its scope sees (rustGlobScope). 18 writes the module of a path from
// self, super or a module of the file (rustPaths).
const RustVersion = TreeSitterVersion + 12

// TypeScriptVersion is TreeSitterVersion plus 1 for TypeScript and TSX: 7 reads `export type *
// from` as valid (issue 730), 8 adds the it() and test() titles as symbols of kind test (issue
// 674), 9 records a method call on a value as RustVersion 16 does, so only those blobs parse again.
//
// Every language records such calls that way since then. Go and the others keep their version: their
// blobs parse again with their next change, because a new version would parse every blob of a lake.
const TypeScriptVersion = TreeSitterVersion + 3

// JavaScriptVersion is TreeSitterVersion plus 2 for JavaScript: it() and test() titles, as in
// TypeScriptVersion.
const JavaScriptVersion = TreeSitterVersion + 3

// SwiftVersion is Swift's own: a change of what Swift gives raises it, so that no other
// language parses again. 8 records a call on a local value as local.
const SwiftVersion = TreeSitterVersion + 2

// DartVersion is Dart's own.
const DartVersion = TreeSitterVersion

// versionOf is the extraction version that parses lang today.
func versionOf(lang string) int {
	switch lang {
	case Language:
		return Version
	case "Rust":
		return RustVersion
	case "Swift":
		return SwiftVersion
	case "Dart":
		return DartVersion
	case "TypeScript", "TSX":
		return TypeScriptVersion
	case "JavaScript":
		return JavaScriptVersion
	}
	return TreeSitterVersion
}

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
	// TooLarge is whether the tree is over Options.MaxNodes, or its parse took more than ahto allows for one: there are no nodes then.
	TooLarge bool
}

// Options says what Go extracts.
type Options struct {
	Nodes  bool // the syntax tree
	Tables bool // symbols, imports, symbol_refs, calls and comments
	// MaxNodes is the most nodes the caller takes, 0 for any number. A larger tree is given up as early as it shows:
	// Result.TooLarge, before it is held whole.
	MaxNodes int
	clock    clock // set by parseTimely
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
	if o.MaxNodes > 0 && moreTokens(src, 4*o.MaxNodes) {
		res.TooLarge = true
		return res
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		res.Status = lake.ParseSyntaxError
		var list scanner.ErrorList
		if errors.As(err, &list) && len(list) > 0 {
			res.Errors, res.Error = len(list), errorText(list[0].Error())
		} else {
			res.Errors, res.Error = 1, errorText(err.Error())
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
	x := &extractor{src: src, base: tf.Base(), size: tf.Size(), lines: tf.Lines(), res: res, clock: o.clock}
	if o.Nodes {
		x.nodes(f, o.MaxNodes)
	}
	if o.Tables {
		x.tables(f)
		if !utf8.Valid(src) {
			x.validUTF8()
		}
	}
	res.Duration = time.Since(t0)
	return res
}

// errorText is the text of a syntax error for a row: go/parser puts the whole token it found into it.
func errorText(s string) string { return strings.ToValidUTF8(words.Clip(s, 400), "\uFFFD") }

// validUTF8 makes the names of a file that is not valid UTF-8 valid, as VARCHAR columns
// need: each run of bad bytes becomes U+FFFD. Go source is UTF-8, so only a file with
// syntax errors has such names; comments and syntax nodes keep their bytes in _raw columns.
func (x *extractor) validUTF8() {
	r := x.res
	v := func(s *string) {
		x.tick()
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
	clock clock
	rows  int64 // see row
	kept  int64 // see keep
	src   []byte
	base  int
	size  int
	lines []int
	res   *Result
	// The optional columns of the rows point into these, see slab.
	i32s slab[int32]
	strs slab[string]
	buf  []byte // scratch for a text being built
}

// slab hands out pointers to values kept in shared chunks. An optional column of a row
// is a pointer; one allocation a chunk replaces one a value (lake.Ptr), which was about
// two million small objects of tokio's parse (2026-11-30). Every pointer has a slot of
// its own, and the chunks live as long as the rows that point into them.
type slab[T any] struct {
	free []T
	next int
}

func (s *slab[T]) ptr(v T) *T {
	if len(s.free) == 0 {
		s.next = min(max(2*s.next, 8), 512)
		s.free = make([]T, s.next)
	}
	p := &s.free[0]
	*p = v
	s.free = s.free[1:]
	return p
}

// tick ends the work once the time of the source is over. Every loop calls it that a source can make long.
func (x *extractor) tick() {
	if x.clock != nil && atomic.LoadInt32(x.clock) != 0 {
		panic(overLimit{})
	}
}

// row counts one more row with n bytes of text, before it is made, and ends the work over mostRows or mostText.
func (x *extractor) row(n int) {
	if x.rows++; x.rows > mostRows(len(x.src)) {
		panic(overLimit{})
	}
	x.keep(n)
}

// keep counts n bytes of text that a row keeps.
func (x *extractor) keep(n int) {
	if x.kept += int64(n); x.kept > mostText(len(x.src)) {
		panic(overLimit{})
	}
	x.tick()
}

// mostRows and mostText are how many rows a source of n bytes may give, its syntax tree aside, and how many bytes of text
// they may keep. Of 171,000 real files in 13 languages the nearest ones took 49 % of the rows (test/cmplxdivide1.go of Go)
// and 33 % of the text (sqlite3.h) (2026-12-31).
var (
	mostRows = func(n int) int64 { return 2000 + int64(n)/4 }
	mostText = func(n int) int64 { return maxFileGlobText + 4*int64(n) }
)

func (x *extractor) i32p(v int32) *int32 { return x.i32s.ptr(v) }
func (x *extractor) strp(v string) *string {
	x.keep(len(v))
	return x.strs.ptr(v)
}

// optStr is v from the slab, or nil when it is empty, as lake.OptString.
func (x *extractor) optStr(v string) *string {
	if v == "" {
		return nil
	}
	return x.strp(v)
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

// moreTokens is whether src has more than most Go tokens. Valid Go code has at most four tokens for each node of its tree (an
// empty group, "var ();"), so a source with more than four for each node allowed has too many nodes.
func moreTokens(src []byte, most int) bool {
	if len(src) <= most {
		return false
	}
	var s scanner.Scanner
	s.Init(token.NewFileSet().AddFile("", -1, len(src)), src, nil, 0)
	for n := 0; n <= most; n++ {
		if _, tok, _ := s.Scan(); tok == token.EOF {
			return false
		}
	}
	return true
}

// goLevels is an estimate of how many levels deep the tree of src is, or most when it is more: a level takes a token, and what a
// comma or semicolon ends is not around what follows it. So it counts the tokens since the last of them, for each open bracket,
// and for good what stays open past them: a statement or a type with a body of its own, also when its brace is missing, an else
// and a label in front of another one. Behind an error go/parser may take a separator for what it misses and go one level down:
// a name behind a dot, say. So nothing ends any more behind a separator or a bracket's end that no Go file has there, and a list
// in front of a colon counts until its bracket ends, as a table's rows look the same.
// It is mostly too high, and may be too low for a form it does not know; that file then counts by its bytes alone. It reads the
// bytes itself, each once: with go/scanner it took a quarter of a parse's time (2026-12-31).
func goLevels(src []byte, most int) int {
	type open struct {
		by byte // the bracket that ends it
		n  int  // the tokens in it since its last comma or semicolon

		list  bool // behind a colon, a name and a comma
		lists int  // the colons behind such a list
	}
	opens := append(make([]open, 0, 32), open{})
	in, n, deepest := &opens[0], 0, 0
	ends := false // whether a line break behind the last token may be a semicolon
	// What the last token wants behind it: 0 nothing, 1 any other but the end of a line or a block (... and x.(type)), 2 any other,
	// 3 an opening square bracket (map), 4 a string (the dot of an import).
	wants := 0
	after := byte(0) // the last token, when it is a separator, a colon or an opening bracket
	broken := false  // whether a token stood where valid Go has none: then nothing ends any more
	var word []byte  // the last token, when it is a word and ends is true
	number := -1     // where the last number ended
	label := 0       // 1 behind a colon, 2 behind a colon and a name
	i := 0
	if bytes.HasPrefix(src, []byte("\ufeff")) { // the scanner leaves it out
		i = len("\ufeff")
	}
	for i < len(src) {
		c := src[i]
		kind := goBytes[c]
		if kind == goRune && nameEnd(src, i, true) > i {
			kind = goWord
		}
		switch kind {
		case goSpace:
			i++
			continue
		case goWord:
			from := i
			for ; i < len(src) && goBytes[src[i]] == goWord; i++ {
			}
			if i < len(src) && src[i] >= utf8.RuneSelf && c > '9' {
				i = nameEnd(src, i, c >= utf8.RuneSelf)
			}
			word, ends = src[from:i], true
			broken = broken || wants > 2
			key := word
			if c <= '9' {
				if key = nil; i == len(src) || src[i] < utf8.RuneSelf || nameEnd(src, i, true) == i {
					key = keywordBehind(word)
				}
			}
			wants, after = 0, 0
			switch string(key) {
			case "if", "for", "switch": // a semicolon may be next
				n++ // for good: it is in no bracket's count
			case "else", "interface", "select", "struct":
				n++
				wants = 2
			case "func":
				if n++; in.n > 0 { // in an expression or a type it takes twice the stack
					n++
				}
				wants = 2
			case "type":
				wants = 1
			case "map":
				wants = 3
			case "case", "chan", "const", "defer", "go", "goto", "import", "package", "range", "var":
				wants = 2
			}
			if c > '9' {
				if label == 1 {
					label = 2
				}
				if string(word) == "e" && number >= 0 && number == from-1 && src[number] == '.' {
					number = i // 1.e
				}
			} else { // a number, with others behind each i and with a name or a keyword behind the last
				number = i
				more := 1 + bytes.Count(word, []byte("i"))
				in.n += more
				n += more
			}
		case goLine:
			i++
			if ends && (word == nil || endsLine(word)) {
				label, in.list, after = 0, false, ';'
				if !broken {
					n -= in.n
					in.n = 0
				}
			}
			ends = false // of a word that ends no line the next break reads nothing again
			continue
		case goQuote:
			i = quoted(src, i)
			broken = broken || wants == 3
			word, ends, wants, after = nil, true, 0, 0
		case goEnd: // , ;
			i++
			in.list = c == ',' && (in.list || label == 2)
			broken = broken || wants > 1 || wants == 1 && c == ';' || misplaced(c, after)
			word, ends, wants, label, after = nil, false, 0, 0, c
			if !broken {
				n -= in.n
				in.n = 0
			}
			continue
		case goClose:
			i++
			broken = broken || wants > 1 || wants == 1 && c == '}' || misplaced(c, after) || c != in.by && len(opens) > 1
			word, ends, wants, after = nil, true, 0, 0
			if c == in.by && !broken { // the bracket stays a token of what it stands in
				n -= in.n + in.lists
				opens = opens[:len(opens)-1]
				in = &opens[len(opens)-1]
				continue
			}
		case goOpen:
			i++
			broken = broken || wants > 3 || wants == 3 && c != '['
			word, ends, wants, after = nil, false, 0, c
			in.n++
			n++
			if deepest = max(deepest, n); deepest >= most {
				return most
			}
			by := c + 2 // of [ and {
			if c == '(' {
				by = ')'
			}
			opens = append(opens, open{by: by})
			in = &opens[len(opens)-1]
			continue
		default:
			if c == '/' && i+1 < len(src) && (src[i+1] == '/' || src[i+1] == '*') {
				i = comment(src, i)
				continue
			}
			i++
			ends = false
			behind := wants
			broken = broken || behind > 2 || kind == goRune || kind == goNone || misplaced(c, after)
			wants = 2
			if c == '.' && (after != 0 || behind > 0 && src[i-2] != '.') && (i == len(src) || src[i] != '.' && src[i]-'0' > 9) {
				wants = 4 // no part of ... or of a number, so an import's
			}
			after = 0
			switch {
			case c == ':' || c == '.' && i-1 == number && wholeNumber(src[:number], word):
				wants = 0
			case c == '+' || c == '-' || c == '.':
				if wants == 2 && behind == 2 && endsWhole(src[:i], number) {
					wants = 0
					if c == '.' {
						wants = 1
					}
				}
			}
			switch {
			case c == ':' && (i == len(src) || src[i] != '='):
				broken = broken || behind > 0
				if label == 2 {
					n++ // for good
				} else if in.list {
					in.lists++
					n++
				}
				label, in.list, after = 1, false, c
			default:
				label = 0
			}
		}
		in.n++
		n++
		if deepest = max(deepest, n); deepest >= most {
			return most
		}
	}
	return deepest
}

// misplaced is whether valid Go never has the token c right behind after, a separator, a colon or an opening bracket; 0 is any other.
func misplaced(c, after byte) bool {
	switch c {
	case ',', '/', '%', '=', '>', '|':
		return after != 0
	case ';':
		return after == ',' || after == '(' || after == '['
	case ':':
		return after != 0 && after != '['
	case ')':
		return after == ':'
	case ']':
		return after == ';'
	}
	return false
}

// nameEnd is where the name ends that goes on at i, or when begins that starts there, with a letter that is not ASCII. It is i
// when there is none.
func nameEnd(src []byte, i int, begins bool) int {
	for i < len(src) {
		size := 1
		if goBytes[src[i]] != goWord || begins {
			var r rune
			if r, size = utf8.DecodeRune(src[i:]); r < utf8.RuneSelf || !unicode.IsLetter(r) && (begins || !unicode.IsDigit(r)) {
				break
			}
		}
		i, begins = i+size, false
	}
	return i
}

// wholeNumber is whether the word b that src ends with is a number of digits alone, which a dot behind it ends: 1.
func wholeNumber(src, b []byte) bool {
	at := len(src) - len(b)
	return b[0] <= '9' && (at == 0 || src[at-1] != '.') && endsLine(b)
}

// endsWhole is whether src ends with ++, -- or ..., which need nothing behind them. The first of their bytes may be the number's
// that ends at number, right in front of them.
func endsWhole(src []byte, number int) bool {
	n := 2
	if src[len(src)-1] == '.' {
		n = 3
	}
	at := len(src) - n
	if at < 0 || at == number || at > 0 && n == 3 && src[at-1] == '.' {
		return false
	}
	return src[at] == src[len(src)-1] && src[at+1] == src[at]
}

// The kinds of byte that goLevels tells apart. goNone is no part of Go outside a literal, nor is a goRune that begins no letter.
const (
	goNone = iota
	goSpace
	goLine
	goWord
	goQuote
	goEnd
	goOpen
	goClose
	goSign
	goRune
)

var goBytes = func() (k [256]uint8) {
	for c := range k {
		if c == '_' || '0' <= c && c <= '9' || 'a' <= c|0x20 && c|0x20 <= 'z' {
			k[c] = goWord
		} else if c >= utf8.RuneSelf {
			k[c] = goRune
		}
	}
	for kind, all := range map[uint8]string{goSpace: " \t\r", goLine: "\n", goQuote: "\"'`", goEnd: ",;", goOpen: "([{", goClose: ")]}", goSign: "+-*/%&|^<>=!~.:"} {
		for i := range len(all) {
			k[all[i]] = kind
		}
	}
	return k
}()

// keywordBehind is the keyword right behind the number at the start of the word b, or nothing.
func keywordBehind(b []byte) []byte {
	if !endsLine(b) { // not only digits
		for t := token.BREAK; t <= token.VAR; t++ {
			if k := t.String(); len(b) > len(k) && string(b[len(b)-len(k):]) == k {
				return b[len(b)-len(k):]
			}
		}
	}
	return nil
}

// endsLine is whether the word b, a name, a keyword or a number, ends a line for sure: a number does when it is only digits.
func endsLine(b []byte) bool {
	if b[0] > '9' {
		return !token.IsKeyword(string(b))
	}
	hex := len(b) > 2 && b[1] == 'x'
	if hex {
		b = b[2:]
	}
	for _, c := range b {
		if c != '_' && (c < '0' || c > '9') && (!hex || c|0x20 < 'a' || c|0x20 > 'f') {
			return false
		}
	}
	return true
}

// quoted is where the literal ends that starts at i: a string and a character end with their line at the latest.
func quoted(src []byte, i int) int {
	q := src[i]
	if q == '`' {
		if n := bytes.IndexByte(src[i+1:], q); n >= 0 {
			return i + n + 2
		}
		return len(src)
	}
	for i++; i < len(src) && src[i] != '\n'; i++ {
		switch src[i] {
		case q:
			return i + 1
		case '\\':
			if i+1 < len(src) && src[i+1] != '\n' {
				i++
			}
		}
	}
	return i
}

// comment is where the comment ends that starts at i, before its line break.
func comment(src []byte, i int) int {
	end, more := "\n", 0
	if src[i+1] == '*' {
		end, more = "*/", 2
	}
	if n := bytes.Index(src[i+2:], []byte(end)); n >= 0 {
		return i + 2 + n + more
	}
	return len(src)
}

// nodes walks the tree in preorder, as ast.Inspect visits it. Over most nodes (0: any number) it keeps none.
func (x *extractor) nodes(f *ast.File, most int) {
	var stack []int32
	out := make([]Node, 0, len(x.src)/7)
	ast.Inspect(f, func(n ast.Node) bool {
		x.tick()
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if most > 0 && len(out) >= most {
			x.res.TooLarge = true
			return false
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
	if !x.res.TooLarge {
		x.res.Nodes = out
	}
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
			x.row(0)
			a, b := x.off(c.Pos()), x.off(c.End())
			row := lake.CommentRow{
				Idx: i32(len(x.res.Comments)), Kind: "line", StartByte: a, EndByte: b,
				StartLine: x.line(a), EndLine: x.line(max(a, b-1)),
				Directive: directive.MatchString(c.Text),
			}
			if strings.HasPrefix(c.Text, "/*") {
				row.Kind = "block"
			}
			row.Text, row.TextRaw = lake.TextOf(x.strp(c.Text))
			if isDoc {
				row.SymbolIdx = x.i32p(sym)
			}
			x.res.Comments = append(x.res.Comments, row)
		}
	}
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// appendCollapse appends b with every run of white space as one space and none at the ends.
func appendCollapse(out, b []byte) []byte {
	space, seen := false, false
	for _, c := range b {
		if isSpace(c) {
			space = seen
			continue
		}
		if space {
			out = append(out, ' ')
			space = false
		}
		out = append(out, c)
		seen = true
	}
	return out
}

// collapsed is b collapsed as appendCollapse does, or nil when that leaves nothing.
func (x *extractor) collapsed(b []byte) *string {
	x.buf = appendCollapse(x.buf[:0], b)
	return x.optStr(string(x.buf))
}

// bodyHash is the FNV-1a hash of b collapsed as appendCollapse does, in hex. It hashes as
// it collapses, so the body is not copied.
func (x *extractor) bodyHash(b []byte) *string {
	if len(b) == 0 {
		return nil
	}
	const offset64, prime64 = 14695981039346656037, 1099511628211
	h := uint64(offset64)
	space, seen := false, false
	for _, c := range b {
		if isSpace(c) {
			space = seen
			continue
		}
		if space {
			h = (h ^ ' ') * prime64
			space = false
		}
		h = (h ^ uint64(c)) * prime64
		seen = true
	}
	var out [16]byte
	for i := len(out) - 1; i >= 0; i-- {
		out[i] = "0123456789abcdef"[h&15]
		h >>= 4
	}
	return x.strp(string(out[:]))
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
