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
// through all the items again for each one. Before, these took from 12 s to minutes.
func TestTablesOfManyItems(t *testing.T) {
	const n = 400000
	for name, c := range map[string]struct {
		src     string
		symbols int
	}{
		"functions":              {strings.Repeat("fn a(){}\n", n) + "#[test]\nfn b(){}\n", n + 1},
		"modules":                {strings.Repeat("mod a;\n", n), 0},
		"one line":               {"// a\n;" + strings.Repeat("fn a(){}", n), n},
		"attributes, then items": {"// a\n" + strings.Repeat("#![a]\n", n/2) + ";\n" + strings.Repeat("fn a(){}\n", n/2), n / 2},
		"re-exports":             {"mod m {" + strings.Repeat("pub fn a(){}\n", n/4) + "}\npub use m::*;\n", n / 4},
	} {
		t.Run(name, func(t *testing.T) {
			t0 := time.Now()
			r := Parse("Rust", []byte(c.src), Options{Tables: true})
			if d := time.Since(t0); d > 10*time.Second {
				t.Errorf("took %s", d)
			} else {
				t.Logf("%s, %d bytes", d.Round(time.Millisecond), len(c.src))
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
			if fns != c.symbols || (tests == 1) != (name == "functions") {
				t.Errorf("%s: %d functions, want %d; %d tests", r.Status, fns, c.symbols, tests)
			}
		})
	}
}
