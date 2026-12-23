package parse

import (
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// Many uses of types far below the declaration they are in take time by their number, not by their
// number and depth: four times the source takes about four times as long.
func TestDeepTypeUses(t *testing.T) {
	rep := strings.Repeat
	for name, c := range map[string]struct {
		lang string
		src  func(n int) string
	}{
		"Swift, nested calls":     {"Swift", func(n int) string { return "func f() { " + rep("g(A.b, ", n) + "1" + rep(")", n) + " }\n" }},
		"Swift, one operator row": {"Swift", func(n int) string { return "let x = A.f()" + rep(" + A.f()", n) + "\n" }},
		"Swift, nested closures":  {"Swift", func(n int) string { return "func f() { " + rep("g { A.b; ", n) + rep("}", n) + " }\n" }},
		"Swift, nested functions": {"Swift", func(n int) string { return rep("func f() { A.b; ", n) + rep("}", n) + "\n" }},
		"Dart, nested calls":      {"Dart", func(n int) string { return "f() { " + rep("g(A.b, ", n) + "1" + rep(")", n) + "; }\n" }},
		"Dart, one operator row":  {"Dart", func(n int) string { return "f() { var x = A.f()" + rep(" + A.f()", n) + "; }\n" }},
		"Dart, nested closures":   {"Dart", func(n int) string { return "f() { " + rep("g(() { A.b; ", n) + rep("});", n) + " }\n" }},
		"Dart, nested functions":  {"Dart", func(n int) string { return rep("f() { A.b; ", n) + rep("}", n) + "\n" }},
	} {
		t.Run(name, func(t *testing.T) {
			took := func(n int) time.Duration {
				b, best := []byte(c.src(n)), time.Duration(0)
				for range 3 {
					t0 := time.Now()
					if r := Parse(c.lang, b, Options{Tables: true}); r.Status != lake.ParseOK || len(r.Refs) < n {
						t.Fatalf("status %s, %d uses of %d", r.Status, len(r.Refs), n)
					}
					if d := time.Since(t0); best == 0 || d < best {
						best = d
					}
				}
				return best
			}
			took(500)
			small, large := took(2000), took(8000)
			t.Logf("%s and %s", small, large)
			if large > 9*small {
				t.Errorf("four times the source took %.1f times as long (%s, %s)", float64(large)/float64(small), small, large)
			}
		})
	}
}
