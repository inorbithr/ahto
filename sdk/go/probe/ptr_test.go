package probe

import (
	"strconv"
	"strings"
	"testing"
)

type ptrPlain struct {
	a int
	b string
}

type ptrNode struct{ next *ptrNode }

func (n *ptrNode) Next() *ptrNode { return n.next }

type ptrNamer interface{ Name() string }

func TestPtrRefTypeFunc(t *testing.T) {
	var np *ptrPlain
	var nn *ptrNode
	var ni ptrNamer
	var nf func()
	cases := []struct {
		v    Var
		kind byte
		s    string
	}{
		{Ptr("p", np), kindString, "nil"},
		{Ptr("p", &ptrPlain{1, "x"}), kindAny, ""},
		{Ref("n", nn), kindString, "nil"},
		{Ref("n", &ptrNode{}), kindString, "*probe.ptrNode"},
		{Type("i", ni), kindString, "nil"},
		{Type("i", &ptrPlain{}), kindString, "*probe.ptrPlain"},
		{Func("f", nf, nf != nil), kindString, "nil"},
		{Func("f", func(int) string { return "" }, true), kindString, "func(int) string"},
	}
	for i, c := range cases {
		if c.v.kind != c.kind || c.v.s != c.s {
			t.Errorf("case %d: kind %d s %q, want %d %q", i, c.v.kind, c.v.s, c.kind, c.s)
		}
	}
	if got, ok := Ptr("p", &ptrPlain{1, "x"}).a.(ptrPlain); !ok || got.a != 1 {
		t.Errorf("Ptr copies the pointee, got %v", Ptr("p", &ptrPlain{1, "x"}).a)
	}
}

// With the site off nothing is built, so the typed values cost nothing; with it on, none
// of these but Ptr allocates, and a pointer passed in does not escape.
func TestPtrNoEscape(t *testing.T) {
	p, n := &ptrPlain{1, "x"}, &ptrNode{}
	var sink Var
	var nf func()
	if a := testing.AllocsPerRun(100, func() { sink = Ref("n", n); sink = Type("i", n); sink = Func("f", nf, false) }); a != 0 {
		t.Errorf("Ref, Type, Func allocate %v", a)
	}
	_ = sink
	_ = p
}

// mixedFields makes the Group the rewriter builds for a struct with one field of each
// kind that holds a pointer, and for a pointer to it.
func mixedFields(p *ptrMixed) Var {
	return Group("m", p == nil,
		Int64("n", int64(Deref(p).n)),
		Int("xs.len", len(Deref(p).xs)),
		Int("m.len", len(Deref(p).m)),
		Ref("next", Deref(p).next),
		Type("i", any(Deref(p).i)),
		Func("f", Deref(p).f, Deref(p).f != nil),
		String("Token", "hunter2"))
}

type ptrMixed struct {
	n    int
	xs   []int
	m    map[string]int
	next *ptrNode
	i    ptrNamer
	f    func(int) string
}

func render1(c *capture, v Var) string {
	var b strings.Builder
	render(&b, c.value(v), true)
	return b.String()
}

func TestGroupFieldsAndPointerToStruct(t *testing.T) {
	m := &ptrMixed{n: 3, xs: []int{1, 2}, m: map[string]int{"a": 1}, next: &ptrNode{}, i: &ptrNamed{}, f: func(int) string { return "" }}
	want := `{"n":3,"xs.len":2,"m.len":1,"next":"*probe.ptrNode","i":"*probe.ptrNamed","f":"func(int) string","Token":"[redacted]"}`
	if got := render1(&capture{left: MaxBytes}, mixedFields(m)); got != want {
		t.Errorf("pointer: %s\nwant %s", got, want)
	}
	if got := render1(&capture{left: MaxBytes}, mixedFields(nil)); got != "nil" {
		t.Errorf("nil pointer: %s", got)
	}
	var z ptrMixed
	want = `{"n":0,"xs.len":0,"m.len":0,"next":"nil","i":"nil","f":"nil","Token":"[redacted]"}`
	if got := render1(&capture{left: MaxBytes}, mixedFields(&z)); got != want {
		t.Errorf("zero fields: %s\nwant %s", got, want)
	}
}

// A group past MaxDepth is cut, and one past the byte budget stops at the fields that fit.
func TestGroupDepthAndBytes(t *testing.T) {
	g := Group("a", false, Group("b", false, Group("c", false, Group("d", false, Int("n", 1)))))
	if got, want := render1(&capture{left: MaxBytes}, g), `{"b":{"c":{"d":"{…}"}}}`; got != want {
		t.Errorf("depth: %s, want %s", got, want)
	}
	var kids []Var
	for i := range 40 {
		kids = append(kids, String("f"+strconv.Itoa(i), strings.Repeat("x", 100)))
	}
	c := &capture{left: 500}
	out := render1(c, Group("big", false, kids...))
	if n := strings.Count(out, `"f`); n == 0 || n >= 40 {
		t.Errorf("budget not applied: %d fields in %d bytes", n, len(out))
	}
}

type ptrNamed struct{}

func (*ptrNamed) Name() string { return "" }
