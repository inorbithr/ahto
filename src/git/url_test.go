package git

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{ //nolint:gosec // fake credentials that Redact must remove
		"https://user:pass@github.com/a/b.git":            "https://***@github.com/a/b.git",
		"fetch https://tok@host/x?access_token=s3cret ok": "fetch https://***@host/x ok",
		"https://github.com/a/b":                          "https://github.com/a/b",
		"ssh://git@host:2222/r":                           "ssh://***@host:2222/r",
		"no url here":                                     "no url here",
		"two: http://a:b@x/1 and git://c@y/2?q=1#frag":    "two: http://***@x/1 and git://***@y/2#frag",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestNormalizeURL(t *testing.T) {
	abs, err := filepath.Abs("some/repo")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		in, fetch, id, scheme, host string
		hasUser                     bool
	}{
		{"https://github.com/golang/example", "https://github.com/golang/example", "github.com/golang/example", "https", "github.com", false},
		{"https://GitHub.com:443/golang/example.git/", "https://github.com/golang/example.git/", "github.com/golang/example", "https", "github.com", false},
		{"https://user:pw@github.com/a/b?x=1", "https://github.com/a/b", "github.com/a/b", "https", "github.com", true},
		{"https://host:8443/a/./c/../b", "https://host:8443/a/b", "host:8443/a/b", "https", "host:8443", false},
		{"git@github.com:golang/example.git", "ssh://git@github.com/golang/example.git", "github.com/golang/example", "ssh", "github.com", false},
		{"ssh://git@host:22/r.git", "ssh://git@host/r.git", "host/r", "ssh", "host", false},
		{"git+ssh://host/r", "ssh://host/r", "host/r", "ssh", "host", false},
		{"git://host:9418/r", "git://host/r", "host/r", "git", "host", false},
		{"https://h/%7euser/r%2Fx", "https://h/~user/r%2Fx", "h/~user/r%2Fx", "https", "h", false},
		{"some/repo", abs, "file:" + filepath.ToSlash(abs), "file", "", false},
		{"file://" + filepath.ToSlash(abs), abs, "file:" + filepath.ToSlash(abs), "file", "", false},
	} {
		n, err := NormalizeURL(tc.in)
		if err != nil {
			t.Errorf("NormalizeURL(%q): %v", tc.in, err)
			continue
		}
		if n.FetchURL != tc.fetch || n.IdentityKey != tc.id || n.Scheme != tc.scheme || n.Host != tc.host || (n.User != nil) != tc.hasUser {
			t.Errorf("NormalizeURL(%q) = fetch %q id %q scheme %q host %q user %v", tc.in, n.FetchURL, n.IdentityKey, n.Scheme, n.Host, n.User != nil)
		}
	}
	for _, bad := range []string{
		"", "ext::sh -c touch% /tmp/x", "fd::3", "ftp://host/r", "https:///nohost",
		"file://otherhost/r", "https://h/r\nx", "https://user:pw@[::1/r",
	} {
		n, err := NormalizeURL(bad)
		if err == nil {
			t.Errorf("NormalizeURL(%q) = %+v; want an error", bad, n)
			continue
		}
		if strings.Contains(err.Error(), "pw") {
			t.Errorf("NormalizeURL(%q) error leaks the password: %v", bad, err)
		}
	}
}

// A host that starts with a dash is an ssh option (ssh://-oProxyCommand=...), and a control
// character in the user info is a line injected into git credential's input.
func TestNormalizeURLRefusesOptionHostsAndControlCharacters(t *testing.T) {
	for _, raw := range []string{
		"ssh://-oProxyCommand=touch%20x/repo",
		"https://-host.example/a/b",
		"https://me%0Ahost=github.com@evil.example/x/y",
		"https://me:pw%0Dx@evil.example/x/y",
		"ssh://me%00@evil.example/x/y",
	} {
		if n, err := NormalizeURL(raw); err == nil {
			t.Errorf("NormalizeURL(%q) = %+v, want an error", raw, n)
		}
	}
	if _, err := NormalizeURL("https://me:pw@host.example/x/y"); err != nil {
		t.Errorf("a plain user name and password: %v", err)
	}
}

// "file:/dir" has no "//", so it reads as an ssh address: it is refused, saying to give the path.
func TestNormalizeURLRefusesFileColonPath(t *testing.T) {
	for _, raw := range []string{"file:/repos/probe", "File:/repos/probe"} {
		_, err := NormalizeURL(raw)
		if err == nil || !strings.Contains(err.Error(), `give the folder's path, "/repos/probe"`) {
			t.Errorf("NormalizeURL(%q) = %v", raw, err)
		}
	}
	if n, err := NormalizeURL("file:///repos/probe"); err != nil || n.IdentityKey != "file:/repos/probe" {
		t.Errorf("file URL = %q, %v", n.IdentityKey, err)
	}
}
