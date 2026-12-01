package secscan

import (
	"bytes"
	"fmt"
	"slices"
	"unicode/utf8"
)

// Candidate is one thing a check of published files found: a secret, or something shaped
// like one that is not (Dismissed says why). The secret never leaves the package: Excerpt
// is its first characters and an ellipsis, or the name it is assigned to.
type Candidate struct {
	Check       string `json:"check"`
	Title       string `json:"title"`
	Line        int    `json:"line"`
	Excerpt     string `json:"excerpt"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// Dismissed is why the candidate is not a problem, "" when it is one.
	Dismissed string `json:"dismissed,omitempty"`
}

// excerptRunes is how much of a value an excerpt shows.
const excerptRunes = 6

// excerpt is the first excerptRunes characters of v and an ellipsis.
func excerpt(v string) string {
	n, i := 0, 0
	for i < len(v) && n < excerptRunes {
		_, w := utf8.DecodeRuneInString(v[i:])
		i += w
		n++
	}
	return v[:i] + "…"
}

// maxToken is how far after a rule's prefix a prefix-only candidate reads.
const maxToken = 200

// Candidates lists the secrets of the text data of the file at p, as Scan finds them,
// and every match the secret rules dismissed, with the reason. Then it lists each
// secret's prefix ("sk-ant-", "ghp_") that no rule matched, such as the "sk-ant-…" a form
// shows as a placeholder: dismissed when it is a placeholder, repeated, the prefix alone
// or too short for the rule, and a secret when 20 or more random characters follow it,
// so a key the rules' exact shapes miss is still found. A check of published pages calls
// it (ahto security scan).
func Candidates(p string, data []byte) []Candidate {
	var out []Candidate
	lower := bytes.ToLower(data)
	var lines *lineIndex
	index := func() *lineIndex {
		if lines == nil {
			lines = newLineIndex(data)
		}
		return lines
	}
	var spans [][2]int
	add := func(f found, why string) {
		spans = append(spans, f.match)
		v := string(data[f.value[0]:f.value[1]])
		ex := excerpt(v)
		if f.rule.byName {
			ex = f.name // a value a person chose may be short; its name says what it is
		}
		c := Candidate{Check: f.rule.id, Title: f.rule.title, Line: index().line(f.match[0]), Excerpt: ex, Dismissed: why}
		if why == "" {
			c.Fingerprint = f.fingerprint(p, data)
		}
		out = append(out, c)
	}
	secrets(p, data, lower, index, func(f found) bool { add(f, ""); return true }, add)
	for i := range secretRules {
		r := &secretRules[i]
		if r.prefix == nil || (r.files != nil && !r.files(p)) || !containsAny(lower, r.keywords) {
			continue
		}
		for _, m := range r.prefix.FindAllIndex(data, -1) {
			if overlaps(spans, m[0], m[1]) {
				continue
			}
			end := m[1]
			for end < len(data) && end-m[1] < maxToken && !stop(data[end]) {
				end++
			}
			token := string(data[m[0]:end])
			c := Candidate{Check: r.id, Title: r.title, Line: index().line(m[0]), Excerpt: excerpt(token),
				Dismissed: prefixDismissal(r, string(bytes.TrimLeft(data[m[1]:end], "-_")))}
			if c.Dismissed == "" {
				c.Fingerprint = fingerprint(r.id, token)
			}
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b Candidate) int { return a.Line - b.Line })
	return slices.CompactFunc(out, func(a, b Candidate) bool {
		return a == b
	})
}

// stop says whether c ends the token after a prefix: a space, a quote or a bracket.
func stop(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', '"', '\'', '`', '<', '>', '(', ')', '[', ']', '{', '}', ',', ';', '\\':
		return true
	}
	return false
}

// prefixDismissal says why body, what follows a rule's prefix, is not a secret, or ""
// when it may be one: 20 or more characters with the rule's entropy.
func prefixDismissal(r *secretRule, body string) string {
	switch {
	case body == "":
		return "the prefix alone with no key after it"
	case placeholderMark(body) != "":
		return fmt.Sprintf("placeholder %q", placeholderMark(body))
	case repeated(body):
		return "repeated characters"
	case len(body) < 20:
		return fmt.Sprintf("%d characters after the prefix, too short for a key", len(body))
	case Entropy(body) < max(r.entropy, 3):
		return fmt.Sprintf("low entropy, %.1f bits per byte below %.1f", Entropy(body), max(r.entropy, 3))
	}
	return ""
}
