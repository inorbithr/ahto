package picture

import (
	"fmt"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// maxDepth is how deep a value this scanner skips may nest. The format itself nests five
// levels; a deeper value sits under a key the checker only skips to find its end.
const maxDepth = 32

// scan reads JSON in place. It is its own scanner and not encoding/json (Decoder.Token
// allocates a string per key and value, and a decode builds values), nor src/internal/jsonmask
// (which masks values and builds them with a Decoder, and neither refuses a repeated key nor
// names where a value broke): the checker has to refuse a key twice, view every string in the
// input without a copy, and allocate nothing when a picture passes, which BenchmarkCheck* and
// the AllocsPerRun test hold. encoding/json/jsontext was not measured against it. It builds no values: a string is a view of the input (or of arena
// when it had escapes), a number is parsed where it is needed and skipped where it is not.
type scan struct {
	b     []byte
	i     int
	arena []byte
	// max is how deep skip may nest; 0 is maxDepth. CheckDetail sets it past the size of the
	// detail (which is at most 64 KiB), so no depth hides a picture from it.
	max int
}

func ref(code Code, field, format string, args ...any) *Refusal {
	return &Refusal{Code: code, Field: field, Msg: fmt.Sprintf(format, args...)}
}

func (s *scan) ws() {
	for s.i < len(s.b) {
		switch s.b[s.i] {
		case ' ', '\t', '\n', '\r':
			s.i++
		default:
			return
		}
	}
}

func (s *scan) bad(what string) *Refusal {
	return ref(CodeNotJSON, "", "the picture is not valid JSON: %s at byte %d", what, s.i)
}

// peek is the next byte after the spaces, 0 at the end.
func (s *scan) peek() byte {
	s.ws()
	if s.i < len(s.b) {
		return s.b[s.i]
	}
	return 0
}

func (s *scan) lit(w string) *Refusal {
	if len(s.b)-s.i >= len(w) && string(s.b[s.i:s.i+len(w)]) == w {
		s.i += len(w)
		return nil
	}
	return s.bad("unexpected value")
}

// raw reads a string's bytes between its quotes, and whether it has escapes.
func (s *scan) raw() ([]byte, bool, *Refusal) {
	if s.peek() != '"' {
		return nil, false, s.bad("expected a string")
	}
	s.i++
	start, esc := s.i, false
	for s.i < len(s.b) {
		switch c := s.b[s.i]; {
		case c == '"':
			out := s.b[start:s.i]
			s.i++
			return out, esc, nil
		case c == '\\':
			esc = true
			s.i++
			if s.i >= len(s.b) {
				return nil, false, s.bad("a string ends in a backslash")
			}
			switch s.b[s.i] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				if s.i+4 >= len(s.b) || !hex4(s.b[s.i+1:s.i+5]) {
					return nil, false, s.bad("a bad \\u escape")
				}
				s.i += 4
			default:
				return nil, false, s.bad("a bad escape")
			}
		case c < 0x20:
			return nil, false, s.bad("a control character in a string")
		}
		s.i++
	}
	return nil, false, s.bad("a string is not closed")
}

func hex4(b []byte) bool {
	for _, c := range b {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func hexv(c byte) rune {
	switch {
	case c <= '9':
		return rune(c - '0')
	case c >= 'a':
		return rune(c-'a') + 10
	}
	return rune(c-'A') + 10
}

// str reads a string: a view of the input when it has no escapes, else unescaped into the
// arena. It is valid UTF-8 and at most max bytes, or refused.
func (s *scan) str(field string, max int) ([]byte, *Refusal) {
	r, esc, rf := s.raw()
	if rf != nil {
		return nil, rf
	}
	if esc {
		r = s.unescape(r)
	}
	if len(r) > max {
		if max == MaxText {
			return nil, ref(CodeTooLong, field, "the picture's %s is longer than 64 KB", field)
		}
		return nil, ref(CodeTooLong, field, "the picture's %s is longer than %d bytes", field, max)
	}
	if !utf8.Valid(r) {
		return nil, ref(CodeBadType, field, "the picture's %s is not valid UTF-8", field)
	}
	return r, nil
}

// unescape writes the string r (already checked to be well formed) at the end of the arena.
func (s *scan) unescape(r []byte) []byte {
	at := len(s.arena)
	for i := 0; i < len(r); i++ {
		c := r[i]
		if c != '\\' {
			s.arena = append(s.arena, c)
			continue
		}
		i++
		switch r[i] {
		case 'b':
			s.arena = append(s.arena, '\b')
		case 'f':
			s.arena = append(s.arena, '\f')
		case 'n':
			s.arena = append(s.arena, '\n')
		case 'r':
			s.arena = append(s.arena, '\r')
		case 't':
			s.arena = append(s.arena, '\t')
		case 'u':
			v := hexv(r[i+1])<<12 | hexv(r[i+2])<<8 | hexv(r[i+3])<<4 | hexv(r[i+4])
			i += 4
			if utf16.IsSurrogate(v) {
				if j := i + 1; j+5 < len(r) && r[j] == '\\' && r[j+1] == 'u' && hex4(r[j+2:j+6]) {
					w := hexv(r[j+2])<<12 | hexv(r[j+3])<<8 | hexv(r[j+4])<<4 | hexv(r[j+5])
					if d := utf16.DecodeRune(v, w); d != utf8.RuneError {
						v, i = d, j+5
					}
				}
				if utf16.IsSurrogate(v) {
					v = utf8.RuneError
				}
			}
			s.arena = utf8.AppendRune(s.arena, v)
		default: // " \ /
			s.arena = append(s.arena, r[i])
		}
	}
	return s.arena[at:]
}

// numSpan reads a number's grammar and returns its bytes.
func (s *scan) numSpan() ([]byte, *Refusal) {
	s.ws()
	start := s.i
	if s.i < len(s.b) && s.b[s.i] == '-' {
		s.i++
	}
	digits := func() int {
		n := 0
		for s.i < len(s.b) && s.b[s.i] >= '0' && s.b[s.i] <= '9' {
			s.i++
			n++
		}
		return n
	}
	switch {
	case s.i < len(s.b) && s.b[s.i] == '0':
		s.i++
	case digits() == 0:
		return nil, s.bad("expected a number")
	}
	if s.i < len(s.b) && s.b[s.i] == '.' {
		s.i++
		if digits() == 0 {
			return nil, s.bad("a number has no digits after its point")
		}
	}
	if s.i < len(s.b) && (s.b[s.i] == 'e' || s.b[s.i] == 'E') {
		s.i++
		if s.i < len(s.b) && (s.b[s.i] == '+' || s.b[s.i] == '-') {
			s.i++
		}
		if digits() == 0 {
			return nil, s.bad("a number has no digits in its exponent")
		}
	}
	return s.b[start:s.i], nil
}

// float reads a finite number.
func (s *scan) float(field string) (float64, *Refusal) {
	if c := s.peek(); c != '-' && (c < '0' || c > '9') {
		return 0, ref(CodeBadType, field, "the picture's %s must be a number", field)
	}
	n, rf := s.numSpan()
	if rf != nil {
		return 0, rf
	}
	var buf [32]byte
	var v float64
	var err error
	if len(n) <= len(buf) {
		v, err = strconv.ParseFloat(string(buf[:copy(buf[:], n)]), 64)
	} else {
		v, err = strconv.ParseFloat(string(n), 64)
	}
	if err != nil { // out of range: an infinity is no number here
		return 0, ref(CodeBadValue, field, "the picture's %s is not a finite number", field)
	}
	return v, nil
}

// whole reads a whole number from 0 (a step number): digits only.
func (s *scan) whole(field string) (int, *Refusal) {
	if c := s.peek(); c < '0' || c > '9' {
		return 0, ref(CodeBadType, field, "the picture's %s must be a whole number", field)
	}
	n, rf := s.numSpan()
	if rf != nil {
		return 0, rf
	}
	v := 0
	for _, c := range n {
		if c < '0' || c > '9' || v > 1<<30 {
			return 0, ref(CodeBadType, field, "the picture's %s must be a whole number", field)
		}
		v = v*10 + int(c-'0')
	}
	return v, nil
}

func (s *scan) boolean(field string) (bool, *Refusal) {
	switch s.peek() {
	case 't':
		return true, s.lit("true")
	case 'f':
		return false, s.lit("false")
	}
	return false, ref(CodeBadType, field, "the picture's %s is true or false", field)
}

// skip reads one value of any kind and returns its extent.
func (s *scan) skip(depth int) (start, end int, rf *Refusal) {
	s.ws()
	start = s.i
	limit := s.max
	if limit == 0 {
		limit = maxDepth
	}
	if depth > limit {
		return 0, 0, ref(CodeNotJSON, "", "the picture nests deeper than %d levels", limit)
	}
	switch s.peek() {
	case '"':
		_, _, rf = s.raw()
	case '{':
		s.i++
		first := true
		for {
			if s.peek() == '}' {
				s.i++
				break
			}
			if !first {
				if s.peek() != ',' {
					return 0, 0, s.bad("expected a comma")
				}
				s.i++
			}
			first = false
			if _, _, rf = s.raw(); rf != nil {
				return 0, 0, rf
			}
			if s.peek() != ':' {
				return 0, 0, s.bad("expected a colon")
			}
			s.i++
			if _, _, rf = s.skip(depth + 1); rf != nil {
				return 0, 0, rf
			}
		}
	case '[':
		s.i++
		first := true
		for {
			if s.peek() == ']' {
				s.i++
				break
			}
			if !first {
				if s.peek() != ',' {
					return 0, 0, s.bad("expected a comma")
				}
				s.i++
			}
			first = false
			if _, _, rf = s.skip(depth + 1); rf != nil {
				return 0, 0, rf
			}
		}
	case 't':
		rf = s.lit("true")
	case 'f':
		rf = s.lit("false")
	case 'n':
		rf = s.lit("null")
	default:
		_, rf = s.numSpan()
	}
	return start, s.i, rf
}

// members walks an object: for each member it finds the key among keys (an unknown key or a
// key twice is refused) and calls fn(index) with the scanner at the member's value, which fn
// must read whole. what names the object in a refusal.
func (s *scan) members(what string, keys []string, fn func(k int) *Refusal) *Refusal {
	if s.peek() != '{' {
		return ref(CodeNotObject, what, "a picture's %s must be an object", what)
	}
	s.i++
	var seen uint64
	for first := true; ; first = false {
		if s.peek() == '}' {
			s.i++
			return nil
		}
		if !first {
			if s.peek() != ',' {
				return s.bad("expected a comma")
			}
			s.i++
		}
		k, rf := s.str("key", MaxText)
		if rf != nil {
			return rf
		}
		if s.peek() != ':' {
			return s.bad("expected a colon")
		}
		s.i++
		at := -1
		for j, w := range keys {
			if string(k) == w {
				at = j
				break
			}
		}
		if at < 0 {
			return ref(CodeUnknownKey, string(k), "a picture's %s has the key \"%s\", which Ahto does not know", what, trim(k))
		}
		if seen&(1<<uint(at)) != 0 {
			return ref(CodeDuplicateKey, keys[at], "a picture's %s has the key \"%s\" twice", what, keys[at])
		}
		seen |= 1 << uint(at)
		if rf := fn(at); rf != nil {
			return rf
		}
	}
}

func trim(k []byte) string {
	if len(k) > 40 {
		return string(k[:40]) + "..."
	}
	return string(k)
}

// elems walks a list of at most max parts, calling fn(i) with the scanner at each element,
// which fn must read whole. It returns how many there were.
func (s *scan) elems(field string, max int, fn func(i int) *Refusal) (int, *Refusal) {
	if s.peek() != '[' {
		return 0, ref(CodeBadType, field, "the picture's %s must be a list", field)
	}
	s.i++
	n := 0
	for first := true; ; first = false {
		if s.peek() == ']' {
			s.i++
			return n, nil
		}
		if !first {
			if s.peek() != ',' {
				return n, s.bad("expected a comma")
			}
			s.i++
		}
		if n >= max {
			return n, ref(CodeTooMany, field, "the picture's %s has more than %d parts; at most %d", field, max, max)
		}
		if rf := fn(n); rf != nil {
			return n, rf
		}
		n++
	}
}
