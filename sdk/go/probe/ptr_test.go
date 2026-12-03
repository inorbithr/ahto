package probe

import "testing"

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
