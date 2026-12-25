//go:build cgo

package parse

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// dartRows are the symbols of src as "kind container.name", its imports as
// "kind path alias name" and its calls as "qualifier.callee".
func dartRows(t *testing.T, src string) (syms, imps, calls []string) {
	t.Helper()
	r := Parse("Dart", []byte(src), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	for _, s := range r.Symbols {
		name := s.Name
		if s.Container != nil {
			name = *s.Container + "." + name
		}
		if s.Exported {
			name += " exported"
		}
		syms = append(syms, s.Kind+" "+name)
	}
	for _, i := range r.Imports {
		imps = append(imps, strings.Join([]string{str(i.Kind), i.Path, str(i.Alias), i.Name}, "|"))
	}
	for _, c := range r.Calls {
		calls = append(calls, str(c.Qualifier)+"|"+c.Callee+"|"+c.Resolution)
	}
	return syms, imps, calls
}

func TestDartDeclarations(t *testing.T) {
	syms, _, _ := dartRows(t, `class A {
  int? x, y;
  static const k = 1;
  A();
  A.named();
  int get g => 1;
  set s(int v) {}
  void _hidden() { var local = 1; void inner() {} }
}
class _B { void m() {} }
extension on A { void added() {} }
extension _X on A { void more() {} }
extension E on List<int> { void sum() {} }
const c = 1;
final f = 2;
var v = 3;
void top() {}
`)
	want := []string{
		"type A exported", "field A.x exported", "field A.y exported", "constant A.k exported",
		"method A.A exported", "method A.named exported", "method A.g exported", "method A.s exported", "method A._hidden",
		"type _B", "method _B.m exported", "method A.added", "type _X", "method A.more", "type E exported", "method List.sum exported",
		"constant c exported", "constant f exported", "variable v exported", "function top exported",
	}
	if !slices.Equal(syms, want) {
		t.Errorf("symbols\n%q\nwant\n%q", syms, want)
	}
}

func TestDartImports(t *testing.T) {
	_, imps, calls := dartRows(t, `import 'dart:async';
import 'package:app/a.dart' as a;
import 'b.dart' show one, two hide three;
import 'c_stub.dart' if (dart.library.io) 'c_io.dart';
export '../d.dart' show four;
part 'e.g.dart';
void f() { a.go(); one(); }
`)
	want := []string{
		"|dart:async||*", "|package:app/a.dart|a|*", "|b.dart||one", "|b.dart||two", "|c_stub.dart||*", "|c_io.dart||*",
		"export|../d.dart||*", "part|e.g.dart||*",
	}
	if !slices.Equal(imps, want) {
		t.Errorf("imports\n%q\nwant\n%q", imps, want)
	}
	if want := []string{"a|go|import", "|one|import"}; !slices.Equal(calls, want) {
		t.Errorf("calls %q, want %q", calls, want)
	}
	if _, imps, _ := dartRows(t, "part of '../e.dart';\n"); !slices.Equal(imps, []string{"part_of|../e.dart||*"}) {
		t.Errorf("part of a uri: %q", imps)
	}
	if _, imps, _ := dartRows(t, "part of my.lib;\n"); !slices.Equal(imps, []string{"part_of|my.lib||*"}) {
		t.Errorf("part of a name: %q", imps)
	}
}

// A type that a member is read from is a use of that type, so a test that only reads
// Kind.value or calls Store.open() still names it.
func TestDartStaticUse(t *testing.T) {
	r := Parse("Dart", []byte(`import 'a.dart' as p;
void f(Object o) { Kind.one; _Log.instance.clear(); Store.open(); p.Mode.two; o.hashCode; x?.y; }
void g(int X) { var Y = 1; X.abs(); Y.abs(); [].map((Z) => Z.x); }
void h() { On.a = 1; Or.b ??= 1; Up.c++; find(Arg, k: Named, p.Pre); final l = [Item, {Key: Value}]; if (o == Eq) {} l = c ? Yes : No; return Ret; }
Object i(int X) => switch (o) { Low.a => 1, p.Far.b || Lit => 2, kMax => X, _ => f(X, (Z) => Z, low, p.low) };
var t = Top;
`), Options{Tables: true})
	var got []string
	for _, ref := range r.Refs {
		q := ""
		if ref.Qualifier != nil {
			q = *ref.Qualifier + "."
		}
		got = append(got, q+ref.Name)
	}
	if want := []string{"Object", "Kind", "_Log", "Store", "p.Mode", "int",
		"On", "Or", "Up", "Arg", "Named", "p.Pre", "Item", "Key", "Value", "Eq", "Yes", "No", "Ret", "Object", "int", "Low", "p.Far", "Lit", "Top"}; !slices.Equal(got, want) {
		t.Errorf("refs %q, want %q", got, want)
	}
}

// The value of a top-level variable is read once.
func TestDartTopLevelValue(t *testing.T) {
	for _, src := range []string{"var a = f(Kind.one);\n", "final Object a = f(Kind.one), b = 1;\n", "class A { static final a = f(Kind.one); }\n"} {
		r := Parse("Dart", []byte(src), Options{Tables: true})
		n := 0
		for _, x := range r.Refs {
			if x.Name == "Kind" {
				n++
			}
		}
		if len(r.Calls) != 1 || n != 1 {
			t.Errorf("%d calls and %d uses, want one of each: %s", len(r.Calls), n, src)
		}
	}
}

// Only a test or testWidgets call with a plain title and a body declares a test.
func TestDartTests(t *testing.T) {
	syms, _, _ := dartRows(t, `import 'package:test/test.dart' as t;
void main() {
  group('g', () {
    test('one', () {});
    testWidgets("two", (tester) async {});
    t.test(r'three\d', () {});
    test('adj' 'acent', () {});
    test('in $loop', () {});
    test(name, () {});
    test('alone');
    other.test('not', () {});
  });
}
`)
	var got []string
	for _, s := range syms {
		if strings.HasPrefix(s, "test ") {
			got = append(got, strings.TrimPrefix(s, "test "))
		}
	}
	if want := []string{`one`, `two`, `three\d`, `adj`}; !slices.Equal(got, want) {
		t.Errorf("tests %q, want %q", got, want)
	}
}

// A broken or unfinished file gives what can be read and never stops the parse.
func TestDartBrokenSources(t *testing.T) {
	var src string
	for _, s := range tsSamples {
		if s.lang == "Dart" {
			src = s.src
		}
	}
	for i := range len(src) {
		Parse("Dart", []byte(src[:i]), Options{Nodes: true, Tables: true})
	}
	for _, bad := range []string{"'", "'''", "r'", "'${", "/*", "/* /*", "}}}}", "((((", "class {", "void (", "@", "#", "\xff\xfe", "a\x00b", ""} {
		Parse("Dart", []byte(bad), Options{Nodes: true, Tables: true})
	}
	r := Parse("Dart", []byte("void good() { helper(); }\nvoid bad( {\n"), Options{Tables: true})
	if r.Status != lake.ParseSyntaxError || !slices.ContainsFunc(r.Symbols, func(s lake.SymbolRow) bool { return s.Name == "good" }) {
		t.Errorf("status %s, symbols %+v: want the whole function before the broken one", r.Status, r.Symbols)
	}
}

func TestDartLongAndDeep(t *testing.T) {
	var long strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&long, "void f%d() { g(%d); }\n", i, i)
	}
	r := Parse("Dart", []byte(long.String()), Options{Tables: true})
	if r.Status != lake.ParseOK || len(r.Symbols) != 20000 || len(r.Calls) != 20000 {
		t.Errorf("long file: status %s, %d symbols, %d calls", r.Status, len(r.Symbols), len(r.Calls))
	}
	for _, deep := range []string{
		"void f() " + strings.Repeat("{ if (true) ", 2000) + strings.Repeat("}", 2000) + "\n",
		"var a = " + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + ";\n",
		strings.Repeat("class S { ", 2000) + strings.Repeat("}", 2000) + "\n",
		strings.Repeat("/*", 100000),
	} {
		Parse("Dart", []byte(deep), Options{Nodes: true, Tables: true})
	}
}

// super.x() is the method of the parent class, so it is not linked to the one declared here.
func TestDartSuperCall(t *testing.T) {
	_, _, calls := dartRows(t, "class A extends B {\n  void x() { super.x(); }\n  void y() { this.x(); }\n}\n")
	if want := []string{"super|x|none", "this|x|same_file"}; !slices.Equal(calls, want) {
		t.Errorf("calls %q, want %q", calls, want)
	}
}

// A long chain of calls takes a time that fits its length: no call reads the chain before it.
func TestDartLongChain(t *testing.T) {
	TimeFitsSize(t, 4000, func(n int) time.Duration { return callChain(t, "Dart", "f(){a", strings.Repeat("b", 200), ";}", n) })
}
