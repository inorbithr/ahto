package git

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"

	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/redirect"
)

// ErrRedirectedAway is a git remote that sends the fetch to another host, or from https
// to http.
var ErrRedirectedAway = redirect.ErrCrossHost

// redirectProbeTimeout bounds the one request SameHostURL makes.
const redirectProbeTimeout = 30 * time.Second

// SameHostURL answers the address a fetch of rawURL (http or https) ends at when the
// forge redirects within its own host, such as http to https or a renamed path. git
// cannot tell a redirect to the same host from one to another (http.followRedirects is
// all or nothing), so a fetch that follows none asks first: one request for the refs
// advertisement, redirects followed only on the same host and never from https to http.
// A redirect to another host is ErrRedirectedAway. Other schemes, and a remote that
// does not redirect, answer rawURL. The probe sends no login and ignores the status. It
// reaches the forge the way the git child does (see probeClient).
func SameHostURL(ctx context.Context, rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return rawURL, nil
	}
	probe := *u
	probe.Path = strings.TrimRight(u.Path, "/") + "/info/refs"
	probe.RawQuery = "service=git-upload-pack"
	ctx, cancel := context.WithTimeout(ctx, redirectProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe.String(), nil)
	if err != nil {
		return rawURL, nil
	}
	resp, err := redirect.Policy{}.Client(probeClient(os.Environ())).Do(req)
	if errors.Is(err, redirect.ErrCrossHost) || errors.Is(err, redirect.ErrDowngrade) {
		why := "redirects to another host"
		if errors.Is(err, redirect.ErrDowngrade) {
			why = "redirects from https to http"
		}
		return "", fmt.Errorf("git: %s %s, which a fetch does not follow; give the final address: %w", Redact(rawURL), why, ErrRedirectedAway)
	}
	if err != nil {
		// Unreachable or not http: git reports it with its own words.
		return rawURL, nil
	}
	_ = resp.Body.Close()
	f := resp.Request.URL
	if f.Host != u.Host || f.Scheme == u.Scheme && f.Path == probe.Path {
		return rawURL, nil
	}
	p, ok := strings.CutSuffix(f.Path, "/info/refs")
	if !ok {
		return rawURL, nil
	}
	out := *f
	out.Path, out.RawPath, out.RawQuery, out.User = p, "", "", u.User
	return out.String(), nil
}

// probeClient is the client of the redirect probe: it reaches the forge the way the git
// child does, from the environment the child gets (childenv.Base): the proxy variables
// (ALL_PROXY too, as curl reads it; a proxy with a login is dropped there, so here) and
// the CA bundle of SSL_CERT_FILE and SSL_CERT_DIR on top of the system roots. The child
// reads no git config (GIT_CONFIG_GLOBAL and GIT_CONFIG_SYSTEM are off), so http.sslCAInfo,
// http.proxy and http.sslVerify are not read here either: a probe that trusted more than
// the fetch would send the fetch to an address it then fails on, and sslVerify=false must
// never weaken a check. TLS verification stays on (issue 1283).
func probeClient(parent []string) *http.Client {
	env := map[string]string{}
	for _, kv := range childenv.Build(parent, childenv.Base) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	get := func(names ...string) string {
		for _, n := range names {
			if v := env[n]; v != "" {
				return v
			}
		}
		return ""
	}
	cfg := httpproxy.Config{
		HTTPProxy:  get("HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"),
		HTTPSProxy: get("HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"),
		NoProxy:    get("NO_PROXY", "no_proxy"),
	}
	proxy := cfg.ProxyFunc()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = func(r *http.Request) (*url.URL, error) { return proxy(r.URL) }
	if pool := extraRoots(env["SSL_CERT_FILE"], env["SSL_CERT_DIR"]); pool != nil {
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Transport: tr}
}

// extraRoots is the system roots plus the PEM files of file and of dir; nil when neither
// names anything readable.
func extraRoots(file, dir string) *x509.CertPool {
	var files []string
	if file != "" {
		files = append(files, file)
	}
	if dir != "" {
		for _, d := range filepath.SplitList(dir) {
			m, _ := filepath.Glob(filepath.Join(d, "*"))
			files = append(files, m...)
		}
	}
	var pool *x509.CertPool
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if pool == nil {
			if pool, _ = x509.SystemCertPool(); pool == nil {
				pool = x509.NewCertPool()
			}
		}
		pool.AppendCertsFromPEM(b)
	}
	return pool
}
