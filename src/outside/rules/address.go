package rules

import (
	"cmp"
	"html"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	longHost = 256 // no host and user part to read is longer
	longPath = 512 // no path to compare is longer
	longMark = 64  // no placeholder is longer
	// overlong stands for an address too long to compare: it is never a known one.
	overlong = "(overlong)"
	// filled stands where a placeholder stood.
	filled = "•"
	// lentMark stands before a path whose content need not be its account's.
	lentMark = "~"
	// blank is a tab or a line end, written out or escaped, that a browser drops from an address.
	blank = `(?:\t|\\[tnr]|\\x0[9adAD]|\\u000[9adAD]|\\u\{0*[9adAD]\})+`
)

var (
	// schemeless is an address that starts with two slashes, or a slash and a backslash, as
	// HTML, CSS and Markdown take it.
	schemeless = regexp.MustCompile(`(?:^|["'(=,\s])(?:/[/\\]|\\/)([^\s"'()<>/\\?#]*[.\]][^\s"'()<>/\\?#]*)`)
	// quoted is the same in a script, where it stands in a string.
	quoted = regexp.MustCompile("[\"'`](?:/[/\\\\]|\\\\/)([a-zA-Z0-9\\-]+\\.[^\\s\"'`<>/\\\\?#]+)")
	// written is a character a script writes by its number, or a slash behind a backslash.
	written = regexp.MustCompile(`\\(?:x[0-9a-fA-F]{2}|u[0-9a-fA-F]{4}|u\{[0-9a-fA-F]{1,6}\}|/)`)
	// blankAfter and blankBefore are such a blank where it stands inside an address.
	blankAfter  = regexp.MustCompile(`([:/])` + blank)
	blankBefore = regexp.MustCompile(blank + `([/.@:])`)
	// scp is user@host:path, as git takes an address without a scheme.
	scp = regexp.MustCompile("(?:^|[\\s\"'`=(\\[{,+])([A-Za-z0-9_.\\-]+)@([A-Za-z0-9\\-]+(?:\\.[A-Za-z0-9\\-]+)+):([^\\s\"'`<>)]+)")
	// pulled is what a Dockerfile takes an image from, and named is the same in YAML.
	pulled = regexp.MustCompile(`(?im)^[ \t]*(?:FROM[ \t]+(?:--\S+[ \t]+)*|(?:COPY|ADD)[ \t]+(?:--\S+[ \t]+)*?--from=|RUN[ \t]+[^\n]*?--mount=\S*?\bfrom=|(ARG|ENV)[ \t]+\w+[= ]["']?)([^\s"',]+)`)
	named  = regexp.MustCompile(`(?m)^[ \t]*(?:-[ \t]+)?["']?(image|container|repository|registry)["']?[ \t]*:[ \t]*["']?([^\s"'#\[{&*|>]+)`)
	// atCommit are the pieces of a path on GitHub that a commit may follow.
	atCommit = []string{"commit", "commits", "blob", "tree", "raw", "archive", "tarball", "zipball", "ref", "sha"}
	// anybodys are the parts of a repository in GitHub's API that others write.
	anybodys = []string{"issues", "pulls", "comments", "forks", "actions", "discussions"}
	// accounts are the hosts where the first piece of a path is always the account.
	accounts = []string{"github.com", "www.github.com", "gist.github.com", "codeload.github.com", "raw.github.com", "raw.githubusercontent.com", "gist.githubusercontent.com", "media.githubusercontent.com"}
	// web are the schemes a browser reads with one slash after them, or none.
	web = []string{"http", "https", "ws", "wss", "ftp"}
	// kinds are first pieces of a path that do not yet say whose it is.
	kinds = []string{"repos", "repositories", "orgs", "users", "projects", "api", "gh", "npm", "v1", "v2", "v3", "v4", "github.com", "gitlab.com", "datasets"}
)

// unescaped is a text as a browser or a script reads it: character references and the
// characters a script writes by number put in, blanks inside an address dropped.
func unescaped(ext, text string) string {
	switch ext {
	case ".html", ".htm", ".svg", ".md", ".mdx", ".vue", ".svelte":
		text = html.UnescapeString(text)
	}
	switch ext {
	case ".html", ".htm", ".svg", ".vue", ".svelte", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs":
		text = blankBefore.ReplaceAllString(blankAfter.ReplaceAllString(text, "$1"), "$1")
	}
	if !strings.Contains(text, `\`) {
		return text
	}
	return written.ReplaceAllStringFunc(text, func(m string) string {
		if m == `\/` {
			return "/"
		}
		n, err := strconv.ParseUint(strings.Trim(m[2:], "{}"), 16, 32)
		if err != nil || n == '\n' {
			return m
		}
		return string(rune(n))
	})
}

// addresses are the places every address in a text of the file p leads to: the host in lower
// case, and after a slash the first piece of the path that says whose it is. A path on GitHub
// that may hold somebody else's content stands once more, whole, after lentMark.
func addresses(p, text string) (out []string) {
	if !strings.Contains(text, ":") && !strings.Contains(text, "/") {
		return nil
	}
	ext := path.Ext(p)
	var bare *regexp.Regexp
	switch ext {
	case ".html", ".htm", ".css", ".scss", ".less", ".vue", ".svelte", ".md", ".mdx", ".svg":
		bare = schemeless
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs":
		bare = quoted
	}
	take := func(s string, dotted bool) {
		if a := address(s, dotted); a != "" {
			out = append(out, a)
			if l := lent(s, a); l != "" {
				out = append(out, l)
			}
		}
	}
	// Both as written and as read: what an escape makes may hide the host, or be it.
	texts := []string{text}
	if plain := unescaped(ext, text); plain != text {
		texts = append(texts, plain)
	}
	for _, t := range texts {
		for i := 0; ; {
			j := strings.IndexByte(t[i:], ':')
			if j < 0 {
				break
			}
			at := i + j + 1
			i = at
			n, slashes := 0, 0
			for at+n < len(t) && (t[at+n] == '/' || t[at+n] == '\\') {
				if t[at+n] == '/' {
					slashes++
				}
				n++
			}
			switch {
			case n >= 2 && slashes > 0: // any scheme
				take(t[at+n:], false)
			case webScheme(t[:at-1]):
				take(t[at+n:], true)
			}
		}
		if bare != nil && (strings.Contains(t, "//") || strings.Contains(t, `/\`) || strings.Contains(t, `\/`)) {
			for _, m := range bare.FindAllStringSubmatchIndex(t, -1) {
				take(t[m[2]:], false)
			}
		}
		if strings.Contains(t, "@") {
			for _, m := range scp.FindAllStringSubmatch(t, -1) {
				if (m[1] == "git" || strings.Contains(m[3], "/")) && !strings.HasPrefix(m[3], "//") {
					take(m[2]+"/"+m[3], false)
				}
			}
		}
	}
	return append(out, images(path.Base(p), text)...)
}

// images are the registry and first piece of every image a Dockerfile or a YAML file names.
// A name of one piece is an official image or a build stage, and nobody else's.
func images(base, text string) (out []string) {
	re := named
	switch {
	case strings.Contains(base, "dockerfile") || strings.Contains(base, "containerfile"):
		re = pulled
	case !strings.HasSuffix(base, ".yml") && !strings.HasSuffix(base, ".yaml"):
		return nil
	}
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		if a := image(m[2], strings.ToLower(m[1])); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// image is the place of the image s names, "" where there is none to tell. key is the word
// that stood before it.
func image(s, key string) string {
	if strings.Contains(s, "://") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "/") {
		return ""
	}
	name, n := word(s, "", longHost)
	if n < 0 {
		return overlong
	}
	name, _, _ = strings.Cut(name, "@") // the digest
	first, rest, slash := strings.Cut(name, "/")
	switch {
	case key == "arg" || key == "env": // any value may stand here: a registry has to show
		if !slash || !strings.Contains(first, ".") {
			return ""
		}
	case key == "registry" && !slash:
		if !strings.Contains(first, ".") {
			return ""
		}
		return host(first)
	case !slash:
		return ""
	}
	registry, account := "docker.io", first
	if strings.ContainsAny(first, ".:"+filled) || first == "localhost" {
		registry = host(first)
		account, _, _ = strings.Cut(rest, "/")
	}
	account, _, _ = strings.Cut(account, ":") // the tag
	if account == "" || account == filled || (registry == "docker.io" && account == "library") {
		return ""
	}
	return registry + "/" + account
}

// lent is the whole address that starts s, after lentMark, where it is one on GitHub whose
// content need not be the account's: a commit, the head of a pull request, an attached file,
// a release download. A fork's commit answers under the name of what it was forked from.
func lent(s, place string) string {
	h, _, _ := strings.Cut(place, "/")
	if h != "github.com" && !strings.HasSuffix(h, ".github.com") && !strings.HasSuffix(h, ".githubusercontent.com") {
		return ""
	}
	from := strings.IndexAny(s, `/\`)
	if from < 0 {
		return ""
	}
	p := s[from:]
	cut := strings.IndexAny(p[:min(len(p), longPath)], " \t\r\n#\"'`<>")
	switch {
	case cut >= 0:
		p = p[:cut]
	case len(p) > longPath:
		return overlong
	}
	p = strings.TrimRight(p, ".,;:!)]}*")
	read := p
	if u, err := url.PathUnescape(p); err == nil {
		read = u
	}
	pieces := strings.FieldsFunc(strings.ToLower(read), func(r rune) bool { return strings.ContainsRune(`/\?=&`, r) })
	if len(pieces) == 0 || !lends(h, pieces) {
		return ""
	}
	return lentMark + h + p
}

func lends(h string, pieces []string) bool {
	// These hosts hold nothing but what somebody uploaded.
	for _, of := range []string{"objects", "user-images", "user-attachments", "release-assets"} {
		if strings.Contains(h, of) {
			return true
		}
	}
	at := func(i int) string {
		if i < len(pieces) {
			return pieces[i]
		}
		return ""
	}
	gist := strings.HasPrefix(h, "gist.")
	for i, p := range pieces {
		stem, ext, _ := strings.Cut(p, ".")
		switch {
		case (i >= 2 || (gist && i >= 1)) && isCommit(stem, 7):
		// Where a commit has to stand, one of four characters may do.
		case i >= 2 && (slices.Contains(atCommit, at(i-1)) || (i == 2 && strings.HasPrefix(h, "raw."))) && isCommit(stem, 4):
		case h == "api.github.com" && i == 3 && pieces[0] == "repos" && slices.Contains(anybodys, p):
		case h == "github.com" && i == 2 && p == "wiki":
		case p == "refs" && at(i+1) == "pull":
		case p == "pull" && (at(i+2) == "head" || at(i+2) == "merge"):
		case i > 0 && at(i-1) == "pull" && (ext == "diff" || ext == "patch"):
		case p == "releases" && (at(i+1) == "download" || at(i+1) == "assets" || at(i+2) == "download"):
		case (i == 0 && p == "user-attachments") || (i == 2 && (p == "files" || p == "assets") && at(i+1) != ""):
		default:
			continue
		}
		return true
	}
	return false
}

// isCommit is a commit id, whole or cut to no less than least characters. One of digits or
// letters alone is one too.
func isCommit(s string, least int) bool {
	return len(s) >= least && len(s) <= 64 && strings.Trim(s, "0123456789abcdef") == ""
}

func webScheme(before string) bool {
	from := len(before)
	for from > 0 && len(before)-from <= len("https") && unicode.IsLetter(rune(before[from-1])) {
		from--
	}
	return slices.Contains(web, strings.ToLower(before[from:]))
}

// address is the place of the address that starts s, "" where there is none: nothing, or
// placeholders alone. dotted asks for a host with a dot.
func address(s string, dotted bool) string {
	authority, n := word(s, "/?#\"'`<>\\", longHost)
	if n < 0 {
		return overlong
	}
	h := host(authority)
	if h == overlong {
		return h
	}
	// A host written as one number is a host too.
	if h == "" || (dotted && !strings.ContainsAny(h, ".[:") && (len(h) < 7 || strings.Trim(h, "0123456789") != "")) {
		return ""
	}
	rest := s[n:]
	if rest == "" || (rest[0] != '/' && rest[0] != '\\') {
		return h
	}
	whole := rest[:min(len(rest), longPath)]
	if i := strings.IndexAny(whole, " \t\r\n?#\"'`<>"); i >= 0 {
		whole = whole[:i]
	} else if len(rest) > longPath {
		return overlong
	}
	if walksBack(whole) {
		return h + whole
	}
	for range 8 {
		rest = strings.TrimLeft(rest, `/\`)
		piece, n := word(rest, "/\\?#\"'`<>()[]{},;|", longHost)
		if n < 0 {
			return overlong
		}
		piece = strings.TrimRight(piece, ".:!*")
		if piece == "" {
			break
		}
		if !slices.Contains(kinds, piece) || slices.Contains(accounts, h) {
			return h + "/" + piece
		}
		rest = rest[n:]
	}
	return h
}

// walksBack is a path that does not stay where it starts.
func walksBack(p string) bool {
	if !strings.Contains(p, "..") && !strings.Contains(p, "%2") {
		return false
	}
	low := strings.ToLower(strings.ReplaceAll(p, `\`, "/")) + "/"
	return strings.Contains(low, "/../") || strings.Contains(low, "%2e")
}

// word reads the start of s up to a blank or one of ends, with a mark for every
// placeholder. n is what it took of s, -1 when that is more than most or a placeholder holds a text.
func word(s, ends string, most int) (w string, n int) {
	var b []byte
	from := 0
	for n < len(s) {
		if n > most {
			return "", -1
		}
		k := placeholder(s[n:], n == 0)
		if k < 0 {
			return "", -1
		}
		if k > 0 {
			b = append(append(b, s[from:n]...), filled...)
			n += k
			from = n
			continue
		}
		r, size := utf8.DecodeRuneInString(s[n:])
		if unicode.IsSpace(r) || strings.ContainsRune(ends, r) {
			break
		}
		n += size
	}
	if b == nil {
		return s[:n], n
	}
	return string(append(b, s[from:n]...)), n
}

// placeholder is the length of the placeholder that starts s, 0 when none does and -1 when it
// holds a text of its own, such as a default, or has no near end: that may be an address. One
// in angle brackets counts only at the start.
func placeholder(s string, first bool) int {
	closed := func(open, end string) int {
		if !strings.HasPrefix(s, open) {
			return 0
		}
		i := strings.Index(s[len(open):max(len(open), min(len(s), longMark))], end)
		if i < 0 {
			return -1
		}
		in := s[len(open) : len(open)+i]
		if strings.ContainsAny(in, "\"'`,") || strings.Contains(in, ":-") || strings.Contains(in, ":=") || ((open == "{" || open == "$(") && strings.Contains(in, ".")) {
			return -1
		}
		return len(open) + i + len(end)
	}
	name := func(c byte) bool {
		return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	switch s[0] {
	case '{':
		if n := closed("{{", "}}"); n != 0 {
			return n
		}
		return closed("{", "}")
	case '$':
		if n := cmp.Or(closed("${", "}"), closed("$(", ")")); n != 0 {
			return n
		}
		n := 1
		for n < len(s) && n < longHost && name(s[n]) {
			n++
		}
		if n > 1 {
			return n
		}
	case '#':
		return closed("#{", "}")
	case '<':
		if first {
			return max(closed("<", ">"), 0)
		}
	case '%':
		hex := func(c byte) bool { return strings.IndexByte("0123456789abcdefABCDEF", c) >= 0 }
		if len(s) > 2 && hex(s[1]) && hex(s[2]) {
			return 0
		}
		n := 1
		for n < len(s) && n < 8 && strings.IndexByte("-+0123456789.*[]", s[n]) >= 0 {
			n++
		}
		if n < len(s) && unicode.IsLetter(rune(s[n])) {
			return n + 1
		}
	}
	return 0
}

// host is the host of an authority, "" where nothing but placeholders is left of it. What
// net/url does not take stays as it is written, and so counts as a host nobody knows.
func host(authority string) string {
	at := strings.LastIndexByte(authority, '@')
	// Where the host of one reader ends before the @, another reads it after: nobody knows.
	if at >= 0 && strings.ContainsAny(authority[:at], ",;|()") {
		return overlong
	}
	authority = authority[at+1:]
	if i := strings.IndexAny(authority, ",;|()"); i >= 0 {
		authority = authority[:i]
	}
	if i := strings.LastIndexByte(authority, ':'); i >= 0 && i > strings.LastIndexByte(authority, ']') {
		authority = authority[:i] // the port
	}
	if strings.IndexFunc(authority, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == ':' }) < 0 {
		return ""
	}
	h := authority
	if u, err := url.Parse("http://" + authority); err == nil {
		h = u.Hostname()
	}
	return strings.ToLower(strings.TrimRight(h, ".:!*}"))
}

// local is an address that stays on the machine or names nobody.
func local(place string) bool {
	host, _, _ := strings.Cut(place, "/")
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "example.com" || strings.HasSuffix(host, ".example") ||
		strings.HasSuffix(host, ".example.com") || strings.HasSuffix(host, ".invalid") || strings.HasSuffix(host, ".test")
}
