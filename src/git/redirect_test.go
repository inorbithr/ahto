package git

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestSameHostURL(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old/info/refs":
			http.Redirect(w, r, "/new/info/refs?service=git-upload-pack", http.StatusMovedPermanently)
		case "/away/info/refs":
			http.Redirect(w, r, other.URL+"/info/refs?service=git-upload-pack", http.StatusFound)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	if got, err := SameHostURL(ctx, srv.URL+"/old"); err != nil || got != srv.URL+"/new" {
		t.Errorf("same-host redirect = %q, %v; want %s/new", got, err, srv.URL)
	}
	if got, err := SameHostURL(ctx, srv.URL+"/plain"); err != nil || got != srv.URL+"/plain" {
		t.Errorf("no redirect = %q, %v; want the address back", got, err)
	}
	if _, err := SameHostURL(ctx, srv.URL+"/away"); !errors.Is(err, ErrRedirectedAway) {
		t.Errorf("redirect to another host: err = %v, want ErrRedirectedAway", err)
	}
	if elsewhere.Load() != 0 {
		t.Errorf("the other host was asked %d times", elsewhere.Load())
	}
	if got, err := SameHostURL(ctx, "ssh://git@example.com/a/b"); err != nil || got != "ssh://git@example.com/a/b" {
		t.Errorf("ssh = %q, %v", got, err)
	}
}

// The probe reaches an https forge the way the git child does: a CA given in SSL_CERT_FILE
// is trusted, and without it the certificate is refused; the proxy variables (ALL_PROXY
// too) and NO_PROXY choose the proxy; git config is not read (issue 1283).
func TestProbeClientFollowsTheChildEnvironment(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(ca, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	get := func(c *http.Client) error {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
		resp, err := c.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		return err
	}
	if err := get(probeClient([]string{"PATH=/bin"})); err == nil {
		t.Error("an unknown CA was trusted")
	}
	if err := get(probeClient([]string{"SSL_CERT_FILE=" + ca})); err != nil {
		t.Errorf("SSL_CERT_FILE not honoured: %v", err)
	}
	// git config is not read: the child sets GIT_CONFIG_GLOBAL off, so neither is it here.
	if err := get(probeClient([]string{"GIT_SSL_NO_VERIFY=1", "GIT_SSL_CAINFO=" + ca})); err == nil {
		t.Error("a git-only TLS setting changed the probe")
	}

	proxyOf := func(env ...string) string {
		u, err := probeClient(env).Transport.(*http.Transport).Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "forge.example"}})
		if err != nil || u == nil {
			return ""
		}
		return u.Host
	}
	for _, c := range []struct {
		name string
		env  []string
		want string
	}{
		{"none", []string{"PATH=/bin"}, ""},
		{"https_proxy", []string{"https_proxy=http://p1:3128"}, "p1:3128"},
		{"all_proxy", []string{"ALL_PROXY=http://p2:3128"}, "p2:3128"},
		{"https wins over all", []string{"HTTPS_PROXY=http://p1:3128", "ALL_PROXY=http://p2:3128"}, "p1:3128"},
		{"no_proxy", []string{"https_proxy=http://p1:3128", "NO_PROXY=forge.example"}, ""},
		{"proxy with a login is dropped, as for the child", []string{"HTTPS_PROXY=http://u:pw@p1:3128"}, ""},
	} {
		if got := proxyOf(c.env...); got != c.want {
			t.Errorf("%s: proxy %q, want %q", c.name, got, c.want)
		}
	}
}
