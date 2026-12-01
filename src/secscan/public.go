package secscan

import (
	"bytes"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/egress"
)

// The checks Public runs, as Candidate.Check names them.
const (
	CheckHomePath      = "home-path"
	CheckIPv4          = "ipv4"
	CheckEmail         = "email"
	CheckPrivateMarker = "private-marker"
)

var (
	homePath      = regexp.MustCompile(`/(Users|home)/([a-z][a-z0-9._-]*)`)
	ipv4          = regexp.MustCompile(`\b[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b`)
	email         = regexp.MustCompile(`[A-Za-z0-9._%+*-]+@[A-Za-z0-9.*-]+\.[A-Za-z]{2,}`)
	privateMarker = regexp.MustCompile(`private:(start|end)`)
)

// placeholderUsers are the user names docs write in a home path for anyone's.
var placeholderUsers = map[string]string{
	"you": "a placeholder user", "user": "a placeholder user", "username": "a placeholder user", "me": "a placeholder user",
	"runner": "the CI runner's home",
}

// shownRanges are the special-purpose IPv4 ranges (egress.Special) an address on a
// public page may be in: they name no machine of ours. Private, shared and link-local
// addresses still describe a network, so they are hits.
var shownRanges = []string{"documentation", "loopback", "this network", "reserved", "multicast", "benchmarking",
	"protocol assignments", "6to4 relay"}

// exampleDomains are the domains RFC 2606 and RFC 6761 keep for examples and tests.
var exampleDomains = []string{"example.com", "example.org", "example.net", ".example", ".test", ".invalid", ".localhost"}

// Public lists what must not be on a public page and looks like it, in the text data of
// a published file: a home directory, an IPv4 address, an email address and a private
// marker of the docs, each masked in Excerpt and dismissed (with the reason) when it is a
// placeholder, a documentation or loopback address, an example domain or already masked.
// The public-safety check calls it with Candidates (ahto security scan --public,
// scripts/public-safety.sh).
func Public(data []byte) []Candidate {
	var out []Candidate
	var lines *lineIndex
	lineOf := func(off int) int {
		if lines == nil {
			lines = newLineIndex(data)
		}
		return lines.line(off)
	}
	if bytes.Contains(data, []byte("/Users/")) || bytes.Contains(data, []byte("/home/")) {
		for _, m := range homePath.FindAllSubmatchIndex(data, -1) {
			root, user := string(data[m[2]:m[3]]), string(data[m[4]:m[5]])
			c := Candidate{Check: CheckHomePath, Title: "Home directory", Line: lineOf(m[0]), Excerpt: "/" + root + "/***",
				Dismissed: placeholderUsers[user]}
			if c.Dismissed != "" {
				c.Excerpt = "/" + root + "/" + user
			}
			out = append(out, c)
		}
	}
	for _, m := range ipv4.FindAllIndex(data, -1) {
		c := Candidate{Check: CheckIPv4, Title: "IPv4 address", Line: lineOf(m[0])}
		v := string(data[m[0]:m[1]])
		c.Excerpt = v[:strings.IndexByte(v, '.')] + ".x.x.x"
		switch a, err := netip.ParseAddr(v); {
		case (m[0] > 0 && data[m[0]-1] == '.') || (m[1]+1 < len(data) && data[m[1]] == '.' && isDigit(data[m[1]+1])):
			c.Dismissed = "part of a longer dotted number, such as a version"
		case err != nil:
			c.Dismissed = "not an address: an octet above 255 or a leading zero"
		case slices.Contains(shownRanges, egress.Special(a)):
			c.Dismissed = "a " + egress.Special(a) + " address"
		}
		out = append(out, c)
	}
	if bytes.IndexByte(data, '@') >= 0 {
		for _, m := range email.FindAllIndex(data, -1) {
			v := string(data[m[0]:m[1]])
			at := strings.IndexByte(v, '@')
			local, domain := v[:at], strings.ToLower(v[at+1:])
			c := Candidate{Check: CheckEmail, Title: "Email address", Line: lineOf(m[0]), Dismissed: emailDismissal(local, domain)}
			c.Excerpt = maskEmail(domain, c.Dismissed != "")
			out = append(out, c)
		}
	}
	for _, m := range privateMarker.FindAllIndex(data, -1) {
		out = append(out, Candidate{Check: CheckPrivateMarker, Title: "Private marker of the docs", Line: lineOf(m[0]),
			Excerpt: string(data[m[0]:m[1]])})
	}
	slices.SortStableFunc(out, func(a, b Candidate) int { return a.Line - b.Line })
	return out
}

// emailDismissal says why an address is not one to hide, or "" when it may be a person's.
func emailDismissal(local, domain string) string {
	switch {
	case strings.Contains(local+domain, "*"):
		return "already masked"
	case isDigit(domain[0]):
		return "a package version or an image size, not an address"
	case domain == "users.noreply.github.com" || strings.HasSuffix(domain, ".users.noreply.github.com"):
		return "a GitHub noreply address"
	case local == "git":
		return "the user of a git remote"
	}
	for _, d := range exampleDomains {
		if domain == strings.TrimPrefix(d, ".") || strings.HasSuffix(domain, d) {
			return "an example domain"
		}
	}
	return ""
}

// maskEmail is an address with its local part masked, and its domain too unless the
// address was dismissed (an example domain, a noreply address): ***@***.com.
func maskEmail(domain string, dismissed bool) string {
	if dismissed {
		return "***@" + domain
	}
	if i := strings.LastIndexByte(domain, '.'); i >= 0 {
		return "***@***" + domain[i:]
	}
	return "***@***"
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
