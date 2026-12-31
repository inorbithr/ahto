package parse

import (
	"context"
	"errors"
	"fmt"
	"path"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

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

// levelBytes is what one level of a nested Go source counts for its turn, as bytes of source: go/parser and the walks over its
// tree call themselves for each level, with up to 1.4 KB of stack (2026-12-31). A source that is as deep as go/parser takes it
// goes alone with 4 GiB of memory, as far as the estimate finds its levels. The other languages need a quarter of that, which is less than tree-sitter may hold for the same
// source (parseHeld) and has given back by then.
const levelBytes = 24

var (
	sourcesAtOnce = sourcesFor(lake.HostMemory())
	sourceTurns   = semaphore.NewWeighted(sourcesAtOnce)
)

// sourcesFor is sourcesAtOnce with so much memory: 2 MiB with 4 GiB or less, or when it is not known. From 8 GiB on it is no
// less than the source that a run holds anyway (lake.parse.max_bytes), so nothing waits there but a Go source of very many
// levels.
func sourcesFor(memory uint64) int64 {
	return max(2<<20, int64(min(memory, 1<<50)>>11)) //nolint:gosec // at most 1<<39
}

// Parse parses src as lang. Go goes through go/parser, the other languages through their
// tree-sitter grammar. A language this build does not parse gives nil.
func Parse(lang string, src []byte, o Options) *Result {
	res, _ := parseWait(context.Background(), 0, lang, src, o) // it fails only with its context
	return res
}

// ErrBusy is that a source got no turn to be parsed within the time its caller waits.
var ErrBusy = errors.New("parse: other large sources are being parsed")

// parseWait is Parse for a caller that waits for its turn as long as ctx, and at most wait (0: any time).
func parseWait(ctx context.Context, wait time.Duration, lang string, src []byte, o Options) (*Result, error) {
	n := int64(len(src))
	if lang == Language && n*levelBytes > freeSource {
		n = max(n, int64(goLevels(src, int(sourcesAtOnce/levelBytes)))*levelBytes)
	}
	if n > freeSource {
		n, turn := min(n, sourcesAtOnce), ctx
		if wait > 0 {
			var cancel context.CancelFunc
			turn, cancel = context.WithTimeout(ctx, wait)
			defer cancel()
		}
		if err := sourceTurns.Acquire(turn, n); err != nil {
			if ctx.Err() == nil {
				err = ErrBusy
			}
			return nil, err
		}
		defer sourceTurns.Release(n)
	}
	return parseApart(lang, src, o), nil
}

// parseApart is parseTimely on a goroutine of its own, for a source that is not very small: the stack of a deep one ends with
// it, a moment after its turn, or with the collection that runs then; the next one takes such a stack first. A worker's own stack would stay as large through the files that follow; one of up to
// parseUntimed bytes takes a few MB at most.
func parseApart(lang string, src []byte, o Options) (res *Result) {
	if len(src) <= parseUntimed {
		return parseTimely(lang, src, o)
	}
	var failed any
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				failed = fmt.Sprintf("%v\n%s", r, debug.Stack())
			}
		}()
		res = parseTimely(lang, src, o)
	}()
	<-done
	if failed != nil {
		panic(failed) // where the caller of parseTimely would meet it
	}
	return res
}

// parseTime ends the work on a source that is slow within its other limits, from its parse to its last row: error recovery
// can cost more with every token, and a walk more with every level. One of up to parseSmall bytes has a quarter of it, one of
// up to parseUntimed is never slow. Of 171,487 real files the slowest took 0.57 s, of those up to parseSmall 0.054 s
// (2026-12-31), so the time decides for no file that is only large, also on a small machine that is busy.
var parseTime = 20 * time.Second

const (
	parseSmall   = 64 << 10
	parseUntimed = 4 << 10
)

// overLimit is what extractor.tick and extractor.row panic with; parseTimely recovers it.
type overLimit struct{}

// clock is set once parseTime is over. It is nil for a source too small to need it.
type clock = *int32

// startClock is the clock of a source of n bytes. The caller calls done at the end.
func startClock(n int) (c clock, done func()) {
	if n <= parseUntimed {
		return nil, func() {}
	}
	most := parseTime
	if n <= parseSmall {
		most /= 4
	}
	c = new(int32)
	timer := time.AfterFunc(most, func() { atomic.StoreInt32(c, 1) })
	return c, func() { timer.Stop() }
}

// parseTimely parses src, and gives it up without a row once its time is over or it has more rows or text than mostRows and mostText.
func parseTimely(lang string, src []byte, o Options) (res *Result) {
	t0 := time.Now()
	var done func()
	o.clock, done = startClock(len(src))
	defer func() {
		done()
		if r := recover(); r != nil {
			if _, ok := r.(overLimit); !ok {
				panic(r)
			}
			res = stopped(o, t0)
		}
	}()
	if lang == Language {
		return Go(src, o)
	}
	if !Parses(lang) {
		return nil
	}
	return treeSitter(lang, src, o)
}

// stopped is the result of a source that was given up: no rows, also none of those already made.
func stopped(o Options, t0 time.Time) *Result {
	return &Result{Status: lake.ParseSyntaxError, Errors: 1, TooLarge: o.MaxNodes > 0, Duration: time.Since(t0),
		Error: "more parser work or memory than the limit for its size, or nested deeper than the limit"}
}
