package parse

import (
	"path"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/query"
)

// extensions maps a file extension to the go-enry name of its language, as
// file_versions.language holds it, for the languages ahto parses.
var extensions = map[string]string{
	".go": "Go",
	".rs": "Rust",
	".c":  "C", ".h": "C",
	".cc": "C++", ".cpp": "C++", ".cxx": "C++", ".c++": "C++", ".hh": "C++", ".hpp": "C++", ".hxx": "C++", ".h++": "C++",
	".php": "PHP",
	".js":  "JavaScript", ".mjs": "JavaScript", ".cjs": "JavaScript", ".jsx": "JavaScript",
	".ts": "TypeScript", ".mts": "TypeScript", ".cts": "TypeScript",
	".tsx": "TSX",
	".py":  "Python", ".pyi": "Python",
	".java": "Java",
	// Blockchain languages. go-enry knows all of them but FunC; a file go-enry gives no
	// language is parsed by its extension.
	".sol":   "Solidity",
	".cairo": "Cairo",
	".fc":    "FunC", ".func": "FunC",
	".nr":     "Noir",
	".circom": "Circom",
	".tact":   "Tact",
	".move":   "Move",
	".sw":     "Sway",
}

// LanguageOf is the language ahto parses the file at p as, by its extension, or "" when it
// parses none. A build without cgo parses Go only.
func LanguageOf(p string) string {
	lang := extensions[strings.ToLower(path.Ext(p))]
	if !Parses(lang) {
		return ""
	}
	return lang
}

func init() { query.LanguageOf = LanguageOf }

// Supported is whether ahto parses the file at path p.
func Supported(p string) bool { return LanguageOf(p) != "" }

// Parses is whether this build parses lang, a go-enry language name.
func Parses(lang string) bool { return lang == Language || slices.Contains(treeSitterLanguages, lang) }

// Languages are the languages this build parses, Go first.
func Languages() []string { return append([]string{Language}, treeSitterLanguages...) }

// Extensions are the file extensions of the languages this build parses, sorted.
func Extensions() []string {
	var out []string
	for _, lang := range Languages() {
		out = append(out, ExtensionsOf(lang)...)
	}
	slices.Sort(out)
	return out
}

// ExtensionsOf are the file extensions parsed as lang, sorted; none for a language this
// build does not parse.
func ExtensionsOf(lang string) []string {
	if !Parses(lang) {
		return nil
	}
	var out []string
	for ext, l := range extensions {
		if l == lang {
			out = append(out, ext)
		}
	}
	slices.Sort(out)
	return out
}

// ParserOf names the parser of lang and the extraction version, as parse_status.parser
// holds it; "" for a language this build does not parse.
func ParserOf(lang string) string {
	if lang == Language {
		return Parser
	}
	return treeSitterParser(lang)
}

// Parse parses src as lang. Go goes through go/parser, the other languages through their
// tree-sitter grammar. A language this build does not parse gives nil.
func Parse(lang string, src []byte, o Options) *Result {
	if lang == Language {
		return Go(src, o)
	}
	if !Parses(lang) {
		return nil
	}
	return treeSitter(lang, src, o)
}
