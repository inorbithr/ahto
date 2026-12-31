package parse

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime/metrics"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/inorbithr/ahto/src/lake"
)

// nested is a Go source of n levels, in several forms.
func nested(n int) map[string][]byte {
	form := func(before, level, in, after string) []byte {
		return []byte("package a\n\n" + before + strings.Repeat(level, n) + in + strings.Repeat(after, n) + "\n")
	}
	return map[string][]byte{
		"groups":    form("var x = ", "(", "1", ")"),
		"types":     form("var x ", "[]", "int", ""),
		"calls":     form("var x = ", "f(", "1", ")"),
		"sums":      form("var x = 1", "+1", "", ""),
		"chain":     form("var x = a", ".b()", "", ""),
		"signs":     form("var x = ", "!", "a", ""),
		"blocks":    form("func f() ", "{", "", "}"),
		"functions": form("var x = ", "func(){ _ = ", "1", "}"),
		"structs":   form("type T ", "struct{ a ", "int", "}"),
		"else":      form("func f() { ", "if a; b {} else ", "{} }", ""),
		"labels":    form("func f() { ", "a: b: c: for a; b; c { ", "", "}"),
		"no braces": form("func f() { ", "if a; b; for c; d; ", "", ""),
	}
}

// The levels counted before the parse are no fewer than these forms have, and a source that is only long counts by its bytes.
func TestGoLevels(t *testing.T) {
	const n = 3000
	for form, src := range nested(n) {
		if got := goLevels(src, 1<<20); got < n || got > 7*n {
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

// The count reads each byte once: a source four times as long takes no more than a few times as long, whatever ends its lines.
func TestGoLevelsReadsOnce(t *testing.T) {
	kinds := map[string]func(n int) string{
		"a word that ends no line": func(n int) string { return strings.Repeat("1", n) + "z" + strings.Repeat("\n", n) },
		"open quotes":              func(n int) string { return strings.Repeat("\"\\\n'", n/2) },
		"spaces":                   func(n int) string { return "a" + strings.Repeat(" \n", n) },
		"open brackets":            func(n int) string { return strings.Repeat("([{", n/2) + strings.Repeat("\n)", n/2) },
	}
	pieces := []string{"//", "/*", "//\n/", "else ", "return ", "1else ", "a:", "0x1", "1i"}
	for c := range 256 {
		pieces = append(pieces, string([]byte{byte(c)}))
	}
	for _, p := range pieces { // many of each, with as many line breaks behind them
		kinds[fmt.Sprintf("%q", p)] = func(n int) string { return strings.Repeat(p, n) + strings.Repeat("\n", n) }
	}
	for what, src := range kinds {
		took := func(n int) time.Duration {
			b, least := []byte(src(n)), time.Hour
			for range 3 {
				t0 := time.Now()
				goLevels(b, 1<<30)
				least = min(least, time.Since(t0))
			}
			return least
		}
		if one, four := took(32<<10), took(128<<10); four > 10*one+5*time.Millisecond {
			t.Errorf("%s: %v, and %v for four times as much", what, one, four)
		}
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

// The stack of a deep source is gone with its parse: the goroutine that asked for it keeps none of it. Not parallel: it reads
// the stacks of the whole program.
func TestDeepStackEnds(t *testing.T) {
	stacks := func() uint64 {
		s := []metrics.Sample{{Name: "/memory/classes/heap/stacks:bytes"}}
		metrics.Read(s)
		return s[0].Value.Uint64()
	}
	src := nested(20_000)["groups"]
	before := stacks()
	if r := Parse(Language, src, Options{Tables: true}); r.Status != lake.ParseOK {
		t.Fatalf("%s: %s", r.Status, r.Error)
	}
	if after := stacks(); after > before+4<<20 {
		t.Errorf("%d MB of stack are left after a source of 20,000 levels", (after-before)>>20)
	}
}

// scannedLevels is what goLevels counts, with the scanner that go/parser uses.
func scannedLevels(src []byte) int {
	type open struct {
		by token.Token // the token that ends it
		n  int         // the tokens in it since its last comma or semicolon
	}
	var s scanner.Scanner
	s.Init(token.NewFileSet().AddFile("", -1, len(src)), src, nil, 0)
	opens := append(make([]open, 0, 32), open{by: token.EOF})
	n, deepest := 0, 0
	var last [2]token.Token
	for {
		_, tok, _ := s.Scan()
		label := tok == token.COLON && last[0] == token.COLON && last[1] == token.IDENT
		last[0], last[1] = last[1], tok
		in := &opens[len(opens)-1]
		switch tok {
		case token.EOF:
			return deepest
		case token.COMMA, token.SEMICOLON:
			n -= in.n
			in.n = 0
			continue
		case in.by: // the bracket stays a token of what it stands in
			n -= in.n
			opens = opens[:len(opens)-1]
			continue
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
// statement: over this package's files, each with pieces of itself moved, doubled and cut. The first also over the bytes that begin and end a literal, a comment and a line.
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
