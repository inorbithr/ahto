package parse

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/lake"
)

const sample = `// Package demo is a test file.
package demo

import (
	"fmt"
	str "strings"
	_ "embed"
	"github.com/x/go-yaml/v3"
)

//go:generate echo hi

// Answer is the answer.
const Answer = 42

var a, b = 1, "two"

/* Point is a point. */
type Point struct {
	X, Y int
	fmt.Stringer
}

type Shape interface {
	Area() float64
}

type List[T any] struct{ items []T }

// Add adds.
func (l *List[T]) Add(v T) { l.items = append(l.items, v) }

func helper(n int) int { return n * Answer }

func Run(p Point, s Shape) error {
	x := helper(p.X)
	fmt.Println(x, str.ToUpper(b), yaml.Marshal)
	var q Point
	_ = q
	m := make(map[string]Point)
	m["k"] = Point{X: 1, Y: a}
	switch v := s.(type) {
	case Shape:
		_ = v.Area()
	}
	f := func(z int) int { return z + 1 }
	_ = f(len(m))
	return nil
}
`

func TestGoTables(t *testing.T) {
	r := Go([]byte(sample), Options{Nodes: true, Tables: true})
	if r.Status != lake.ParseOK || r.Errors != 0 {
		t.Fatalf("status %s errors %d: %s", r.Status, r.Errors, r.Error)
	}

	var syms []string
	for _, s := range r.Symbols {
		c := ""
		if s.Container != nil {
			c = *s.Container + "."
		}
		syms = append(syms, s.Kind+":"+c+s.Name)
	}
	want := []string{"constant:Answer", "variable:a", "variable:b", "struct:Point", "field:Point.X", "field:Point.Y",
		"field:Point.Stringer", "interface:Shape", "interface_method:Shape.Area", "struct:List", "field:List.items",
		"method:List.Add", "function:helper", "function:Run"}
	if !reflect.DeepEqual(syms, want) {
		t.Fatalf("symbols\n got %v\nwant %v", syms, want)
	}
	byName := map[string]lake.SymbolRow{}
	for _, s := range r.Symbols {
		byName[s.Name] = s
	}
	if d := byName["Answer"].Doc; d == nil || *d != "Answer is the answer." {
		t.Errorf("Answer doc %v", d)
	}
	if s := byName["Add"].Signature; s == nil || *s != "(v T)" {
		t.Errorf("Add signature %v", s)
	}
	if !byName["Run"].Exported || byName["helper"].Exported {
		t.Errorf("exported wrong")
	}
	if got := sample[byName["Answer"].StartByte:byName["Answer"].EndByte]; !strings.HasPrefix(got, "// Answer") || !strings.HasSuffix(got, "= 42") {
		t.Errorf("Answer span %q", got)
	}
	if byName["helper"].BodyHash == nil {
		t.Errorf("no body hash")
	}

	var imps []string
	for _, i := range r.Imports {
		imps = append(imps, i.Name+"="+i.Path)
	}
	if want := []string{"fmt=fmt", "str=strings", "_=embed", "yaml=github.com/x/go-yaml/v3"}; !reflect.DeepEqual(imps, want) {
		t.Errorf("imports %v", imps)
	}

	calls := map[string]lake.CallRow{}
	for _, c := range r.Calls {
		calls[c.Callee] = c
	}
	check := func(callee, res string) {
		t.Helper()
		c, ok := calls[callee]
		if !ok {
			t.Errorf("no call %s", callee)
			return
		}
		if c.Resolution != res {
			t.Errorf("call %s resolution %s, want %s", callee, c.Resolution, res)
		}
	}
	check("helper", "same_file")
	check("Println", "import")
	check("ToUpper", "import")
	check("append", "predeclared")
	check("make", "predeclared")
	check("Area", "local")
	check("f", "local")
	if c := calls["ToUpper"]; c.ImportPath == nil || *c.ImportPath != "strings" {
		t.Errorf("ToUpper path %v", c.ImportPath)
	}
	if c := calls["helper"]; c.CallerIdx == nil || r.Symbols[*c.CallerIdx].Name != "Run" || r.Symbols[*c.TargetSymbolIdx].Name != "helper" {
		t.Errorf("helper call %+v", c)
	}

	refs := map[string][]lake.SymbolRefRow{}
	for _, rf := range r.Refs {
		refs[rf.Name] = append(refs[rf.Name], rf)
	}
	for _, local := range []string{"x", "q", "m", "v", "z", "l", "T", "p", "s", "items", "X", "Y"} {
		if len(refs[local]) > 0 {
			t.Errorf("ref to local or field %s: %+v", local, refs[local])
		}
	}
	if rs := refs["Answer"]; len(rs) != 1 || rs[0].Resolution != "same_file" || r.Symbols[*rs[0].SymbolIdx].Name != "helper" {
		t.Errorf("Answer refs %+v", rs)
	}
	if rs := refs["Point"]; len(rs) < 3 || rs[0].Kind != "type" {
		t.Errorf("Point refs %+v", rs)
	}
	if rs := refs["Marshal"]; len(rs) != 1 || rs[0].Resolution != "import" || *rs[0].Qualifier != "yaml" {
		t.Errorf("Marshal refs %+v", rs)
	}
	if rs := refs["Stringer"]; len(rs) != 1 || rs[0].Kind != "type" {
		t.Errorf("Stringer refs %+v", rs)
	}
	if len(refs["a"]) != 1 || len(refs["b"]) != 1 {
		t.Errorf("a b refs %+v %+v", refs["a"], refs["b"])
	}
	for _, pre := range []string{"int", "error", "nil", "any", "float64", "string"} {
		if len(refs[pre]) > 0 {
			t.Errorf("predeclared ref %s", pre)
		}
	}

	var dirs, docs int
	for _, c := range r.Comments {
		if c.Directive {
			dirs++
		}
		if c.SymbolIdx != nil {
			docs++
		}
	}
	if len(r.Comments) != 5 || dirs != 1 || docs != 3 {
		t.Errorf("comments %d directives %d docs %d", len(r.Comments), dirs, docs)
	}
	if r.Comments[3].Kind != "block" {
		t.Errorf("block comment kind %s", r.Comments[3].Kind)
	}

	if r.Nodes[0].Kind != "File" || r.Nodes[0].Parent != -1 {
		t.Errorf("root %+v", r.Nodes[0])
	}
	for i, n := range r.Nodes[1:] {
		if n.Parent < 0 || int(n.Parent) > i || n.Depth != r.Nodes[n.Parent].Depth+1 {
			t.Fatalf("node %d %+v", i+1, n)
		}
	}
	back := NodesFromRows(NodeRows("b", r.Nodes))
	if !reflect.DeepEqual(back, r.Nodes) {
		t.Errorf("node round trip differs")
	}
}

// TestGoChainQualifier: a call through a chain of names keeps the chain as its
// qualifier, local when it starts at a local name; a chain never resolves as an import,
// and a call through any other expression has no qualifier.
func TestGoChainQualifier(t *testing.T) {
	src := `package p

import "os"

type S struct{ rt struct{ in *os.File } }

func (s *S) Go() {
	s.rt.in.Close()
	os.Stdout.Write(nil)
	f().Run()
}

func f() *S { return nil }
`
	r := Go([]byte(src), Options{Tables: true})
	got := map[string]string{}
	for _, c := range r.Calls {
		q := "<nil>"
		if c.Qualifier != nil {
			q = *c.Qualifier
		}
		got[c.Callee] = q + " " + c.Resolution
	}
	for callee, want := range map[string]string{"Close": "s.rt.in local", "Write": "os.Stdout none", "Run": "<nil> value"} {
		if got[callee] != want {
			t.Errorf("call %s = %q, want %q", callee, got[callee], want)
		}
	}
}

func TestGoSyntaxError(t *testing.T) {
	r := Go([]byte("package p\n\nfunc F() { x := \n}\n\nfunc G() {}\n"), Options{Nodes: true, Tables: true})
	if r.Status != lake.ParseSyntaxError || r.Errors == 0 || r.Error == "" {
		t.Fatalf("got %+v", r)
	}
	if len(r.Nodes) == 0 || len(r.Symbols) == 0 {
		t.Errorf("no partial rows: %d nodes %d symbols", len(r.Nodes), len(r.Symbols))
	}
	if r := Go([]byte("not go at all"), Options{Nodes: true, Tables: true}); r.Status != lake.ParseSyntaxError {
		t.Errorf("garbage parsed: %+v", r.Status)
	}
}

func TestNodeRowsUTF8(t *testing.T) {
	r := Go([]byte("package p\n\nvar s = \"\xff\"\n"), Options{Nodes: true})
	rows := NodeRows("b", r.Nodes)
	raw := 0
	for _, row := range rows {
		if row.NameRaw != nil {
			raw++
		}
	}
	if raw != 1 {
		t.Errorf("raw names %d", raw)
	}
	if !reflect.DeepEqual(NodesFromRows(rows), r.Nodes) {
		t.Errorf("round trip")
	}
}

// TestTablesUTF8: the VARCHAR columns stay valid UTF-8, as DuckDB refuses a Parquet file
// with a bad string. An import of "\xff" is valid Go; a bad byte in a name is not.
func TestTablesUTF8(t *testing.T) {
	r := Go([]byte("package p\n\nimport \"\\xff\"\n\nfunc a\xffb() { a\xffb() }\n"), Options{Tables: true})
	if r.Status != lake.ParseSyntaxError || len(r.Imports) != 1 || r.Imports[0].Path != `"\xff"` {
		t.Fatalf("status %s imports %+v", r.Status, r.Imports)
	}
	var names []string
	for _, s := range r.Symbols {
		names = append(names, s.Name)
	}
	for _, c := range r.Calls {
		names = append(names, c.Callee)
	}
	for _, s := range append(names, r.Error, r.Imports[0].Name) {
		if !utf8.ValidString(s) {
			t.Errorf("not UTF-8: %q", s)
		}
	}
	if len(names) == 0 {
		t.Errorf("no names recovered")
	}
}

func TestImportName(t *testing.T) {
	for in, want := range map[string]string{
		"fmt": "fmt", "gopkg.in/yaml.v3": "yaml", "github.com/a/go-bar": "bar", "k8s.io/api/v1": "api",
		"github.com/a/b/v2": "b", "github.com/x/foo-go": "foo",
	} {
		if got := importName(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// A change to Rust rows bumps the Rust version only: a Rust blob parsed at the shared
// tree-sitter version is stale, a blob of another language at that version is not.
func TestVersionOfPerLanguage(t *testing.T) {
	for _, lang := range []string{"Python", "Java", "Cairo"} {
		if v := versionOf(lang); v != TreeSitterVersion {
			t.Errorf("versionOf(%s) = %d, want %d", lang, v, TreeSitterVersion)
		}
	}
	if int64(TreeSitterVersion) >= int64(versionOf("Rust")) {
		t.Errorf("a Rust blob at version %d is not stale (Rust is %d)", TreeSitterVersion, versionOf("Rust"))
	}
	for _, lang := range []string{"JavaScript"} {
		if versionOf(lang) != JavaScriptVersion || JavaScriptVersion <= TreeSitterVersion {
			t.Errorf("versionOf(%s) = %d, want %d above %d", lang, versionOf(lang), JavaScriptVersion, TreeSitterVersion)
		}
	}
	for _, lang := range []string{"TypeScript", "TSX"} {
		if versionOf(lang) != TypeScriptVersion || TypeScriptVersion <= TreeSitterVersion {
			t.Errorf("versionOf(%s) = %d, want %d above %d", lang, versionOf(lang), TypeScriptVersion, TreeSitterVersion)
		}
	}
	if versionOf(Language) != Version {
		t.Errorf("Go version = %d, want %d", versionOf(Language), Version)
	}
	for _, lang := range []string{"Rust", "Python"} {
		want := " v" + strconv.Itoa(versionOf(lang))
		if got := treeSitterParser(lang); !strings.HasSuffix(got, want) {
			t.Errorf("treeSitterParser(%s) = %q, want suffix %q", lang, got, want)
		}
	}
}
