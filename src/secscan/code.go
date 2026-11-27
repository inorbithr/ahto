package secscan

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"
)

// lang is a language the call rules read: it says what a comment, a string and a constant
// argument look like.
type lang int

const (
	langOther lang = iota
	langGo
	langC
	langRust
	langPython
	langJS
)

func langOf(ext string) lang {
	switch {
	case contains(goExt, ext):
		return langGo
	case contains(cExt, ext):
		return langC
	case contains(rustExt, ext):
		return langRust
	case contains(pythonExt, ext):
		return langPython
	case contains(jsExt, ext):
		return langJS
	}
	return langOther
}

// mask returns a copy of data with every comment turned into spaces and, unless
// keepStrings, the contents of every string and character literal too. Newlines and the
// quotes stay, so offsets and lines are data's. A call rule matches the masked text, so a
// call named in a comment, a doc string or a message is not a call; the arguments of a
// call are read with the strings kept.
func mask(data []byte, l lang, keepStrings bool) []byte {
	out := bytes.Clone(data)
	blank := func(from, to int) {
		for k := from; k < to; k++ {
			if out[k] != '\n' {
				out[k] = ' '
			}
		}
	}
	n := len(data)
	for i := 0; i < n; {
		c := data[i]
		switch {
		case c == '#' && l == langPython, c == '/' && l != langPython && i+1 < n && data[i+1] == '/':
			j := lineEnd(data, i)
			blank(i, j)
			i = j
		case c == '/' && l != langPython && i+1 < n && data[i+1] == '*':
			j := blockEnd(data, i, l == langRust)
			blank(i, j)
			i = j
		case c == 'r' && l == langRust && rustRawStart(data, i):
			from, to, next := rustRaw(data, i)
			if !keepStrings {
				blank(from, to)
			}
			i = next
		case c == '"' || c == '\'' || c == '`':
			from, to, next, ok := quoted(data, i, l)
			if !ok {
				i++
				continue
			}
			if !keepStrings {
				blank(from, to)
			}
			i = next
		default:
			i++
		}
	}
	return out
}

func lineEnd(data []byte, i int) int {
	if j := bytes.IndexByte(data[i:], '\n'); j >= 0 {
		return i + j
	}
	return len(data)
}

// blockEnd is the offset after the block comment that starts at i; Rust's nest.
func blockEnd(data []byte, i int, nest bool) int {
	depth := 1
	for j := i + 2; j < len(data); {
		switch {
		case nest && data[j] == '/' && j+1 < len(data) && data[j+1] == '*':
			depth++
			j += 2
		case data[j] == '*' && j+1 < len(data) && data[j+1] == '/':
			depth--
			j += 2
			if depth == 0 {
				return j
			}
		default:
			j++
		}
	}
	return len(data)
}

func ident(c byte) bool {
	return c == '_' || c >= 0x80 || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// rustRawStart says whether a raw string (r"..", r#".."#, br"..", cr"..") starts at i.
func rustRawStart(data []byte, i int) bool {
	if i > 0 && ident(data[i-1]) && (data[i-1] != 'b' && data[i-1] != 'c' || i >= 2 && ident(data[i-2])) {
		return false
	}
	j := i + 1
	for j < len(data) && data[j] == '#' {
		j++
	}
	return j < len(data) && data[j] == '"'
}

func rustRaw(data []byte, i int) (from, to, next int) {
	j := i + 1
	for data[j] == '#' {
		j++
	}
	from = j + 1
	end := append([]byte{'"'}, data[i+1:j]...)
	k := bytes.Index(data[from:], end)
	if k < 0 {
		return from, len(data), len(data)
	}
	return from, from + k, from + k + len(end)
}

// quoted finds the literal whose quote is at i: its contents are data[from:to] and the
// text after it starts at next. ok is false when the quote starts no literal: a Rust
// lifetime, a C++ digit separator, a backquote outside Go and JavaScript.
func quoted(data []byte, i int, l lang) (from, to, next int, ok bool) {
	q, n := data[i], len(data)
	if l == langOther {
		return 0, 0, 0, false
	}
	switch q {
	case '`':
		switch l {
		case langGo: // a raw string: no escapes, may span lines
			k := bytes.IndexByte(data[i+1:], '`')
			if k < 0 {
				return i + 1, n, n, true
			}
			return i + 1, i + 1 + k, i + 2 + k, true
		case langJS: // a template
			from, to, next = scanQuoted(data, i+1, '`', true)
			return from, to, next, true
		}
		return 0, 0, 0, false
	case '\'':
		if l == langRust && (i+1 >= n || data[i+1] != '\\') {
			// 'x' is a character; 'a without a closing quote is a lifetime or a label.
			_, size := utf8.DecodeRune(data[i+1:])
			if size > 0 && data[i+1] != '\'' && i+1+size < n && data[i+1+size] == '\'' {
				return i + 1, i + 1 + size, i + 2 + size, true
			}
			return 0, 0, 0, false
		}
		if l == langC && digitSeparator(data, i) {
			return 0, 0, 0, false
		}
	}
	if l == langPython && i+2 < n && data[i+1] == q && data[i+2] == q {
		for k := i + 3; k < n; k++ {
			if data[k] == '\\' {
				k++
			} else if data[k] == q && k+2 < n && data[k+1] == q && data[k+2] == q {
				return i + 3, k, k + 3, true
			}
		}
		return i + 3, n, n, true
	}
	from, to, next = scanQuoted(data, i+1, q, q == '"' && l == langRust)
	return from, to, next, true
}

// scanQuoted reads a literal from its first byte to quote q; one that may not span lines
// ends at the newline when it is not closed before.
func scanQuoted(data []byte, from int, q byte, multiline bool) (_, to, next int) {
	for k := from; k < len(data); k++ {
		switch data[k] {
		case '\\':
			k++
		case q:
			return from, k, k + 1
		case '\n':
			if !multiline {
				return from, k, k
			}
		}
	}
	return from, len(data), len(data)
}

// digitSeparator says whether the quote at i is inside a C++14 number such as 1'000'000.
func digitSeparator(data []byte, i int) bool {
	j := i - 1
	for j >= 0 && (ident(data[j]) || data[j] == '\'') {
		j--
	}
	tok := data[j+1 : i]
	return len(tok) > 0 && '0' <= tok[0] && tok[0] <= '9' && i+1 < len(data) && ident(data[i+1])
}

// maxCallBytes bounds how far after a call's name its arguments are read.
const maxCallBytes = 2000

// call is a matched call and its arguments, read from the text with comments masked and
// strings kept, across lines.
type call struct {
	name   string   // the text the rule matched
	args   []string // trimmed
	closed bool     // the call's closing parenthesis was found, so every argument is whole
	lang   lang
}

// parseCall splits the arguments in rest, the text after a call's opening parenthesis.
func parseCall(name string, rest []byte, l lang) call {
	c := call{name: name, lang: l}
	depth, start := 0, 0
	for i := 0; i < len(rest); i++ {
		switch ch := rest[i]; {
		case ch == '"' || ch == '`' || ch == '\'':
			if _, _, next, ok := quoted(rest, i, l); ok {
				i = next - 1
			}
		case ch == '(' || ch == '[' || ch == '{':
			depth++
		case ch == ')' || ch == ']' || ch == '}':
			if depth == 0 {
				c.args = append(c.args, strings.TrimSpace(string(rest[start:i])))
				c.closed = true
				return c
			}
			depth--
		case ch == ',' && depth == 0:
			c.args = append(c.args, strings.TrimSpace(string(rest[start:i])))
			start = i + 1
		}
	}
	c.args = append(c.args, strings.TrimSpace(string(rest[start:])))
	return c
}

// constant says whether argument i is whole and a constant. A missing argument, or a call
// whose end was not found, is not: the hit stays.
func (c call) constant(i int) bool {
	return c.closed && i < len(c.args) && constant(c.args[i], c.lang)
}

var cMacro = regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)

// constant says whether the argument a is a constant: string literals, alone, joined with
// + or side by side, and in C a macro written in capitals. A Python f-string and a
// JavaScript template with ${...} are not.
func constant(a string, l lang) bool {
	if a == "" {
		return false
	}
	if l == langC && cMacro.MatchString(a) {
		return true
	}
	b := []byte(a)
	seen := false
	for i := 0; i < len(b); {
		switch c := b[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '+' || c == '(' || c == ')':
			i++
		case c == '"' || c == '\'' || c == '`':
			from, to, next, ok := quoted(b, i, l)
			if !ok || (c == '`' && l == langJS && bytes.Contains(b[from:to], []byte("${"))) {
				return false
			}
			seen = true
			i = next
		case ident(c):
			j := i
			for j < len(b) && ident(b[j]) {
				j++
			}
			if j == len(b) || (b[j] != '"' && b[j] != '\'') || !stringPrefix(a[i:j], l) {
				return false
			}
			i = j
		default:
			return false
		}
	}
	return seen
}

// stringPrefix says whether p before a quote keeps the literal a constant: Python's r, b
// and u (not f), C's L, u, U and u8.
func stringPrefix(p string, l lang) bool {
	switch l {
	case langPython:
		switch strings.ToLower(p) {
		case "r", "b", "u", "rb", "br":
			return true
		}
	case langC:
		switch p {
		case "L", "u", "U", "u8":
			return true
		}
	}
	return false
}

// The checks of the call rules: true keeps the hit.

// anyVariable: any argument not a constant, after skip arguments (a Go context).
func anyVariable(c call) bool {
	if !c.closed {
		return true
	}
	args := c.args
	if strings.Contains(c.name, "Context") && len(args) > 0 {
		args = args[1:]
	}
	for _, a := range args {
		if a != "" && !constant(a, c.lang) { // "" after a trailing comma
			return true
		}
	}
	return false
}

func variableArg(i int) func(call) bool {
	return func(c call) bool { return !c.constant(i) }
}

// unboundedString is a %s with no precision: it copies the whole string.
var unboundedString = regexp.MustCompile(`%[-+ #0]*(?:\d+|\*)?s`)

// sprintfUnbounded: the format is not a constant, or it holds an unbounded %s. A
// constant format of numbers has a known longest output (flawfinder rates it lower).
func sprintfUnbounded(c call) bool {
	return !c.constant(1) || unboundedString.MatchString(c.args[1])
}

var shellTrue = regexp.MustCompile(`^shell\s*=\s*True$`)

// subprocessShell: shell=True and a command that is not a constant.
func subprocessShell(c call) bool {
	for _, a := range c.args[min(1, len(c.args)):] {
		if shellTrue.MatchString(a) {
			return !c.constant(0)
		}
	}
	return false
}

// yamlUnsafeLoader: no Loader, or one that builds any object (bandit B506 allows the
// SafeLoader family and BaseLoader).
func yamlUnsafeLoader(c call) bool {
	loader := ""
	for i, a := range c.args {
		if k, v, ok := strings.Cut(a, "="); ok && strings.TrimSpace(k) == "Loader" {
			loader = v
		} else if i == 1 && !ok {
			loader = a
		}
	}
	loader = strings.TrimSpace(loader)
	return !strings.HasSuffix(loader, "SafeLoader") && !strings.HasSuffix(loader, "BaseLoader")
}

// rustLines knows, for each line of a Rust file, whether it is test code (in a
// #[cfg(test)] module or under a #[test] function) and whether it is in an unsafe block or
// function whose safety is written down, and it finds SAFETY comments. The Rust project
// asks for a "// SAFETY:" comment on every unsafe block and a "# Safety" section on every
// unsafe function (clippy's undocumented_unsafe_blocks and missing_safety_doc, read
// 2026-11-25).
type rustLines struct {
	raw, code  [][]byte
	test, safe []bool // at the start of each line
}

var rustTestAttr = regexp.MustCompile(`#\[\s*(?:cfg\s*\(\s*(?:all\s*\(\s*)?test\b|(?:[\w:]+::)?test\s*\])`)

func newRustLines(data, code []byte) *rustLines {
	r := &rustLines{}
	for l := range bytes.Lines(data) {
		r.raw = append(r.raw, l)
	}
	for l := range bytes.Lines(code) {
		r.code = append(r.code, l)
	}
	r.test = make([]bool, len(r.code))
	r.safe = make([]bool, len(r.code))
	type region struct{ test, unsafe, doc bool }
	stack := []region{{}}
	var pendTest, pendUnsafe, pendDoc bool
	paren := 0
	for i, m := range r.code {
		top := stack[len(stack)-1]
		r.test[i] = top.test || pendTest
		r.safe[i] = top.unsafe && top.doc
		attrs := rustTestAttr.FindAllIndex(m, -1)
		for j := 0; j < len(m); j++ {
			if len(attrs) > 0 && j >= attrs[0][0] {
				pendTest = true
				j = max(j, attrs[0][1]-1)
				attrs = attrs[1:]
				continue
			}
			switch c := m[j]; {
			case c == 'u' && word(m, j, "unsafe"):
				// unsafe { and unsafe fn open an unsafe context; unsafe impl and trait do not.
				k := j + len("unsafe")
				for k < len(m) && (m[k] == ' ' || m[k] == '\t') {
					k++
				}
				if !word(m, k, "impl") && !word(m, k, "trait") {
					pendUnsafe, pendDoc = true, r.safety(i)
				}
				j += len("unsafe") - 1
			case c == '(' || c == '[':
				paren++
			case c == ')' || c == ']':
				paren = max(0, paren-1)
			case c == '{':
				cur := stack[len(stack)-1]
				next := region{test: cur.test || pendTest, unsafe: cur.unsafe, doc: cur.unsafe && cur.doc}
				if pendUnsafe {
					next.unsafe, next.doc = true, pendDoc || next.doc
				}
				stack = append(stack, next)
				pendTest, pendUnsafe = false, false
			case c == '}':
				if len(stack) > 1 {
					stack = stack[:len(stack)-1]
				}
			case c == ';' && paren == 0:
				pendTest, pendUnsafe = false, false
			}
		}
	}
	return r
}

// word says whether w starts at j in m as a whole word.
func word(m []byte, j int, w string) bool {
	return bytes.HasPrefix(m[j:], []byte(w)) && (j == 0 || !ident(m[j-1])) && (j+len(w) == len(m) || !ident(m[j+len(w)]))
}

func hasSafety(b []byte) bool { return bytes.Contains(bytes.ToLower(b), []byte("safety")) }

// comment says whether line i holds a comment and no code.
func (r *rustLines) comment(i int) bool {
	return len(bytes.TrimSpace(r.raw[i])) > 0 && len(bytes.TrimSpace(r.code[i])) == 0
}

// trailing says whether the comment at the end of line i mentions safety.
func (r *rustLines) trailing(i int) bool {
	var b []byte
	for k, c := range r.raw[i] {
		if r.code[i][k] == ' ' && c != ' ' && c != '\t' && c != '\n' {
			b = append(b, c)
		}
	}
	return hasSafety(b)
}

// safety says whether the code on line i has its safety written down: in a comment on
// the line, on the comment line right after it, or in the comments above it, read up
// through attributes and the lines of the same statement, not past a blank line or the
// end of another statement.
func (r *rustLines) safety(i int) bool {
	if r.trailing(i) || (i+1 < len(r.raw) && r.comment(i+1) && hasSafety(r.raw[i+1])) {
		return true
	}
	cont := 0
	for j := i - 1; j >= 0 && j >= i-60; j-- {
		raw, code := bytes.TrimSpace(r.raw[j]), bytes.TrimSpace(r.code[j])
		switch {
		case len(raw) == 0:
			return false
		case len(code) == 0:
			if hasSafety(raw) {
				return true
			}
		case bytes.HasPrefix(code, []byte("#[")):
		default:
			if last := code[len(code)-1]; last == ';' || last == '{' || last == '}' || last == ',' {
				return false
			}
			if cont++; cont > 3 {
				return false
			}
		}
	}
	return false
}

// documented says whether the hit of rule id on line i (0-based) has its safety written
// down: an unsafe block by its own comment, a transmute by its own or by its unsafe
// block's or function's.
func (r *rustLines) documented(id string, i int) bool {
	if id == "rust-transmute" && r.safe[i] {
		return true
	}
	return r.safety(i)
}

// statement reads the right side of an assignment from rest, which starts after its =:
// up to the ; or the end of the line that ends it, outside brackets and strings. ok is
// false when neither was found within rest, so the right side may be cut.
func statement(rest []byte, l lang) (string, bool) {
	depth := 0
	for i := 0; i < len(rest); i++ {
		switch ch := rest[i]; {
		case ch == '"' || ch == '`' || ch == '\'':
			if _, _, next, ok := quoted(rest, i, l); ok {
				i = next - 1
			}
		case ch == '(' || ch == '[' || ch == '{':
			depth++
		case ch == ')' || ch == ']' || ch == '}':
			if depth == 0 {
				return strings.TrimSpace(string(rest[:i])), true
			}
			depth--
		case depth == 0 && (ch == ';' || ch == '\n' || ch == ','):
			return strings.TrimSpace(string(rest[:i])), true
		}
	}
	return strings.TrimSpace(string(rest)), false
}

// literalType is the type of the composite literal whose braces hold offset at of
// masked code (strings and comments blank): the name before its opening brace, with its
// package, or "" when the literal elides it (an element of a list or map) or at is not in
// a literal.
func literalType(masked []byte, at int) string {
	depth := 0
	for i := at - 1; i >= max(0, at-4*maxCallBytes); i-- {
		switch masked[i] {
		case '}', ')', ']':
			depth++
		case '(', '[':
			if depth == 0 {
				return ""
			}
			depth--
		case '{':
			if depth > 0 {
				depth--
				continue
			}
			j := i
			for j > 0 && (masked[j-1] == ' ' || masked[j-1] == '\t') {
				j--
			}
			k := j
			for k > 0 && (ident(masked[k-1]) || masked[k-1] == '.') {
				k--
			}
			return string(masked[k:j])
		}
	}
	return ""
}

// tlsConfig keeps a field of a tls.Config literal, under any import name that says tls.
func tlsConfig(c call) bool {
	pkg, typ, ok := strings.Cut(c.name, ".")
	return ok && typ == "Config" && strings.Contains(strings.ToLower(pkg), "tls")
}
