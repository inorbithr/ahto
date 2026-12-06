// Package loopback says whether a host or an address is this machine, and serves a
// handler on one. It is the one check behind every listener that must stay on loopback
// (protocol.listen, and through Serve --pprof-listen, --otlp-listen and --tap-listen) and
// behind the gateway's Host and Origin checks.
package loopback

import (
	"net"
	"net/url"
)

// Host reports whether host is this machine: "localhost" or a loopback IP. An empty host
// (which listens on every address) is not.
func Host(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Addr is Host for an address that may carry a port: a listen address, a Host header or
// a socket peer.
func Addr(addr string) bool {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return Host(host)
	}
	return Host(addr)
}

// HTTPSOrLocal reports whether u may be dialled as an upstream: https, or http to a
// loopback host (a model or release server on this machine). It needs a host. It is the one
// copy of this rule; a caller adds its own checks (credentials, path) and its own wording.
func HTTPSOrLocal(u *url.URL) bool {
	if u.Hostname() == "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && Host(u.Hostname())
}
