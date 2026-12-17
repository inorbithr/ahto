// Package redact makes untrusted text fit to keep or to show: what an agent read or
// wrote, keys and tokens too, reaches a store or a view only through Text.
package redact

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/secscan"
)

// clipped is what words.Clip adds to a text it cut; Text leaves room for it.
const clipped = "..."

// Text is s printable only (words.Printable: no terminal escapes), its secrets masked
// (secscan.Redact), the passwords and query strings of its URLs dropped (git.Redact),
// and cut to at most n bytes, ending in "..." when it was cut. s is cut to twice n
// before the scan, so a long text costs no more than that.
func Text(s string, n int) string {
	t, _ := TextCut(s, n)
	return t
}

// TextCut is Text, and whether it cut s.
func TextCut(s string, n int) (string, bool) {
	c := git.Redact(anthropicKeys(secscan.Redact(words.Printable(words.Clip(s, 2*n)))))
	return words.Clip(c, n-len(clipped)), len(s) > 2*n || len(c) > n-len(clipped)
}

// anthropicPrefix starts an Anthropic key. The secret rules know the real shapes (api, admin,
// oauth, 80 to 120 characters); a cautious mask also takes any shorter one, so a key cut by a
// clip, a model or a person's typing is not left in a text that is kept or shown.
const anthropicPrefix = "sk-ant-"

// minAnthropic is how many characters of [A-Za-z0-9_-] after the prefix make a key.
const minAnthropic = 8

// anthropicKeys replaces every sk-ant- followed by at least minAnthropic key characters,
// and those characters, with secscan.Mask. A text without the prefix is returned as it is.
func anthropicKeys(s string) string {
	i := strings.Index(s, anthropicPrefix)
	if i < 0 {
		return s
	}
	var b strings.Builder
	for i >= 0 {
		end := i + len(anthropicPrefix)
		for end < len(s) && keyChar(s[end]) {
			end++
		}
		b.WriteString(s[:i])
		if end-i-len(anthropicPrefix) >= minAnthropic {
			b.WriteString(secscan.Mask)
		} else {
			b.WriteString(s[i:end])
		}
		s = s[end:]
		i = strings.Index(s, anthropicPrefix)
	}
	b.WriteString(s)
	return b.String()
}

func keyChar(c byte) bool {
	return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// MinSecret is the shortest configured value Values will mask. A shorter one (a
// two-letter header, "true", "1") would mangle ordinary text; real keys and tokens are
// longer.
const MinSecret = 8

// Values replaces every secret that is at least MinSecret long with secscan.Mask, as
// the provider may echo it: as is, JSON-escaped, or URL-encoded. A Bearer or Basic
// prefix is left, the value after it goes. It is the step for text that carries what a
// provider or server said back, with the agent's configured keys and header values.
func Values(s string, secrets []string) string {
	return mask(s, Longest(secrets))
}

// ValuesAny is Values for secrets the caller knows are secret whatever their length (a
// server's header and env values, which the operator wrote as credentials): it has no
// MinSecret floor, and skips only the empty value.
func ValuesAny(s string, secrets []string) string {
	return mask(s, longest(secrets, 1))
}

func mask(s string, secrets []string) string {
	for _, v := range secrets {
		forms := forms(v)
		for _, f := range forms {
			s = strings.ReplaceAll(s, f, secscan.Mask)
		}
	}
	return s
}

// Longest is the secrets of at least MinSecret bytes, longest first and without
// repeats: a secret that holds another is masked whole, not left half-shown.
func Longest(secrets []string) []string { return longest(secrets, MinSecret) }

func longest(secrets []string, floor int) []string {
	var out []string
	for _, v := range secrets {
		for _, w := range []string{v, bare(v)} {
			if len(w) >= floor && !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b string) int { return len(b) - len(a) })
	return out
}

// bare is v without a leading Bearer, Basic or Token scheme: a provider may echo the
// credential alone.
func bare(v string) string {
	for _, p := range []string{"Bearer ", "Basic ", "Token "} {
		if len(v) > len(p) && strings.EqualFold(v[:len(p)], p) {
			return v[len(p):]
		}
	}
	return v
}

// forms are the ways a provider may echo v: as is, URL-encoded, JSON-escaped.
func forms(v string) []string {
	out := []string{v, url.QueryEscape(v), url.PathEscape(v)}
	if j, err := json.Marshal(v); err == nil {
		out = append(out, string(j[1:len(j)-1]))
	}
	return out
}

// Reach is the length of the longest text Values would mask for secrets: the longest
// form of any of them. A stream held back by Reach-1 bytes cannot split one.
func Reach(secrets []string) int {
	n := 0
	for _, v := range Longest(secrets) {
		for _, f := range forms(v) {
			n = max(n, len(f))
		}
	}
	return n
}
