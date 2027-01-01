package query

import (
	"regexp"
	"strings"
)

// callArg is what stands before a string that is the repository or the commit of a call of
// commits_of, head_files or head_tree; argWindow is how far back it is looked for.
var callArg = regexp.MustCompile(`(?i)\b(?:commits_of|head_files|head_tree)"?` + gap + `\(` + gap + `(?:` + literal + gap + `,` + gap + `)?$`)

const argWindow = 512

// unquoted is q with NULL in place of each string that holds the name of a macro, for the search
// for macro calls (withMacros). Such a string is never a call: it may be a comment, a path or a
// commit subject of a repository, which a query holds as a value, and what it says must not decide
// what the engine loads. The arguments of a call stay whatever they hold (a repository or a branch may
// be named like a macro), and so does every string without such a name.
func unquoted(q string) string {
	var b strings.Builder
	kept := 0 // q is in b up to here
	for i := 0; i < len(q); {
		end := i + 1
		text := false
		switch c := q[i]; {
		case c == '\'':
			end, text = quotedEnd(q, i, '\'', i > 0 && (q[i-1] == 'e' || q[i-1] == 'E') && (i == 1 || !wordByte(q[i-2]))), true
		case c == '"':
			end = quotedEnd(q, i, '"', false)
		case c == '$' && (i == 0 || !wordByte(q[i-1])):
			if tag := dollarTag(q[i:]); tag != "" {
				text = true
				if n := strings.Index(q[i+len(tag):], tag); n >= 0 {
					end = i + 2*len(tag) + n
				} else {
					end = len(q)
				}
			}
		case strings.HasPrefix(q[i:], "--"):
			if n := strings.IndexByte(q[i:], '\n'); n >= 0 {
				end = i + n
			} else {
				end = len(q)
			}
		case strings.HasPrefix(q[i:], "/*"):
			if n := strings.Index(q[i+2:], "*/"); n >= 0 {
				end = i + 2 + n + 2
			} else {
				end = len(q)
			}
		}
		if text && holdsMacro(q[i:end]) && !callArg.MatchString(q[max(kept, i-argWindow):i]) {
			b.WriteString(q[kept:i])
			b.WriteString(" NULL ")
			kept = end
		}
		i = end
	}
	if kept == 0 {
		return q
	}
	b.WriteString(q[kept:])
	return b.String()
}

// quotedEnd is where the text in quotes that starts at q[i] ends, behind its closing quote. A
// doubled quote is part of it, and with escapes (E'...') a quote behind a backslash too.
func quotedEnd(q string, i int, quote byte, escapes bool) int {
	for j := i + 1; j < len(q); j++ {
		switch {
		case escapes && q[j] == '\\':
			j++
		case q[j] != quote:
		case j+1 < len(q) && q[j+1] == quote:
			j++
		default:
			return j + 1
		}
	}
	return len(q)
}

// dollarTag is the $$ or $name$ that q starts with, "" for none, such as a $1.
func dollarTag(q string) string {
	for j := 1; j < len(q); j++ {
		if q[j] == '$' {
			return q[:j+1]
		}
		if !wordByte(q[j]) || j == 1 && q[j] >= '0' && q[j] <= '9' {
			return ""
		}
	}
	return ""
}

// wordByte is whether c may be inside a name.
func wordByte(c byte) bool {
	return c == '_' || c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
