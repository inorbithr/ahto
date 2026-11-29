package git

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/ianaindex"
)

// Decode returns b as UTF-8. Bytes that are valid UTF-8 come back as they are, like Git
// reads them. Other bytes are decoded with the charset a commit's encoding header names
// (an IANA or WHATWG name such as ISO-8859-2), or as ISO-8859-1 when the header is empty
// or names no known charset; ISO-8859-1 decodes every byte. The bool says whether b had to
// be decoded.
func Decode(b []byte, charset string) (string, bool) {
	if utf8.Valid(b) {
		return string(b), false
	}
	if e := charsetOf(charset); e != nil {
		if s, err := e.NewDecoder().Bytes(b); err == nil && utf8.Valid(s) && !strings.ContainsRune(string(s), utf8.RuneError) {
			return string(s), true
		}
	}
	s, _ := charmap.ISO8859_1.NewDecoder().Bytes(b) // every byte maps to one rune
	return string(s), true
}

func charsetOf(name string) encoding.Encoding {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	if e, err := ianaindex.IANA.Encoding(name); err == nil && e != nil {
		return e
	}
	if e, err := htmlindex.Get(name); err == nil {
		return e
	}
	return nil
}

// Decoded returns id with its name and email as UTF-8, decoded with the commit's encoding
// header as Decode does; the bool says whether either had to be decoded. Raw stays the
// original bytes. An id whose line has no usual shape comes back unchanged.
func (id Ident) Decoded(charset string) (Ident, bool) {
	if !id.OK {
		return id, false
	}
	name, a := Decode([]byte(id.Name), charset)
	email, b := Decode([]byte(id.Email), charset)
	id.Name, id.Email = name, email
	return id, a || b
}
