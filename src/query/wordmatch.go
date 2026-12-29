package query

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Matcher finds the words of a search in a text the way WordStart and (?i) on each word
// would, with Unicode simple case folding, without compiling a regexp per search: two
// Unicode-class regexps per word took longer than the whole search from the code index
// (ADR 0045). The code lines of source.Search and the in-memory indexes of the other
// kinds (SearchIndex) rank with it.
type Matcher struct {
	Words [][][]rune // per alternative of each word, per rune, the runes it matches ignoring case
	upper []rune     // per entry of Words, the upper case of its first rune when that differs, else -1
	ends  []int      // where the alternatives of each word end in Words; nil when no word has two
	whole string     // the words joined by a space: what the whole-name ranks compare to
	other []string   // the same for the other choices of alternatives
}

// NewMatcher is the Matcher of words, as Words or SearchWords give them.
func NewMatcher(words []string) *Matcher {
	m := &Matcher{}
	if hasAlt(words) {
		all := wholes(words)
		m.whole, m.other = all[0], all[1:]
		var alts []string
		for _, w := range words {
			alts = append(alts, strings.Split(w, Alt)...)
			m.ends = append(m.ends, len(alts))
		}
		words = alts
	} else {
		m.whole = strings.Join(words, " ")
	}
	for _, w := range words {
		var fw [][]rune
		for _, r := range w {
			orbit := []rune{r}
			for c := unicode.SimpleFold(r); c != r; c = unicode.SimpleFold(c) {
				orbit = append(orbit, c)
			}
			fw = append(fw, orbit)
		}
		up := rune(-1)
		if r, _ := utf8.DecodeRuneInString(w); unicode.IsLetter(r) && unicode.ToUpper(r) != r {
			up = unicode.ToUpper(r)
		}
		m.Words = append(m.Words, fw)
		m.upper = append(m.upper, up)
	}
	return m
}

// FoldAt is where w ends when it starts at byte p of text, ignoring case, or -1.
func FoldAt(text string, p int, w [][]rune) int {
	for _, orbit := range w {
		if p >= len(text) {
			return -1
		}
		r, n := utf8.DecodeRuneInString(text[p:])
		if !slices.Contains(orbit, r) {
			return -1
		}
		p += n
	}
	return p
}

// startsWord says whether word i of m starts a word of text: after the start or a rune
// that is not a letter or a digit, or as its upper case after a lower case letter or a
// digit (the Conn of openConn).
func (m *Matcher) startsWord(text string, i int) bool {
	w, up := m.Words[i], m.upper[i]
	prev := rune(-1)
	for p := 0; p < len(text); {
		r, n := utf8.DecodeRuneInString(text[p:])
		if (prev < 0 || !unicode.IsLetter(prev) && !unicode.IsNumber(prev)) && FoldAt(text, p, w) >= 0 {
			return true
		}
		if up >= 0 && prev >= 0 && (unicode.IsLower(prev) || unicode.IsNumber(prev)) && r == up && FoldAt(text, p+n, w[1:]) >= 0 {
			return true
		}
		prev, p = r, p+n
	}
	return false
}

// StartsAll says whether every word, or one of its alternatives, starts a word of text.
func (m *Matcher) StartsAll(text string) bool {
	if m.ends == nil {
		for i := range m.Words {
			if !m.startsWord(text, i) {
				return false
			}
		}
		return true
	}
	i := 0
	for _, end := range m.ends {
		for i < end && !m.startsWord(text, i) {
			i++
		}
		if i == end {
			return false
		}
		i = end
	}
	return true
}

// Rank is the rank of a name against the words, as the SQL of Search computes it: lower
// is the name in lower case and full the longer form in lower case (container.name, the
// path), or the same as lower.
func (m *Matcher) Rank(name, lower, full string) int {
	exact := func(w string) bool { return lower == w || full == w }
	prefix := func(w string) bool { return strings.HasPrefix(lower, w) || strings.HasPrefix(full, w) }
	switch {
	case exact(m.whole) || slices.ContainsFunc(m.other, exact):
		return RankExact
	case prefix(m.whole) || slices.ContainsFunc(m.other, prefix):
		return RankPrefix
	case m.StartsAll(name):
		return RankWord
	}
	return RankAny
}
