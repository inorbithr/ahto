//go:build cgo

package parse

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
)

// A file that ends in a compiler directive with no newline is parsed; one with a zero byte
// is not (RFC 0069). Neither changes the source.
func TestSwiftDirectiveAtEnd(t *testing.T) {
	for _, d := range []string{"#if", "#elseif", "#else", "#endif"} {
		for _, src := range []string{d, d + "\n", "func a() {}\n" + d} {
			b := []byte(src)
			r := Parse("Swift", b, Options{Nodes: true, Tables: true})
			if r.Status == "" || r.Error == "a zero byte in the source" || string(b) != src {
				t.Errorf("%q: status %s, %q", src, r.Status, r.Error)
			}
			for _, n := range r.Nodes {
				if int(n.End) > len(src)+1 {
					t.Errorf("%q: node ends at %d", src, n.End)
				}
			}
		}
		r := Parse("Swift", []byte("func a() {}\n"+d+"\x00"), Options{Nodes: true, Tables: true})
		if r.Status != lake.ParseSyntaxError || r.Errors != 1 || r.Error != "a zero byte in the source" || len(r.Symbols)+len(r.Nodes) != 0 {
			t.Errorf("%s and a zero byte: status %s, %d errors, %q", d, r.Status, r.Errors, r.Error)
		}
	}
}

func TestSwiftInput(t *testing.T) {
	ends := []byte("a\n")
	if in, ok := swiftInput(ends); !ok || &in[0] != &ends[0] || len(in) != 2 {
		t.Error("a source that ends in a newline is copied")
	}
	buf := []byte("abX")
	if in, ok := swiftInput(buf[:2]); !ok || string(in) != "ab\n" || buf[2] != 'X' {
		t.Errorf("input %q, the buffer behind the source %q", in, buf)
	}
	call := []byte("open(set) reopen(1) open(2)\n")
	if in, ok := swiftInput(call); !ok || string(in) != "open(set) reopen(1) _pen(2)\n" || string(call[20:24]) != "open" {
		t.Errorf("input %q, the source %q", in, call)
	}
	if in, ok := swiftInput(nil); !ok || string(in) != "\n" {
		t.Errorf("empty source: %q", in)
	}
}

func TestSwiftVisibility(t *testing.T) {
	r := Parse("Swift", []byte(`public struct A {
    public func p() {}
    open func o() {}
    package func k() {}
    internal func i() {}
    fileprivate func f() {}
    private func v() {}
    func d() {}
    public private(set) var set = 1
}
public protocol P { func inProtocol() }
public extension A { func inExtension() {}; private func no() {} }
public enum E {
    case one
    func inEnum() {}
    struct InEnum {}
    var held: Int { 1 }
    public func said() {}
}
public extension A {
    enum G {
        case three
        func inG() {}
    }
}
enum F { case two }
`), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	got := map[string]bool{}
	for _, s := range r.Symbols {
		got[s.Name] = s.Exported
	}
	for name, want := range map[string]bool{"A": true, "p": true, "o": true, "k": false, "i": false, "f": false, "v": false, "d": false,
		"set": true, "P": true, "inProtocol": true, "inExtension": true, "no": false, "one": true, "two": false,
		"inEnum": false, "InEnum": false, "held": false, "said": true, "G": true, "three": true, "inG": false} {
		if e, ok := got[name]; !ok || e != want {
			t.Errorf("%s: exported %v (found %v), want %v", name, e, ok, want)
		}
	}
}

// testFns are the names of the test_fn rows of src.
func testFns(src string) []string {
	var out []string
	for _, i := range Parse("Swift", []byte(src), Options{Tables: true}).Imports {
		if i.Kind != nil && *i.Kind == "test_fn" {
			out = append(out, i.Name)
		}
	}
	return out
}

func TestSwiftTestMarks(t *testing.T) {
	got := testFns(`import XCTest
import Testing
final class CanvasTests: XCTestCase {
    func testRedraw() throws {}
    func testWith(value: Int) {}
    func helper() {}
}
@Suite("s") struct S {
    @Test func plain() {}
    @Test("named", arguments: [1]) func args(r: Int) {}
    func no() {}
}
@Test @MainActor func free() async {}
func testFree() {}
`)
	if want := []string{"testRedraw", "plain", "args", "free"}; !slices.Equal(got, want) {
		t.Errorf("test_fn rows %v, want %v", got, want)
	}
	if got := testFns("class A { func testIt() {} }\n"); len(got) != 0 {
		t.Errorf("without XCTest: %v", got)
	}
}

// A broken or unfinished file gives what can be read and never stops the parse: every
// prefix of a file, and some forms that are wrong.
func TestSwiftBrokenSources(t *testing.T) {
	var src string
	for _, s := range tsSamples {
		if s.lang == "Swift" {
			src = s.src
		}
	}
	for i := range len(src) {
		Parse("Swift", []byte(src[:i]), Options{Nodes: true, Tables: true})
	}
	for _, bad := range []string{"\"", "\"\"\"", "#\"", "/*", "/* /*", "}}}}", "((((", "class {", "func (", "@", "#", "\\(", "\xff\xfe", "let a = \"x\n"} {
		Parse("Swift", []byte(bad), Options{Nodes: true, Tables: true})
	}
	r := Parse("Swift", []byte("func good() { helper() }\nfunc bad( {\n"), Options{Tables: true})
	if r.Status != lake.ParseSyntaxError || !slices.ContainsFunc(r.Symbols, func(s lake.SymbolRow) bool { return s.Name == "good" }) {
		t.Errorf("status %s, symbols %+v: want the whole function before the broken one", r.Status, r.Symbols)
	}
}

func TestSwiftLongAndDeep(t *testing.T) {
	var long strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&long, "func f%d() { g(%d) }\n", i, i)
	}
	r := Parse("Swift", []byte(long.String()), Options{Tables: true})
	if r.Status != lake.ParseOK || len(r.Symbols) != 20000 || len(r.Calls) != 20000 {
		t.Errorf("long file: status %s, %d symbols, %d calls", r.Status, len(r.Symbols), len(r.Calls))
	}
	// One function with as many locals of one name as calls: a call does not read them all.
	r = Parse("Swift", []byte("func f() {\n"+strings.Repeat("do { let a = x; a.g() }\na.g()\n", 20000)+"}\n"), Options{Tables: true})
	if n := len(r.Calls); r.Status != lake.ParseOK || n != 40000 || r.Calls[n-2].Resolution != "local" || r.Calls[n-1].Resolution != "none" {
		t.Errorf("many locals: status %s, %d calls", r.Status, n)
	}
	for _, deep := range []string{
		"func f() " + strings.Repeat("{ if true ", 2000) + strings.Repeat("}", 2000) + "\n",
		"let a = " + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + "\n",
		strings.Repeat("struct S { ", 2000) + strings.Repeat("}", 2000) + "\n",
		strings.Repeat("/*", 100000),
	} {
		Parse("Swift", []byte(deep), Options{Nodes: true, Tables: true})
	}
}

// Many uses of types far below the declaration they are in take time by their number, not by their
// number and depth: four times the source takes about four times as long.
func TestSwiftDeepTypeUses(t *testing.T) {
	rep := strings.Repeat
	for name, src := range map[string]func(n int) string{
		"nested calls":     func(n int) string { return "func f() { " + rep("g(A.b, ", n) + "1" + rep(")", n) + " }\n" },
		"one operator row": func(n int) string { return "let x = A.f()" + rep(" + A.f()", n) + "\n" },
		"nested closures":  func(n int) string { return "func f() { " + rep("g { A.b; ", n) + rep("}", n) + " }\n" },
		"nested functions": func(n int) string { return rep("func f() { A.b; ", n) + rep("}", n) + "\n" },
	} {
		t.Run(name, func(t *testing.T) {
			TimeFitsSize(t, 2000, func(n int) time.Duration {
				b := []byte(src(n))
				var r *Result
				d := OwnTime(func() { r = Parse("Swift", b, Options{Tables: true}) })
				if r.Status != lake.ParseOK || len(r.Refs) < n {
					t.Fatalf("status %s, %d uses of %d", r.Status, len(r.Refs), n)
				}
				return d
			})
		})
	}
}

// The limit of parser work (parseChecks) holds for Swift too: an unfinished file that needs more
// is given up, and so is one whose comments never end.
func TestSwiftParseLimit(t *testing.T) {
	src, err := os.ReadFile("testdata/swift_unfinished.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range [][]byte{src, []byte(strings.Repeat("/*", 100000))} {
		r := Parse("Swift", src, Options{Nodes: true, Tables: true})
		if r.Status != lake.ParseSyntaxError || r.Errors != 1 || !strings.Contains(r.Error, "limit") || len(r.Symbols)+len(r.Nodes) != 0 {
			t.Fatalf("status %s, %d errors, %q, %d symbols", r.Status, r.Errors, r.Error, len(r.Symbols))
		}
	}
}

// A lake made by a version that did not parse Swift: the next run parses its Swift files
// and no file of another language again (ADR 0047).
func TestSwiftParsedOnAnOldLake(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.go", "package a\n\nfunc A() {}\n", "a")
	gittest.Commit(t, src, "b.rs", "pub fn b() {}\n", "b")
	gittest.Commit(t, src, "c.swift", "public func c() {}\n", "c")
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
		t.Fatal(err)
	}

	langs, ext := treeSitterLanguages, extensions[".swift"]
	treeSitterLanguages = slices.DeleteFunc(slices.Clone(langs), func(l string) bool { return l == "Swift" })
	delete(extensions, ".swift")
	restore := func() { treeSitterLanguages, extensions[".swift"] = langs, ext }
	defer restore()
	old, err := Run(t.Context(), l, RunOptions{})
	if err != nil || old.Parsed != 2 {
		t.Fatalf("the old version parsed %d, %v; want a.go and b.rs", old.Parsed, err)
	}
	restore()

	st, err := Run(t.Context(), l, RunOptions{})
	if err != nil || st.Parsed != 1 || st.Reparsed != 0 {
		t.Fatalf("the new version parsed %d, again %d, %v; want c.swift alone", st.Parsed, st.Reparsed, err)
	}
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(t.Context(), "SELECT count(*) FROM symbols WHERE name = 'c'")
	if err != nil || res.Rows[0][0].(int64) != 1 {
		t.Fatalf("symbol c: %v, %v", res, err)
	}
	if again, err := Run(t.Context(), l, RunOptions{}); err != nil || again.Parsed != 0 {
		t.Errorf("a third run parsed %d, %v", again.Parsed, err)
	}
}

// TestSwiftDeclarations: initialisers, deinitialisers and subscripts are members with a
// signature, and what a function or a closure declares is no symbol.
func TestSwiftDeclarations(t *testing.T) {
	r := Parse("Swift", []byte(`let top = 1
func free() { let a = 1 }
struct S {
    init(n: Int) { let b = n }
    deinit { var c = 0 }
    subscript(i: Int) -> Int { i }
    lazy var made: Int = {
        let d = 1
        func inner() {}
        struct Local {}
        return d
    }()
}
`), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	var got []string
	for _, s := range r.Symbols {
		got = append(got, s.Kind+" "+s.Name)
		if (s.Name == "init" || s.Name == "subscript") && (s.Signature == nil || !strings.HasPrefix(*s.Signature, "(")) {
			t.Errorf("%s has no signature", s.Name)
		}
	}
	want := []string{"constant top", "function free", "struct S", "method init", "method deinit", "method subscript", "field made"}
	if !slices.Equal(got, want) {
		t.Errorf("symbols %q, want %q", got, want)
	}
}

// TestSwiftCallAfterAnOperator: an operator before a call does not hide the call.
func TestSwiftCallAfterAnOperator(t *testing.T) {
	r := Parse("Swift", []byte(`func run(d: Dir) {
    line(d.s + " - " + W.short(d.dir), mono: true)
    if !M.last(t) && d.ok { }
    let n = d.x ?? W.fallback(1)
    let p = -scale(2) * W.twice(3)
}
`), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	var got []string
	for _, c := range r.Calls {
		got = append(got, c.Callee)
	}
	slices.Sort(got)
	want := []string{"fallback", "last", "line", "scale", "short", "twice"}
	if !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
}

// TestSwiftKeywordsAsNames: open and async are also plain names of functions; a call of one at
// the start of a statement keeps the class around it, and its own name and place.
func TestSwiftKeywordsAsNames(t *testing.T) {
	src := `final class App {
    open(set) var state = 0
    func open(_ s: String) {}
    func async(_ a: () -> Void, _ b: () -> Void) {}
    func start(k: Kind) {
        switch k {
        case .a(let t):
            open(t)
        case .b:
            guard let t = load() else { return }
            open(t)
        }
        async({ [k] in run(k) }, { [weak self] in self?.reopen(1) })
    }
    func last() { close() }
}
`
	r := Parse("Swift", []byte(src), Options{Tables: true})
	var got []string
	for _, s := range r.Symbols {
		c := ""
		if s.Container != nil {
			c = *s.Container + "."
		}
		got = append(got, c+s.Name)
	}
	if want := []string{"App", "App.state", "App.open", "App.async", "App.start", "App.last"}; !slices.Equal(got, want) {
		t.Errorf("symbols %q, want %q (%s)", got, want, r.Error)
	}
	got = nil
	for _, c := range r.Calls {
		got = append(got, c.Callee)
	}
	slices.Sort(got)
	if want := []string{"async", "close", "load", "open", "open", "reopen", "run"}; !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
}

// TestSwiftOwnNames: only self and Self name a method's own type; parent is a variable.
func TestSwiftOwnNames(t *testing.T) {
	r := Parse("Swift", []byte(`struct S {
    func a() {}
    func b(parent: S) {
        parent.a()
        self.a()
    }
}
`), Options{Tables: true})
	var got []string
	for _, c := range r.Calls {
		got = append(got, c.Resolution)
	}
	if want := []string{"none", "same_file"}; !slices.Equal(got, want) {
		t.Errorf("resolutions %q, want %q", got, want)
	}
}

// TestSwiftLocals: a call on a local value is local where the value is seen, and one on a
// property, a parameter of the function or the same value unwrapped is not.
func TestSwiftLocals(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"a property", `own.a()`, "none"},
		{"before and after", `own.a(); let own = Other(); own.b()`, "none local"},
		{"in its own value", `let own = own.a(); own.b()`, "none local"},
		{"beside its block", `do { let own = x; own.a() }; own.b()`, "local none"},
		{"self's", `let own = x; self.own.a()`, "none"},
		{"with a type and no value", `let own: Other; own.a()`, "local"},
		{"the second of two", `let a = 1, own = x; own.a()`, "local"},
		{"a tuple", `let (a, own) = x; own.a()`, "local"},
		{"if let", `if let own = x.make() { own.a() } else { own.b() }; own.c()`, "none local none none"},
		{"the same value", `if let own { own.a() }; guard let own = self.own else { return }; own.b()`, "none none"},
		{"guard let", `guard let own = own.a() else { own.b(); return }; own.c()`, "none none local"},
		{"while let", `while let own = it.next() { own.a() }; own.b()`, "none local none"},
		{"for", `for own in own.a() where own.b() { own.c() }; own.d()`, "none local local none"},
		{"a closure's", `x = { own in own.a() }; y = { (own: T, _ b: Int) in own.b() }; own.c()`, "local local none"},
		{"captured", `x = { [own] in own.a() }; y = { [own = other] in own.b() }`, "none local"},
		{"catch", `do { } catch let own { own.a() }; do { } catch { error.b(); own.c() }`, "local local none"},
		{"a case", `switch v { case .leaf(let own): own.a()
  default: own.b() }`, "local none"},
		{"a case with a tuple", "switch v { case let (a, own): own.a()\n  case own: own.b()\n  default: break }", "local none"},
		{"a nested function's", `func g(to own: Other, own2: Int) { own.a(); own2.b(); to.c() }; own.d()`, "local local none none"},
		{"a longer path", `let own = x; own.view.a()`, "local"},
		{"a parameter", `it.a()`, "none"},
		{"if case", `if case .leaf(let own) = v { own.a() } else { own.b() }; own.c()`, "local none none"},
		{"if case let", `if case let .leaf(own, _) = v, own.a() { own.b() }; if case let own? = own.c() { own.d() }`, "local local none local"},
		{"if case let a tuple", `if case let (a, own) = v { own.a() }; if case let own as Lines = v { own.b() }`, "local local"},
		{"a case with no let", `if case .leaf(own) = v { own.a() }; if case own = v { own.b() }`, "none none"},
		{"guard case", `guard case .leaf(let own) = v, own.a() else { own.b(); return }; own.c()`, "local none local"},
		{"while case", `while case .leaf(let own) = v { own.a() }; own.b()`, "local none"},
		{"case and let", `if case .leaf(let a) = v, let own = x { a.a(); own.b() }; own.c()`, "local local none"},
		{"an empty block", `if let own = x { } else { own.a() }; if let own = x { /* no */ } else if y { own.b() }`, "none none"},
		{"the property again", `let own = x; own.a(); if let own = self.own { own.b() }; do { let own = self?.own ?? y; own.c() }; own.d()`, "local none none local"},
		{"the property captured", `let own = x; y = { [own = self.own] in own.a() }; own.b()`, "none local"},
		{"the property over a parameter", `if let it = self.it { it.a() }; it.b()`, "local none"},
	} {
		r := Parse("Swift", []byte("class V {\n  var own = Lines()\n  func f(it: Lines) {\n    "+c.body+"\n  }\n}\n"), Options{Tables: true})
		if r.Errors > 0 {
			t.Errorf("%s: %d errors", c.name, r.Errors)
		}
		var got []string
		for _, call := range r.Calls {
			if call.Qualifier != nil {
				got = append(got, call.Resolution)
			}
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: %s, want %s", c.name, s, c.want)
		}
	}
}

// A type that a member is read from is a use of that type; a local or a parameter is not.
func TestSwiftStaticUse(t *testing.T) {
	r := Parse("Swift", []byte(`func f(Given: Int) {
  let Own = 1
  _ = Kind.value
  Store.shared.x()
  Log.open()
  _ = Given.magnitude + Own.magnitude + Self.zero.hashValue + value.count
}
`), Options{Tables: true})
	var got []string
	for _, ref := range r.Refs {
		got = append(got, ref.Name)
	}
	if want := []string{"Int", "Kind", "Store", "Log"}; !slices.Equal(got, want) {
		t.Errorf("refs %q, want %q", got, want)
	}
}

// A long chain of calls takes a time that fits its length: no call reads the whole chain before
// it. The called name is long, so that such a look costs far more than the tree.
func TestSwiftLongChain(t *testing.T) {
	// A fast look at the whole chain is still too quick for the clock, so the limit is asked too.
	if s := strings.Repeat("a", maxReceiver+1); receiver(s) != "()." {
		t.Error("a text longer than maxReceiver is read as a path")
	}
	TimeFitsSize(t, 4000, func(n int) time.Duration { return swiftChain(t, strings.Repeat("b", 200), n) })
}

// A chain tens of thousands of calls deep is read whole.
func TestSwiftDeepChain(t *testing.T) { swiftChain(t, "b", 60000) }

// swiftChain parses a chain of n calls of name, checks that every call is there, and answers the time.
func swiftChain(t *testing.T, name string, n int) time.Duration {
	t.Helper()
	src := []byte("func f(){a" + strings.Repeat("."+name+"()", n) + "}")
	var r *Result
	d := OwnTime(func() { r = Parse("Swift", src, Options{Tables: true}) })
	if r.Status != lake.ParseOK || len(r.Calls) != n {
		t.Fatalf("status %s, %d calls, want %d", r.Status, len(r.Calls), n)
	}
	return d
}

// TestSwiftReceiverTypes: a call on a local value has the type the source says the value has.
func TestSwiftReceiverTypes(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"written", `let a: Lines, b: Lines? = x; a.f(); b?.f()`, "Lines Lines"},
		{"no plain name", `let a: [Lines] = [], b: Lines.Mode = x, c: any Lines = x, d: Box<Lines> = x; a.f(); b.f(); c.f(); d.f()`, "- - - -"},
		{"constructed", `let a = Lines(1), b = Lines { 1 }; var c = try? Lines(); a.f(); b.f(); c?.f()`, "Lines Lines Lines"},
		{"cast", `let a = x as? Lines; guard let b = x as? Lines else { return }; let c = x as! Lines ?? y; a?.f(); b.f(); c.f()`, "Lines Lines Lines"},
		{"made", `let a = make(), b = self.make(1), c = try await make(); a.f(); b.f(); c.f()`, "make() make() make()"},
		{"made by another", `let a = store.make(), b = Lines.make(), c = Lines.shared, d = make().other; a.f(); b.f(); c.f(); d.f()`, "- - - -"},
		{"made by a local", `let make = { 1 }; let a = make(), b = inner(); a.f(); b.f(); func inner() -> Lines { x }`, "- -"},
		{"a longer path", `let a = Lines(); a.view.f()`, "-"},
		{"the inner one", `let a = Lines(); do { let a = Other(); a.f(); if x { let a = y; a.f() }; a.f() }; a.f()`, "Other - Other Lines"},
		{"the same value", `let a = Lines(); if let a { a.f() }; let b = b ?? x; b.f(); guard let own = self?.own else { return }; own.f()`, "Lines - -"},
		{"a case has none", `let a = Lines(); if case .leaf(let a) = v { a.f() }; if let a = self.a { a.f() }; a.f()`, "- - Lines"},
		{"parameters", `x = { (a: Lines, b: Lines?, c: [Lines]) in a.f(); b.f(); c.f() }; func g(to a: Lines) { a.f() }`, "Lines Lines - Lines"},
		{"no type said", `for a in x { a.f() }; let (b, c) = Lines(); b.f(); c.f()`, "- - -"},
		{"a property", `own.f()`, "-"},
	} {
		r := Parse("Swift", []byte("class V {\n  var own = Lines()\n  func f(b: Lines?) {\n    "+c.body+"\n  }\n}\n"), Options{Tables: true})
		if r.Errors > 0 {
			t.Errorf("%s: %d errors", c.name, r.Errors)
		}
		var got []string
		for _, call := range r.Calls {
			if call.Callee != "f" {
				continue
			}
			ty := "-"
			if call.ReceiverType != nil {
				ty = *call.ReceiverType
			}
			got = append(got, ty)
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: %s, want %s", c.name, s, c.want)
		}
	}
}
