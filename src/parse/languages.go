package parse

import (
	"context"
	"path"
	"slices"
	"strings"

	"golang.org/x/sync/semaphore"

	"github.com/inorbithr/ahto/src/lake"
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
	".java":  "Java",
	".swift": "Swift",
	".dart":  "Dart",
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

// freeSource is the size up to which a source is parsed at any time. The larger ones that are parsed at the same time, for a
// run and for a caller (Load) alike, are together at most sourcesAtOnce, and one over it goes alone: a tree may take hundreds
// of times its source while it is made, and every worker of a run holds one.
const freeSource = 64 << 10

var (
	sourcesAtOnce = sourcesFor(lake.HostMemory())
	sourceTurns   = semaphore.NewWeighted(sourcesAtOnce)
)

// sourcesFor is sourcesAtOnce with so much memory: 2 MiB with 4 GiB or less, or when it is not known. From 8 GiB on it is no
// less than the source that a run holds anyway (lake.parse.max_bytes), so nothing waits there.
func sourcesFor(memory uint64) int64 {
	return max(2<<20, int64(min(memory, 1<<50)>>11)) //nolint:gosec // at most 1<<39
}

// Parse parses src as lang. Go goes through go/parser, the other languages through their
// tree-sitter grammar. A language this build does not parse gives nil.
func Parse(lang string, src []byte, o Options) *Result {
	if len(src) > freeSource {
		n := min(int64(len(src)), sourcesAtOnce)
		_ = sourceTurns.Acquire(context.Background(), n) // it fails only with its context
		defer sourceTurns.Release(n)
	}
	if lang == Language {
		return Go(src, o)
	}
	if !Parses(lang) {
		return nil
	}
	return treeSitter(lang, src, o)
}
