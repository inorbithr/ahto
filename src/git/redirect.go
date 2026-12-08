package git

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrRedirectedAway is a git remote that sends the fetch to another host, or from https
// to http.
var ErrRedirectedAway = errors.New("redirect to another host")

// redirectProbeTimeout bounds the one request SameHostURL makes.
const redirectProbeTimeout = 30 * time.Second

// SameHostURL answers the address a fetch of rawURL (http or https) ends at when the
// forge redirects within its own host, such as http to https or a renamed path. git
// cannot tell a redirect to the same host from one to another (http.followRedirects is
// all or nothing), so a fetch that follows none asks first: one request for the refs
// advertisement, redirects followed only on the same host and never from https to http.
// A redirect to another host is ErrRedirectedAway. Other schemes, and a remote that
// does not redirect, answer rawURL. The probe sends no login and ignores the status.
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
	c := &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Host != via[0].URL.Host || (via[0].URL.Scheme == "https" && r.URL.Scheme != "https") {
			return ErrRedirectedAway
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}}
	resp, err := c.Do(req)
	if errors.Is(err, ErrRedirectedAway) {
		return "", fmt.Errorf("git: %s redirects to another host, which a fetch does not follow; give the final address: %w", Redact(rawURL), ErrRedirectedAway)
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
