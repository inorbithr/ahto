package protocol

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The session cookie of a node open to the network is HttpOnly, SameSite=Strict and Secure,
// also when TLS ends at a proxy in front of it (the hop to the node is plain HTTP). A loopback
// gateway serves plain HTTP, where Secure would keep the browser from sending it back
// (atlas/rfc/0059, section of 2026-12-17).
func TestSessionCookieFlags(t *testing.T) {
	for _, c := range []struct {
		name   string
		caller Caller
		secure bool
	}{
		{"loopback", Caller{}, false},
		{"tls", Caller{TLS: true}, true},
		{"public node behind a proxy", Caller{remotePublic: true}, true},
	} {
		rec := httptest.NewRecorder()
		c.caller.w = rec
		c.caller.setSession(t.Context(), "ab")
		cks := rec.Result().Cookies()
		if len(cks) != 1 {
			t.Fatalf("%s: %d cookies", c.name, len(cks))
		}
		ck := cks[0]
		if !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Secure != c.secure || ck.Path != "/" {
			t.Errorf("%s: httponly %v samesite %v secure %v path %q", c.name, ck.HttpOnly, ck.SameSite, ck.Secure, ck.Path)
		}
	}
}
