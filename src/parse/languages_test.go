package parse

import (
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/filerole"
)

// TestJSExtsMatchLanguages: the one list of JavaScript and TypeScript extensions
// (filerole.JSExts, which the relevant_tests SQL and the security scan use) is the set of
// extensions this table gives a JavaScript, TypeScript or TSX language, so a new one cannot be
// added to one and forgotten in the other.
func TestJSExtsMatchLanguages(t *testing.T) {
	var table []string
	for ext, lang := range extensions {
		if lang == "JavaScript" || lang == "TypeScript" || lang == "TSX" {
			table = append(table, ext)
		}
	}
	slices.Sort(table)
	want := slices.Clone(filerole.JSExts)
	slices.Sort(want)
	if !slices.Equal(table, want) {
		t.Errorf("language table JS/TS extensions = %v, filerole.JSExts = %v", table, want)
	}
}

// TestJavaExtsMatchLanguages (issue 928): the Java extensions the relevant_tests SQL names are
// the ones the parser's language table gives Java.
func TestJavaExtsMatchLanguages(t *testing.T) {
	var table []string
	for ext, lang := range extensions {
		if lang == "Java" {
			table = append(table, ext)
		}
	}
	slices.Sort(table)
	want := slices.Clone(filerole.JavaExts)
	slices.Sort(want)
	if !slices.Equal(table, want) {
		t.Errorf("language table Java extensions = %v, filerole.JavaExts = %v", table, want)
	}
}

// TestRustGoPythonExtsMatchLanguages (issue 933): the extensions the relevant_tests SQL names
// for Rust, Go and Python are ones the parser's table gives that language.
func TestRustGoPythonExtsMatchLanguages(t *testing.T) {
	for lang, exts := range map[string][]string{"Rust": filerole.RustExts, "Go": filerole.GoExts, "Python": filerole.PythonExts} {
		for _, e := range exts {
			if got := extensions[e]; got != lang {
				t.Errorf("%s is %q in the language table, want %s", e, got, lang)
			}
		}
	}
}
