package picture

import "bytes"

var (
	visualKey = []byte(`"visual"`)
	uEscape   = []byte(`\u`)
)

// CheckDetail checks every visual section of a phone detail before it is forwarded (RFC
// 0052's canonical bytes: UTF-8 JSON with a sections list of {title, body, kind?}). The body
// of a section of kind visual is a picture, and a picture that breaks a rule refuses the
// whole detail with a *Refusal. A canonical that holds no visual section, or that is not the
// sections JSON at all (it is then plain text the phone shows as it is), passes.
//
// The common detail has no picture, so it costs two scans, for the word "visual" and for a
// \u escape (the only way to write that word, or a key, in other letters). A detail with
// either is walked.
func CheckDetail(canonical []byte) error {
	if !bytes.Contains(canonical, visualKey) && !bytes.Contains(canonical, uEscape) {
		return nil
	}
	c := pool.Get().(*checker)
	defer func() {
		c.b = nil
		if cap(c.arena) > 1<<16 {
			c.arena = nil
		}
		pool.Put(c)
	}()
	*c = checker{scan: scan{b: canonical, arena: c.arena[:0]}, ids: c.ids[:0], boxes: c.boxes[:0]}
	var out *Refusal
	rf := c.walk(func(key []byte) *Refusal {
		if string(key) != "sections" {
			_, _, rf := c.skip(0)
			return rf
		}
		_, rf := c.elems("sections", MaxUnits, func(i int) *Refusal {
			var body []byte
			var visual, hasBody bool
			rf := c.walk(func(key []byte) *Refusal {
				switch string(key) {
				case "kind":
					k, rf := c.str("kind", MaxText)
					visual = string(k) == SectionVisual
					return rf
				case "body":
					b, rf := c.str("body", MaxBytes)
					body, hasBody = b, rf == nil
					if rf != nil && rf.Code == CodeTooLong {
						out = ref(CodeTooBig, "body", "visual section %d is longer than %d bytes", i+1, MaxBytes)
					}
					return rf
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
			if !hasBody {
				out = ref(CodeNotJSON, "body", "visual section %d has no body", i+1)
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
		return nil // not sections JSON: plain text the phone shows as it is
	}
	return nil
}

// walk reads an object and calls fn with the scanner at each member's value, which fn must
// read whole. Unlike members it takes any key.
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
