package protocol

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// APIPrefix is where the web app calls the gateway: a request below it is served as if it
// came without the prefix, and the discovery pages name the prefix in their URLs.
const APIPrefix = "/api"

// withUI answers the web app (Options.UI) around the gateway's own handler:
//
//   - a path below /api goes to the gateway without /api, with X-Forwarded-Prefix /api
//     (after any prefix a proxy in front already sent);
//   - a GET or HEAD the gateway has no handler or REST route for is answered from the web
//     app: its file, or index.html for a page the app routes itself;
//   - everything else, gRPC included, goes to the gateway unchanged.
//
// So the gateway's own paths (/healthz, /mcp, /llms.txt, /openapi.json, the /v1 routes)
// answer at the root as they do without a web app, and the app fills the rest.
func (g *Gateway) withUI(mux *http.ServeMux, next http.Handler) http.Handler {
	ui := g.opts.UI
	if ui == nil {
		return next
	}
	// The gate at Invoke requires the write token in the Ahto-Write header on a loopback
	// gateway with identity off (atlas/studies/0036, ADR 0027). The app the gateway serves
	// itself is same-origin and goes through no proxy, so the gateway hands its own page the
	// token to echo back; the browser's same-origin policy keeps a cross-site attacker from
	// reading it. The token is injected only when the gate is live (identity off, token set)
	// and the gateway takes no remote callers: with allow_remote the page goes to anyone who
	// reaches the port or a proxy in front of it, and the token would open every write to them.
	pageToken := func() string {
		if g.identity().on() || g.settings.AllowRemote {
			return ""
		}
		return g.writeToken
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isGRPC(r) {
			next.ServeHTTP(w, r)
			return
		}
		if p := r.URL.Path; p == APIPrefix || strings.HasPrefix(p, APIPrefix+"/") {
			next.ServeHTTP(w, stripAPI(r))
			return
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !g.owns(mux, r) && serveUI(ui, pageToken(), w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// stripAPI is the request without the /api prefix, with the prefix added to
// X-Forwarded-Prefix.
func stripAPI(r *http.Request) *http.Request {
	prefix := ForwardedPrefix(r) + APIPrefix
	r2 := r.Clone(r.Context())
	r2.URL.Path = strings.TrimPrefix(r.URL.Path, APIPrefix)
	if r2.URL.Path == "" {
		r2.URL.Path = "/"
	}
	if raw, ok := strings.CutPrefix(r.URL.RawPath, APIPrefix); ok && raw != "" {
		r2.URL.RawPath = raw
	} else {
		r2.URL.RawPath = ""
	}
	r2.RequestURI = r2.URL.RequestURI()
	r2.Header.Set("X-Forwarded-Prefix", prefix)
	return r2
}

// owns reports whether the gateway itself answers the path: a handler other than the REST
// catch-all at "/", or a path whose first segment starts a REST route (/v1/...), so a
// mistyped API path stays a JSON 404 and never becomes the web app.
func (g *Gateway) owns(mux *http.ServeMux, r *http.Request) bool {
	_, pattern := mux.Handler(r)
	switch pattern {
	case "":
		return false
	case "/":
		first := firstSegment(r.URL.EscapedPath())
		for _, rpc := range g.table.Load().rpcs {
			for _, b := range rpc.Bindings {
				if firstSegment(b.Template.String()) == first {
					return true
				}
			}
		}
		return false
	}
	return true
}

// firstSegment is "/v1" for "/v1/base/ping", and "/" for "/".
func firstSegment(p string) string {
	if i := strings.IndexByte(strings.TrimPrefix(p, "/"), '/'); i >= 0 {
		return p[:i+1]
	}
	return p
}

// serveUI writes the web app's answer and reports whether it had one. A missing file under
// assets/, a missing .md, and a missing path asked for by a client that does not take HTML
// get no answer here, so the gateway's JSON 404 goes out.
func serveUI(ui fs.FS, token string, w http.ResponseWriter, r *http.Request) bool {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if uiFile(ui, name, token, w, r) {
		return true
	}
	if strings.HasPrefix(name, "assets/") || strings.HasSuffix(name, ".md") || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return false
	}
	return uiFile(ui, "index.html", token, w, r)
}

// uiFile serves one file of the web app with the caching the demo's Caddy gives it: the
// hashed files under assets/ are kept for a year, everything else is checked every time.
func uiFile(ui fs.FS, name, token string, w http.ResponseWriter, r *http.Request) bool {
	if !fs.ValidPath(name) {
		return false
	}
	f, err := ui.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return false
	}
	modTime := st.ModTime()
	body, ok := f.(io.ReadSeeker)
	if !ok {
		b, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		body = bytes.NewReader(b)
	}
	// index.html carries the write token for its own same-origin writes when the gate is
	// live. Injecting changes the length, so serve the rewritten bytes with the time now.
	if token != "" && name == "index.html" {
		b, err := io.ReadAll(body)
		if err != nil {
			return false
		}
		body = bytes.NewReader(injectWriteToken(b, token))
		modTime = time.Time{}
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "frame-ancestors 'self'") // no other origin shows the page inside its own
	h.Set("X-Frame-Options", "SAMEORIGIN")
	if strings.HasPrefix(name, "assets/") {
		h.Set("Cache-Control", ImmutableCache)
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	if strings.HasSuffix(name, ".md") {
		h.Set("Content-Type", "text/markdown; charset=utf-8")
	}
	http.ServeContent(w, r, name, modTime, body)
	return true
}

// injectWriteToken puts a small inline script into index.html that adds the Ahto-Write
// header to the page's own same-origin /api requests, and keeps the token as
// window.ahtoWriteToken for the page's WebSocket, which cannot set a header, so the app
// the gateway serves itself passes the write gate (atlas/studies/0036). The browser's same-origin policy keeps a
// cross-site page from reading this one's HTML, so the token stays out of an attacker's
// reach. The token is JSON-encoded (HTML-escaped), so it cannot break out of the script.
func injectWriteToken(html []byte, token string) []byte {
	enc, err := json.Marshal(token) // default escaping turns < > & into \u00xx: no </script> breakout
	if err != nil {
		return html
	}
	script := []byte(`<script>(function(){var t=` + string(enc) + `;if(!t)return;window.ahtoWriteToken=t;` +
		`var api=location.origin+"/api";var of=window.fetch.bind(window);` +
		`window.fetch=function(i,o){try{var u=(typeof i==="string"?i:(i&&i.url))||"";` +
		`var abs=new URL(u,location.href).href;` +
		`if(abs===api||abs.indexOf(api+"/")===0){o=Object.assign({},o);` +
		`var src=(o&&o.headers)||(i&&typeof i==="object"?i.headers:null)||{};` +
		`var h=new Headers(src);if(!h.has("Ahto-Write")){h.set("Ahto-Write",t);o.headers=h;}}}` +
		`catch(e){}return of(i,o);};})();</script>`)
	if i := bytes.LastIndex(html, []byte("</head>")); i >= 0 {
		return append(append(append([]byte{}, html[:i]...), script...), html[i:]...)
	}
	if i := bytes.LastIndex(html, []byte("</body>")); i >= 0 {
		return append(append(append([]byte{}, html[:i]...), script...), html[i:]...)
	}
	return append(append([]byte{}, html...), script...)
}
