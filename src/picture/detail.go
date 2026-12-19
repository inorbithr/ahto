package picture

import (
	"bytes"
	"math"
)

var (
	visualKey = []byte("visual")
	uEscape   = []byte(`\u`)
)

// mayHoldPicture is the cheap gate of CheckDetail. A section kind can only be the word
// "visual" if the bytes hold it, or hold a \u escape (the one way to write a letter of it
// another way); so a detail with neither is no picture carrier. The common detail has no
// backslash and costs one byte scan and one search; the \u search is made only when there is
// a backslash.
func mayHoldPicture(c []byte) bool {
	if bytes.Contains(c, visualKey) {
		return true
	}
	return bytes.IndexByte(c, '\\') >= 0 && bytes.Contains(c, uEscape)
}

// CheckDetail checks every visual section of a phone detail before it is forwarded (RFC
// 0052's canonical bytes: UTF-8 JSON with a sections list of {title, body, kind?}). The body
// of a section of kind visual is a picture, and a picture that breaks a rule refuses the
// whole detail with a *Refusal.
//
// It fails closed. A canonical that cannot hold a picture (it has neither the word visual nor
// a \u escape) or that is not JSON at all (it does not start with an object: plain text the
// phone shows as it is) passes. A canonical that starts with an object and might hold one is
// read to its end, whatever the depth: a value that does not parse, a key twice in the
// detail's sections or in one section, a section of kind visual with no text body, or bytes
// after the object, refuses it, because a phone's own parser may read what this one cannot.
func CheckDetail(canonical []byte) error {
	if !mayHoldPicture(canonical) {
		return nil
	}
	if len(canonical) > 2*MaxBytes {
		return ref(CodeTooBig, "", "the detail is %d bytes, more than the %d allowed", len(canonical), 2*MaxBytes)
	}
	c := pool.Get().(*checker)
	defer func() {
		c.b = nil
		if cap(c.arena) > 1<<16 {
			c.arena = nil
		}
		pool.Put(c)
	}()
	*c = checker{scan: scan{b: canonical, arena: c.arena[:0], max: len(canonical) + 1}, ids: c.ids[:0], boxes: c.boxes[:0]}
	if c.peek() != '{' {
		return nil // plain text
	}
	var out *Refusal // the first refusal of a picture or of a repeated key
	var seenSections bool
	rf := c.walk(func(key []byte) *Refusal {
		if string(key) != "sections" {
			_, _, rf := c.skip(0)
			return rf
		}
		if seenSections {
			out = ref(CodeDuplicateKey, "sections", "the detail has the key \"sections\" twice")
			return out
		}
		seenSections = true
		_, rf := c.elems("sections", MaxUnits, func(i int) *Refusal {
			var body []byte
			var visual, hasKind, hasBody, bodyIsText, hasArtifact, hasVersion bool
			var artifactBad *Refusal // what is wrong with artifact or version, said only if the section is visual
			rf := c.walk(func(key []byte) *Refusal {
				switch string(key) {
				case "kind":
					if hasKind {
						out = ref(CodeDuplicateKey, "kind", "section %d has the key \"kind\" twice", i+1)
						return out
					}
					hasKind = true
					if c.peek() != '"' {
						_, _, rf := c.skip(0)
						return rf
					}
					k, rf := c.str("kind", MaxText)
					visual = string(k) == SectionVisual
					return rf
				case "body":
					if hasBody {
						out = ref(CodeDuplicateKey, "body", "section %d has the key \"body\" twice", i+1)
						return out
					}
					hasBody = true
					if c.peek() != '"' {
						_, _, rf := c.skip(0)
						return rf
					}
					b, rf := c.str("body", MaxBytes)
					body, bodyIsText = b, rf == nil
					if rf != nil && rf.Code == CodeTooLong {
						out = ref(CodeTooBig, "body", "visual section %d is longer than %d bytes", i+1, MaxBytes)
						return out
					}
					return rf
				case "artifact": // set only when the picture came from an artifact, with its version
					if hasArtifact {
						out = ref(CodeDuplicateKey, "artifact", "section %d has the key \"artifact\" twice", i+1)
						return out
					}
					hasArtifact = true
					if c.peek() != '"' {
						_, _, rf := c.skip(0)
						artifactBad = ref(CodeBadType, "artifact", "the artifact of visual section %d must be a text", i+1)
						return rf
					}
					a, rf := c.str("artifact", MaxID)
					switch {
					case rf != nil && rf.Code == CodeNotJSON:
						return rf
					case rf != nil:
						artifactBad = rf
					case len(a) == 0:
						artifactBad = ref(CodeBadValue, "artifact", "the artifact of visual section %d is empty", i+1)
					}
					return nil
				case "version":
					if hasVersion {
						out = ref(CodeDuplicateKey, "version", "section %d has the key \"version\" twice", i+1)
						return out
					}
					hasVersion = true
					if d := c.peek(); d < '0' || d > '9' {
						_, _, rf := c.skip(0)
						artifactBad = ref(CodeBadType, "version", "the version of visual section %d must be a whole number from 1", i+1)
						return rf
					}
					v, rf := c.whole("version")
					switch {
					case rf != nil && rf.Code == CodeNotJSON:
						return rf
					case rf != nil || v < 1 || v > math.MaxUint32:
						artifactBad = ref(CodeBadValue, "version", "the version of visual section %d must be a whole number from 1", i+1)
					}
					return nil
				}
				_, _, rf := c.skip(0)
				return rf
			})
			if rf != nil {
				return rf
			}
			if !visual {
				return nil
			}
			if artifactBad == nil && hasArtifact != hasVersion {
				artifactBad = ref(CodeMissing, "artifact", "visual section %d needs both artifact and version, or neither", i+1)
			}
			if artifactBad != nil {
				out = artifactBad
				return out
			}
			if !bodyIsText {
				out = ref(CodeMissing, "body", "visual section %d has no text body", i+1)
				return out
			}
			if r := check(body); r != nil {
				out = ref(r.Code, r.Field, "visual section %d: %s", i+1, r.Msg)
				return out
			}
			return nil
		})
		return rf
	})
	switch {
	case out != nil:
		return out
	case rf != nil:
		return ref(CodeNotJSON, "", "the detail may hold a visual section but is not readable: %s", rf.Msg)
	case c.peek() != 0 || c.i < len(c.b):
		return ref(CodeNotJSON, "", "the detail has bytes after its object")
	}
	return nil
}

// walk reads an object and calls fn with the scanner at each member's value, which fn must
// read whole. Unlike members it takes any key and does not look for a key twice (the callers
// that care do).
func (s *scan) walk(fn func(key []byte) *Refusal) *Refusal {
	if s.peek() != '{' {
		return ref(CodeNotObject, "", "not an object")
	}
	s.i++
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
		if rf := fn(k); rf != nil {
			return rf
		}
	}
}
