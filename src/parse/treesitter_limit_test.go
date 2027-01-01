//go:build cgo

package parse

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/testwait"
)

// A source that makes the grammar read to the end of the file again for every token is given
// up after the checks its size allows, the same way each time, and the parser that gave up
// parses the next file as usual.
func TestParseChecks(t *testing.T) {
	src := []byte(strings.Repeat("r#\"", 30000))
	for range 2 {
		r := Parse("Rust", src, Options{Nodes: true, Tables: true})
		if r.Status != lake.ParseSyntaxError || r.Errors != 1 || !strings.Contains(r.Error, "limit") || len(r.Symbols)+len(r.Nodes) != 0 {
			t.Fatalf("status %s, %d errors, %q, %d symbols, %d nodes", r.Status, r.Errors, r.Error, len(r.Symbols), len(r.Nodes))
		}
		next := Parse("Rust", []byte("fn a() {}\n"), Options{Tables: true})
		if next.Status != lake.ParseOK || len(next.Symbols) != 1 {
			t.Fatalf("the next file: status %s, %d symbols", next.Status, len(next.Symbols))
		}
	}
}

// A large source is given up once its time is over, and one within it is not.
func TestParseTime(t *testing.T) {
	old := parseTime
	t.Cleanup(func() { parseTime = old })
	src := []byte(strings.Repeat("fn a() { b(c, d); }\n", 50000))
	if r := Parse("Rust", src, Options{Tables: true}); r.Status != lake.ParseOK || len(r.Symbols) != 50000 {
		t.Fatalf("within the time: status %s, %d symbols", r.Status, len(r.Symbols))
	}
	parseTime = time.Nanosecond
	if r := Parse("Rust", src, Options{Tables: true}); r.Status != lake.ParseSyntaxError || len(r.Symbols) != 0 {
		t.Fatalf("over the time: status %s, %d symbols", r.Status, len(r.Symbols))
	}
	// The clock may run out at any point of a comment whose characters go over the ends of the pieces.
	wide := []byte("// " + strings.Repeat("\u20ac", 400000) + "\n")
	for d := time.Microsecond; d < 20*time.Millisecond; d += d/4 + 1 {
		parseTime = d
		if r := Parse("Rust", wide, Options{Tables: true}); r.Status != lake.ParseOK && r.Status != lake.ParseSyntaxError {
			t.Fatalf("stopped after %s: status %s", d, r.Status)
		}
	}
	if r := Parse("Rust", src[:200], Options{Tables: true}); r.Status != lake.ParseOK || len(r.Symbols) != 10 {
		t.Fatalf("a small source has no clock: status %s, %d symbols", r.Status, len(r.Symbols))
	}
}

// The time is for all the work on a source, also for the walks after its parse. A source over it leaves no row and gives its
// turn on. Not parallel: it holds the turns.
func TestParseTimeOfTheWalks(t *testing.T) {
	old, most, turns := parseTime, sourcesAtOnce, sourceTurns
	t.Cleanup(func() { parseTime, sourcesAtOnce, sourceTurns = old, most, turns })
	parseTime = 500 * time.Millisecond // a quarter of it for a small source
	if r := Parse(Language, []byte("package a\n\nvar x = "+strings.Repeat("!", 60000)+"1\n"), Options{Nodes: true}); r.Status != lake.ParseSyntaxError || len(r.Nodes) != 0 || r.Duration > 3*time.Second {
		t.Errorf("a small source: %s after %s, %d nodes", r.Status, r.Duration, len(r.Nodes))
	}
	const together = 128 << 10
	other := []byte("package a\n\n// " + strings.Repeat("a", 70_000) + "\n") // it needs a turn, and hardly any of its own time
	for _, c := range []struct {
		name, lang, src string
		o               Options
	}{
		{"go", Language, "package a\n\nfunc f() { _ = a" + strings.Repeat("+a", 60000) + " }\n", Options{Nodes: true}},
		{"dart", "Dart", strings.Repeat("List<", 40000), Options{Tables: true}},
	} {
		parseTime, sourcesAtOnce, sourceTurns = 150*time.Millisecond, together, semaphore.NewWeighted(together)
		slow := make(chan *Result, 1)
		t0 := time.Now()
		go func() { slow <- Parse(c.lang, []byte(c.src), c.o) }()
		for sourceTurns.TryAcquire(together) { // until the slow source holds the turn
			sourceTurns.Release(together)
			time.Sleep(time.Millisecond)
		}
		next := Parse(Language, other, Options{})
		waited := time.Since(t0)
		r := <-slow
		if r.Status != lake.ParseSyntaxError || !strings.HasPrefix(r.Error, "more parser work") ||
			len(r.Nodes)+len(r.Symbols)+len(r.Refs)+len(r.Calls)+len(r.Comments) != 0 {
			t.Errorf("%s %+v: %s %q after %s, %d nodes, %d refs, %d calls", c.name, c.o, r.Status, r.Error, r.Duration, len(r.Nodes), len(r.Refs), len(r.Calls))
		}
		if next.Status != lake.ParseOK || waited > 3*time.Second {
			t.Errorf("%s: the next source, %s, waited %s", c.name, next.Status, waited)
		}
	}
}

// Sources of a few kB that ask for a row, or a copy of their text, for each of many others are given up, without a row.
func TestParseMade(t *testing.T) {
	t.Parallel()
	rep := strings.Repeat
	for _, c := range []struct{ name, lang, src string }{
		{"signatures in signatures", "TypeScript", "interface I{" + rep("m(a:{", 4000) + rep("});", 4000) + "}\n"},
		{"signatures in signatures", "C++", "struct S{" + rep("int m(struct{", 3000) + rep("}a);", 3000) + "};\n"},
		{"calls of a macro with tests", "Rust", "macro_rules! m{()=>{" + rep("#[test]fn a(){}", 400) + "}}\n" + rep("m!();\n", 1000)},
		{"names of an import", "Dart", "import 'a'" + rep(" if(a)'b'", 300) + " show a" + rep(",b", 1300) + ";\n"},
		{"fields of one type", Language, "package a\n\ntype " + rep("T", 100<<10) + " struct {\n" + rep("a,", 25000) + "b int\n}\n\n// \xff\n"},
		{"paths of one name", "Dart", "import 'a'" + rep(" if(a)'b'", 5000) + " show " + rep("b", 60<<10) + ";\n"},
		{"names of a macro's test", "Rust", "macro_rules! m{($a:ident)=>{" + rep("#[test]fn [<"+rep("$a ", 20)+">](){}", 100) + "}}\n" + rep("m!("+rep("b", 200)+");\n", 30)},
	} {
		r := Parse(c.lang, []byte(c.src), Options{Nodes: true, Tables: true})
		if r.Status != lake.ParseSyntaxError || !strings.HasPrefix(r.Error, "more parser work") ||
			len(r.Nodes)+len(r.Symbols)+len(r.Imports)+len(r.Refs)+len(r.Calls)+len(r.Comments) != 0 {
			t.Errorf("%s, %s, %d bytes: %s %q, %d symbols, %d imports", c.lang, c.name, len(c.src), r.Status, r.Error, len(r.Symbols), len(r.Imports))
		}
	}
	// The value of many names is hashed once.
	src := "package a\n\nvar a" + rep(", b", 1<<18) + " = \"" + rep("x", 1<<20) + "\"\n"
	if r := Parse(Language, []byte(src), Options{Tables: true}); r.Status != lake.ParseOK || len(r.Symbols) != 1<<18+1 || r.Symbols[0].BodyHash == nil {
		t.Errorf("many names of one value: %s, %d symbols", r.Status, len(r.Symbols))
	}
}

// A name that a macro would give is not built when no name is that long, and the text of an error is cut.
func TestParseMadeNames(t *testing.T) {
	rep := strings.Repeat
	src := "macro_rules! m{($a:ident)=>{#[test]fn [<" + rep("$a ", 4000) + ">](){}}}\nm!(" + rep("b", 8<<10) + ");\n"
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	r := Parse("Rust", []byte(src), Options{Tables: true})
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; r.Status != lake.ParseOK || n > 16<<20 {
		t.Errorf("a name of 32 MB: %s, %d bytes allocated for it", r.Status, n)
	}
	src, most := "use "+rep("a", 4000)+"::*;\nfn f(){"+rep("b();", 20000)+"}\n", 0
	r = Parse("Rust", []byte(src), Options{Tables: true})
	for _, c := range r.Calls {
		if c.ImportPath != nil {
			most += len(*c.ImportPath)
		}
	}
	if r.Status != lake.ParseOK || len(r.Calls) != 20000 || most == 0 || int64(most) > mostText(len(src)) {
		t.Errorf("calls under one glob: %s, %d calls, %d bytes of lists", r.Status, len(r.Calls), most)
	}
	r = Parse(Language, []byte("package a\n\nvar x int \""+rep("q", 100<<10)+"\"\n"), Options{Tables: true})
	if r.Status != lake.ParseSyntaxError || r.Error == "" || len(r.Error) > 410 {
		t.Errorf("an error about a long literal: %s, %d bytes of text", r.Status, len(r.Error))
	}
}

// A caller gets its turn, or leaves: with its context, or after the time it waits.
func TestParseWait(t *testing.T) {
	most, turns := sourcesAtOnce, sourceTurns
	t.Cleanup(func() { sourcesAtOnce, sourceTurns = most, turns })
	const together = 128 << 10
	sourcesAtOnce, sourceTurns = together, semaphore.NewWeighted(together)
	src := []byte("package a\n" + strings.Repeat("var a = b\n", 7000))
	if !sourceTurns.TryAcquire(together) {
		t.Fatal("a source is in work")
	}
	if r, err := parseWait(t.Context(), 20*time.Millisecond, Language, src, Options{}); r != nil || !errors.Is(err, ErrBusy) {
		t.Errorf("after its time: %v, want %v", err, ErrBusy)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	if r, err := parseWait(ctx, time.Minute, Language, src, Options{}); r != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("a caller that left: %v, want %v", err, context.Canceled)
	}
	sourceTurns.Release(together)
	if r, err := parseWait(t.Context(), time.Minute, Language, src, Options{}); err != nil || r.Status != lake.ParseOK {
		t.Errorf("with a turn: %v", err)
	}
	if !sourceTurns.TryAcquire(together) {
		t.Error("a turn was not given back")
	}
}

// The source is handed to tree-sitter in pieces: names and positions across their borders, and
// characters of several bytes, stay what they are.
func TestParsePieces(t *testing.T) {
	for shift := range 8 {
		pad := "// " + strings.Repeat("ž", 253) + strings.Repeat("x", shift) + "\n"
		src := strings.Repeat(pad+"fn čaša_long_name() { other_long_name(\"日本語\") }\n", 40)
		r := Parse("Rust", []byte(src), Options{Tables: true})
		if r.Status != lake.ParseOK || len(r.Symbols) != 40 || len(r.Calls) != 40 {
			t.Fatalf("shift %d: status %s, %d symbols, %d calls", shift, r.Status, len(r.Symbols), len(r.Calls))
		}
		for _, s := range r.Symbols {
			if s.Name != "čaša_long_name" || !strings.HasSuffix(src[:s.EndByte], "(\"日本語\") }") {
				t.Fatalf("shift %d: symbol %q ends at %d", shift, s.Name, s.EndByte)
			}
		}
	}
}

// Every symbol of a source nested as deep as real code is has a body hash; far deeper, the
// inner ones have none, so that the work does not grow with the depth.
func TestBodyHashOfDeepNesting(t *testing.T) {
	hashes := func(depth int) (with, all int) {
		t.Helper()
		src := strings.Repeat("class S { ", depth) + strings.Repeat("}", depth) + "\n"
		r := Parse("Java", []byte(src), Options{Tables: true})
		for _, s := range r.Symbols {
			if s.BodyHash != nil {
				with++
			}
		}
		return with, len(r.Symbols)
	}
	if with, all := hashes(100); all != 100 || with != all {
		t.Errorf("100 levels: %d of %d symbols have a hash", with, all)
	}
	if with, all := hashes(20000); all != 20000 || with == 0 || with == all {
		t.Errorf("20000 levels: %d of %d symbols have a hash", with, all)
	}
}

// A parse may be stopped at any check, also while tree-sitter balances the finished tree, and
// the file after it is read as ever.
func TestParseStoppedAnywhere(t *testing.T) {
	old := parseChecks
	t.Cleanup(func() { parseChecks = old })
	items := strings.Repeat("fn a() { b(c); }\n", 1500)
	stopAnywhere(t, old, []byte(items))
	// One comment over many pieces, with characters of three bytes that go over their ends.
	stopAnywhere(t, old, []byte("// "+strings.Repeat("\u20ac", 4000)+"\n"+items))
	// And at any size that the parser holds: a file is given up or read whole, never cut where the limit was reached.
	held := parseHeld
	t.Cleanup(func() { parseHeld = held })
	for _, c := range []struct{ lang, src string }{{"Rust", items}, {"TypeScript", "let x = " + strings.Repeat("a<", 8000)}} {
		whole := Parse(c.lang, []byte(c.src), Options{Nodes: true, Tables: true})
		stops := 0
		for most := int64(64 << 10); ; most += most/30 + 1 {
			parseHeld = func(int) int64 { return most }
			r := Parse(c.lang, []byte(c.src), Options{Nodes: true, Tables: true})
			parseHeld = held
			if next := Parse("Rust", []byte("fn a() {}\n"), Options{Tables: true}); next.Status != lake.ParseOK || len(next.Symbols) != 1 {
				t.Fatalf("after a stop at %d bytes: status %s, %d symbols", most, next.Status, len(next.Symbols))
			}
			if strings.Contains(r.Error, "limit") {
				stops++
				continue
			}
			if len(r.Nodes) != len(whole.Nodes) || r.Error != whole.Error {
				t.Fatalf("%s, a limit of %d bytes: %d nodes (%s), and %d without it", c.lang, most, len(r.Nodes), r.Error, len(whole.Nodes))
			}
			if most > 64<<20 {
				break
			}
		}
		if stops < 20 {
			t.Errorf("%s: only %d stops", c.lang, stops)
		}
	}
}

// A source whose tokens the parser can read in several ways, or has to keep until the end, is given up at the limit for
// its memory. The next file is read as ever.
func TestParseHeld(t *testing.T) {
	for n := 1 << 10; n <= 4<<20; n *= 2 { // the densest real files hold 125 to 130 bytes a byte
		if held := parseHeld(n); held < 140*int64(n) || held > 600<<20 {
			t.Errorf("a source of %d bytes may hold %d", n, held)
		}
	}
	const size = 512 << 10 // each form would hold more than three times its limit
	for _, c := range []struct{ lang, before, unit, after, honest string }{
		{"C++", "", "a<", "", "int f() { return 1; }\n"}, {"C++", "int x = ", "(a)(", "", "int f() { return 1; }\n"},
		{"TypeScript", "let x = ", "a<", "", "function f(): number { return 1; }\n"},
	} {
		src := []byte(c.before + strings.Repeat(c.unit, size/len(c.unit)) + c.after)
		if r := Parse(c.lang, src, Options{Nodes: true, Tables: true}); r.Status != lake.ParseSyntaxError || !strings.Contains(r.Error, "limit") || len(r.Nodes) != 0 {
			t.Errorf("%s %q: status %s (%s), %d nodes", c.lang, c.unit, r.Status, r.Error, len(r.Nodes))
		}
		if r := Parse(c.lang, []byte(c.honest), Options{Tables: true}); r.Status != lake.ParseOK || len(r.Symbols) != 1 {
			t.Errorf("%s: the next file: status %s, %d symbols", c.lang, r.Status, len(r.Symbols))
		}
	}
}

// A caller that takes few nodes gets a tree of exactly that many, and none of a larger one, whose parse may not hold the
// memory of a tree that nobody takes.
func TestParseMaxNodes(t *testing.T) {
	t.Parallel()
	for lang, src := range map[string]string{"JavaScript": "a();\nlet b = [1, 2, {}];\n", "Go": "package a\n\nvar b = [][]int{{}, {}, {1}}\n"} {
		n := len(Parse(lang, []byte(src), Options{Nodes: true}).Nodes)
		if r := Parse(lang, []byte(src), Options{Nodes: true, MaxNodes: n}); r.TooLarge || r.Status != lake.ParseOK || len(r.Nodes) != n {
			t.Errorf("%s: %d nodes for a caller that takes %d, too large %v", lang, len(r.Nodes), n, r.TooLarge)
		}
		if r := Parse(lang, []byte(src), Options{Nodes: true, MaxNodes: n - 1}); !r.TooLarge || len(r.Nodes) != 0 {
			t.Errorf("%s: %d nodes for a caller that takes %d, too large %v", lang, len(r.Nodes), n-1, r.TooLarge)
		}
	}
	if list := []byte("package a\n\nvar b = [][]int{" + strings.Repeat("{},", 1000) + "}\n"); moreTokens(list, 4*len(Parse("Go", list, Options{Nodes: true}).Nodes)) {
		t.Error("a list of empty literals counts as more than its nodes")
	}
	loadGrammars()
	src := []byte(strings.Repeat("a();", 64<<10))
	for _, most := range []int{0, 10} {
		p := grammars["JavaScript"].get()
		tree := parseSource(p, src, most, nil)
		p.Close()
		if tree != nil {
			tree.Close()
		}
		if (tree != nil) != (most == 0) {
			t.Errorf("a tree of 460,000 nodes for a caller that takes %d (0: any): held whole %v", most, tree != nil)
		}
	}
}

// Large sources wait until those in work leave room for them, small ones do not. Not parallel: it holds the turns.
func TestParseSourcesAtOnce(t *testing.T) {
	for memory, want := range map[uint64]int64{0: 2 << 20, 2 << 30: 2 << 20, 4 << 30: 2 << 20, 8 << 30: 4 << 20, 64 << 30: 32 << 20} {
		if got := sourcesFor(memory); got != want {
			t.Errorf("with %d bytes of memory: %d, want %d", memory, got, want)
		}
	}
	most, turns := sourcesAtOnce, sourceTurns
	t.Cleanup(func() { sourcesAtOnce, sourceTurns = most, turns })
	const together = 1 << 20
	sourcesAtOnce, sourceTurns = together, semaphore.NewWeighted(together)
	src := []byte("var a = 1;" + strings.Repeat(" ", 2*together))
	parse := func(n int) chan *Result {
		done := make(chan *Result, 1)
		go func() { done <- Parse("JavaScript", src[:n], Options{Tables: true}) }()
		return done
	}
	ok := func(what string, done chan *Result) {
		t.Helper()
		select {
		case r := <-done:
			if r.Status != lake.ParseOK || len(r.Symbols) != 1 {
				t.Errorf("%s: %s, %d symbols", what, r.Status, len(r.Symbols))
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: it waits", what)
		}
	}
	if !sourceTurns.TryAcquire(together / 2) {
		t.Fatal("a source is in work")
	}
	ok("a small source", parse(freeSource))
	ok("the other half", parse(together/2))
	large := parse(len(src))
	select {
	case r := <-large:
		t.Error("a source over the limit was parsed beside another one")
		large <- r
	case <-time.After(200 * time.Millisecond):
	}
	sourceTurns.Release(together / 2)
	ok("after its turn came", large)
	if !sourceTurns.TryAcquire(together) {
		t.Fatal("a turn was not given back")
	}
	sourceTurns.Release(together)
}

func stopAnywhere(t *testing.T, old func(int) uint64, src []byte) {
	t.Helper()
	for at, step := uint64(1), uint64(1); ; at += step {
		parseChecks = func(int) uint64 { return at }
		r := Parse("Rust", src, Options{Tables: true})
		parseChecks = old
		next := Parse("Rust", []byte("fn a() {}\n"), Options{Tables: true})
		if next.Status != lake.ParseOK || len(next.Symbols) != 1 {
			t.Fatalf("after a stop at check %d: status %s, %d symbols", at, next.Status, len(next.Symbols))
		}
		if r.Status == lake.ParseOK {
			if at < 100 {
				t.Fatalf("the parse took only %d checks", at)
			}
			return
		}
	}
}

// A file nested deeper than any that people write is left out with its reason, and the file after it is read as ever. Just
// under the limit every form is read whole, several files at once, with a quarter of the stack that Go allows.
func TestParseNestedDeep(t *testing.T) {
	if !testwait.SmallStack(t, 256<<20) {
		return
	}
	const deepest = 130000 // ahto_ts_flatten's
	for _, c := range []struct{ lang, before, open, mid, close, after string }{
		{"Swift", "", "func f(){", "", "}", "\n"},
		{"Swift", "", "struct A{let a: B = {", "", "}}", "\n"},
		{"Swift", "let a: ", "[", "A", "]", "\n"},
		{"Swift", "func f(){a", ".b()", "", "", "}\n"},
		{"Dart", "class A { ", "var a = () {", "", "};", "}\n"},
		{"Dart", "", "void a() {", "", "}", "\n"},
		{"Dart", "", "List<", "A", ">", " a;\n"},
		{"C", "", "struct A {", "int a;", "} a;", "\n"},
		{"C", "int ", "*", "a", "", ";\n"},
		{"C++", "", "class A {", "", "};", "\n"},
		{"JavaScript", "", "class A { a = ", "1", "}", "\n"},
		{"JavaScript", "", "a(() => {", "", "})", "\n"},
		{"TypeScript", "", "namespace a {", "", "}", "\n"},
		{"Rust", "", "fn a() {", "", "}", "\n"},
		{"Rust", "use ", "a::{", "b", "}", ";\n"},
		{"Rust", "fn a() {", "a!(", "b", ")", "}\n"},
		{"Python", "x = ", "func(", "1", ")", "\n"},
		{"Java", "", "class A {", "", "}", "\n"},
	} {
		t.Run(c.lang+" "+c.open, func(t *testing.T) {
			t.Parallel()
			at := func(n int) (*Result, int) {
				r := Parse(c.lang, []byte(c.before+strings.Repeat(c.open, n)+c.mid+strings.Repeat(c.close, n)+c.after), Options{Nodes: true, Tables: true})
				var d int32
				for _, nd := range r.Nodes {
					d = max(d, nd.Depth)
				}
				return r, int(d)
			}
			_, a := at(20)
			_, b := at(40)
			each := (b - a) / 20 // levels
			if each < 1 {
				t.Fatalf("%d levels for 20, %d for 40", a, b)
			}
			n := (deepest - 100 - a) / each
			read := deepest - 100
			if c.open == "a!(" {
				read = 90000 // it holds the most of all forms, and reaches parseHeld at about 110,000
			}
			if r, d := at((read - a) / each); r.Status != lake.ParseOK || d < read-200 {
				t.Errorf("%d levels: status %s (%s), %d levels read", read, r.Status, r.Error, d)
			}
			for _, n := range []int{n + 300, 8 * n} {
				if r, _ := at(n); r.Status != lake.ParseSyntaxError || !strings.Contains(r.Error, "deeper") || len(r.Nodes)+len(r.Symbols) != 0 {
					t.Errorf("%d nested, over the limit: status %s (%s), %d nodes", n, r.Status, r.Error, len(r.Nodes))
				}
			}
			if r := Parse(c.lang, []byte(c.before+c.open+c.mid+c.close+c.after), Options{Tables: true}); r.Status != lake.ParseOK {
				t.Errorf("the next file: status %s (%s)", r.Status, r.Error)
			}
		})
	}
}

// The tables of a file of very many small items take a time that fits its size: nothing looks
// through all the items again for each one. Four times the items take about four times as long,
// on any machine; with such a look they take about sixteen times as long.
func TestTablesOfManyItems(t *testing.T) {
	old := parseTime
	t.Cleanup(func() { parseTime = old })
	parseTime = 10 * time.Minute // the clock on the wall says nothing here: a busy machine took over 20 s (#2186)
	const n = 50000
	for name, c := range map[string]struct {
		src     func(n int) string
		symbols func(n int) int
	}{
		"functions": {
			func(n int) string { return strings.Repeat("fn a(){}\n", n) + "#[test]\nfn b(){}\n" },
			func(n int) int { return n + 1 },
		},
		"modules": {
			func(n int) string { return strings.Repeat("mod a;\n", n) },
			func(int) int { return 0 },
		},
		"one line": {
			func(n int) string { return "// a\n;" + strings.Repeat("fn a(){}", n) },
			func(n int) int { return n },
		},
		"attributes, then items": {
			func(n int) string {
				return "// a\n" + strings.Repeat("#![a]\n", n) + ";\n" + strings.Repeat("fn a(){}\n", n)
			},
			func(n int) int { return n },
		},
		"re-exports": {
			func(n int) string { return "mod m {" + strings.Repeat("pub fn a(){}\n", n) + "}\npub use m::*;\n" },
			func(n int) int { return n },
		},
	} {
		t.Run(name, func(t *testing.T) {
			TimeFitsSize(t, n, func(n int) time.Duration {
				src := []byte(c.src(n))
				var r *Result
				d := OwnTime(func() { r = Parse("Rust", src, Options{Tables: true}) })
				fns, tests := 0, 0
				for i := range r.Symbols {
					if r.Symbols[i].Kind == "function" {
						fns++
					}
				}
				for i := range r.Imports {
					if k := r.Imports[i].Kind; k != nil && *k == "test_fn" {
						tests++
					}
				}
				if want := c.symbols(n); r.Status != lake.ParseOK || fns != want || (tests == 1) != (name == "functions") {
					t.Fatalf("status %s, %d functions, want %d; %d tests", r.Status, fns, want, tests)
				}
				return d
			})
		})
	}
}
