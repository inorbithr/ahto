package git

import (
	"regexp"
)

// urlRE finds URLs with a scheme: the scheme, optional userinfo, the rest up to a
// query, fragment or space, and an optional query.
var urlRE = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)([^/\s@?#]*@)?([^\s?#]*)(\?[^\s#]*)?`)

// Redact returns s with the userinfo of every URL in it replaced by "***" and every
// query string dropped, so a log line or an error never holds a password or a token.
func Redact(s string) string {
	return urlRE.ReplaceAllStringFunc(s, func(u string) string {
		m := urlRE.FindStringSubmatch(u)
		out := m[1]
		if m[2] != "" {
			out += "***@"
		}
		return out + m[3]
	})
}
