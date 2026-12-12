// Package redirect is the one redirect rule for every request the server makes to an
// address it did not write itself: a forge, a registry, a bucket, a model endpoint.
// Callers pick the strictness; the default is the strictest rule that still allows a
// same-host move (http to https, a renamed path), at most 10 hops.
package redirect

import (
	"errors"
	"net/http"
	"net/url"
)

// MaxHops is how many redirects a request follows.
const MaxHops = 10

var (
	// ErrCrossHost is a redirect to another host.
	ErrCrossHost = errors.New("redirect to another host")
	// ErrDowngrade is a redirect from https to http on the same host.
	ErrDowngrade = errors.New("redirect from https to http")
	// ErrTooMany is a request that was redirected MaxHops times.
	ErrTooMany = errors.New("stopped after 10 redirects")
)

// Policy is a redirect rule. The zero value follows a redirect on the same host only,
// never from https to http, up to MaxHops.
type Policy struct {
	// None follows no redirect: the redirect answer itself is returned, so a key in the
	// request stays where it was sent.
	None bool
	// AnyHost allows a redirect to another host (a CDN in front of a bucket); the
	// downgrade and Scheme rules still hold.
	AnyHost bool
	// Scheme, if set, vets every redirect target (the bundle fetch allows https, or http
	// to this machine).
	Scheme func(*url.URL) error
}

// Check is an http.Client CheckRedirect.
func (p Policy) Check(req *http.Request, via []*http.Request) error {
	if p.None {
		return http.ErrUseLastResponse
	}
	if len(via) == 0 {
		return nil
	}
	if !p.AnyHost && req.URL.Host != via[0].URL.Host {
		return ErrCrossHost
	}
	if p.Scheme != nil {
		if err := p.Scheme(req.URL); err != nil {
			return err
		}
	} else if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return ErrDowngrade
	}
	if len(via) >= MaxHops {
		return ErrTooMany
	}
	return nil
}

// Client is a copy of c (a new client when c is nil) that follows p.
func (p Policy) Client(c *http.Client) *http.Client {
	n := &http.Client{}
	if c != nil {
		cp := *c
		n = &cp
	}
	n.CheckRedirect = p.Check
	return n
}
