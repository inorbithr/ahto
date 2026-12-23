//go:build cgo

package parse

import (
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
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
	if r := Parse("Rust", src[:200], Options{Tables: true}); r.Status != lake.ParseOK || len(r.Symbols) != 10 {
		t.Fatalf("a small source has no clock: status %s, %d symbols", r.Status, len(r.Symbols))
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
	src := []byte(strings.Repeat("fn a() { b(c); }\n", 1500))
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

// The tables of a file of very many small items take a time that fits its size: nothing looks
// through all the items again for each one. Four times the items take about four times as long,
// on any machine; with such a look they take about sixteen times as long.
func TestTablesOfManyItems(t *testing.T) {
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
			// The shortest of three: another process on the machine only ever adds time.
			took := func(n int) time.Duration {
				src, best := []byte(c.src(n)), time.Duration(0)
				for range 3 {
					t0 := time.Now()
					r := Parse("Rust", src, Options{Tables: true})
					if d := time.Since(t0); best == 0 || d < best {
						best = d
					}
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
				}
				return best
			}
			small, large := took(n), took(4*n)
			t.Logf("%s, and %s for four times the items", small, large)
			if large > 9*small {
				t.Errorf("four times the items took %.1f times as long (%s, %s)", float64(large)/float64(small), small, large)
			}
		})
	}
}

// longChain parses one item n and 4n times and fails when the time grows with the square of n.
func longChain(t *testing.T, lang, before, item, after string) {
	t.Helper()
	took := func(n int) time.Duration {
		src, best := []byte(before+strings.Repeat(item, n)+after), time.Duration(0)
		for range 3 {
			t0 := time.Now()
			r := Parse(lang, src, Options{Tables: true})
			if d := time.Since(t0); best == 0 || d < best {
				best = d
			}
			if r.Status != lake.ParseOK || len(r.Calls) != n {
				t.Fatalf("status %s, %d calls, want %d", r.Status, len(r.Calls), n)
			}
		}
		return best
	}
	const n = 60000
	if small, large := took(n), took(4*n); large > 9*small {
		t.Errorf("four times the calls took %.1f times as long (%s, %s)", float64(large)/float64(small), small, large)
	}
}
