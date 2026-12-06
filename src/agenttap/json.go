package agenttap

import (
	"bytes"
	"unicode/utf16"
	"unicode/utf8"
)

// The decoders read JSON in place: they walk an object's members and keep the few values
// they need, without building a tree and without allocating. The walk checks structure
// only as far as it needs to find a value's end; input it cannot walk is reported, not
// guessed at. A key is compared as written, so a key spelled with escapes does not match;
// providers write their keys plainly.

// skipWS returns the index of the first byte at or after i that is not JSON whitespace.
func skipWS(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// skipString returns the index just past the string that starts at b[i] ('"'), or -1.
func skipString(b []byte, i int) int {
	start := i + 1
	for j := start; ; {
		k := bytes.IndexByte(b[j:], '"')
		if k < 0 {
			return -1
		}
		q := j + k
		n := 0
		for p := q - 1; p >= start && b[p] == '\\'; p-- {
			n++
		}
		if n%2 == 0 {
			return q + 1
		}
		j = q + 1
	}
}

// skipValue returns the index just past the value that starts at or after b[i], or -1.
// Objects and arrays are walked with a counter, not recursion, so depth costs nothing.
func skipValue(b []byte, i int) int {
	i = skipWS(b, i)
	if i >= len(b) {
		return -1
	}
	switch b[i] {
	case '"':
		return skipString(b, i)
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				if i = skipString(b, i); i < 0 {
					return -1
				}
				continue
			case '{', '[':
				depth++
			case '}', ']':
				if depth--; depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return -1
	case '}', ']', ',', ':':
		return -1
	}
	j := i
	for j < len(b) {
		switch b[j] {
		case ',', '}', ']', ' ', '\t', '\n', '\r':
			return j
		}
		j++
	}
	return j
}

// members walks an object's members. The zero value walks nothing.
type members struct {
	b    []byte
	i    int
	more bool // a member came before, so the next needs a comma
	bad  bool
}

// object starts a walk of v's members; ok is false when v is not an object.
func object(v []byte) (members, bool) {
	i := skipWS(v, 0)
	if i >= len(v) || v[i] != '{' {
		return members{}, false
	}
	return members{b: v, i: i + 1}, true
}

// next returns the next member's key (as written, without quotes) and raw value, or
// ok false at the end of the object or at input it cannot walk (then bad is set).
func (m *members) next() (key, val []byte, ok bool) {
	if m.b == nil || m.bad {
		return nil, nil, false
	}
	b := m.b
	i := skipWS(b, m.i)
	if i < len(b) && b[i] == '}' {
		m.b = nil
		return nil, nil, false
	}
	if m.more {
		if i >= len(b) || b[i] != ',' {
			return m.fail()
		}
		i = skipWS(b, i+1)
	}
	if i >= len(b) || b[i] != '"' {
		return m.fail()
	}
	e := skipString(b, i)
	if e < 0 {
		return m.fail()
	}
	key = b[i+1 : e-1]
	i = skipWS(b, e)
	if i >= len(b) || b[i] != ':' {
		return m.fail()
	}
	i = skipWS(b, i+1)
	ve := skipValue(b, i)
	if ve < 0 {
		return m.fail()
	}
	m.i, m.more = ve, true
	return key, b[i:ve], true
}

func (m *members) fail() ([]byte, []byte, bool) {
	m.bad = true
	return nil, nil, false
}

// member returns the raw value of v's member named key, or nil.
func member(v []byte, key string) []byte {
	m, _ := object(v)
	for {
		k, val, ok := m.next()
		if !ok {
			return nil
		}
		if string(k) == key {
			return val
		}
	}
}

// elements walks an array's values. The zero value walks nothing.
type elements struct {
	b    []byte
	i    int
	more bool
	bad  bool
}

// array starts a walk of v's elements; ok is false when v is not an array.
func array(v []byte) (elements, bool) {
	i := skipWS(v, 0)
	if i >= len(v) || v[i] != '[' {
		return elements{}, false
	}
	return elements{b: v, i: i + 1}, true
}

// next returns the next element's raw value, or ok false at the end or at bad input.
func (e *elements) next() (val []byte, ok bool) {
	if e.b == nil || e.bad {
		return nil, false
	}
	b := e.b
	i := skipWS(b, e.i)
	if i < len(b) && b[i] == ']' {
		e.b = nil
		return nil, false
	}
	if e.more {
		if i >= len(b) || b[i] != ',' {
			e.bad = true
			return nil, false
		}
		i = skipWS(b, i+1)
	}
	ve := skipValue(b, i)
	if ve < 0 {
		e.bad = true
		return nil, false
	}
	e.i, e.more = ve, true
	return b[i:ve], true
}

// rawString is a string value's bytes between the quotes, escapes as written; ok is
// false for any other value.
func rawString(v []byte) ([]byte, bool) {
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return nil, false
	}
	return v[1 : len(v)-1], true
}

// str is a string value's raw bytes, or nil for any other value.
func str(v []byte) []byte {
	s, _ := rawString(v)
	return s
}

// number reads an integer value, or the integer part of a fraction; ok is false for any
// other value and for more than 18 digits, which no token count reaches.
func number(v []byte) (int64, bool) {
	i, neg := 0, false
	if len(v) > 0 && v[0] == '-' {
		neg, i = true, 1
	}
	if i >= len(v) || v[i] < '0' || v[i] > '9' {
		return 0, false
	}
	var n int64
	for d := 0; i < len(v) && v[i] >= '0' && v[i] <= '9'; i++ {
		if d++; d > 18 {
			return 0, false
		}
		n = n*10 + int64(v[i]-'0')
	}
	if neg {
		n = -n
	}
	return n, true
}

// escape decodes the escape at the start of s (s[0] is '\\') and returns the rune and the
// bytes it took, or width 0 when the escape is malformed. A lone surrogate is U+FFFD, as
// encoding/json reads it.
func escape(s []byte) (rune, int) {
	if len(s) < 2 {
		return 0, 0
	}
	switch s[1] {
	case '"', '\\', '/':
		return rune(s[1]), 2
	case 'b':
		return '\b', 2
	case 'f':
		return '\f', 2
	case 'n':
		return '\n', 2
	case 'r':
		return '\r', 2
	case 't':
		return '\t', 2
	case 'u':
		r, ok := hex4(s[2:])
		if !ok {
			return 0, 0
		}
		if !utf16.IsSurrogate(r) {
			return r, 6
		}
		if len(s) >= 12 && s[6] == '\\' && s[7] == 'u' {
			if r2, ok := hex4(s[8:]); ok {
				if d := utf16.DecodeRune(r, r2); d != utf8.RuneError {
					return d, 12
				}
			}
		}
		return utf8.RuneError, 6
	}
	return 0, 0
}

// hex4 reads four hex digits.
func hex4(b []byte) (rune, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var r rune
	for _, c := range b[:4] {
		switch {
		case c >= '0' && c <= '9':
			c -= '0'
		case c >= 'a' && c <= 'f':
			c -= 'a' - 10
		case c >= 'A' && c <= 'F':
			c -= 'A' - 10
		default:
			return 0, false
		}
		r = r<<4 | rune(c)
	}
	return r, true
}

// appendString appends the decoded string value v to dst, keeping at most n bytes of it,
// cut on a rune boundary. A value that is not a string appends nothing; a malformed
// escape ends the copy there.
func appendString(dst, v []byte, n int) []byte {
	raw, ok := rawString(v)
	if !ok {
		return dst
	}
	limit := len(dst) + n
	for {
		k := bytes.IndexByte(raw, '\\')
		if k < 0 {
			return appendCut(dst, raw, limit)
		}
		before := len(dst)
		if dst = appendCut(dst, raw[:k], limit); len(dst)-before < k {
			return dst
		}
		r, w := escape(raw[k:])
		if w == 0 || len(dst)+utf8.RuneLen(r) > limit {
			return dst
		}
		dst = utf8.AppendRune(dst, r)
		raw = raw[k+w:]
	}
}

// strLen is the decoded length in bytes of the string value v; 0 for any other value.
func strLen(v []byte) int64 {
	raw, ok := rawString(v)
	if !ok {
		return 0
	}
	n := int64(len(raw))
	for {
		k := bytes.IndexByte(raw, '\\')
		if k < 0 {
			return n
		}
		r, w := escape(raw[k:])
		if w == 0 {
			return n
		}
		n += int64(utf8.RuneLen(r) - w)
		raw = raw[k+w:]
	}
}

// appendCut appends s to dst without going past limit bytes; a cut steps back to the
// start of the rune it would split.
func appendCut[T string | []byte](dst []byte, s T, limit int) []byte {
	room := limit - len(dst)
	if room <= 0 {
		return dst
	}
	if len(s) > room {
		i := room
		for j := 0; j < utf8.UTFMax-1 && i > 0 && !utf8.RuneStart(s[i]); j++ {
			i--
		}
		s = s[:i]
	}
	return append(dst, s...)
}

// set replaces dst with the string value v, capped at maxValue, when v is a non-empty
// string; any other value leaves dst as it is.
func set(dst *[]byte, v []byte) {
	if len(str(v)) > 0 {
		*dst = appendString((*dst)[:0], v, maxValue)
	}
}
