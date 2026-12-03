package probe

import "testing"

// The off path of a site that captures a pointer, an interface and a func: the guard
// is two atomic loads and the values are never made. Run with -benchmem: 0 allocs.
func BenchmarkSiteOffPointers(b *testing.B) {
	var s Site
	p, n := &ptrPlain{1, "x"}, &ptrNode{}
	var i ptrNamer
	f := func() {}
	b.ReportAllocs()
	for range b.N {
		if s.On() {
			s.Hit(b.Context(), Ptr("p", p), Ref("n", n), Type("i", i), Func("f", f, f != nil))
		}
	}
}

// The off path of a site that captures a struct field by field and a pointer to one.
func BenchmarkSiteOffGroups(b *testing.B) {
	var s Site
	m := &ptrMixed{}
	b.ReportAllocs()
	for range b.N {
		if s.On() {
			s.Hit(b.Context(), mixedFields(m), mixedFields(nil))
		}
	}
}
