package parse

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/inorbithr/ahto/src/lake"
)

// nested is a Go source of n levels, in several forms.
func nested(n int) map[string][]byte {
	form := func(before, level, in, after string) []byte {
		return []byte("package a\n\n" + before + strings.Repeat(level, n) + in + strings.Repeat(after, n) + "\n")
	}
	return map[string][]byte{
		"groups":     form("var x = ", "(", "1", ")"),
		"types":      form("var x ", "[]", "int", ""),
		"calls":      form("var x = ", "f(", "1", ")"),
		"sums":       form("var x = 1", "+1", "", ""),
		"chain":      form("var x = a", ".b()", "", ""),
		"signs":      form("var x = ", "!", "a", ""),
		"blocks":     form("func f() ", "{", "", "}"),
		"functions":  form("var x = ", "func(){ _ = ", "1", "}"),
		"structs":    form("type T ", "struct{ a ", "int", "}"),
		"else":       form("func f() { ", "if a; b {} else ", "{} }", ""),
		"labels":     form("func f() { ", "a: b: c: for a; b; c { ", "", "}"),
		"no braces":  form("func f() { ", "if a; b; for c; d; ", "", ""),
		"lists":      form("func f() { ", "a, b:\n", "}", ""),
		"dots":       form("var x = a", ".;", "", ""),
		"maps":       form("var x ", "map,", "int", ""),
		"arrows":     form("var x ", "<-,", "int", ""),
		"names":      form("func f() { ", "é, 1: ", "}", ""),
		"commas":     form("var x = ", "(]) 1,, type", "", ""),
		"colons":     form("var x = T{ ", "a{f;:}\n//line x.go:1\n", "", ""),
		"signs left": form("var x = ", "(?)\n", "", ""),
		"channels":   form("var x ", "chan func a; ", "int", ""),
	}
}

// The levels counted before the parse are no fewer than these forms have, and a source that is only long counts by its bytes.
func TestGoLevels(t *testing.T) {
	const n = 3000
	for form, src := range nested(n) {
		if got := goLevels(src, 1<<20); got < n || got > 8*n {
			t.Errorf("%s: %d levels counted, it has %d", form, got, n)
		}
		if got := goLevels(src, 100); got != 100 {
			t.Errorf("%s: counted on to %d, past the most asked for", form, got)
		}
	}
	for form, src := range map[string]string{
		"a table":       "var x = []int{" + strings.Repeat("1, 2, {3, 4},\n", n) + "}",
		"functions":     strings.Repeat("func f(a int) int { return g(a, b.c()) }\n", n),
		"brackets left": strings.Repeat(")\n", n),
		"a comment":     "/* " + strings.Repeat("(", n) + " */",
		"numbers":       strings.Repeat("var x, y = map /* a */ /* b */ // c\n[string]float64{\"a\": 1., \"b\": .5}, [...]int{1}\n", n),
		"names":         strings.Repeat("func f() { é := 1\n\té++ }\n", n),
	} {
		if got := goLevels([]byte("package a\n\n"+src+"\n"), 1<<20); got > max(20, len(src)/levelBytes) {
			t.Errorf("%s: %d levels", form, got)
		}
	}
}

// Labels stand in each other however the statement behind them goes on.
func TestGoLevelsOfLabels(t *testing.T) {
	src := "package a\n\nfunc f() { " + strings.Repeat(strings.Repeat("a: ", 100)+"for a; b, c = d, e; f { ", 50)
	if got := goLevels([]byte(src), 1<<20); got < 50*100 {
		t.Errorf("%d levels counted, it has over %d", got, 50*100)
	}
}

// The count reads each byte once: a source 64 times as long takes about 64 times as long, whatever ends its lines, and not 4096 times.
func TestGoLevelsReadsOnce(t *testing.T) {
	kinds := map[string]func(n int) string{
		"a word that ends no line": func(n int) string { return strings.Repeat("1", n) + "z" + strings.Repeat("\n", n) },
		"open quotes":              func(n int) string { return strings.Repeat("\"\\\n'", n/2) },
		"spaces":                   func(n int) string { return "a" + strings.Repeat(" \n", n) },
		"open brackets":            func(n int) string { return strings.Repeat("([{", n/2) + strings.Repeat("\n)", n/2) },
	}
	each := []string{"1", "0x1", "a", "é", " ", "\n", "\"", "'", "`", ".", "+", "-", ":", ",", ";", "/", "(", ")", "[", "]", "{", "}", "map ", "func ", "1.e", "+-.:", "用map", "é1", "…func ", "٣", "…", "\xff"}
	for _, a := range each { // many of one, then many of another
		for _, b := range each {
			kinds[fmt.Sprintf("%q, then %q", a, b)] = func(n int) string {
				return strings.Repeat(a, n/len(a)) + strings.Repeat(b, n/len(b))
			}
		}
	}
	pieces := []string{"//", "/*", "//\n/", "else ", "return ", "1else ", "a:", "0x1", "1i"}
	for c := range 256 {
		pieces = append(pieces, string([]byte{byte(c)}))
	}
	for _, p := range pieces { // many of each, with as many line breaks behind them
		kinds[fmt.Sprintf("%q", p)] = func(n int) string { return strings.Repeat(p, n) + strings.Repeat("\n", n) }
	}
	took := func(b []byte) time.Duration {
		at := time.Now()
		goLevels(b, 1<<30)
		return time.Since(at)
	}
	for what, src := range kinds {
		small, large := []byte(src(4<<10)), []byte(src(64<<10))
		one, all := min(took(small), took(small)), took(large)
		look := func(looks int, slow func() bool) bool {
			for n := 0; n < looks && slow(); n++ {
				one, all = min(one, took(small)), min(all, took(large))
			}
			return slow()
		}
		if !look(2, func() bool { return all > 60*one+time.Millisecond }) {
			continue
		}
		// Many open brackets need fresh memory for their list, and that alone took 66 times as long on a busy runner (2027-01-01).
		// Over a wider span it is far from what a form takes that is read again and again. One that is slow already needs no second look.
		if all < time.Second {
			large = []byte(src(256 << 10))
			all = took(large)
			if !look(4, func() bool { return all > 1000*one }) {
				continue
			}
		}
		t.Fatalf("%s: %v, and %v for %d times as much", what, one, all, len(large)/len(small))
	}
}

// A deep source waits for its turn however few bytes it has, a flat one of the same size does not. Not parallel: it holds the turns.
func TestDeepSourceWaits(t *testing.T) {
	most, turns := sourcesAtOnce, sourceTurns
	t.Cleanup(func() { sourcesAtOnce, sourceTurns = most, turns })
	const together = 256 << 10
	sourcesAtOnce, sourceTurns = together, semaphore.NewWeighted(together)
	if !sourceTurns.TryAcquire(together / 2) {
		t.Fatal("a source is in work")
	}
	parse := func(src []byte) (*Result, error) {
		return parseWait(t.Context(), 100*time.Millisecond, Language, src, Options{Tables: true})
	}
	for form, src := range nested(10_000) {
		if len(src) > freeSource {
			src = nested(5500)[form]
		}
		if r, err := parse(src); r != nil || err == nil {
			t.Errorf("%s, %d bytes: parsed beside another source", form, len(src))
		}
	}
	flat := []byte("package a\n\nvar x = []int{" + strings.Repeat("1,", 10_000) + "}\n")
	if r, err := parse(flat); err != nil || r.Status != lake.ParseOK {
		t.Errorf("a flat source of %d bytes: %v", len(flat), err)
	}
	sourceTurns.Release(together / 2)
	if r, err := parse(nested(10_000)["groups"]); err != nil || r.Status != lake.ParseOK {
		t.Errorf("with a turn: %v", err)
	}
	if !sourceTurns.TryAcquire(together) {
		t.Error("a turn was not given back")
	}
}

// The stack of a deep source is gone soon after its parse: the goroutine that asked for it keeps none of it. No collection runs
// meanwhile, as one keeps an ended stack until it is over and halves an idle one. Not parallel: it reads the stacks of the whole
// program.
func TestDeepStackEnds(t *testing.T) {
	stacks := func() uint64 {
		s := []metrics.Sample{{Name: "/memory/classes/heap/stacks:bytes"}}
		metrics.Read(s)
		return s[0].Value.Uint64()
	}
	runtime.GC()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	src := nested(20_000)["groups"]
	before := stacks()
	if r := Parse(Language, src, Options{Tables: true}); r.Status != lake.ParseOK {
		t.Fatalf("%s: %s", r.Status, r.Error)
	}
	after := stacks()
	for end := time.Now().Add(5 * time.Second); after > before+4<<20 && time.Now().Before(end); after = stacks() {
		time.Sleep(time.Millisecond)
	}
	if after > before+4<<20 {
		t.Errorf("%d MB of stack are left after a source of 20,000 levels", (after-before)>>20)
	}
}

// scannedLevels is what goLevels counts, with the scanner that go/parser uses.
func scannedLevels(src []byte) int {
	type open struct {
		by token.Token // the token that ends it
		n  int         // the tokens in it since its last comma or semicolon

		list  bool // behind a colon, a name and a comma
		lists int  // the colons behind such a list
	}
	var s scanner.Scanner
	s.Init(token.NewFileSet().AddFile("", -1, len(src)), src, nil, 0)
	opens := append(make([]open, 0, 32), open{by: token.EOF})
	n, deepest, broken := 0, 0, false
	var last [2]token.Token
	for {
		_, tok, _ := s.Scan()
		named := last[0] == token.COLON && last[1] == token.IDENT
		label := tok == token.COLON && named
		in := &opens[len(opens)-1]
		switch tok {
		case token.COMMA, token.SEMICOLON, token.RPAREN, token.RBRACK, token.RBRACE:
			switch l := last[1]; l {
			case token.INC, token.DEC, token.COMMA, token.SEMICOLON, token.COLON, token.LPAREN, token.LBRACK, token.LBRACE, token.RPAREN, token.RBRACK, token.RBRACE:
			case token.ELLIPSIS, token.TYPE:
				broken = broken || tok == token.SEMICOLON || tok == token.RBRACE
			default:
				broken = broken || l.IsOperator() || l == token.MAP || l == token.CHAN
			}
		}
		last[0], last[1] = last[1], tok
		switch {
		case tok == token.EOF:
			return deepest
		case tok == token.COMMA || tok == token.SEMICOLON:
			in.list = tok == token.COMMA && (in.list || named)
			if !broken {
				n -= in.n
				in.n = 0
			}
			continue
		case tok == in.by && !broken: // the bracket stays a token of what it stands in
			n -= in.n + in.lists
			opens = opens[:len(opens)-1]
			continue
		case tok == token.COLON:
			if in.list && !label {
				in.lists++
				n++
			}
			in.list = false
		}
		in.n++
		n++
		switch tok {
		case token.IF, token.ELSE, token.FOR, token.SWITCH, token.SELECT, token.FUNC, token.STRUCT, token.INTERFACE:
			n++
		}
		if label {
			n++
		}
		deepest = max(deepest, n)
		switch tok {
		case token.LPAREN:
			opens = append(opens, open{by: token.RPAREN})
		case token.LBRACK:
			opens = append(opens, open{by: token.RBRACK})
		case token.LBRACE:
			opens = append(opens, open{by: token.RBRACE})
		}
	}
}

// No form of valid Go makes the plain lines behind it count for more than their bytes.
func TestGoLevelsOfValidGo(t *testing.T) {
	forms := []string{
		"x++", "x--", "x++; y--", "{ x++ }", "for ;; x++ { }", "for i := 0; i < 3; i++ { }", "f(x...)", "f(a[1]...)", "f(x..., )",
		"f(g()...)", "f([]int{1}...)", "_ = [...]int{1.}", "_ = f(1.)", "_ = f(1., 2.)", "_ = 1.;",
		"_ = []float64{1., .5, 0x1.p3, 1.e3, 1e+3, 1.e+3, 0x1p-2, 1_0.}", "_ = 1.e3 + 2", "_ = 1i", "_ = x[1:]", "_ = x[:]",
		"_ = x[:n:m]", "_ = x[a+1:]", "switch y := x.(type) { case int, *T: }", "switch x.(type) { case nil: default: }",
		"switch { case a: ; default: }", "switch { default: }", "select { case <-c: case v := <-c: _ = v; case c <- 1: default: }",
		"select { }", "for { }", "for range c { }", "for range 10 { break }", "L: for { continue L }", "L: { goto L }",
		"{ goto L; L: }", "go f()", "defer func() { }()", "var a, b int", "const c, d = 1, 2", "var ( )", "type ( )", "const ( )",
		"type A = B", "type A struct { }", "type A interface { ~int | ~string; m() }",
		"type A[P any, Q interface{ ~[]P }] struct { P; *Q }", "var c <-chan int", "var c chan<- int", "var c chan (<-chan int)",
		"var c [](chan int)", "var m map[string]map[int]chan struct{}", "var m map /* k */ [string]int",
		"var m map // k\n[string]int", "var f func(...int) (a, b int)", "var f func(int, ...string)", "var f func()",
		"_ = func() { }", "_ = a &^ b", "a &^= b", "a <<= 1", "_ = -(-a)", "_ = - -a", "_ = a - -b", "_ = a + +b", "_ = *p",
		"_ = **p", "_ = (*T)(nil)", "_ = &T{A: a, B: b}", "_ = T{A: a, B: b, C: c}", "_ = map[K]V{a: b, c: d}",
		"_ = map[K]V{a: b,\nc: d,\n}", "_ = 'a'", "_ = '\\''", "_ = `a\nb`", "_ = \"a\\\"b\"", "x.y.\nz()", "x.\n// c\ny()",
		"x. /* c */ y()", "x /* c */ ++", "x++ // c", "x++ /* c */; y()", "return", "return 1, 2", "return -1",
		"if x := f(); x { } else if y { } else { }", "if a { }; b()", "ünï := 1", "größe.ä()", "f(ä, ö)", "case_ := 1",
		"f(func(a, b int) { })", "f(func(int) int { return 1 }, 2)", "_ = a.(T)", "_ = a.(interface { })", "_ = a.(struct{ })",
		"_ = a.(chan int)", "_ = []func(){ }", "var x [2.]int", "_ = 1.+2", "_ = 1.-2", "_ = 1./2", "_ = 1.*2", "_ = 1..x",
		"_ = f(0x1F)", "_ = 0b1 + 0o7", "x = y; ;", "fallthrough", "_ = a < -b", "_ = <-c", "<-c", "c <- <-d", "c <- -1",
		"f(a,\nb,\n)", "f(\na)", "goto L; L:",
		"var m map\n[string]int", "var m map /* a */ /* b */ // c\n[string]int", "é++", "_ = T{1: é, 2: ö}; é++", "for ;; {\n}", "switch {\ncase a:;\ndefault\n:\n}", "_ = a[:]; _ = a[\n:1]", "f(a...\n, )", "_ = [...]int{\n.5,\n}",
		"menümap := 1", "f(menümap)", "mapé := 1", "f(menüvar)", "f(menüfunc, 1)", "f(menügo)", "f(menürange)", "f(menüchan)", "menücase, b := 1, 2",
		"用户map := 1", "f(用户map)", "é1map := 1", "é1++", "{ é1++ }", "f(é1...)", "{ map1é++ }", "x = é", "x =\n用户", strings.Repeat("x = é\n", 1000),
	}
	for k := token.BREAK; k <= token.VAR; k++ { // a keyword is none within a name
		for _, name := range []string{"用%s", "%sü", "λ1%s", "%s٣", "a٣%s"} {
			name = fmt.Sprintf(name, k)
			if strings.HasPrefix(name, k.String()+"٣") {
				name = "ö" + name
			}
			forms = append(forms, fmt.Sprintf("{ %[1]s := 1; %[1]s++ }; f(%[1]s, %[1]s)", name))
		}
	}
	for _, form := range forms {
		src := []byte("package a\n\nimport . \"b\"\nimport (\n\t\"c\"\n\t. \"d\"\n)\n\nfunc f() {\n" + form + "\n" + strings.Repeat("x = f(1, 2)\n", 1000) + "}\n")
		if _, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution); err != nil {
			t.Errorf("%q: %v", form, err)
		}
		if got := goLevels(src, 1<<20); got > len(src)/levelBytes {
			t.Errorf("%q: %d levels in %d bytes", form, got, len(src))
		}
	}
}

// A few tokens again and again make no tree that is much deeper than what goLevels counts, wherever they stand: go/parser goes on
// behind an error, and takes a separator for what it misses. A level may be a few nodes.
func TestGoLevelsOfPatterns(t *testing.T) {
	const times = 100
	tokens := strings.Fields("a é 1 …func …map ٣func \xffmap émap \"s\" # + * <- ++ = := ... . ( ) [ ] { } , ; : break case chan defer else for func go if interface map range return select struct switch type var")
	tokens = append(tokens, "\n", "\n//line x.go:1\n")
	check := func(pattern ...string) {
		body := strings.Repeat(strings.Join(pattern, " ")+" ", times)
		for _, place := range [][2]string{{"", ""}, {"func f() { ", " }"}, {"var x = a ", ""}, {"var x ", ""}} {
			src := []byte("package a\n\n" + place[0] + body + place[1] + "\n")
			if got, want := goLevels(src, 1<<20), treeDepth(src); 5*got+20 < want {
				t.Errorf("%d levels, the tree of %q has %d: %q", got, place[0], want, pattern)
			}
		}
	}
	var some errgroup.Group
	some.SetLimit(runtime.GOMAXPROCS(0))
	for _, a := range tokens {
		some.Go(func() error {
			for _, b := range tokens {
				check(a, b)
			}
			return nil
		})
	}
	for seed := range uint64(40) {
		some.Go(func() error {
			rnd := rand.New(rand.NewPCG(3, seed))
			for range 100 {
				pattern := make([]string, 3+rnd.IntN(4))
				for i := range pattern {
					pattern[i] = tokens[rnd.IntN(len(tokens))]
				}
				check(pattern...)
			}
			return nil
		})
	}
	_ = some.Wait() // check says what is wrong
}

// treeDepth is how deep the tree is that go/parser makes of src, with errors or without.
func treeDepth(src []byte) int {
	f, _ := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
	if f == nil {
		return 0
	}
	depth, deepest := 0, 0
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			depth--
		} else {
			depth++
			deepest = max(deepest, depth)
		}
		return true
	})
	return deepest
}

// What goLevels reads of its own is never less than go/scanner gives, nor than the tree is deep, but for the few nodes around a
// statement: over this package's files, each with pieces of itself moved, doubled and cut. The first also over the bytes that
// begin and end a literal, a comment and a line.
func TestGoLevelsAsScanned(t *testing.T) {
	check := func(what string, src []byte) {
		t.Helper()
		if got, want := goLevels(src, 1<<30), scannedLevels(src); got < want {
			t.Errorf("%s: %d levels, go/scanner %d in %.80q", what, got, want, src)
		}
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no files", err)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		check(f, src)
		const around = 8
		src = src[:min(len(src), 8<<10)]
		for range 20 {
			b := bytes.Clone(src)
			for range 5 {
				from, n, to := rnd.IntN(len(b)+1), rnd.IntN(200), rnd.IntN(len(b)+1)
				b = slices.Insert(b, to, bytes.Clone(b[from:min(from+n, len(b))])...)
				b = slices.Delete(b, to, min(to+rnd.IntN(200), len(b)))
			}
			check(f+", changed", b)
			if got, want := goLevels(b, 1<<30), treeDepth(b); got+around < want {
				t.Errorf("%s, changed: %d levels, the tree has %d", f, got, want)
			}
		}
	}
	const pieces = "\"'`/*\\\n\r ,;()[]{}.+a1\x00\xff"
	for range 200_000 {
		b := make([]byte, 1+rnd.IntN(24))
		for i := range b {
			b[i] = pieces[rnd.IntN(len(pieces))]
			if rnd.IntN(12) == 0 {
				b = append(b[:i], append([]byte([]string{"else", "return", "//", "/*", "*/", "if"}[rnd.IntN(6)]), b[i:]...)...)
			}
		}
		check("pieces", b)
	}
}
