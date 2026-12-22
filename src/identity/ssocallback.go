package identity

import (
	"crypto/subtle"
	"html"
	"net/http"
	"strings"

	"github.com/inorbithr/ahto/src/protocol"
)

// The gateway's part of the provider sign-in over HTTP (atlas/rfc/0059, 4.1): two routes below
// /signin/ on the gateway's existing mux, as one public surface. Both answer only a request
// that reached this machine's socket from this machine, whatever allow_remote says.
//
//	GET /signin/begin/<nonce>   spends the single-use begin nonce, sets the cookie the callback
//	                            needs and redirects to the provider's page
//	GET /signin/callback        the provider's return: code and state, and the cookie
//
// The browser is the only caller that holds the cookie, so a local process, or a container that
// reaches the host's loopback, that has only the provider's address cannot finish a sign-in.

const cookieName = "ahto-signin"

// SignInSurface is the surface the gateway mounts at /signin/. It is public because the cookie,
// the state and the loopback socket are its checks, not a session.
func (s *Service) SignInSurface() protocol.Surface {
	return protocol.NewPublicSurface("signin", "/signin/", func(*protocol.Gateway) http.Handler { return s.signInHandler() })
}

// signInHandler routes the two paths; StripPrefix has cut "/signin" off, so the handler reads
// them as /begin/<nonce> and /callback.
func (s *Service) signInHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /begin/{nonce}", s.begin)
	mux.HandleFunc("GET /callback", s.callback)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if c := protocol.CallerOf(r.Context()); !s.on() || s.SignIn == nil || c == nil || !c.LocalBrowser() {
			page(w, http.StatusForbidden, "Sign-in is not available here.")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// begin is the first visit of the browser: it spends the nonce, sets the cookie and goes to the
// provider. An unknown, used or expired nonce gets the same page as an unknown state, and no
// cookie.
func (s *Service) begin(w http.ResponseWriter, r *http.Request) {
	cookie, to, ok := s.begun(r.PathValue("nonce"))
	if !ok {
		page(w, http.StatusNotFound, "This sign-in is not open. Start it again in the app.")
		return
	}
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: the return address is http on 127.0.0.1, where Secure would keep the browser from sending it
		Name: cookieName, Value: cookie, Path: "/signin/", MaxAge: int(signInLife.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, to, http.StatusFound)
}

// callback is the provider's return. It answers a fixed page that echoes nothing from the query.
func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var cookie string
	if c, err := r.Cookie(cookieName); err == nil {
		cookie = c.Value
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		s.cancel(q.Get("state"), cookie)
		page(w, http.StatusBadRequest, "The sign-in did not finish. You can close this tab and try again in the app.")
		return
	}
	if reason := s.completeSignIn(q.Get("state"), q.Get("code"), nil, cookie, true); reason != "" {
		page(w, http.StatusBadRequest, "This sign-in is not open. Start it again in the app.")
		return
	}
	page(w, http.StatusOK, "You are signed in at the provider. You can close this tab and go back to the app.")
}

// cancel ends the sign-in a browser's callback says failed (the person pressed Cancel), when the
// cookie proves it is that browser's. The app's watch hears REFUSED with code_refused.
func (s *Service) cancel(state, cookie string) {
	g := &s.sso
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.byState[state]; p != nil && !p.codeSeen && p.cookie != "" && subtle.ConstantTimeCompare([]byte(cookie), []byte(p.cookie)) == 1 {
		p.codeSeen = true
		p.refuse(reasonCodeRefused, "")
	}
}

func page(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(code)
	_, _ = w.Write([]byte("<!doctype html><meta charset=utf-8><title>ahto</title><body style=\"font:16px system-ui;margin:3em auto;max-width:30em\"><p>" + html.EscapeString(strings.TrimSpace(msg)) + "</p>"))
}
