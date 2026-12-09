package cli

import "testing"

// The login target comes from a command-line argument: a bare host and a URL both go
// through git.NormalizeURL, so a control character is refused in either.
func TestLoginTarget(t *testing.T) {
	for _, arg := range []string{"evil.example\nhost=github.com", "https://evil.example/a\nb", "https://a%0Ahost=x@evil.example/x/y", "evil.example:8443\x00"} {
		if _, _, err := loginTarget(arg); err == nil {
			t.Errorf("loginTarget(%q) took a control character", arg)
		}
	}
	tg, repo, err := loginTarget("GitHub.com")
	if err != nil || tg.Scheme != "https" || tg.Host != "github.com" || repo != "" {
		t.Errorf("a bare host: %+v %q %v", tg, repo, err)
	}
	tg, _, err = loginTarget("git.example.com:8443")
	if err != nil || tg.Host != "git.example.com:8443" {
		t.Errorf("a host with a port: %+v %v", tg, err)
	}
	tg, repo, err = loginTarget("https://github.com/a/b")
	if err != nil || tg.Host != "github.com" || repo == "" {
		t.Errorf("a repository: %+v %q %v", tg, repo, err)
	}
}
