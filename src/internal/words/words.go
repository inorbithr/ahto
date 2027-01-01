// Package words writes the small bits of English that answers share.
package words

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Count is "1 call" or "3 calls": n and noun, with an s when n is not 1.
func Count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// Clip shortens s to at most n bytes plus "...", cut at a rune boundary, so a long or
// untrusted string fits in an error or a log line.
func Clip(s string, n int) string {
	if c := Cut(s, n); len(c) < len(s) {
		return c + "..."
	}
	return s
}

// Cut is s cut to at most n bytes on a rune boundary, with no mark that it was cut.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Printable is s safe to write to a terminal: control characters other than newline and
// tab are dropped (so no escape sequence moves the cursor, clears the screen or sets the
// title), as are the bidirectional overrides and isolates that make text read in another
// order than it runs, and bytes that are not UTF-8. Text a peer or an agent sends goes
// through it before it is printed.
func Printable(s string) string {
	clean := func(r rune) bool {
		return r == '\n' || r == '\t' || (!unicode.IsControl(r) && !bidi(r) && r != utf8.RuneError)
	}
	if strings.IndexFunc(s, func(r rune) bool { return !clean(r) }) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if clean(r) {
			return r
		}
		return -1
	}, s)
}

// bidi reports the bidirectional embeddings, overrides and isolates (U+202A to U+202E,
// U+2066 to U+2069).
func bidi(r rune) bool { return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) }

// Hidden reports a character a reader does not see, or that changes what they see: a control
// character other than newline, tab and carriage return, a format character (zero width,
// direction marks, tags), a line or paragraph separator, a filler that shows as nothing and
// the variation selectors, but for U+FE0F, which picks the colour form of an emoji.
func Hidden(r rune) bool {
	switch {
	case r == '\n' || r == '\t' || r == '\r' || (r >= ' ' && r < 0x7f):
		return false
	case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp), bidi(r):
		return true
	}
	return r == 0x115F || r == 0x1160 || r == 0x3164 || r == 0xFFA0 || r == 0x2800 || (r >= 0xFE00 && r <= 0xFE0E) || (r >= 0xE0100 && r <= 0xE01EF)
}
