package protocol

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isGRPC(r) {
			next.ServeHTTP(w, r)
			return
		}
		if p := r.URL.Path; p == APIPrefix || strings.HasPrefix(p, APIPrefix+"/") {
			next.ServeHTTP(w, stripAPI(r))
			return
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !g.owns(mux, r) && serveUI(ui, w, r) {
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
func serveUI(ui fs.FS, w http.ResponseWriter, r *http.Request) bool {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if uiFile(ui, name, w, r) {
		return true
	}
	if strings.HasPrefix(name, "assets/") || strings.HasSuffix(name, ".md") || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return false
	}
	return uiFile(ui, "index.html", w, r)
}

// uiFile serves one file of the web app with the caching the demo's Caddy gives it: the
// hashed files under assets/ are kept for a year, everything else is checked every time.
func uiFile(ui fs.FS, name string, w http.ResponseWriter, r *http.Request) bool {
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
	body, ok := f.(io.ReadSeeker)
	if !ok {
		b, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		body = bytes.NewReader(b)
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	if strings.HasPrefix(name, "assets/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	if strings.HasSuffix(name, ".md") {
		h.Set("Content-Type", "text/markdown; charset=utf-8")
	}
	http.ServeContent(w, r, name, st.ModTime(), body)
	return true
}
