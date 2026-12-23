package git

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// Normalized is a remote URL as ahto stores and fetches it.
type Normalized struct {
	// FetchURL is what git is given: no password, no token. For ssh it keeps the user
	// name, which picks the account on the server and is not a secret.
	FetchURL string
	// IdentityKey names the repository across remotes: host and path, without a
	// trailing "/" or ".git"; "file:" and the path for a local repository.
	IdentityKey string
	// Scheme is https, http, ssh, git or file.
	Scheme string
	// Host is the host, with the port when it is not the default.
	Host string
	// Path is the normalized path.
	Path string
	// User is the userinfo taken out of the URL, for this run's credentials only. It
	// is never stored or logged.
	User *url.Userinfo
}

var defaultPorts = map[string]string{"https": "443", "http": "80", "ssh": "22", "git": "9418"}

// NormalizeURL reads a remote as git does (a URL, an scp-like address or a local path)
// and returns it normalized (atlas/rfc/0004, URL normalization and identity).
// Remote helpers ("transport::address", including ext::) are refused.
func NormalizeURL(raw string) (Normalized, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Normalized{}, errors.New("git: empty URL")
	}
	for _, c := range s {
		if c < 0x20 || c == 0x7f {
			return Normalized{}, errors.New("git: URL has a control character")
		}
	}
	if i := strings.Index(s, "::"); i > 0 && isScheme(s[:i]) {
		return Normalized{}, fmt.Errorf("git: remote helper %q:: is not allowed", s[:i])
	}
	if strings.Contains(s, "://") {
		return normalizeURL(s)
	}
	colon, slash := strings.IndexByte(s, ':'), strings.IndexByte(s, '/')
	if colon < 0 || (slash >= 0 && slash < colon) || isDrive(s) {
		return normalizeLocal(s)
	}
	// scp-like: [user@]host:path, read by git as ssh://[user@]host/path.
	userHost, p := s[:colon], s[colon+1:]
	// "file:/dir" is how a local repository is listed, not how one is addressed.
	if strings.EqualFold(userHost, "file") && strings.HasPrefix(p, "/") {
		return Normalized{}, fmt.Errorf("git: %q reads as an ssh address with the host %q; give the folder's path, %q", raw, userHost, p)
	}
	user, host, hasUser := strings.Cut(userHost, "@")
	if !hasUser {
		user, host = "", userHost
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "" {
		return Normalized{}, fmt.Errorf("git: %q has no host", Redact(raw))
	}
	u := &url.URL{Scheme: "ssh", Host: host, Path: "/" + strings.TrimPrefix(p, "/")}
	if user != "" {
		u.User = url.User(user)
	}
	if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	}
	return normalizeURL(u.String())
}

func isScheme(s string) bool {
	if s == "" || !isAlpha(s[0]) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !isAlpha(c) && (c < '0' || c > '9') && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func isAlpha(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// isDrive reports a Windows drive path such as C:\repo or C:/repo.
func isDrive(s string) bool {
	return len(s) >= 3 && isAlpha(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

func normalizeLocal(p string) (Normalized, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return Normalized{}, fmt.Errorf("git: local path %q: %w", p, err)
	}
	abs = filepath.Clean(abs)
	return Normalized{FetchURL: abs, IdentityKey: "file:" + filepath.ToSlash(abs), Scheme: "file", Path: abs}, nil
}

// hasControl says whether s holds a control character: a newline in a value written to a
// line-based protocol (git credential) adds a line of the writer's choosing.
func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func normalizeURL(s string) (Normalized, error) {
	u, err := url.Parse(s)
	if err != nil {
		return Normalized{}, fmt.Errorf("git: %s", Redact(err.Error()))
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "git+ssh", "ssh+git":
		scheme = "ssh"
	}
	if !slices.Contains(Schemes, scheme) {
		return Normalized{}, fmt.Errorf("git: scheme %q is not one of %v", scheme, Schemes)
	}
	if scheme == "file" {
		if h := strings.ToLower(u.Host); h != "" && h != "localhost" {
			return Normalized{}, fmt.Errorf("git: file URL with host %q", u.Host)
		}
		return normalizeLocal(u.Path)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return Normalized{}, fmt.Errorf("git: %q has no host", Redact(s))
	}
	if strings.HasPrefix(host, "-") {
		return Normalized{}, fmt.Errorf("git: host %q starts with a dash", host) // ssh would read it as an option
	}
	if u.User != nil {
		pw, _ := u.User.Password()
		if hasControl(u.User.Username()) || hasControl(pw) {
			return Normalized{}, errors.New("git: the URL's user name or password holds a control character")
		}
	}
	hostport := host
	if strings.Contains(host, ":") {
		hostport = "[" + host + "]"
	}
	if port := u.Port(); port != "" && port != defaultPorts[scheme] {
		hostport = net.JoinHostPort(host, port)
	}
	p := cleanPath(normalizeEscapes(u.EscapedPath()))

	n := Normalized{Scheme: scheme, Host: hostport, Path: p, User: u.User}
	fetch := &url.URL{Scheme: scheme, Host: hostport}
	if scheme == "ssh" && u.User != nil && u.User.Username() != "" {
		fetch.User = url.User(u.User.Username())
		if _, hasPass := u.User.Password(); !hasPass {
			n.User = nil // the ssh user name is part of the address, not a credential
		}
	}
	n.FetchURL = fetch.String() + p
	id := strings.TrimSuffix(strings.TrimSuffix(p, "/"), ".git")
	n.IdentityKey = hostport + id
	return n, nil
}

// cleanPath resolves "." and ".." segments and keeps a trailing slash.
func cleanPath(p string) string {
	if p == "" {
		return "/"
	}
	c := path.Clean("/" + p)
	if strings.HasSuffix(p, "/") && c != "/" {
		c += "/"
	}
	return c
}

// normalizeEscapes upper-cases percent escapes and decodes those of unreserved
// characters, as git's url_normalize does.
func normalizeEscapes(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] == '%' && i+2 < len(p) && isHex(p[i+1]) && isHex(p[i+2]) {
			c := unhex(p[i+1])<<4 | unhex(p[i+2])
			if isUnreserved(c) {
				b.WriteByte(c)
			} else {
				b.WriteString(strings.ToUpper(p[i : i+3]))
			}
			i += 2
			continue
		}
		b.WriteByte(p[i])
	}
	return b.String()
}

func isHex(c byte) bool { return c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'f' }

func unhex(c byte) byte {
	if c <= '9' {
		return c - '0'
	}
	return (c | 0x20) - 'a' + 10
}

func isUnreserved(c byte) bool {
	return isAlpha(c) || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~'
}
